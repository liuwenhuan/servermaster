package gui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/redact"
)

func pgApp(t *testing.T) (*App, *pgFake) {
	t.Helper()
	a := fixture(t)
	f := newPgFake()
	a.plug = f
	a.pg.sync = true
	return a, f
}

func pgOpen(t *testing.T, a *App, w, h int) *ui.Tester {
	t.Helper()
	a.openSettings("插件")
	tt := ui.NewTester(a.View, w, h)
	settle(tt)
	return tt
}

func pgClick(t *testing.T, tt *ui.Tester, s string) {
	t.Helper()
	if err := tt.Click(s); err != nil {
		t.Fatalf("click %q: %v; texts %q", s, err, tt.Texts())
	}
	settle(tt)
}

// pgFocusBelow clicks the input that sits under a label.
func pgFocusBelow(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no %q: %q", label, tt.Texts())
	}
	tt.ClickAt(r.X+24, r.Y+r.H+16)
	settle(tt)
}

func pgWant(t *testing.T, tt *ui.Tester, want ...string) {
	t.Helper()
	for _, s := range want {
		if !tt.HasText(s) {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
}

func pgNot(t *testing.T, tt *ui.Tester, not ...string) {
	t.Helper()
	for _, s := range not {
		for _, x := range tt.Texts() {
			if strings.Contains(x, s) {
				t.Errorf("unexpected %q in text %q", s, x)
			}
		}
	}
}

func TestPluginListPage(t *testing.T) {
	a, _ := pgApp(t)
	tt := pgOpen(t, a, 1100, 760)
	pgWant(t, tt, "插件", "Cloudflare", "Shellbox", "官方", "git", "危险", "已安装 · 待启用", "未配置", "对外开放", "已安装的插件", "导入插件")
	shot(t, tt, "plugins-list-light")
	a.themeMode = ThemeDark
	a.themeAnimAt = a.themeAnimAt.Add(-1)
	settle(tt)
	shot(t, tt, "plugins-list-dark")
	a.themeMode = ThemeLight
	a.setGlass(glassRegular)
	settle(tt)
	shot(t, tt, "plugins-list-glass")
}

func TestPluginListNarrow(t *testing.T) {
	a, _ := pgApp(t)
	tt := pgOpen(t, a, 420, 780)
	pgWant(t, tt, "Cloudflare", "Shellbox")
	shot(t, tt, "plugins-list-narrow")
	a.pguiOpenImport(nil)
	settle(tt)
	shot(t, tt, "plugins-import-narrow")
}

func TestPluginNoBackend(t *testing.T) {
	a := fixture(t)
	a.openSettings("插件")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	pgWant(t, tt, "这个版本里插件功能还不可用。")
}

func TestPluginEnableAndGlobalSwitches(t *testing.T) {
	a, f := pgApp(t)
	tt := pgOpen(t, a, 1100, 760)

	// the global switches are off, turning them on is saved
	if f.gMCP || f.gCLI {
		t.Fatal("global switches must start off")
	}
	pgClick(t, tt, "MCP 总开关")
	pgClick(t, tt, "命令行总开关")
	if !f.gMCP || !f.gCLI {
		t.Fatalf("global switches %v %v", f.gMCP, f.gCLI)
	}

	// a plug-in that is not configured cannot be enabled: the reason is shown
	pgClick(t, tt, "启用 Cloudflare")
	if f.get("cloudflare").info.Enabled {
		t.Fatal("not configured, must stay off")
	}
	pgWant(t, tt, "not configured")

	// a dangerous plug-in asks first; cancelling leaves it off
	pgClick(t, tt, "启用 Shellbox")
	if a.pg.risk == nil {
		t.Fatalf("dangerous enable must ask: %q", tt.Texts())
	}
	pgWant(t, tt, "启用「Shellbox」？", "应用无法限制它")
	shot(t, tt, "plugins-enable-risk")
	pgClick(t, tt, "取消")
	if a.pg.risk != nil || f.get("shellbox").info.Enabled {
		t.Fatal("cancel must not enable")
	}
	pgClick(t, tt, "启用 Shellbox")
	pgClick(t, tt, "启用")
	if !f.get("shellbox").info.Enabled {
		t.Fatalf("confirmed enable did not happen: %q", tt.Texts())
	}
	pgWant(t, tt, "已启用")
}

func TestPluginDetailFormSecretsAndTest(t *testing.T) {
	a, f := pgApp(t)
	tt := pgOpen(t, a, 1100, 2400)
	pgClick(t, tt, "Cloudflare")
	pgWant(t, tt, "配置档", "API Token *", "Default account", "Proxy new records", "部署说明", "Create an API token", "测试连接", "动作（3）",
		"cloudflare.dns_delete", "高风险", "只读", "中风险", "插件权限", "api.cloudflare.com", "对外开放", "导出…", "查看清单")
	shot(t, tt, "plugins-detail-light")

	// a required secret is asked for
	pgClick(t, tt, "保存")
	pgWant(t, tt, "请填写：API Token")

	// type the token, save: it is stored, then only "已保存" is shown, never the value
	pgFocusBelow(t, tt, "API Token *")
	tt.Type("cf-token-VERY-SECRET")
	settle(tt)
	pgClick(t, tt, "保存")
	if got := f.get("cloudflare").secrets["main"]["api_token"]; got != "cf-token-VERY-SECRET" {
		t.Fatalf("secret not stored: %q", got)
	}
	pgWant(t, tt, "已保存")
	pgNot(t, tt, "VERY-SECRET")
	if !f.get("cloudflare").info.Configured && !f.PluginList()[0].Configured {
		t.Fatal("configured flag not refreshed")
	}
	shot(t, tt, "plugins-detail-saved")

	// test connection: result and time
	pgClick(t, tt, "测试连接")
	pgWant(t, tt, "连接正常", "用时 230 毫秒", "token active")
	if len(f.calls) == 0 || f.calls[len(f.calls)-1] != "test cloudflare/main" {
		t.Fatalf("calls %v", f.calls)
	}
	f.testRes.OK, f.testRes.Message = false, "401 invalid token"
	pgClick(t, tt, "测试连接")
	pgWant(t, tt, "连接失败", "401 invalid token")

	// clearing a stored secret
	pgClick(t, tt, "清除")
	pgWant(t, tt, "撤销清除")
	pgClick(t, tt, "保存") // required and cleared, nothing typed
	pgWant(t, tt, "请填写：API Token")
	pgClick(t, tt, "撤销清除")

	// MCP / CLI switches of the plug-in
	pgClick(t, tt, "MCP 开关")
	if !f.get("cloudflare").info.MCP {
		t.Fatal("mcp switch")
	}
	pgClick(t, tt, "命令行开关")
	if !f.get("cloudflare").info.CLI {
		t.Fatal("cli switch")
	}

	// export: a save dialog, the package without configuration
	out := filepath.Join(t.TempDir(), "cf.zip")
	a.saveDialog = func(string) string { return out }
	pgClick(t, tt, "导出…")
	if len(f.exports) != 1 {
		t.Fatalf("exports %v", f.exports)
	}
	pgWant(t, tt, "不含配置和密钥")

	// the manifest
	pgClick(t, tt, "查看清单")
	pgWant(t, tt, "收起清单")
	if !tt.HasText("api: 1\nid: cloudflare\n") {
		t.Errorf("manifest not shown: %q", tt.Texts())
	}
}

func TestPluginProfiles(t *testing.T) {
	a, f := pgApp(t)
	tt := pgOpen(t, a, 1100, 1000)
	pgClick(t, tt, "Cloudflare")
	pgWant(t, tt, "main · 默认", "新增配置档")

	pgClick(t, tt, "新增配置档")
	tt.Type("work") // the field has the focus
	pgClick(t, tt, "保存")
	cf := f.get("cloudflare")
	if len(cf.info.Profiles) != 2 || cf.info.Profiles[1] != "work" {
		t.Fatalf("profiles %v: %q", cf.info.Profiles, tt.Texts())
	}
	pgWant(t, tt, "设置 · work")

	// the form of the new profile is empty and its secret is separate
	pgNot(t, tt, "已保存，不显示")

	pgClick(t, tt, "设为默认")
	if cf.info.Default != "work" {
		t.Fatalf("default %q", cf.info.Default)
	}
	pgWant(t, tt, "work · 默认")

	pgClick(t, tt, "重命名")
	tt.Type("2") // the field has the focus and holds "work"
	pgClick(t, tt, "保存")
	if cf.info.Profiles[1] != "work2" || cf.info.Default != "work2" {
		t.Fatalf("rename: %v default %q", cf.info.Profiles, cf.info.Default)
	}

	pgClick(t, tt, "删除")
	pgWant(t, tt, "确认删除")
	pgClick(t, tt, "确认删除")
	if len(cf.info.Profiles) != 1 {
		t.Fatalf("profiles after delete %v", cf.info.Profiles)
	}
}

func TestPluginDetailDangerousExposeAsks(t *testing.T) {
	a, f := pgApp(t)
	tt := pgOpen(t, a, 1100, 1700)
	pgClick(t, tt, "Shellbox")
	pgWant(t, tt, "第三方代码", "应用无法限制它", "bin/shellbox", "会运行的程序或脚本")
	shot(t, tt, "plugins-detail-danger")
	pgClick(t, tt, "MCP 开关")
	if a.pg.risk == nil || f.get("shellbox").info.MCP {
		t.Fatal("dangerous plug-in must ask before it is opened to MCP")
	}
	pgWant(t, tt, "对MCP开放「Shellbox」？")
	pgClick(t, tt, "开放")
	if !f.get("shellbox").info.MCP {
		t.Fatal("not opened after confirm")
	}
	// delete needs a second click
	pgClick(t, tt, "删除插件")
	if f.get("shellbox") == nil {
		t.Fatal("deleted at once")
	}
	pgClick(t, tt, "确认删除")
	if f.get("shellbox") != nil || !tt.HasText("已删除「Shellbox」") {
		t.Fatalf("not deleted: %q", tt.Texts())
	}
}

func TestPluginImportNonDangerous(t *testing.T) {
	a, f := pgApp(t)
	tt := pgOpen(t, a, 1100, 900)
	a.openDialog = func() string { return "/tmp/hello.zip" }
	pgClick(t, tt, "导入…")
	pgWant(t, tt, "从文件导入", "从 git 链接导入", "选择文件…")
	shot(t, tt, "plugins-import-choose")
	pgClick(t, tt, "选择文件…")
	pgClick(t, tt, "下一步")
	pgWant(t, tt, "Hello", "来源", "hello.zip", "SHA-256", "访问的主机", "api.example.com", "使用的密钥", "api_key", "动作（2）", "hello.ping", "hello.set", "未验证", "作者与主页")
	pgNot(t, tt, "我已了解风险并信任这个来源", "应用无法限制它")
	shot(t, tt, "plugins-import-confirm")
	pgClick(t, tt, "导入")
	if len(f.installs) != 1 {
		t.Fatalf("installs %v: %q", f.installs, tt.Texts())
	}
	pgWant(t, tt, "已安装「Hello」", "待启用")
	pgClick(t, tt, "去设置里启用")
	if a.pg.imp != nil || a.settings == nil || a.settings.pguiPage().sel != "hello" {
		t.Fatalf("not at the plug-in's detail: sel=%q", a.settings.pguiPage().sel)
	}
	if f.get("hello").info.Enabled {
		t.Fatal("import must not enable")
	}
}

func TestPluginImportDangerousNeedsTick(t *testing.T) {
	a, f := pgApp(t)
	tt := pgOpen(t, a, 1100, 1100)
	a.pguiOpenImport(&pguiSource{Kind: "file", Path: "/tmp/danger.zip"})
	settle(tt)
	pgWant(t, tt, "Shellbox 2", "危险：这个插件包含会运行的代码", "runtime: process", "这个插件会在你的电脑上以你的身份运行代码，可以读写你的文件、访问网络、读取它拿到的密钥。应用无法限制它。只导入你信任来源的插件。",
		"会运行的程序或脚本", "bin/helper", "声明的第三方代码", "https://example.com/dl/helper.tar.gz", "未验证", "我已了解风险并信任这个来源", "hello.set")
	shot(t, tt, "plugins-import-danger")
	_ = tt.Click("导入") // disabled
	settle(tt)
	if len(f.installs) != 0 {
		t.Fatal("imported without the tick")
	}
	pgClick(t, tt, "我已了解风险并信任这个来源")
	pgClick(t, tt, "导入")
	if len(f.installs) != 1 {
		t.Fatalf("not imported after tick: %q", tt.Texts())
	}
	shot(t, tt, "plugins-import-done")
}

func TestPluginImportGitUpdateBuiltinAndErrors(t *testing.T) {
	a, f := pgApp(t)
	tt := pgOpen(t, a, 1100, 1000)

	// git: only https
	a.pguiOpenImport(&pguiSource{Kind: "git", URL: "http://example.com/x.git"})
	settle(tt)
	pgWant(t, tt, "只支持 https:// 开头的 git 链接")
	a.pguiCloseImport()

	// git with a ref: the commit is shown
	a.pguiOpenImport(&pguiSource{Kind: "git", URL: "https://example.com/hello.git", Ref: "v1"})
	settle(tt)
	pgWant(t, tt, "https://example.com/hello.git", "分支/标签：v1", "3f2a9c1d4e5b6a7988776655443322110fedcba9")
	pgClick(t, tt, "取消")
	if len(f.discards) != 1 {
		t.Fatalf("a cancelled import must give the staged package back: %v", f.discards)
	}

	// update: the permission change is shown
	a.pguiOpenImport(&pguiSource{Kind: "file", Path: "/tmp/update.zip"})
	settle(tt)
	pgWant(t, tt, "更新：v0.9.0 → v1.0.0", "新版要的权限比旧版多，请看清再确认：", "新增主机：cdn.example.com", "更新插件")
	shot(t, tt, "plugins-import-update")
	a.pguiCloseImport()

	// a built-in id cannot be imported
	a.pguiOpenImport(&pguiSource{Kind: "file", Path: "/tmp/cloudflare.zip"})
	settle(tt)
	pgWant(t, tt, "这个插件和内置的官方插件同名，不能导入来覆盖它。请改一个 id。")
	_ = tt.Click("导入")
	settle(tt)
	if len(f.installs) != 0 {
		t.Fatal("built-in id imported")
	}
	a.pguiCloseImport()

	// a bad package: the error stays on the first step
	a.pguiOpenImport(&pguiSource{Kind: "file", Path: "/tmp/bad.zip"})
	settle(tt)
	pgWant(t, tt, "not a plugin package", "下一步")
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if a.pg.imp != nil {
		t.Fatal("Esc closes the window")
	}
}

func TestPluginImportDropOnPage(t *testing.T) {
	a, _ := pgApp(t)
	tt := pgOpen(t, a, 1100, 900)
	r, ok := tt.Find("压缩包或 git 链接")
	if !ok {
		t.Fatalf("no import block: %q", tt.Texts())
	}
	p := filepath.Join(t.TempDir(), "hello.zip")
	_ = os.WriteFile(p, []byte("zip"), 0o600)
	if !tt.DropFiles(r.X+r.W/2, r.Y+r.H/2, p) {
		t.Fatal("the import block does not take dropped files")
	}
	settle(tt)
	if a.pg.imp == nil || a.pg.imp.step != 2 {
		t.Fatalf("dropped file not read: %+v", a.pg.imp)
	}
}

// ---- the assistant's card ----

type pgSess struct {
	approved map[string]bool
}

func (s *pgSess) Turn(ctx context.Context, text string) <-chan assistant.Event {
	ch := make(chan assistant.Event)
	close(ch)
	return ch
}
func (s *pgSess) Approve(id string, ok bool) bool { s.approved[id] = ok; return true }
func (s *pgSess) Sent() []assistant.SentMessage   { return nil }
func (s *pgSess) RedactedCount() int              { return 0 }
func (s *pgSess) Replacements() []redact.Replacement {
	return nil
}

func pgAssistant(t *testing.T, a *App) (*ui.Tester, *pgSess) {
	t.Helper()
	s := &pgSess{approved: map[string]bool{}}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		return s, aiInfo{Model: "m"}, nil
	}
	tt := ui.NewTester(a.View, 1100, 900)
	settle(tt)
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	return tt, s
}

// submit is what plugin.submit does once the user approved the call: the engine goroutine hands the draft to the app.
func pgSubmit(t *testing.T, a *App, tt *ui.Tester, key string) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- a.PluginDraftSubmitted(context.Background(), actions.PluginDraft{Files: map[string]string{"plugin.yaml": key, "README.md": "x"}})
	}()
	pumpUntil(t, a, tt, "the card", func() bool {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("submit: %v", err)
			}
			return true
		default:
			return false
		}
	})
	settle(tt)
}

