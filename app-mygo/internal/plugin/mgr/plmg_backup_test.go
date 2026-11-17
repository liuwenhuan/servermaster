package mgr

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/portable"
)

const plmgBackupPW = "correct horse battery"

// plmgSource makes a rig with a user plugin "plmguser" with two profiles, settings, secrets and an open MCP switch.
func plmgSource(t *testing.T) *plmgRig {
	t.Helper()
	r := plmgNew(t)
	user := strings.Replace(plmgManifest, "id: plmgdemo", "id: plmguser", 1)
	plmgInstall(t, r, map[string]string{"plugin.yaml": user, "README.md": "# hi"}, false)
	plmgConfigure(t, r, "plmguser", "default", "SEC-default-token")
	if err := r.M.AddProfile(plmgCtx, "plmguser", "work"); err != nil {
		t.Fatal(err)
	}
	plmgConfigure(t, r, "plmguser", "work", "SEC-work-token")
	if err := r.M.SetSetting(plmgCtx, "plmguser", "work", "region", "us"); err != nil {
		t.Fatal(err)
	}
	if err := r.M.SetDefaultProfile(plmgCtx, "plmguser", "work"); err != nil {
		t.Fatal(err)
	}
	if err := r.M.SetOpen(plmgCtx, "plmguser", "mcp", true, false); err != nil {
		t.Fatal(err)
	}
	if err := r.M.Enable(plmgCtx, "plmguser", false); err != nil {
		t.Fatal(err)
	}
	return r
}

