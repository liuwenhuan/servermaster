package core

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/store"
	_ "modernc.org/sqlite"
)

func npxSetup(t *testing.T) (*Core, *store.Store) {
	t.Helper()
	c, st := newCore(t)
	ctx := context.Background()
	cfg := netproxy.Config{Mode: netproxy.ModeDirect, Proxies: []netproxy.Proxy{
		{ID: "p1", Name: "socks", Type: "socks5", Host: "127.0.0.1", Port: 1080, Username: "u", SSH: true},
		{ID: "p2", Name: "web only", Type: "http", Host: "127.0.0.1", Port: 3128, SSH: false},
	}}
	if err := c.SetProxyConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := c.SetProxyPassword("p1", "pw1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		netproxy.Default.Attach(nil, nil)
		netproxy.Default.Set(context.Background(), netproxy.Config{})
	})
	return c, st
}

func TestNpxResolveUsesProxy(t *testing.T) {
	ctx := context.Background()
	c, st := npxSetup(t)
	st.SaveServer(ctx, store.Server{ID: "a", Alias: "a", Host: "h", Username: "u", AuthType: "agent", ProxyID: "p1"})
	st.SaveServer(ctx, store.Server{ID: "b", Alias: "b", Host: "h", Username: "u", AuthType: "agent", ProxyID: "p2"})
	st.SaveServer(ctx, store.Server{ID: "j", Alias: "j", Host: "h", Username: "u", AuthType: "agent"})
	st.SaveServer(ctx, store.Server{ID: "both", Alias: "both", Host: "h", Username: "u", AuthType: "agent", ProxyID: "p1", JumpID: "j"})
	st.SaveServer(ctx, store.Server{ID: "gone", Alias: "gone", Host: "h", Username: "u", AuthType: "agent", ProxyID: "zzz"})
	c.Reload(ctx)

	tg, err := c.Resolve(ctx, "a")
	if err != nil || tg.Proxy == nil || tg.Proxy.ID != "p1" || tg.ProxyPassword != "pw1" {
		t.Fatalf("%+v %v", tg, err)
	}
	if tg, _ := c.Resolve(ctx, "b"); tg.Proxy != nil {
		t.Fatal("a proxy that is not for SSH must not be used")
	}
	if tg, err := c.Resolve(ctx, "gone"); err != nil || tg.Proxy != nil {
		t.Fatalf("missing proxy should mean direct: %+v %v", tg, err)
	}
	if _, err := c.Resolve(ctx, "both"); err == nil {
		t.Fatal("proxy and jump host together must be refused")
	}
	// Probe takes the same path (unreachable proxy port: a connection error, not a panic)
	_, err = c.Probe(ctx, store.Server{ID: "a", Host: "h", Port: 22, Username: "u", AuthType: "agent", ProxyID: "p1", JumpID: "j"}, Credentials{})
	if err == nil {
		t.Fatal("probe with proxy and jump must fail")
	}
}