func TestPluginAssistantCardApprove(t *testing.T) {
	a, f := pgApp(t)
	f.drafts["c1"] = pguiPreview{ID: "hello", Name: "Hello", Version: "1.0.0", Desc: "A minimal plugin", Hosts: []string{"api.example.com"},
		Actions: []pguiAction{{"hello.ping", "low", "Ping"}, {"hello.set", "medium", "Set"}}}
	tt, s := pgAssistant(t, a)
	pgSubmit(t, a, tt, "c1")
	pgWant(t, tt, "插件已编写完成", "AI 助手生成", "Hello", "api.example.com", "plugin.yaml", "README.md", "确认导入", "取消", "hello.ping")
	pgNot(t, tt, "我已了解风险并信任这个来源")
	shot(t, tt, "plugins-ai-card")
	if len(f.draftInstalls) != 0 || len(s.approved) != 0 {
		t.Fatal("nothing may happen before the user presses the button")
	}
	pgClick(t, tt, "确认导入")
	if len(f.draftInstalls) != 1 || f.draftInstalls[0] != "hello" {
		t.Fatalf("not installed: %v", f.draftInstalls)
	}
	pgWant(t, tt, "已导入「Hello」：已安装，还没有启用", "去设置里启用")
	shot(t, tt, "plugins-ai-card-done")
	pgClick(t, tt, "去设置里启用")
	if a.settings == nil {
		t.Fatal("the link must open the settings")
	}
}

