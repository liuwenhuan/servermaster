package portable

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/store"
)

const pxaPW = "px-secret-pw-77"

// pxaSeed gives the store two proxies (one with a password in sec), custom mode and a server using the first.
func pxaSeed(t *testing.T, st *store.Store, sec *core.MemSecrets) {
	t.Helper()
	ctx := context.Background()
	seed(t, st)
	cfg := netproxy.Config{Mode: netproxy.ModeCustom, Default: "hk", Proxies: []netproxy.Proxy{
		{ID: "hk", Name: "香港", Type: "socks5", Host: "198.51.100.9", Port: 1080, Username: "u", SSH: true},
		{ID: "web", Name: "web-only", Type: "http", Host: "198.51.100.10", Port: 8080},
	}}
	if err := netproxy.Save(ctx, st, cfg); err != nil {
		t.Fatal(err)
	}
	if err := sec.Set(netproxy.SecretKey("hk"), []byte(pxaPW)); err != nil {
		t.Fatal(err)
	}
	s, _ := st.Servers(ctx)
	for _, sv := range s {
		if sv.ID == "bast" {
			sv.ProxyID = "hk"
			if err := st.SaveServer(ctx, sv); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func pxaServer(t *testing.T, st *store.Store, alias string) store.Server {
	t.Helper()
	list, _ := st.Servers(context.Background())
	for _, s := range list {
		if s.Alias == alias {
			return s
		}
	}
	t.Fatalf("no server %s", alias)
	return store.Server{}
}

func TestPxaPlainExportCarriesProxiesNotPasswords(t *testing.T) {
	st := openMem(t)
	sec := &core.MemSecrets{}
	pxaSeed(t, st, sec)
	cfg, err := Export(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := Marshal(cfg)
	if strings.Contains(string(data), pxaPW) || cfg.Secrets != nil {
		t.Fatalf("plain export holds a credential: %s", data)
	}
	if cfg.Proxy == nil || cfg.Proxy.Mode != "custom" || cfg.Proxy.Default != "香港" || len(cfg.Proxy.Proxies) != 2 {
		t.Fatalf("proxy section: %+v", cfg.Proxy)
	}
	var bast Server
	for _, s := range cfg.Servers {
		if s.Alias == "bastion" {
			bast = s
		}
	}
	if bast.Proxy != "香港" {
		t.Fatalf("server proxy: %q", bast.Proxy)
	}
	if _, raw := cfg.Settings[netproxy.SettingKey]; raw {
		t.Fatal("the raw net.proxy setting travels with its local ids")
	}
}

func TestPxaSecureRoundTrip(t *testing.T) {
	src := openMem(t)
	srcSec := &core.MemSecrets{}
	pxaSeed(t, src, srcSec)
	ctx := context.Background()
	blob, cfg, err := ExportSecure(ctx, src, srcSec, "export-pass-1")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Secrets == nil || len(cfg.Secrets.Proxies) != 1 || cfg.Secrets.Proxies[0].Password != pxaPW {
		t.Fatalf("proxy secrets: %+v", cfg.Secrets)
	}
	if strings.Contains(string(blob), pxaPW) {
		t.Fatal("password visible in the sealed file")
	}
	dst := openMem(t)
	dstSec := &core.MemSecrets{}
	rep, err := ImportFile(ctx, dst, blob, "export-pass-1", ImportOptions{Secrets: dstSec})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ProxiesAdded) != 2 {
		t.Fatalf("report: %+v", rep)
	}
	got := netproxy.Load(ctx, dst)
	if got.Mode != netproxy.ModeCustom || len(got.Proxies) != 2 {
		t.Fatalf("config: %+v", got)
	}
	def, ok := got.Find(got.Default)
	if !ok || def.Name != "香港" || !def.SSH || def.Username != "u" {
		t.Fatalf("default: %+v", def)
	}
	if b, err := dstSec.Get(netproxy.SecretKey(def.ID)); err != nil || string(b) != pxaPW {
		t.Fatalf("password not restored: %q %v", b, err)
	}
	if sv := pxaServer(t, dst, "bastion"); sv.ProxyID != def.ID {
		t.Fatalf("server proxy id %q, want %q", sv.ProxyID, def.ID)
	}
	// importing again merges by name: no duplicates, same ids
	if rep, err = ImportFile(ctx, dst, blob, "export-pass-1", ImportOptions{Secrets: dstSec}); err != nil {
		t.Fatal(err)
	}
	if len(rep.ProxiesAdded) != 0 || len(rep.ProxiesUpdated) != 2 || len(netproxy.Load(ctx, dst).Proxies) != 2 {
		t.Fatalf("second import: %+v", rep)
	}
}

func TestPxaOldBackupKeepsProxies(t *testing.T) {
	st := openMem(t)
	pxaSeed(t, st, &core.MemSecrets{})
	old := `{"version":1,"exported_at":"x","groups":[],"servers":[{"alias":"bastion","host":"198.51.100.7","port":22,"username":"root","auth_type":"password","os_family":"","sort":0}]}`
	rep, err := Import(context.Background(), st, []byte(old))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 0 {
		t.Fatalf("warnings: %v", rep.Warnings)
	}
	if got := netproxy.Load(context.Background(), st); got.Mode != netproxy.ModeCustom || len(got.Proxies) != 2 {
		t.Fatalf("an old file changed the proxy settings: %+v", got)
	}
	if pxaServer(t, st, "bastion").ProxyID != "hk" {
		t.Fatal("an old file cleared the server's proxy")
	}
}

func TestPxaMissingProxyFallsBackToDirect(t *testing.T) {
	st := openMem(t)
	cfg := `{"version":1,"exported_at":"x","groups":[],"servers":[{"alias":"a","host":"h","port":22,"username":"root","auth_type":"password","os_family":"","sort":0,"proxy":"gone"}]}`
	rep, err := Import(context.Background(), st, []byte(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "gone") {
		t.Fatalf("warnings: %v", rep.Warnings)
	}
	if pxaServer(t, st, "a").ProxyID != "" {
		t.Fatal("server still points at a proxy that does not exist")
	}
}

func TestPxaJumpAndProxyConflictKeepsJump(t *testing.T) {
	st := openMem(t)
	file := Config{Version: Version, Proxy: &ProxySection{Mode: "direct", Proxies: []ProxyEntry{{Name: "p", Type: "socks5", Host: "h", Port: 1, SSH: true}}},
		Servers: []Server{{Alias: "j", Host: "jh", Port: 22}, {Alias: "x", Host: "xh", Port: 22, Jump: "j", Proxy: "p"}}}
	data, _ := json.Marshal(file)
	rep, err := Import(context.Background(), st, data)
	if err != nil {
		t.Fatal(err)
	}
	x := pxaServer(t, st, "x")
	if x.JumpID == "" || x.ProxyID != "" || len(rep.Warnings) != 1 {
		t.Fatalf("x: %+v warnings %v", x, rep.Warnings)
	}
}

func TestPxaImportKeepsExistingPasswordOfSameName(t *testing.T) {
	st := openMem(t)
	sec := &core.MemSecrets{}
	pxaSeed(t, st, sec)
	data, _ := Marshal(Config{Version: Version, Proxy: &ProxySection{Mode: "custom", Default: "香港",
		Proxies: []ProxyEntry{{Name: "香港", Type: "socks5", Host: "198.51.100.99", Port: 1081, Username: "u", SSH: true}}}})
	if _, err := Import(context.Background(), st, data); err != nil {
		t.Fatal(err)
	}
	got := netproxy.Load(context.Background(), st)
	p, _ := got.Find("hk")
	if p.Host != "198.51.100.99" || len(got.Proxies) != 2 {
		t.Fatalf("not merged by name: %+v", got)
	}
	if b, err := sec.Get(netproxy.SecretKey("hk")); err != nil || string(b) != pxaPW {
		t.Fatal("existing password lost")
	}
}
