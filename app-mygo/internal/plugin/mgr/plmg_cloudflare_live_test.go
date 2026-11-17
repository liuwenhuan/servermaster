package mgr

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/builtin"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// TestPlmgCloudflareLive runs the read-only actions of the built-in Cloudflare plugin against the real API with a
// token from the environment (CF_TOKEN); it is skipped without one. Run it with the token taken from the keychain in
// the same command, never written down:
//
//	CF_TOKEN="$(secret-tool lookup service servermaster-test key cloudflare-token)" go test ./internal/plugin/mgr -run CloudflareLive -v
//
// It logs only counts and yes/no, never the token, account names or ids. Nothing is changed on the account.
func TestPlmgCloudflareLive(t *testing.T) {
	tok := os.Getenv("CF_TOKEN")
	if tok == "" {
		t.Skip("CF_TOKEN not set")
	}
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	defer c.Close()
	env := &actions.Env{Core: c, Host: &plmgHost{}}
	reg := actions.Default(env)
	m := New(Options{Core: c, Registry: reg, Dir: filepath.Join(dir, "plugins"), Builtin: builtin.FS,
		Net: plugin.NetOptions{Proxy: http.ProxyFromEnvironment}})
	env.Plugins = m
	ctx := context.Background()
	if err := m.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.SetSecret(ctx, "cloudflare", "default", "api_token", tok+"\n"); err != nil { // as pasted, with a line break
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "cloudflare", false); err != nil {
		t.Fatal(err)
	}
	call := func(action, args string) (actions.Result, error) {
		cl := actions.Caller{Source: "assistant", Approve: func(context.Context, actions.Request) error { return nil }}
		return reg.Call(ctx, cl, action, json.RawMessage(args))
	}
	type zone struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Account string `json:"account"`
	}
	zonesOf := func(res actions.Result) []zone {
		b, _ := json.Marshal(res.Data)
		var d struct {
			Items []zone `json:"items"`
		}
		_ = json.Unmarshal(b, &d)
		return d.Items
	}
	setAcc := func(v string) {
		if err := m.SetSetting(ctx, "cloudflare", "default", "default_account", v); err != nil {
			t.Fatal(err)
		}
	}

	tr, err := m.TestConnection(ctx, "cloudflare", "")
	if err != nil || !tr.OK {
		t.Fatalf("test connection failed: %v (ok=%v)", err, tr.OK)
	}
	t.Logf("test connection: ok, mentions zone count: %v, mentions account: %v", strings.Contains(tr.Message, "令牌能看到的域名数量"), strings.Contains(tr.Message, "使用的账户"))

	res, err := call("cloudflare.zones", `{}`)
	if err != nil {
		t.Fatalf("zones: %v", err)
	}
	zs := zonesOf(res)
	t.Logf("zones (no default account): %d", len(zs))
	if len(zs) == 0 {
		t.Fatal("no zone")
	}
	z := zs[0]
	if _, err := call("cloudflare.zone_get", `{"zone":"`+z.Name+`"}`); err != nil {
		t.Fatalf("zone_get: %v", err)
	}
	t.Log("zone_get: ok")
	dr, err := call("cloudflare.dns_list", `{"zone":"`+z.Name+`"}`)
	if err != nil {
		t.Fatalf("dns_list: %v", err)
	}
	b, _ := json.Marshal(dr.Data)
	var dd struct {
		Count int `json:"count"`
	}
	_ = json.Unmarshal(b, &dd)
	t.Logf("dns_list: %d records", dd.Count)

	// the default account in the forms users type: full name, upper case, the e-mail part only, the id
	full := z.Account
	variants := map[string]string{"full name": full, "upper case": strings.ToUpper(full)}
	if i := strings.Index(full, "'s Account"); i > 0 {
		variants["e-mail only"] = full[:i]
	}
	for label, v := range variants {
		if v == "" {
			continue
		}
		setAcc(v)
		r, err := call("cloudflare.zones", `{}`)
		if err != nil {
			t.Errorf("default account (%s): %v", label, "error")
			continue
		}
		t.Logf("default account (%s): %d zones", label, len(zonesOf(r)))
		if len(zonesOf(r)) == 0 {
			t.Errorf("default account (%s): 0 zones", label)
		}
	}
	setAcc("no-such-account-xyz")
	_, err = call("cloudflare.zones", `{}`)
	t.Logf("default account (no match): error=%v, lists accounts=%v", err != nil, err != nil && strings.Contains(err.Error(), "可选："))
	if err == nil {
		t.Error("an unmatched default account must fail")
	}
	if _, err := call("cloudflare.zone_get", `{"zone":"`+z.Name+`"}`); err != nil {
		t.Errorf("zone_get with an unmatched default account: %v", err)
	}
	tr, _ = m.TestConnection(ctx, "cloudflare", "")
	t.Logf("test connection with unmatched account: ok=%v, says no match=%v", tr.OK, strings.Contains(tr.Message, "没有匹配到"))
	setAcc("")
	// an account-level action finds the account from the zones (the token cannot list accounts)
	for _, a := range []string{"cloudflare.workers_list", "cloudflare.tunnels"} {
		_, err := call(a, `{}`)
		status := "ok"
		if err != nil {
			status = "error"
			for _, code := range []string{"HTTP 401", "HTTP 403", "找不到 Cloudflare 账户", "多个账户"} {
				if strings.Contains(err.Error(), code) {
					status = code
				}
			}
		}
		t.Logf("%s: %s", a, status)
	}
	ar, err := call("cloudflare.accounts", `{}`)
	t.Logf("accounts: error=%v, has explanation when empty=%v", err != nil, err == nil && strings.Contains(ar.Summary, "Account Settings"))
}