func TestPluginAssistantCardDangerousDenyAndFailure(t *testing.T) {
	a, f := pgApp(t)
	f.drafts["c2"] = pguiPreview{ID: "box", Name: "Box", Version: "0.1.0", Dangerous: true, DangerReasons: []string{"runtime: process"},
		Execs: []pguiExec{{Path: "run.sh", SHA256: strings.Repeat("ef", 32)}}, Actions: []pguiAction{{"box.run", "medium", "Run"}}}
	f.drafts["c3"] = pguiPreview{ID: "plain", Name: "Plain", Version: "1.0.0"}
	f.drafts["fail"] = pguiPreview{ID: "bad", Name: "Bad", Version: "1.0.0"}
	tt, _ := pgAssistant(t, a)
	pgSubmit(t, a, tt, "c2")
	pgWant(t, tt, "应用无法限制它", "我已了解风险并信任这个来源", "run.sh")
	shot(t, tt, "plugins-ai-card-danger")
	_ = tt.Click("确认导入")
	settle(tt)
	if len(f.draftInstalls) != 0 {
		t.Fatal("installed without the tick")
	}
	pgClick(t, tt, "我已了解风险并信任这个来源")
	pgClick(t, tt, "确认导入")
	if len(f.draftInstalls) != 1 {
		t.Fatalf("not installed after tick: %q", tt.Texts())
	}

	pgSubmit(t, a, tt, "c3")
	pgClick(t, tt, "取消")
	pgWant(t, tt, "已取消，没有导入")
	if len(f.draftInstalls) != 1 {
		t.Fatal("cancel installed")
	}

	pgSubmit(t, a, tt, "fail")
	pgClick(t, tt, "确认导入")
	pgWant(t, tt, "导入失败", "boom")
}

