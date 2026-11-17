package mgr

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/plugin/builtin"
	"github.com/vpsmaster/app-mygo/internal/portable"
)

// The official Cloudflare plugin is built in: its package is never exported, but what the user did with it (profiles,
// settings, switches, tokens) is theirs and goes with the backup.

const (
	plmgTok1 = "SEC-cf-token-1"
	plmgTok2 = "SEC-cf-token-2"
)

func plmgCF(t *testing.T) *plmgRig { t.Helper(); return plmgNewIn(t, t.TempDir(), builtin.FS) }

// plmgCFSource is a machine where Cloudflare has two profiles, a default account, an open MCP switch, and is enabled.
func plmgCFSource(t *testing.T) *plmgRig {
	t.Helper()
	r := plmgCF(t)
	plmgConfigure(t, r, "cloudflare", "default", plmgTok1)
	if err := r.M.SetSetting(plmgCtx, "cloudflare", "default", "default_account", "acc-main"); err != nil {
		t.Fatal(err)
	}
	if err := r.M.AddProfile(plmgCtx, "cloudflare", "work"); err != nil {
		t.Fatal(err)
	}
	plmgConfigure(t, r, "cloudflare", "work", plmgTok2)
	if err := r.M.SetDefaultProfile(plmgCtx, "cloudflare", "work"); err != nil {
		t.Fatal(err)
	}
	if err := r.M.SetOpen(plmgCtx, "cloudflare", "mcp", true, false); err != nil {
		t.Fatal(err)
	}
	if err := r.M.Enable(plmgCtx, "cloudflare", false); err != nil {
		t.Fatal(err)
	}
	return r
}

func plmgCFChoice(secrets bool) *portable.Selection {
	return &portable.Selection{Plugins: map[string]portable.PluginChoice{"cloudflare": {Restore: true, Secrets: secrets}}}
}

func TestPlmgOfficialPluginConfigTravelsEncrypted(t *testing.T) {
	src := plmgCFSource(t)
	data := plmgSealed(t, src)
	if strings.Contains(string(data), "SEC-cf") || strings.Contains(string(data), "acc-main") {
		t.Fatal("configuration visible in the sealed file")
	}
	plain, err := portable.Open(data, plmgBackupPW)
	if err != nil {
		t.Fatal(err)
	}
	var cfg portable.Config
	if err := json.Unmarshal(plain, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Plugins) != 1 || !cfg.Plugins[0].Builtin || len(cfg.Plugins[0].Package) != 0 || cfg.Plugins[0].Version == "" {
		t.Fatalf("bundle: %+v", cfg.Plugins)
	}
	if cfg.Secrets == nil || len(cfg.Secrets.Plugins) != 2 {
		t.Fatalf("secrets: %+v", cfg.Secrets)
	}

	dst := plmgCF(t) // empty database, empty keychain
	pv, err := portable.PreviewFile(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.PreviewOptions{Plugins: dst.M})
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Plugins) != 1 {
		t.Fatalf("preview: %+v", pv.Plugins)
	}
	it := pv.Plugins[0]
	if !it.ConfigOnly || !it.Builtin || !it.Installed || !it.HasConfig || !it.HasSecrets || it.Invalid != "" || it.Name != "Cloudflare" {
		t.Fatalf("item: %+v", it)
	}
	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.ImportOptions{Secrets: dst.Core.Keychain(), Plugins: dst.M}, plmgCFChoice(true))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.PluginsRestored) != 1 || rep.SecretsRestored != 2 || len(rep.Pending) != 0 {
		t.Fatalf("report: %+v", rep)
	}
	d, err := dst.M.Detail(plmgCtx, "cloudflare")
	if err != nil {
		t.Fatal(err)
	}
	if d.Enabled || d.DefaultProfile != "work" || len(d.Profiles) != 2 || !d.MCPOpen || d.CLIOpen {
		t.Fatalf("state: %+v", d.Summary)
	}
	if d.ProfileViews[0].Values["default_account"] != "acc-main" {
		t.Fatalf("setting: %+v", d.ProfileViews)
	}
	for p, want := range map[string]string{"default": plmgTok1, "work": plmgTok2} {
		if b, _ := dst.Core.Keychain().Get(secretKey("cloudflare", p, "api_token")); string(b) != want {
			t.Fatalf("token of %s: %q", p, b)
		}
	}
	if _, ok := dst.Reg.Get("cloudflare.zones"); ok {
		t.Fatal("a restore switched the plugin on")
	}
}

func TestPlmgOfficialPluginPlainExportHasNoTokens(t *testing.T) {
	src := plmgCFSource(t)
	b := plmgPlain(t, src)
	s := string(b)
	if strings.Contains(s, "SEC-cf") || strings.Contains(s, `"secrets"`) {
		t.Fatal("tokens in the plain export")
	}
	if !strings.Contains(s, "acc-main") {
		t.Fatal("the plain settings are missing")
	}
	dst := plmgCF(t)
	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, b, "", portable.ImportOptions{Secrets: dst.Core.Keychain(), Plugins: dst.M}, plmgCFChoice(true))
	if err != nil || rep.SecretsRestored != 0 || len(rep.PluginsRestored) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	d, _ := dst.M.Detail(plmgCtx, "cloudflare")
	if d.ProfileViews[0].SecretSaved["api_token"] || d.ProfileViews[0].Values["default_account"] != "acc-main" {
		t.Fatalf("%+v", d.ProfileViews)
	}
}