func plmgPlain(t *testing.T, r *plmgRig) []byte {
	t.Helper()
	cfg, err := portable.ExportWith(plmgCtx, r.Core.Store, portable.ExportOptions{Plugins: r.M})
	if err != nil {
		t.Fatal(err)
	}
	b, err := portable.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func plmgSealed(t *testing.T, r *plmgRig) []byte {
	t.Helper()
	b, _, err := portable.ExportSecureWith(plmgCtx, r.Core.Store, r.Core.Keychain(), plmgBackupPW, portable.ExportOptions{Plugins: r.M})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func plmgAll() *portable.Selection {
	return &portable.Selection{Plugins: map[string]portable.PluginChoice{"plmguser": {Restore: true, Config: true, Secrets: true}}}
}

func TestPlmgPlainExportHasPluginsButNoSecrets(t *testing.T) {
	r := plmgSource(t)
	b := plmgPlain(t, r)
	s := string(b)
	for _, bad := range []string{"SEC-default-token", "SEC-work-token", `"secrets"`} {
		if strings.Contains(s, bad) {
			t.Fatalf("plain export contains %q", bad)
		}
	}
	var cfg portable.Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Plugins) != 1 || cfg.Plugins[0].ID != "plmguser" || len(cfg.Plugins[0].Package) == 0 {
		t.Fatalf("plugins: %+v", cfg.Plugins)
	}
	pb := cfg.Plugins[0]
	if len(pb.Profiles) != 2 || !pb.MCP || !pb.Enabled {
		t.Fatalf("bundle: %+v", pb)
	}
	for k := range cfg.Settings {
		if strings.HasPrefix(k, "plugin") {
			t.Fatalf("plugin setting %s travels as a plain setting", k)
		}
	}
	// an official plugin nobody configured has nothing to back up
	if strings.Contains(s, `"plmgdemo"`) {
		t.Fatal("an unconfigured official plugin is in the export")
	}
}

func TestPlmgSealedExportCarriesSecretsOnlyEncrypted(t *testing.T) {
	r := plmgSource(t)
	b := plmgSealed(t, r)
	if strings.Contains(string(b), "SEC-") || !portable.IsSealed(b) {
		t.Fatal("the secrets are visible in the sealed file")
	}
	if _, err := portable.Open(b, "wrong password!"); !errors.Is(err, portable.ErrBadPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	plain, err := portable.Open(b, plmgBackupPW)
	if err != nil {
		t.Fatal(err)
	}
	var cfg portable.Config
	if err := json.Unmarshal(plain, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Secrets == nil || len(cfg.Secrets.Plugins) != 2 {
		t.Fatalf("plugin secrets: %+v", cfg.Secrets)
	}
	// a wrong password changes nothing on the target
	dst := plmgNew(t)
	if _, err := portable.ImportSelected(plmgCtx, dst.Core.Store, b, "nope nope nope", portable.ImportOptions{Plugins: dst.M}, plmgAll()); !errors.Is(err, portable.ErrBadPassword) {
		t.Fatalf("import with a wrong password: %v", err)
	}
	if len(dst.M.List(plmgCtx)) != 1 {
		t.Fatal("a plugin appeared after a failed import")
	}
}

func TestPlmgRoundTripRestoresPluginProfilesAndSecrets(t *testing.T) {
	src := plmgSource(t)
	dst := plmgNew(t)
	data := plmgSealed(t, src)
	opt := portable.ImportOptions{Secrets: dst.Core.Keychain(), Plugins: dst.M}

	pv, err := portable.PreviewFile(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.PreviewOptions{Plugins: dst.M})
	if err != nil {
		t.Fatal(err)
	}
	if !pv.Encrypted || len(pv.Plugins) != 1 {
		t.Fatalf("preview: %+v", pv)
	}
	it := pv.Plugins[0]
	if it.ID != "plmguser" || it.Version != "1.0.0" || it.Installed || !it.HasConfig || !it.HasSecrets || it.Dangerous || it.Invalid != "" || len(it.Profiles) != 2 {
		t.Fatalf("plugin item: %+v", it)
	}
	if len(dst.M.List(plmgCtx)) != 1 {
		t.Fatal("the preview installed something")
	}

	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW, opt, plmgAll())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.PluginsRestored) != 1 || rep.SecretsRestored != 2 {
		t.Fatalf("report: %+v", rep)
	}
	d, err := dst.M.Detail(plmgCtx, "plmguser")
	if err != nil {
		t.Fatal(err)
	}
	if d.Enabled {
		t.Fatal("a restored plugin must not be enabled by the import")
	}
	if d.DefaultProfile != "work" || len(d.Profiles) != 2 || !d.MCPOpen || d.Source != SourceZip {
		t.Fatalf("restored state: %+v", d.Summary)
	}
	for _, pv := range d.ProfileViews {
		if !pv.SecretSaved["api_token"] {
			t.Fatalf("secret of %s not restored", pv.Name)
		}
		if pv.Name == "work" && pv.Values["region"] != "us" {
			t.Fatalf("setting of work: %+v", pv.Values)
		}
	}
	if b, _ := dst.Core.Keychain().Get(secretKey("plmguser", "work", "api_token")); string(b) != "SEC-work-token" {
		t.Fatalf("work secret: %q", b)
	}
	// it can now be enabled and used on the new machine
	if err := dst.M.Enable(plmgCtx, "plmguser", false); err != nil {
		t.Fatal(err)
	}
	if _, err := plmgCall(dst, "gui", "plmguser.whoami", `{}`); err != nil || dst.Fake.lastAuth() != "Bearer SEC-work-token" {
		t.Fatalf("restored plugin does not work: %v %q", err, dst.Fake.lastAuth())
	}
}

func TestPlmgSelectiveRestore(t *testing.T) {
	src := plmgSource(t)
	data := plmgSealed(t, src)

	t.Run("not chosen: nothing", func(t *testing.T) {
		dst := plmgNew(t)
		rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.ImportOptions{Plugins: dst.M}, &portable.Selection{})
		if err != nil || len(rep.PluginsRestored) != 0 || len(dst.M.List(plmgCtx)) != 1 {
			t.Fatalf("%+v %v", rep, err)
		}
	})
	t.Run("old behaviour (no selection): plugins stay out", func(t *testing.T) {
		dst := plmgNew(t)
		rep, err := portable.ImportFile(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.ImportOptions{Plugins: dst.M})
		if err != nil || len(rep.PluginsRestored) != 0 || len(dst.M.List(plmgCtx)) != 1 {
			t.Fatalf("%+v %v", rep, err)
		}
	})
	t.Run("package only: no profiles, no secrets, no switches", func(t *testing.T) {
		dst := plmgNew(t)
		sel := &portable.Selection{Plugins: map[string]portable.PluginChoice{"plmguser": {Restore: true}}}
		if _, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.ImportOptions{Plugins: dst.M}, sel); err != nil {
			t.Fatal(err)
		}
		d, _ := dst.M.Detail(plmgCtx, "plmguser")
		if d == nil || len(d.Profiles) != 1 || d.MCPOpen || d.ProfileViews[0].SecretSaved["api_token"] {
			t.Fatalf("%+v", d)
		}
	})
	t.Run("config without secrets", func(t *testing.T) {
		dst := plmgNew(t)
		sel := &portable.Selection{Plugins: map[string]portable.PluginChoice{"plmguser": {Restore: true, Config: true}}}
		rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.ImportOptions{Plugins: dst.M}, sel)
		if err != nil || rep.SecretsRestored != 0 {
			t.Fatalf("%+v %v", rep, err)
		}
		d, _ := dst.M.Detail(plmgCtx, "plmguser")
		if len(d.Profiles) != 2 || d.ProfileViews[1].SecretSaved["api_token"] {
			t.Fatalf("%+v", d.ProfileViews)
		}
	})
	t.Run("a plain file has no secrets to restore", func(t *testing.T) {
		dst := plmgNew(t)
		rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, plmgPlain(t, src), "", portable.ImportOptions{Plugins: dst.M}, plmgAll())
		if err != nil || len(rep.PluginsRestored) != 1 || rep.SecretsRestored != 0 {
			t.Fatalf("%+v %v", rep, err)
		}
		if d, _ := dst.M.Detail(plmgCtx, "plmguser"); d.ProfileViews[0].SecretSaved["api_token"] {
			t.Fatal("a secret came from nowhere")
		}
	})
	t.Run("the same plugin twice keeps one", func(t *testing.T) {
		dst := plmgNew(t)
		for i := 0; i < 2; i++ {
			if _, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, plmgBackupPW, portable.ImportOptions{Plugins: dst.M}, plmgAll()); err != nil {
				t.Fatal(err)
			}
		}
		if len(dst.M.List(plmgCtx)) != 2 {
			t.Fatal("duplicate")
		}
	})
}