func TestPluginDraftWithoutConversation(t *testing.T) {
	a, f := pgApp(t)
	f.drafts["c1"] = pguiPreview{ID: "hello", Name: "Hello"}
	tt := ui.NewTester(a.View, 1100, 700)
	settle(tt)
	done := make(chan error, 1)
	go func() {
		done <- a.PluginDraftSubmitted(context.Background(), actions.PluginDraft{Files: map[string]string{"plugin.yaml": "c1"}})
	}()
	pumpUntil(t, a, tt, "answer", func() bool { return len(done) > 0 })
	if err := <-done; err == nil {
		t.Fatal("no conversation: the action must be told")
	}
}

func TestPluginAssistantCardSurvivesRestartAsExpired(t *testing.T) {
	m := &aiMsg{kind: aiPlugin, id: "x", pl: &pguiCard{Pv: pguiPreview{Name: "Hello"}}}
	r := fromRec(toRec(m))
	if r.kind != aiPlugin || r.pl == nil || r.pl.Pv.Name != "Hello" || r.state != "expired" {
		t.Fatalf("restored card %+v", r)
	}
}

var _ = llm.Message{}

// ---- backup ----

func pgBackup() pguiBackupPreview {
	return pguiBackupPreview{
		Plugins: []pguiBackupPlugin{
			{ID: "cloudflare", Name: "Cloudflare", Version: "1.0.0", HasConfig: true, HasSecrets: true, Installed: "1.0.0"},
			{ID: "shellbox", Name: "Shellbox", Version: "0.3.1", Dangerous: true, HasConfig: true},
		},
		Commands: []pguiBackupCmd{
			{ID: "user-1", Name: "Restart nginx", Group: "web"},
			{ID: "user-2", Name: "Disk report", Group: "ops", Conflict: true},
		},
	}
}