func TestPlmgOfficialPluginWrongPasswordChangesNothing(t *testing.T) {
	data := plmgSealed(t, plmgCFSource(t))
	dst := plmgCF(t)
	if _, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, "wrong wrong wrong", portable.ImportOptions{Secrets: dst.Core.Keychain(), Plugins: dst.M}, plmgCFChoice(true)); !errors.Is(err, portable.ErrBadPassword) {
		t.Fatalf("%v", err)
	}
	if dst.M.hasUserData(plmgCtx, dst.M.ent["cloudflare"]) {
		t.Fatal("something was written")
	}
}

func TestPlmgOfficialPluginUnconfiguredIsNotExported(t *testing.T) {
	r := plmgCF(t)
	cfg, err := portable.ExportWith(plmgCtx, r.Core.Store, portable.ExportOptions{Plugins: r.M})
	if err != nil || len(cfg.Plugins) != 0 {
		t.Fatalf("%+v %v", cfg.Plugins, err)
	}
}

// plmgHang is a keychain that never answers.
type plmgHang struct{ block chan struct{} }

func (h plmgHang) Get(string) ([]byte, error) { <-h.block; return nil, core.ErrNoSecret }
func (h plmgHang) Set(string, []byte) error   { <-h.block; return nil }
func (h plmgHang) Delete(string) error        { <-h.block; return nil }

func TestPlmgOfficialPluginHungKeychainGoesPending(t *testing.T) {
	data := plmgSealed(t, plmgCFSource(t))
	dst := plmgCF(t)
	h := plmgHang{block: make(chan struct{})}
	t.Cleanup(func() { close(h.block) })
	start := time.Now()
	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW,
		portable.ImportOptions{Secrets: h, Plugins: dst.M, KeychainTimeout: 150 * time.Millisecond}, plmgCFChoice(true))
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("the import waited for the keychain")
	}
	if len(rep.Pending) != 2 || rep.SecretsRestored != 0 || len(rep.PluginsRestored) != 1 {
		t.Fatalf("report: pending %d restored %d plugins %v", len(rep.Pending), rep.SecretsRestored, rep.PluginsRestored)
	}
	if d, _ := dst.M.Detail(plmgCtx, "cloudflare"); d.DefaultProfile != "work" || d.ProfileViews[0].Values["default_account"] != "acc-main" {
		t.Fatal("the configuration was not restored while the secrets wait")
	}
	// the keychain is back: retry writes the tokens
	n, left := portable.RetryPending(rep.Pending, dst.Core.Keychain(), time.Second)
	if n != 2 || len(left) != 0 {
		t.Fatalf("retry: %d %v", n, left)
	}
	if b, _ := dst.Core.Keychain().Get(secretKey("cloudflare", "work", "api_token")); string(b) != plmgTok2 {
		t.Fatalf("token after retry: %q", b)
	}
}

func TestPlmgOfficialPluginMergeKeepsWhatIsThere(t *testing.T) {
	data := plmgSealed(t, plmgCFSource(t))
	setup := func() *plmgRig {
		dst := plmgCF(t)
		plmgConfigure(t, dst, "cloudflare", "default", "DST-own-token")
		if err := dst.M.SetSetting(plmgCtx, "cloudflare", "default", "default_account", "acc-dst"); err != nil {
			t.Fatal(err)
		}
		return dst
	}
	tok := func(r *plmgRig, p string) string {
		b, _ := r.Core.Keychain().Get(secretKey("cloudflare", p, "api_token"))
		return string(b)
	}
	// default rule: an existing token is kept, a new profile's token comes, settings of the backup win,
	// the default profile and switches of this machine stay
	dst := setup()
	sel := plmgCFChoice(true)
	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.ImportOptions{Secrets: dst.Core.Keychain(), Plugins: dst.M}, sel)
	if err != nil || rep.SecretsRestored != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	d, _ := dst.M.Detail(plmgCtx, "cloudflare")
	if tok(dst, "default") != "DST-own-token" || tok(dst, "work") != plmgTok2 {
		t.Fatalf("tokens: %q %q", tok(dst, "default"), tok(dst, "work"))
	}
	if d.ProfileViews[0].Values["default_account"] != "acc-main" {
		t.Fatalf("settings of the backup should win: %+v", d.ProfileViews[0].Values)
	}
	if d.DefaultProfile != "default" || d.MCPOpen || len(d.Profiles) != 2 {
		t.Fatalf("this machine's default and switches stay: %+v", d.Summary)
	}
	// with the overwrite choice the token is replaced
	dst = setup()
	sel.Plugins["cloudflare"] = portable.PluginChoice{Restore: true, Secrets: true, OverwriteSecrets: true}
	if _, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.ImportOptions{Secrets: dst.Core.Keychain(), Plugins: dst.M}, sel); err != nil {
		t.Fatal(err)
	}
	if tok(dst, "default") != plmgTok1 {
		t.Fatalf("overwrite: %q", tok(dst, "default"))
	}
}

