package gui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func plmgBackupPrev() pguiBackupPreview {
	return pguiBackupPreview{Plugins: []pguiBackupPlugin{
		{ID: "cloudflare", Name: "Cloudflare", Version: "1.0.0", HasConfig: true, HasSecrets: true, Installed: "1.0.0", ConfigOnly: true, LocalSecrets: true},
		{ID: "demo", Name: "Demo", Version: "1.0.0", HasConfig: true, HasSecrets: true, Installed: "1.0.0", LocalSecrets: false},
		{ID: "plain", Name: "Plain", Version: "1.0.0", HasConfig: true, HasSecrets: false, Installed: "1.0.0"},
	}}
}

func plmgImport(t *testing.T, a *App, w, h int) *ui.Tester {
	t.Helper()
	a.openSettings("导入与导出")
	tt := ui.NewTester(a.View, w, h)
	settle(tt)
	p := filepath.Join(t.TempDir(), "backup.json")
	_ = os.WriteFile(p, []byte(`{"version":1}`), 0o600)
	a.openDialog = func() string { return p }
	a.importConfig(a.settings.xfer())
	settle(tt)
	return tt
}

func TestPlmgOverwriteTokensSwitch(t *testing.T) {
	a, f := pgApp(t)
	f.bkPrev = plmgBackupPrev()
	tt := plmgImport(t, a, 1100, 1300)
	// shown only for the plugin that has a token here and in the backup
	pgWant(t, tt, "覆盖本机已有的令牌", "本机已有令牌的位置默认保留，只补上缺的。")
	if tt.HasText("将覆盖 1 个插件的令牌") {
		t.Fatal("overwrite is on by default")
	}
	shot(t, tt, "plugins-backup-overwrite-off")

	// default: existing tokens are kept
	pgClick(t, tt, "导入所选")
	if sel := f.bkApply; sel == nil || sel.Plugins["cloudflare"].OverwriteSecrets {
		t.Fatalf("default must keep the tokens: %+v", f.bkApply)
	}

	a, f = pgApp(t)
	f.bkPrev = plmgBackupPrev()
	tt = plmgImport(t, a, 1100, 1300)
	pgClick(t, tt, "覆盖本机已有的令牌")
	pgWant(t, tt, "备份里的令牌会替换本机现有的令牌。", "将覆盖 1 个插件的令牌")
	shot(t, tt, "plugins-backup-overwrite-on")
	pgClick(t, tt, "导入所选")
	sel := f.bkApply
	if sel == nil || !sel.Plugins["cloudflare"].OverwriteSecrets || sel.Plugins["demo"].OverwriteSecrets || sel.Plugins["plain"].OverwriteSecrets {
		t.Fatalf("only the plugin with a local token is overwritten: %+v", sel)
	}

	// turning the plugin's restore off hides the switch and the summary
	a, f = pgApp(t)
	f.bkPrev = plmgBackupPrev()
	tt = plmgImport(t, a, 1100, 1300)
	pgClick(t, tt, "覆盖本机已有的令牌")
	pgClick(t, tt, "Cloudflare（官方插件，仅恢复配置）")
	if tt.HasText("覆盖本机已有的令牌") || tt.HasText("将覆盖 1 个插件的令牌") {
		t.Fatal("the switch stays for a plugin that is not restored")
	}
}

func TestPlmgOverwriteSwitchNotShownWithoutLocalTokens(t *testing.T) {
	a, f := pgApp(t)
	p := plmgBackupPrev()
	p.Plugins = p.Plugins[1:] // no plugin has a token here
	f.bkPrev = p
	tt := plmgImport(t, a, 1100, 1000)
	if tt.HasText("覆盖本机已有的令牌") {
		t.Fatal("the switch shows although this machine has no token")
	}
}

func TestPlmgOverwriteSwitchNarrow(t *testing.T) {
	for name, w := range map[string]int{"narrow": 420, "zoom13": 330} {
		a, f := pgApp(t)
		f.bkPrev = plmgBackupPrev()
		tt := plmgImport(t, a, w, 1500)
		pgClick(t, tt, "覆盖本机已有的令牌")
		pgWant(t, tt, "将覆盖 1 个插件的令牌")
		shot(t, tt, "plugins-backup-overwrite-"+name)
	}
}