func TestPluginBackupExportOptions(t *testing.T) {
	a, f := pgApp(t)
	a.openSettings("导入与导出")
	tt := ui.NewTester(a.View, 1100, 1000)
	settle(tt)
	pgClick(t, tt, "导出…")
	pgWant(t, tt, "文件里包含", "插件及其配置", "连同插件的密钥一起加密带出", "密钥只在加密的导出文件里；不加密的导出不会包含插件密钥。")
	shot(t, tt, "plugins-backup-export")
	pgClick(t, tt, "连同插件的密钥一起加密带出")
	pgWant(t, tt, "插件密钥不会包含，换电脑后要重新填。")
	x := a.settings.xfer()
	if err := a.setManagePassword("correct-horse"); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "b.vpsm")
	a.saveDialog = func(string) string { return out }
	a.exportConfig(x)
	settle(tt)
	if f.bkExport == nil || !f.bkExport.Plugins || f.bkExport.Secrets {
		t.Fatalf("export options %+v", f.bkExport)
	}
	if b, _ := os.ReadFile(out); string(b) != "VPSM-backup" {
		t.Fatalf("file %q", b)
	}
	pgWant(t, tt, "含插件及其配置，不含插件密钥")
}

func pgImportBackup(t *testing.T, a *App) (*ui.Tester, *xferState) {
	t.Helper()
	a.openSettings("导入与导出")
	tt := ui.NewTester(a.View, 1100, 1200)
	settle(tt)
	p := filepath.Join(t.TempDir(), "backup.json")
	_ = os.WriteFile(p, []byte(`{"version":1}`), 0o600)
	a.openDialog = func() string { return p }
	x := a.settings.xfer()
	a.importConfig(x)
	settle(tt)
	return tt, x
}