func TestPlmgOfficialPluginMissingInThisApp(t *testing.T) {
	src := plmgCFSource(t)
	var cfg portable.Config
	if err := json.Unmarshal(plmgPlain(t, src), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Plugins[0].ID = "gone-plugin"
	b, _ := json.Marshal(cfg)
	dst := plmgNew(t)
	pv, err := portable.PreviewFile(plmgCtx, dst.Core.Store, b, "", portable.PreviewOptions{Plugins: dst.M})
	if err != nil || pv.Plugins[0].Invalid == "" {
		t.Fatalf("preview: %+v %v", pv.Plugins, err)
	}
	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, b, "", portable.ImportOptions{Plugins: dst.M},
		&portable.Selection{Plugins: map[string]portable.PluginChoice{"gone-plugin": {Restore: true}}})
	if err != nil || len(rep.PluginsRestored) != 0 || len(rep.Warnings) == 0 {
		t.Fatalf("a missing official plugin was ignored silently: %+v %v", rep, err)
	}
}

func TestPlmgBackupWithUserAndOfficialPlugins(t *testing.T) {
	src := plmgCFSource(t)
	user := strings.Replace(plmgManifest, "id: plmgdemo", "id: plmguser", 1)
	plmgInstall(t, src, map[string]string{"plugin.yaml": user}, false)
	plmgConfigure(t, src, "plmguser", "default", "SEC-user-token")
	data := plmgSealed(t, src)
	dst := plmgCF(t)
	pv, err := portable.PreviewFile(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.PreviewOptions{Plugins: dst.M})
	if err != nil || len(pv.Plugins) != 2 {
		t.Fatalf("%+v %v", pv.Plugins, err)
	}
	sel := &portable.Selection{Plugins: map[string]portable.PluginChoice{
		"cloudflare": {Restore: true, Secrets: true}, "plmguser": {Restore: true, Config: true, Secrets: true}}}
	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.ImportOptions{Secrets: dst.Core.Keychain(), Plugins: dst.M}, sel)
	if err != nil || len(rep.PluginsRestored) != 2 || rep.SecretsRestored != 3 {
		t.Fatalf("%+v %v", rep, err)
	}
	if !dst.M.hasSecret("cloudflare", "work", "api_token") || !dst.M.hasSecret("plmguser", "default", "api_token") {
		t.Fatal("tokens missing")
	}
	// the user's plugin brought its package, the official one did not
	if _, _, builtinFlag := dst.M.InstalledPlugin("cloudflare"); !builtinFlag {
		t.Fatal("cloudflare must stay the official plugin")
	}
}

// The preview says (without any value) whether this machine already has a token where the backup's go.
func TestPlmgPreviewTellsWhetherLocalTokensExist(t *testing.T) {
	src := plmgCFSource(t)
	sealed := plmgSealed(t, src)
	look := func(r *plmgRig, data []byte, pw string) portable.PluginItem {
		pv, err := portable.PreviewFile(plmgCtx, r.Core.Store, data, pw, portable.PreviewOptions{Plugins: r.M})
		if err != nil || len(pv.Plugins) != 1 {
			t.Fatalf("%+v %v", pv.Plugins, err)
		}
		return pv.Plugins[0]
	}
	if it := look(plmgCF(t), sealed, plmgBackupPW); it.LocalSecrets || !it.HasSecrets {
		t.Fatalf("empty machine: %+v", it)
	}
	have := plmgCF(t)
	if err := have.M.AddProfile(plmgCtx, "cloudflare", "work"); err != nil {
		t.Fatal(err)
	}
	plmgConfigure(t, have, "cloudflare", "work", "DST-own-token")
	it := look(have, sealed, plmgBackupPW)
	if !it.LocalSecrets {
		t.Fatalf("a local token exists: %+v", it)
	}
	if b, _ := json.Marshal(it); strings.Contains(string(b), "DST-own") || strings.Contains(string(b), "SEC-cf") {
		t.Fatalf("a token value is in the preview: %s", b)
	}
	// a token on another profile name does not count
	other := plmgCF(t)
	if err := other.M.AddProfile(plmgCtx, "cloudflare", "elsewhere"); err != nil {
		t.Fatal(err)
	}
	plmgConfigure(t, other, "cloudflare", "elsewhere", "DST-own-token")
	if it := look(other, sealed, plmgBackupPW); it.LocalSecrets {
		t.Fatal("a token on a profile the backup does not have must not count")
	}
	// a plain backup has no tokens at all: nothing to overwrite
	if it := look(have, plmgPlain(t, src), ""); it.HasSecrets || it.LocalSecrets {
		t.Fatalf("plain backup: %+v", it)
	}
}
