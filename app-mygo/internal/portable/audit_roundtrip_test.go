package portable

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// An audit of a whole export and import: a realistic machine A (renamed host, empty group, ordered groups, key file,
// key in the keychain, jump host, proxy, billing, models, per-host settings) is exported with a password and imported
// into a fresh machine B; what does not come back is listed.
func TestAuditFullRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := openMem(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	keyDir := t.TempDir()
	keyFile := filepath.Join(keyDir, "id_ed25519")
	must(os.WriteFile(keyFile, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nKEYA\n-----END OPENSSH PRIVATE KEY-----\n"), 0o600))

	// Groups in the user's order, one of them empty.
	must(src.SetSetting(ctx, core.SettingGroupOrder, `["备份","生产","空分组"]`))
	must(src.SetSetting(ctx, core.SettingGroupsExtra, `["空分组"]`))
	// A host whose alias was changed after it was created: its id is the old name.
	servers := []store.Server{
		{ID: "bastion", Alias: "bastion", Group: "生产", Host: "198.51.100.7", Port: 22, Username: "root", AuthType: "password", OSFamily: "linux", Sort: 1, Tags: []string{"edge", "jp"}},
		{ID: "old-name", Alias: "new-name", Group: "生产", Host: "203.0.113.41", Port: 2222, Username: "deploy", AuthType: "key", KeyPath: keyFile, JumpID: "bastion", Sort: 2, OSFamily: "linux", Note: "主库", Country: "DE", City: "Frankfurt", Provider: "Hetzner", RenewURL: "https://r", ConsoleURL: "https://c"},
		{ID: "kc-key", Alias: "kc-key", Group: "备份", Host: "192.0.2.9", Port: 22, Username: "u", AuthType: "key", KeyPath: core.KeyInKeychain, Sort: 3, OSFamily: "linux"},
		{ID: "win", Alias: "win-build", Group: "备份", Host: "192.0.2.20", Port: 22, Username: "Administrator", AuthType: "password", OSFamily: "windows", Sort: 4, ProxyID: "hk"},
		{ID: "agentk", Alias: "agent-host", Host: "192.0.2.30", Port: 22, Username: "a", AuthType: "agent", OSFamily: "linux", Sort: 5},
	}
	for _, s := range servers {
		must(src.SaveServer(ctx, s))
	}
	must(src.SaveBilling(ctx, store.Billing{ServerID: "old-name", Price: 9.5, Currency: "EUR", CycleMonths: 12, NextDue: "2027-01-02", AutoRenew: true, RemindDays: []int{14, 3}, TrafficQuota: 5 << 40, TrafficMode: "out", BillingDay: 5}))
	must(templates.Save(ctx, src, templates.Template{ID: "my-disk", Name: "磁盘", Risk: "low", Scripts: map[string]string{"linux": "df -h"}}))
	must(src.SaveProvider(ctx, store.Provider{ID: "p1", Kind: "openai", Name: "DeepSeek", BaseURL: "https://x/v1", Model: "m", SecretRef: "llm:p1", Sort: 0}))
	must(src.SaveProvider(ctx, store.Provider{ID: "p2", Kind: "openai", Name: "本地", BaseURL: "http://127.0.0.1:11434/v1", Model: "q", Trusted: true, Sort: 1}))
	must(src.SetDefaultProvider(ctx, "p2"))
	must(netproxy.Save(ctx, src, netproxy.Config{Mode: netproxy.ModeCustom, Default: "hk", Proxies: []netproxy.Proxy{
		{ID: "hk", Name: "HK", Type: netproxy.TypeSOCKS5, Host: "10.0.0.2", Port: 1080, Username: "u", SSH: true}}}))
	// Settings: ordinary, and keyed by a host id.
	must(src.SetSetting(ctx, "theme", "dark"))
	must(src.SetSetting(ctx, "ui.text_scale", "1.2"))
	must(src.SetSetting(ctx, agent.KeyConfPrefix+"old-name", `{"cpu":91}`))
	must(src.SetSetting(ctx, agent.KeyConfGlobal, `{"cpu":80}`))
	must(src.SetSetting(ctx, "billing.notified", `{"old-name":["2027-01-02:14"]}`))
	must(src.SetSetting(ctx, "ui.attention", `{"handled":{"off-old-name":{}}}`))

	kc := memSecrets{
		core.SecretKey("bastion", "password"): []byte("pw-bastion"), core.SecretKey("win", "password"): []byte("pw-win"),
		core.SecretKey("old-name", "passphrase"): []byte("pp-key"), core.SecretKey("kc-key", "key"): []byte("KEYKC"),
		"llm:p1": []byte("sk-1"), netproxy.SecretKey("hk"): []byte("pw-proxy"),
	}
	old := defaultKDF
	defaultKDF = fastKDF
	defer func() { defaultKDF = old }()
	data, _, err := ExportSecure(ctx, src, kc, "export-pass-1")
	must(err)

	must(os.Remove(keyFile)) // machine B does not have the key file
	dst := openMem(t)
	dkc := memSecrets{}
	rep, err := ImportFile(ctx, dst, data, "export-pass-1", ImportOptions{Secrets: dkc, KeyDir: filepath.Join(t.TempDir(), "keys")})
	must(err)
	t.Logf("report: added %v updated %v warnings %v pending %d settings %d", rep.ServersAdded, rep.ServersUpdated, rep.Warnings, len(rep.Pending), rep.Settings)

	var problems []string
	bad := func(format string, a ...any) { problems = append(problems, format); t.Errorf(format, a...) }

	// Groups: order and the empty one.
	for k, want := range map[string]string{core.SettingGroupOrder: `["备份","生产","空分组"]`, core.SettingGroupsExtra: `["空分组"]`} {
		if g := dst.Setting(ctx, k, ""); g != want {
			bad("group setting %s: %q became %q", k, want, g)
		}
	}
	// Servers: every portable field.
	got, _ := dst.Servers(ctx)
	byAlias := map[string]store.Server{}
	for _, s := range got {
		byAlias[s.Alias] = s
	}
	for _, w := range servers {
		g, ok := byAlias[w.Alias]
		if !ok {
			bad("server %q is missing", w.Alias)
			continue
		}
		for _, f := range []string{"Group", "OSFamily", "Host", "Port", "Username", "AuthType", "Country", "City", "Provider", "ConsoleURL", "RenewURL", "Note", "Sort"} {
			if a, b := reflect.ValueOf(w).FieldByName(f).Interface(), reflect.ValueOf(g).FieldByName(f).Interface(); !reflect.DeepEqual(a, b) {
				bad("server %q field %s: %v became %v", w.Alias, f, a, b)
			}
		}
		if !slices.Equal(w.Tags, g.Tags) && !(len(w.Tags) == 0 && len(g.Tags) == 0) {
			bad("server %q tags: %v became %v", w.Alias, w.Tags, g.Tags)
		}
	}
	// Jump and proxy by relation.
	if j := byAlias["new-name"].JumpID; j == "" || byAlias["bastion"].ID != j {
		bad("the jump host of new-name is lost: %q", j)
	}
	pc := netproxy.Load(ctx, dst)
	if p, ok := pc.Find(byAlias["win-build"].ProxyID); !ok || p.Name != "HK" {
		bad("the proxy of win-build is lost: %+v", byAlias["win-build"].ProxyID)
	}
	// Credentials.
	chk := func(what, key, want string) {
		if g, err := dkc.Get(key); err != nil || string(g) != want {
			bad("%s not restored (%v)", what, err)
		}
	}
	chk("bastion password", core.SecretKey(byAlias["bastion"].ID, "password"), "pw-bastion")
	chk("win-build password", core.SecretKey(byAlias["win-build"].ID, "password"), "pw-win")
	chk("passphrase of new-name", core.SecretKey(byAlias["new-name"].ID, "passphrase"), "pp-key")
	chk("proxy password", netproxy.SecretKey(pc.Default), "pw-proxy")
	if k := byAlias["new-name"]; k.KeyPath != core.KeyInKeychain {
		bad("the key file of new-name should be in the keychain on B, path %q", k.KeyPath)
	} else {
		chk("key file of new-name", core.SecretKey(k.ID, "key"), "-----BEGIN OPENSSH PRIVATE KEY-----\nKEYA\n-----END OPENSSH PRIVATE KEY-----\n")
	}
	if k := byAlias["kc-key"]; k.KeyPath != core.KeyInKeychain {
		bad("the keychain key of kc-key: path %q", k.KeyPath)
	} else {
		chk("keychain key of kc-key", core.SecretKey(k.ID, "key"), "KEYKC")
	}
	// Billing.
	bills, _ := dst.AllBilling(ctx)
	b := bills[byAlias["new-name"].ID]
	if b.Price != 9.5 || b.Currency != "EUR" || b.CycleMonths != 12 || b.NextDue != "2027-01-02" || !b.AutoRenew || !slices.Equal(b.RemindDays, []int{14, 3}) || b.TrafficQuota != 5<<40 || b.TrafficMode != "out" || b.BillingDay != 5 {
		bad("billing: %+v", b)
	}
	// Models: both, in order, with the default and the key.
	ps, _ := dst.Providers(ctx)
	if len(ps) != 2 || ps[0].Name != "DeepSeek" || ps[1].Name != "本地" || !ps[1].Trusted {
		bad("providers: %+v", ps)
	}
	if id := dst.DefaultProviderID(ctx); len(ps) == 2 && id != ps[1].ID {
		bad("the default model was 本地 on A; on B it is %q", id)
	}
	if len(ps) > 0 {
		if g, err := dkc.Get(ps[0].SecretRef); err != nil || string(g) != "sk-1" {
			bad("the API key of DeepSeek is not restored (%v)", err)
		}
	}
	// Commands and settings.
	if tpl, _ := templates.User(ctx, dst); len(tpl) != 1 || tpl[0].ID != "my-disk" {
		bad("custom commands: %+v", tpl)
	}
	for k, v := range map[string]string{"theme": "dark", "ui.text_scale": "1.2", agent.KeyConfGlobal: `{"cpu":80}`} {
		if g := dst.Setting(ctx, k, ""); g != v {
			bad("setting %s: %q became %q", k, v, g)
		}
	}
	// A per-host setting must follow the host to its new id.
	if want, g := `{"cpu":91}`, dst.Setting(ctx, agent.KeyConfPrefix+byAlias["new-name"].ID, ""); g != want {
		bad("the monitoring settings of new-name (id %q on B, was old-name on A) are lost: %q", byAlias["new-name"].ID, g)
	}
	for _, k := range []string{"billing.notified", "ui.attention", agent.KeyConfPrefix + "old-name"} {
		if g := dst.Setting(ctx, k, ""); g != "" {
			bad("the setting %s (keyed by ids of machine A) came along as it was: %q", k, g)
		}
	}
	// Importing the same file again changes nothing: no copies, the same ids, the jump host and the keys stay.
	before, _ := dst.Servers(ctx)
	rep2, err := ImportFile(ctx, dst, data, "export-pass-1", ImportOptions{Secrets: dkc, KeyDir: filepath.Join(t.TempDir(), "keys")})
	must(err)
	after, _ := dst.Servers(ctx)
	if len(after) != len(before) || len(rep2.ServersAdded) != 0 || len(rep2.ServersUpdated) != len(servers) {
		bad("a second import: %d servers became %d, added %v updated %v", len(before), len(after), rep2.ServersAdded, rep2.ServersUpdated)
	}
	for i := range before {
		if i < len(after) && (before[i].ID != after[i].ID || before[i].JumpID != after[i].JumpID || before[i].KeyPath != after[i].KeyPath || before[i].ProxyID != after[i].ProxyID) {
			bad("a second import changed %q: %+v became %+v", before[i].Alias, before[i], after[i])
		}
	}
	if len(problems) > 0 {
		t.Logf("%d things did not come back", len(problems))
	}
}