func TestPluginBackupSelectiveImport(t *testing.T) {
	a, f := pgApp(t)
	f.bkPrev = pgBackup()
	tt, x := pgImportBackup(t, a)
	pgWant(t, tt, "Cloudflare", "Shellbox", "Restart nginx", "Disk report", "同名已存在", "同时恢复它的配置和密钥", "同时恢复它的配置", "危险", "已装 v1.0.0", "会运行代码：恢复前会再确认一次。")
	shot(t, tt, "plugins-backup-pick")

	// leave the dangerous plug-in and one command out
	pgClick(t, tt, "Shellbox")
	pgClick(t, tt, "Restart nginx")
	pgClick(t, tt, "同时恢复它的配置和密钥") // no config for Cloudflare
	pgClick(t, tt, "改名导入")
	pgClick(t, tt, "导入所选")
	if a.pg.risk != nil {
		t.Fatal("no dangerous plug-in is selected, nothing to confirm")
	}
	sel := f.bkApply
	if sel == nil {
		t.Fatalf("not applied: %q", tt.Texts())
	}
	if pk, ok := sel.Plugins["cloudflare"]; !ok || !pk.Restore || pk.Config {
		t.Errorf("cloudflare pick %+v", sel.Plugins)
	}
	if _, ok := sel.Plugins["shellbox"]; ok {
		t.Error("shellbox was not selected")
	}
	if _, ok := sel.Commands["user-1"]; ok {
		t.Error("user-1 was not selected")
	}
	if sel.Commands["user-2"] != pguiCmdRename {
		t.Errorf("conflict answer %v", sel.Commands)
	}
	if a.pg.bk != nil || x.fileMsg != "restored" {
		t.Errorf("after apply: bk=%v msg=%q", a.pg.bk, x.fileMsg)
	}
}

