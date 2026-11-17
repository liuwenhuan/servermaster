package gui

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// authorApp is aiApp with the app's real actions registry in the sessions, so the tools are the ones the user gets.
func authorApp(t *testing.T, steps ...func([]llm.Message) llm.Message) (*App, *scriptModel) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	a := fixture(t)
	a.EnablePlugins()
	a.pg.sync = true
	m := &scriptModel{steps: steps}
	ex := &fakeExec{guiExec: guiExec{a}, out: "ok"}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		s, err := assistant.New(ctx, assistant.Config{Scope: sc, Model: m, Executor: ex, Terminal: term, Actions: a.actionRegistry()})
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	return a, m
}

// domainOps lists the operations a domain tool of the session offers.
func domainOps(t *testing.T, s *assistant.Session, domain string) []string {
	t.Helper()
	for _, tl := range s.Tools() {
		if tl.Function.Name != domain {
			continue
		}
		var sc struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(tl.Function.Parameters, &sc); err != nil {
			t.Fatal(err)
		}
		return sc.Properties["op"].Enum
	}
	return nil
}

// The 指令 page says the assistant can write commands and has a button that opens the command-writing assistant: its
// own title, opening line and examples, only the authoring tools, and a conversation kept apart from the hosts'.
func TestAuthoringAssistantForCommands(t *testing.T) {
	a, _ := authorApp(t, say("好的，先说说这个指令要做什么。"))
	tt := ui.NewTester(a.View, 1100, 760)
	a.openSettings("指令")
	settle(tt)
	for _, s := range []string{"指令", "我的指令", "新建指令", "用 AI 助手编写",
		"不会写脚本？可以让应用自带的 AI 助手帮你写指令：它按规范写好、检查并试运行，你确认后才保存。"} {
		if !tt.HasText(s) {
			t.Errorf("templates page: missing %q in %q", s, tt.Texts())
		}
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "自定义指令") {
		t.Errorf("the old name is still shown: %q", tt.Texts())
	}
	shot(t, tt, "author-templates-page")

	if err := tt.Click("用 AI 助手编写"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	if a.ai.scope.Kind != assistant.ScopeAuthorTemplate {
		t.Fatalf("scope %+v", a.ai.scope)
	}
	for _, s := range []string{"指令编写助手", "编写指令", "写一个指令：查看占用空间最大的 10 个目录",
		"我只帮你编写和测试指令：按规范写好、检查、试渲染，你确认后保存；要在服务器上试运行时，由你指定一台测试主机并确认。其他运维操作请用普通的 AI 助手。"} {
		if !tt.HasText(s) {
			t.Errorf("writing assistant: missing %q in %q", s, tt.Texts())
		}
	}
	if tt.HasText("全部服务器") || tt.HasText("哪些服务器现在需要关注？") {
		t.Errorf("the writing assistant looks like the normal one: %q", tt.Texts())
	}
	shot(t, tt, "author-templates-assistant")

	s := a.ai.sess.(*assistant.Session)
	if got, want := s.ToolNames(), []string{"describe_action", "list_servers", "run_template", "template"}; !slices.Equal(got, want) {
		t.Errorf("tools %v, want %v", got, want)
	}
	ops := domainOps(t, s, "template")
	for _, op := range []string{"list", "get", "schema", "validate", "dry_run", "save"} {
		if !slices.Contains(ops, op) {
			t.Errorf("template.%s missing from %v", op, ops)
		}
	}
	for _, op := range []string{"delete", "restore"} {
		if slices.Contains(ops, op) {
			t.Errorf("template.%s offered: %v", op, ops)
		}
	}

	typeAndSend(t, tt, "帮我写一个查看磁盘占用的指令")
	pumpUntil(t, a, tt, "answer", func() bool { return !a.ai.busy && len(a.ai.msgs) >= 2 })
	waitChatSaved(t, a, authorTemplateKey, "查看磁盘占用")
	if ch, _ := a.Core.Store.LatestAIChat(context.Background(), "all"); ch.ID != "" {
		t.Errorf("the writing conversation was saved as the all-servers one: %+v", ch.ScopeKey)
	}

	// The normal assistant is another conversation, and the writing one comes back from the button.
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	settle(tt)
	if a.ai.scope.Kind != assistant.ScopeAll || len(a.ai.msgs) != 0 {
		t.Fatalf("the normal assistant shows the writing conversation: %+v", a.ai.scope)
	}
	a.openAuthoring(assistant.ScopeAuthorTemplate)
	if a.ai.scope.Kind != assistant.ScopeAuthorTemplate || len(a.ai.msgs) < 2 {
		t.Fatalf("the writing conversation did not come back: %+v %d", a.ai.scope, len(a.ai.msgs))
	}

	a.openSettings("助手对话记录")
	settle(tt)
	if !tt.HasText("帮我写一个查看磁盘占用的指令") || !strings.Contains(strings.Join(tt.Texts(), " "), "编写指令") {
		t.Errorf("records page: %q", tt.Texts())
	}
	shot(t, tt, "author-records")
}

// The 插件 page has the same line and button; the plugin-writing assistant has only the plugin authoring tools and no
// server at all.
func TestAuthoringAssistantForPlugins(t *testing.T) {
	a, _ := authorApp(t, say("好的。"))
	tt := ui.NewTester(a.View, 1100, 760)
	a.openSettings("插件")
	settle(tt)
	for _, s := range []string{"用 AI 助手编写",
		"想接入别的服务？可以让应用自带的 AI 助手帮你写插件：它按规范写好并检查，交给你确认后导入，启用仍由你来开。"} {
		if !tt.HasText(s) {
			t.Errorf("plugins page: missing %q in %q", s, tt.Texts())
		}
	}
	shot(t, tt, "author-plugins-page")
	if err := tt.Click("用 AI 助手编写"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	if a.ai.scope.Kind != assistant.ScopeAuthorPlugin {
		t.Fatalf("scope %+v", a.ai.scope)
	}
	for _, s := range []string{"插件编写助手", "编写插件", "写插件之前，我需要准备什么？",
		"我只帮你编写插件：按规范写好文件、检查，再交给你确认导入。安装和启用由你在插件页完成，我不能操作服务器。"} {
		if !tt.HasText(s) {
			t.Errorf("writing assistant: missing %q in %q", s, tt.Texts())
		}
	}
	shot(t, tt, "author-plugins-assistant")
	s := a.ai.sess.(*assistant.Session)
	if got, want := s.ToolNames(), []string{"describe_action", "plugin"}; !slices.Equal(got, want) {
		t.Errorf("tools %v, want %v", got, want)
	}
	if got, want := domainOps(t, s, "plugin"), []string{"list", "describe", "schema", "validate", "submit"}; !slices.Equal(got, want) {
		t.Errorf("plugin ops %v, want %v", got, want)
	}
	if !strings.Contains(s.System(), "plugin.submit") || strings.Contains(s.System(), "run_command") {
		t.Errorf("system prompt:\n%s", s.System())
	}
	typeAndSend(t, tt, "我想写一个查询天气的插件")
	pumpUntil(t, a, tt, "answer", func() bool { return !a.ai.busy && len(a.ai.msgs) >= 2 })
	waitChatSaved(t, a, authorPluginKey, "查询天气")
	if chatScopeLabel(mustChat(t, a, authorPluginKey)) != "编写插件" {
		t.Error("the record is not labelled 编写插件")
	}
}

func mustChat(t *testing.T, a *App, key string) (ch store.AIChat) {
	t.Helper()
	ch, err := a.Core.Store.LatestAIChat(context.Background(), key)
	if err != nil || ch.ID == "" {
		t.Fatalf("no conversation %s: %v", key, err)
	}
	return ch
}

const authorManifest = "id: biggest-dirs\nname: 最大的目录\ngroup: 系统维护\nrisk: low\nscripts:\n  linux: du -xh / 2>/dev/null | sort -rh | head -n 10\n"

// From the settings the writing assistant docks beside them in a wide window: both show, a command it saves appears in
// the list at once, closing the assistant leaves the settings and closing the settings leaves the assistant docked.
func TestAuthoringBesideSettings(t *testing.T) {
	a, _ := authorApp(t,
		call("c1", "template", map[string]any{"op": "save", "manifest": authorManifest}, "写好了，保存给你确认。"),
		say("已保存「最大的目录」。"))
	tt := ui.NewTester(a.View, 1280, 800)
	a.openSettings("指令")
	settle(tt)
	if err := tt.Click("用 AI 助手编写"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	if a.settings == nil || !a.authorBeside(1280) {
		t.Fatalf("settings %v, beside %v", a.settings != nil, a.authorBeside(1280))
	}
	for _, s := range []string{"我的指令", "还没有自己的指令", "指令编写助手", "写一个指令：查看占用空间最大的 10 个目录"} {
		if !tt.HasText(s) {
			t.Errorf("beside: missing %q in %q", s, tt.Texts())
		}
	}
	page, _ := tt.Find("还没有自己的指令")
	head, _ := tt.Find("指令编写助手")
	if head.X <= page.X+page.W/2 {
		t.Errorf("the assistant is not at the right of the settings: page %+v head %+v", page, head)
	}
	shot(t, tt, "author-beside-settings")

	typeAndSend(t, tt, "写一个查看最大目录的指令")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	a.ai.decide(a.ai.last(), "run")
	pumpUntil(t, a, tt, "saved", func() bool { return !a.ai.busy })
	pumpUntil(t, a, tt, "list refreshed", func() bool { settle(tt); return tt.HasText("最大的目录") })
	if tt.HasText("还没有自己的指令") {
		t.Errorf("the list still says empty: %q", tt.Texts())
	}
	shot(t, tt, "author-beside-saved")

	// Closing the assistant leaves the settings; opening it again brings the conversation back.
	a.closePanel()
	settle(tt)
	if a.ai != nil || a.settings == nil {
		t.Fatalf("close: ai %v settings %v", a.ai != nil, a.settings != nil)
	}
	a.openAuthoring(assistant.ScopeAuthorTemplate)
	if a.ai == nil || len(a.ai.msgs) < 2 || a.settings == nil {
		t.Fatal("the writing conversation did not come back beside the settings")
	}
	// Closing the settings keeps the assistant, docked beside the servers.
	a.settings = nil // what the close button does
	settle(tt)
	if a.ai == nil || a.ai.scope.Kind != assistant.ScopeAuthorTemplate || !tt.HasText("指令编写助手") || !tt.HasText("tokyo-web-01") {
		t.Errorf("after closing the settings: %q", tt.Texts())
	}
}

// A window too narrow for both: the assistant covers the settings, and closing it (or Escape) goes back to them.
func TestAuthoringNarrowCoversSettings(t *testing.T) {
	a, _ := authorApp(t, say("好的。"))
	tt := ui.NewTester(a.View, 760, 760)
	a.openSettings("指令")
	settle(tt)
	if err := tt.Click("用 AI 助手编写"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	if a.authorBeside(760) || a.settings == nil {
		t.Fatalf("beside %v settings %v", a.authorBeside(760), a.settings != nil)
	}
	if !tt.HasText("指令编写助手") || !tt.HasText("返回") { // the covering panel has a back button (the page under it stays in the tree)
		t.Errorf("narrow: the assistant should cover the settings: %q", tt.Texts())
	}
	shot(t, tt, "author-narrow-over")
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if a.ai != nil || a.settings == nil || !tt.HasText("还没有自己的指令") {
		t.Fatalf("escape: ai %v settings %v %q", a.ai != nil, a.settings != nil, tt.Texts())
	}
	shot(t, tt, "author-narrow-back")
}
