package gui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/i18n"
)

var hanzi = regexp.MustCompile(`[\x{4e00}-\x{9fff}]`)

// In English no screen shows Chinese except what the user's own data holds (the fixture's group names, cities and
// the built-in commands' own text).
func TestEnglishInterfaceHasNoChinese(t *testing.T) {
	defer i18n.Set(i18n.ZH)
	data := map[string]bool{"简体中文": true, "CPU 偏高": true, "离线": true, "生产": true, "备份": true, "东京": true, "法兰克福": true, "香港": true, "洛杉矶": true, "新加坡": true}
	screens := []struct {
		name string
		open func(a *App)
	}{
		{"overview", func(a *App) {}},
		{"detail", func(a *App) { a.openDetail("tokyo-web-01") }},
		{"form", func(a *App) { a.openForm("") }},
		{"tests", func(a *App) { a.openTests([]string{"tokyo-web-01"}) }},
		{"batch", func(a *App) { a.openBatch([]string{"tokyo-web-01", "fra-db-01"}) }},
		{"billing", func(a *App) { a.openBilling() }},
		{"assistant", func(a *App) { a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll}) }},
		{"settings-look", func(a *App) { a.openSettings("Appearance") }},
	}
	for _, tab := range []string{"监控与告警", "分组", "执行记录", "自定义指令", "模型", "测试", "费用", "导入与导出"} {
		tab := tab
		screens = append(screens, struct {
			name string
			open func(a *App)
		}{"settings-" + tab, func(a *App) { a.openSettings(tr(tab)) }})
	}
	for _, sc := range screens {
		a := fixture(t)
		a.setLang("en") // saves the choice and applies it
		tt := ui.NewTester(a.View, 1100, 720)
		settle(tt)
		sc.open(a)
		settle(tt)
		for _, s := range tt.Texts() {
			if hanzi.MatchString(s) && !data[s] && !strings.Contains(s, "{{") { // scripts are code, not interface
				if shown := hanziOnlyData(s, data); !shown {
					t.Errorf("%s: Chinese in the English interface: %q", sc.name, s)
				}
			}
		}
	}
}

// hanziOnlyData reports whether every Chinese run in s is one of the fixture's own words.
func hanziOnlyData(s string, data map[string]bool) bool {
	rest := s
	for w := range data {
		rest = regexp.MustCompile(regexp.QuoteMeta(w)).ReplaceAllString(rest, "")
	}
	// the built-in commands' own names and descriptions come from shared/templates and stay Chinese
	return !hanzi.MatchString(rest)
}

// A language file in the user's directory adds a language to the settings, and choosing it translates the
// strings it has (and the rest falls back to English).
func TestUserLanguageFileShowsUpInSettings(t *testing.T) {
	defer i18n.Set(i18n.ZH)
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	langDir := i18n.UserDir()
	if err := os.MkdirAll(langDir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(langDir, "ja.json"), []byte(`{"code":"ja","name":"日本語","strings":{"设置":"設定","外观":"外観"}}`), 0o644)
	if _, errs := i18n.LoadDir(langDir); len(errs) > 0 {
		t.Fatal(errs)
	}
	a := fixture(t)
	a.openSettings("外观")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if !tt.HasText("日本語") {
		t.Fatalf("the new language is not offered: %q", tt.Texts())
	}
	a.setLang("ja")
	settle(tt)
	if !tt.HasText("設定") || !tt.HasText("外観") {
		t.Fatalf("the Japanese strings are not shown: %q", tt.Texts())
	}
	if !tt.HasText("Language") { // not translated in the file: English
		t.Fatalf("no English fallback: %q", tt.Texts())
	}
}