func TestPluginBackupDangerousAsksAgain(t *testing.T) {
	a, f := pgApp(t)
	f.bkPrev = pgBackup()
	tt, _ := pgImportBackup(t, a)
	pgClick(t, tt, "导入所选")
	if a.pg.risk == nil || f.bkApply != nil {
		t.Fatalf("a dangerous plug-in in the backup must ask: %q", tt.Texts())
	}
	pgWant(t, tt, "恢复含第三方代码的插件？", "Shellbox", "我已了解风险并信任这个备份")
	shot(t, tt, "plugins-backup-risk")
	_ = tt.Click("确认恢复") // disabled without the tick
	settle(tt)
	if f.bkApply != nil {
		t.Fatal("restored without the tick")
	}
	pgClick(t, tt, "我已了解风险并信任这个备份")
	pgClick(t, tt, "确认恢复")
	if f.bkApply == nil || !f.bkApply.Trusted["shellbox"] || !f.bkApply.Plugins["shellbox"].Restore {
		t.Fatalf("apply %+v", f.bkApply)
	}
	if f.bkApply.Commands["user-2"] != pguiCmdSkip {
		t.Errorf("the default for a conflict is to keep what exists: %v", f.bkApply.Commands)
	}
}

func TestPluginBackupWrongPasswordKeepsWaiting(t *testing.T) {
	a, f := pgApp(t)
	f.bkErr = os.ErrInvalid
	a.openSettings("导入与导出")
	tt := ui.NewTester(a.View, 1100, 900)
	settle(tt)
	x := a.settings.xfer()
	x.impData, x.impName, x.impPw = []byte("sealed"), "b.vpsm", "bad"
	a.importSealed(x)
	settle(tt)
	if x.impData == nil || !strings.HasPrefix(x.fileErr, "导入失败：") {
		t.Fatalf("a wrong password keeps the file waiting: data=%v err=%q", x.impData != nil, x.fileErr)
	}
	if a.pg.bk != nil {
		t.Fatal("no choice without a readable backup")
	}
}

// ---- English ----

func TestPluginScreensEnglishHaveNoChinese(t *testing.T) {
	check := func(name string, tt *ui.Tester) {
		t.Helper()
		for _, s := range tt.Texts() {
			for _, r := range s {
				if unicode.Is(unicode.Han, r) && s != "简体中文" && s != "日本語" {
					t.Errorf("%s: Chinese left in %q", name, s)
					break
				}
			}
		}
	}
	a, f := pgApp(t)
	a.setLang("en")
	defer a.setLang("zh")
	tt := pgOpen(t, a, 1100, 1300)
	check("list", tt)
	shot(t, tt, "plugins-list-en")
	pgClick(t, tt, "Cloudflare")
	check("detail", tt)
	pgClick(t, tt, "Test connection")
	check("detail-test", tt)
	shot(t, tt, "plugins-detail-en")
	a.settings.pguiPage().sel, a.settings.pguiPage().det = "", nil
	a.pguiOpenImport(&pguiSource{Kind: "file", Path: "/tmp/danger.zip"})
	settle(tt)
	check("import-danger", tt)
	shot(t, tt, "plugins-import-danger-en")
	a.pguiCloseImport()
	a.pguiAskRisk(&pguiRisk{title: "t", body: pguiDangerText(), yes: tr("启用")})
	settle(tt)
	check("risk", tt)
	a.pg.risk = nil
	settle(tt)
	f.bkPrev = pgBackup()
	a.openSettings(tr("导入与导出"))
	settle(tt)
	p := filepath.Join(t.TempDir(), "b.json")
	_ = os.WriteFile(p, []byte("{}"), 0o600)
	a.openDialog = func() string { return p }
	a.importConfig(a.settings.xfer())
	settle(tt)
	check("backup", tt)
	shot(t, tt, "plugins-backup-pick-en")
}