func TestPlmgRestoreRechecksThePackage(t *testing.T) {
	src := plmgSource(t)
	dst := plmgNew(t)
	var cfg portable.Config
	if err := json.Unmarshal(plmgPlain(t, src), &cfg); err != nil {
		t.Fatal(err)
	}
	// a crafted file: the record says plmguser, the package is something else
	cfg.Plugins[0].ID = "plmgother"
	cfg.Plugins[0].Dangerous = false
	b, _ := json.Marshal(cfg)
	sel := &portable.Selection{Plugins: map[string]portable.PluginChoice{"plmgother": {Restore: true, Config: true}}}
	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, b, "", portable.ImportOptions{Plugins: dst.M}, sel)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.PluginsRestored) != 0 || len(rep.Warnings) == 0 {
		t.Fatalf("a package with another id was restored: %+v", rep)
	}
	// a crafted file that smuggles plugin state through the plain settings is ignored
	cfg.Settings = map[string]string{"pluginmeta.plmgdemo": `{"enabled":true,"mcp":true}`, "plugins.mcp_open": "true", "plugin.plmgdemo.default.region": "us"}
	b, _ = json.Marshal(cfg)
	if _, err := portable.ImportFile(plmgCtx, dst.Core.Store, b, "", portable.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if mcp, _ := dst.M.GlobalOpen(plmgCtx); mcp || dst.M.loadMeta(plmgCtx, "plmgdemo").MCP || dst.M.loadMeta(plmgCtx, "plmgdemo").Enabled {
		t.Fatal("an import switched plugin state on")
	}
	if v := dst.Core.Store.Setting(plmgCtx, "plugin.plmgdemo.default.region", "none"); v != "none" {
		t.Fatal("an import wrote a plugin setting")
	}
}

func TestPlmgDangerousPluginRestoreNeedsAck(t *testing.T) {
	src := plmgNew(t)
	files := plmgDangerFiles(t)
	s := plmgInstall(t, src, files, true)
	data := plmgPlain(t, src)
	dst := plmgNew(t)
	opt := portable.ImportOptions{Plugins: dst.M}
	sel := func(ack bool) *portable.Selection {
		return &portable.Selection{Plugins: map[string]portable.PluginChoice{s.ID: {Restore: true, Config: true, AckRisk: ack}}}
	}
	pv, err := portable.PreviewFile(plmgCtx, dst.Core.Store, data, "", portable.PreviewOptions{Plugins: dst.M})
	if err != nil || len(pv.Plugins) != 1 || !pv.Plugins[0].Dangerous {
		t.Fatalf("preview: %+v %v", pv, err)
	}
	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, data, "", opt, sel(false))
	if err != nil || len(rep.PluginsRestored) != 0 || len(rep.Warnings) == 0 {
		t.Fatalf("without ack: %+v %v", rep, err)
	}
	if _, err := dst.M.Detail(plmgCtx, s.ID); err == nil {
		t.Fatal("a dangerous plugin was installed without the user's confirmation")
	}
	rep, err = portable.ImportSelected(plmgCtx, dst.Core.Store, data, "", opt, sel(true))
	if err != nil || len(rep.PluginsRestored) != 1 {
		t.Fatalf("with ack: %+v %v", rep, err)
	}
	if d, _ := dst.M.Detail(plmgCtx, s.ID); d == nil || d.Enabled || !d.Dangerous {
		t.Fatalf("%+v", d)
	}
}

func TestPlmgOldBackupsStillImport(t *testing.T) {
	dst := plmgNew(t)
	old := []byte(`{"version":1,"exported_at":"2025-01-01T00:00:00Z","groups":[],"servers":[{"alias":"a","host":"203.0.113.9","port":22,"username":"root","auth_type":"password","os_family":"linux","sort":0}]}`)
	pv, err := portable.PreviewFile(plmgCtx, dst.Core.Store, old, "", portable.PreviewOptions{Plugins: dst.M})
	if err != nil || len(pv.Plugins) != 0 || pv.Servers != 1 {
		t.Fatalf("%+v %v", pv, err)
	}
	rep, err := portable.ImportSelected(plmgCtx, dst.Core.Store, old, "", portable.ImportOptions{Plugins: dst.M}, plmgAll())
	if err != nil || len(rep.ServersAdded) != 1 || len(rep.PluginsRestored) != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
}