func TestNpxDeleteProxyFallsBack(t *testing.T) {
	ctx := context.Background()
	c, st := npxSetup(t)
	st.SaveServer(ctx, store.Server{ID: "a", Alias: "a", Host: "h", Username: "u", AuthType: "agent", ProxyID: "p1"})
	st.SaveServer(ctx, store.Server{ID: "b", Alias: "b", Host: "h", Username: "u", AuthType: "agent", ProxyID: "p1"})
	st.SaveServer(ctx, store.Server{ID: "c", Alias: "c", Host: "h", Username: "u", AuthType: "agent"})
	c.Reload(ctx)
	if err := c.SetProxyConfig(ctx, netproxy.Config{Mode: netproxy.ModeCustom, Default: "p1", Proxies: c.ProxyConfig().Proxies}); err != nil {
		t.Fatal(err)
	}
	users, err := c.ProxyUsers(ctx, "p1")
	if err != nil || len(users) != 2 {
		t.Fatalf("users %v %v", users, err)
	}
	affected, err := c.DeleteProxy(ctx, "p1")
	if err != nil || len(affected) != 2 {
		t.Fatalf("affected %v %v", affected, err)
	}
	for _, id := range []string{"a", "b"} {
		sv, _ := st.Server(ctx, id)
		if sv.ProxyID != "" {
			t.Fatalf("%s still points at the deleted proxy", id)
		}
		if tg, _ := c.Resolve(ctx, id); tg.Proxy != nil {
			t.Fatalf("%s resolves through a deleted proxy", id)
		}
	}
	cfg := c.ProxyConfig()
	if _, ok := cfg.Find("p1"); ok || cfg.Mode != netproxy.ModeSystem || cfg.Default != "" {
		t.Fatalf("config after delete: %+v", cfg)
	}
	if c.ProxyHasPassword("p1") {
		t.Fatal("password of a deleted proxy is still in the keychain")
	}
	// persisted
	if st.Setting(ctx, netproxy.SettingKey, "") == "" || strings.Contains(st.Setting(ctx, netproxy.SettingKey, ""), `"p1"`) {
		t.Fatalf("stored: %s", st.Setting(ctx, netproxy.SettingKey, ""))
	}
	if _, err := c.DeleteProxy(ctx, "p1"); err == nil {
		t.Fatal("deleting twice should say the proxy does not exist")
	}
}

func TestNpxSSHFlagOffReleasesServers(t *testing.T) {
	ctx := context.Background()
	c, st := npxSetup(t)
	st.SaveServer(ctx, store.Server{ID: "a", Alias: "a", Host: "h", Username: "u", AuthType: "agent", ProxyID: "p1"})
	c.Reload(ctx)
	cfg := c.ProxyConfig()
	cfg.Proxies[0].SSH = false
	if err := c.SetProxyConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if sv, _ := st.Server(ctx, "a"); sv.ProxyID != "" {
		t.Fatal("a proxy no longer allowed for SSH must release its servers")
	}
	if !c.ProxyHasPassword("p1") {
		t.Fatal("the password must stay when only the SSH flag changed")
	}
}

func TestNpxTestProxyUnknownAndSecrets(t *testing.T) {
	c, _ := npxSetup(t)
	if r := c.TestProxy(context.Background(), "nope", ""); r.OK || r.Err == "" {
		t.Fatalf("%+v", r)
	}
	if err := c.SetProxyPassword("nope", "x"); err == nil {
		t.Fatal("password for an unknown proxy")
	}
	r := c.TestProxy(context.Background(), "p1", "127.0.0.1:9") // nothing listens on 1080
	if r.OK || strings.Contains(r.Err, "pw1") {
		t.Fatalf("%+v", r)
	}
}

// An old database (created before proxy_id existed) is upgraded when it is opened.
func TestNpxMigrateOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE server (id TEXT PRIMARY KEY, alias TEXT NOT NULL UNIQUE, group_id INTEGER, tags TEXT NOT NULL DEFAULT '[]',
		os_family TEXT NOT NULL DEFAULT 'linux', host TEXT NOT NULL, port INTEGER NOT NULL DEFAULT 22, username TEXT NOT NULL, auth_type TEXT NOT NULL,
		key_path TEXT, secret_ref TEXT, jump_server_id TEXT, hostkey_fp TEXT, country TEXT, city TEXT, provider TEXT, console_url TEXT, renew_url TEXT,
		note TEXT NOT NULL DEFAULT '', sort INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
		INSERT INTO server(id, alias, host, username, auth_type, created_at) VALUES('old','old','h','u','agent',1);`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open old db: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	sv, err := st.Server(ctx, "old")
	if err != nil || sv.ProxyID != "" {
		t.Fatalf("%+v %v", sv, err)
	}
	sv.ProxyID = "p9"
	if err := st.SaveServer(ctx, sv); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.ServersUsingProxy(ctx, "p9"); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if n, err := st.ClearProxyRef(ctx, "p9"); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
}
