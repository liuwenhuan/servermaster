package gui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/ipc"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/tokens"
)

// extFixture is the app with a socket path of its own (the real control.sock is never used) and updates dropped.
func extFixture(t *testing.T) *App {
	t.Helper()
	a := fixture(t)
	a.testUpdate = func(func()) {}
	dir, err := os.MkdirTemp("", "gx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	a.extS().sock = filepath.Join(dir, "c.sock")
	t.Cleanup(a.StopControl)
	return a
}

func req(level risk.Level, name string, args actions.Args, params ...actions.Param) actions.Request {
	dom, op, _ := strings.Cut(name, ".")
	return actions.Request{Action: actions.Action{Domain: dom, Op: op, Params: params}, Args: args, Level: level,
		Describe: "do " + name, Source: "mcp", Token: "claude"}
}

func TestAutoApprovePolicy(t *testing.T) {
	a := extFixture(t)
	set := func(k, v string) { a.saveSetting(k, v) }
	cases := []struct {
		source, ext, hi string
		level           risk.Level
		want            bool
	}{
		{"mcp", "off", "", risk.Medium, false},
		{"mcp", "read", "", risk.Medium, false},
		{"mcp", "medium", "", risk.Medium, true},
		{"mcp", "medium", "", risk.High, false},
		{"mcp", "high", "", risk.High, false}, // needs the extra switch
		{"mcp", "high", "true", risk.High, true},
		{"mcp", "medium", "true", risk.High, false}, // the switch alone is not enough
		{"cli", "high", "true", risk.Medium, true},
		{"assistant", "high", "true", risk.Medium, false}, // the assistant has its own setting
	}
	for i, c := range cases {
		set(keyApproveExternal, c.ext)
		set(keyApproveHighOK, c.hi)
		if got := a.autoApprove(c.source, req(c.level, "x.y", nil)); got != c.want {
			t.Errorf("case %d %+v: got %v", i, c, got)
		}
	}
	set(keyApproveExternal, "off")
	set(keyApproveAssistant, "medium")
	// The old global level no longer applies to the in-app assistant (design Q5: each conversation has its level), and
	// it never leaks into external calls.
	if a.autoApprove("assistant", req(risk.Medium, "x.y", nil)) != actions.AssistantGlobalAuto || a.autoApprove("mcp", req(risk.Medium, "x.y", nil)) {
		t.Error("assistant and external settings are mixed up")
	}
}

func TestPolicySettingsAreNotAIWritable(t *testing.T) {
	for _, k := range []string{actions.KeyAssistantMax, actions.KeyAssistantDefault, keyApproveExternal, keyApproveHighOK, keyMCPEnabled, keyMCPAllowSecrets} {
		s, ok := actions.SettingByKey(k)
		if !ok || s.AIWritable {
			t.Errorf("%s: registered %v, AI writable %v", k, ok, s.AIWritable)
		}
	}
}

func TestExternalSettingsPage(t *testing.T) {
	for _, w := range []int{1100, 420} {
		a := extFixture(t)
		a.openSettings("AI 与自动化")
		tt := ui.NewTester(a.View, w, 1800)
		settle(tt)
		for _, s := range []string{"允许外部程序连接", "自动批准", "访问令牌", "新建令牌", "最近的调用", a.controlPath()} {
			if !tt.HasText(s) {
				t.Errorf("w%d: missing %q", w, s)
			}
		}
		shot(t, tt, map[int]string{1100: "ext-1100", 420: "ext-420"}[w])
	}
}

func TestExternalPageSwitchesAndTokens(t *testing.T) {
	a := extFixture(t)
	a.openSettings("AI 与自动化")
	tt := ui.NewTester(a.View, 1100, 1800)
	settle(tt)
	p := a.extPageState()

	p.enabled = true
	settle(tt)
	if !a.settingBool(keyMCPEnabled) {
		t.Fatal("the switch was not saved")
	}
	if on, errMsg := a.controlStatus(); !on || errMsg != "" {
		t.Fatalf("not listening: %v %q", on, errMsg)
	}
	settle(tt)
	if !tt.HasText("正在监听") {
		t.Error("the page does not say it listens")
	}
	p.enabled = false
	settle(tt)
	if on, _ := a.controlStatus(); on {
		t.Error("still listening after switching off")
	}

	if err := tt.Click("到中风险"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	// The only segmented level left on the page is the external callers' (the in-app assistant has two drop-downs).
	if a.setting(keyApproveExternal, "off") != "medium" {
		t.Errorf("level not saved: %q", a.setting(keyApproveExternal, "off"))
	}

	p.newName, p.newWrite, p.newActions, p.newServers = "claude", true, "server.*, billing.get", "web-1"
	if err := tt.Click("创建令牌"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if p.err != "" || !strings.HasPrefix(p.secret, "vpsm_") {
		t.Fatalf("not created: err %q secret %q", p.err, p.secret)
	}
	if !tt.HasText(p.secret) || !tt.HasText("mcpServers") || !tt.HasText("claude") {
		t.Errorf("the secret, the config or the token row is not shown: %q", tt.Texts())
	}
	shot(t, tt, "ext-newtoken")
	if err := tt.Click("复制令牌"); err != nil {
		t.Fatal(err)
	}
	if tt.Clipboard() != p.secret {
		t.Error("the secret was not copied")
	}
	if err := tt.Click("复制配置"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tt.Clipboard(), `"SERVERMASTER_TOKEN": "`+p.secret+`"`) || !strings.Contains(tt.Clipboard(), `"args": [`) {
		t.Errorf("config: %q", tt.Clipboard())
	}
	if strings.Contains(a.setting("access.tokens", ""), p.secret) {
		t.Error("the secret is stored in clear")
	}
	secret := p.secret
	if err := tt.Click("我已保存"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tt.HasText(secret) {
		t.Error("the secret is still on screen")
	}
	if _, ok := a.tokenStore().Verify(secret); !ok {
		t.Error("token does not verify")
	}
	// a duplicate name is an error on the page
	p.newName = "claude"
	a.createToken(p)
	if p.err == "" {
		t.Error("duplicate name accepted")
	}
	// revoke needs two clicks
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if _, ok := a.tokenStore().Verify(secret); !ok {
		t.Fatal("revoked after one click")
	}
	if err := tt.Click("确认撤销"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if _, ok := a.tokenStore().Verify(secret); ok {
		t.Error("token still valid after revoking")
	}
}

// ask runs fn on its own goroutine and waits for the question to show.
func asyncAsk(t *testing.T, a *App, fn func() error) chan error {
	t.Helper()
	ch := make(chan error, 1)
	go func() { ch <- fn() }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if k, _ := a.frontAsk(); k != nil {
			return ch
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the question did not show")
	return nil
}

func wait(t *testing.T, ch chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("blocked")
		return nil
	}
}

func TestConfirmExternalApproveAndDeny(t *testing.T) {
	a := extFixture(t)
	tt := ui.NewTester(a.View, 900, 700)
	secretP := actions.Param{Name: "password", Type: actions.Secret}
	r := req(risk.Medium, "server.add", actions.Args{"alias": "web-9", "password": "hunter2"}, secretP)
	r.Describe = "添加服务器 web-9"

	ch := asyncAsk(t, a, func() error { return a.confirmExternal(context.Background(), r) })
	settle(tt)
	for _, s := range []string{"添加服务器 web-9", "server.add", "MCP · 令牌 claude", "批准", "拒绝"} {
		if !tt.HasText(s) {
			t.Errorf("dialog lacks %q: %q", s, tt.Texts())
		}
	}
	if tt.HasText("hunter2") {
		t.Error("the password is shown")
	}
	shot(t, tt, "ext-confirm")
	if err := tt.Click("批准"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, ch); err != nil {
		t.Fatalf("approve: %v", err)
	}
	settle(tt)
	if tt.HasText("添加服务器 web-9") {
		t.Error("the dialog stays after the answer")
	}

	ch = asyncAsk(t, a, func() error { return a.confirmExternal(context.Background(), r) })
	settle(tt)
	if err := tt.Click("拒绝"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, ch); !errors.Is(err, actions.ErrDenied) {
		t.Fatalf("deny: %v", err)
	}
}

func TestConfirmExternalQueue(t *testing.T) {
	a := extFixture(t)
	tt := ui.NewTester(a.View, 900, 700)
	r1, r2 := req(risk.Medium, "a.one", nil), req(risk.Medium, "a.two", nil)
	r1.Describe, r2.Describe = "第一件", "第二件"
	c1 := asyncAsk(t, a, func() error { return a.confirmExternal(context.Background(), r1) })
	c2 := make(chan error, 1)
	go func() { c2 <- a.confirmExternal(context.Background(), r2) }()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, n := a.frontAsk(); n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second question not queued")
		}
	}
	settle(tt)
	if !tt.HasText("第一件") || tt.HasText("第二件") || !tt.HasText("还有 1 个在等待") {
		t.Errorf("queue: %q", tt.Texts())
	}
	if err := tt.Click("批准"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, c1); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("第二件") || tt.HasText("还有 1 个在等待") {
		t.Errorf("after the first: %q", tt.Texts())
	}
	if err := tt.Click("拒绝"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, c2); !errors.Is(err, actions.ErrDenied) {
		t.Errorf("second: %v", err)
	}
}

func TestConfirmExternalTimeoutAndCancel(t *testing.T) {
	a := extFixture(t)
	a.extS().timer = 80 * time.Millisecond
	r := req(risk.Medium, "a.one", nil)
	if err := a.confirmExternal(context.Background(), r); !errors.Is(err, actions.ErrDenied) {
		t.Errorf("timeout: %v", err)
	}
	if k, _ := a.frontAsk(); k != nil {
		t.Error("the timed-out question is still queued")
	}
	// the caller going away cancels the question
	a.extS().timer = 0
	ctx, cancel := context.WithCancel(context.Background())
	c := asyncAsk(t, a, func() error { return a.confirmExternal(ctx, r) })
	cancel()
	if err := wait(t, c); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
}

func TestConfirmHighNeedsTheActionName(t *testing.T) {
	a := extFixture(t)
	tt := ui.NewTester(a.View, 900, 700)
	r := req(risk.High, "server.delete", actions.Args{"alias": "web-1"})
	ch := asyncAsk(t, a, func() error { return a.confirmExternal(context.Background(), r) })
	settle(tt)
	if !tt.HasText("高风险") {
		t.Errorf("no risk badge: %q", tt.Texts())
	}
	_ = tt.Click("批准") // inert until the name is typed
	select {
	case err := <-ch:
		t.Fatalf("approved without typing the name: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	k, _ := a.frontAsk()
	k.typed = "server.delete"
	settle(tt)
	if err := tt.Click("批准"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, ch); err != nil {
		t.Fatalf("after typing: %v", err)
	}
}

func TestAskSecretDialog(t *testing.T) {
	a := extFixture(t)
	tt := ui.NewTester(a.View, 900, 700)
	got := make(chan string, 1)
	ch := asyncAsk(t, a, func() error {
		s, err := a.AskSecret(context.Background(), "server.add: password")
		got <- s
		return err
	})
	settle(tt)
	if !tt.HasText("server.add: password") {
		t.Errorf("no prompt: %q", tt.Texts())
	}
	k, _ := a.frontAsk()
	k.typed = "s3cret"
	settle(tt)
	if tt.HasText("s3cret") {
		t.Error("the secret is shown in clear")
	}
	if err := tt.Click("确定"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, ch); err != nil || <-got != "s3cret" {
		t.Fatalf("secret not returned: %v", err)
	}
	ch = asyncAsk(t, a, func() error { _, err := a.AskSecret(context.Background(), "x"); return err })
	settle(tt)
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, ch); !errors.Is(err, actions.ErrDenied) {
		t.Fatalf("cancel: %v", err)
	}
}

// The remote desktop password question uses the same dialog with an explanation of its own instead of the one for
// external programs.
func TestAskSecretDialogWithNote(t *testing.T) {
	a := extFixture(t)
	tt := ui.NewTester(a.View, 900, 700)
	ch := asyncAsk(t, a, func() error {
		_, err := a.askSecretNote(context.Background(), "远程桌面 Administrator@203.0.113.9 的密码", "NOTE: stdin only")
		return err
	})
	settle(tt)
	if !tt.HasText("NOTE: stdin only") || tt.HasText("外部程序请求使用一个密码。它只在本机应用里输入，不会写入记录。") {
		t.Errorf("note: %q", tt.Texts())
	}
	shot(t, tt, "rdp-password-ask")
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, ch); !errors.Is(err, actions.ErrDenied) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestRecordKeepsTheAuditTrail(t *testing.T) {
	a := extFixture(t)
	for i := 0; i < logKeep+5; i++ {
		a.Record(actions.Event{Source: "mcp", Token: "t", Action: "server.list", Verdict: "read"})
	}
	l := a.actionLog()
	if len(l) != logKeep || l[0].Action != "server.list" || l[0].Time.IsZero() {
		t.Fatalf("log %d %+v", len(l), l[0])
	}
	var saved []logEntry
	if err := json.Unmarshal([]byte(a.setting(keyActionLog, "")), &saved); err != nil || len(saved) != logKeep {
		t.Fatalf("not persisted: %v %d", err, len(saved))
	}
}

// The whole way: a token, the socket, the scopes, the policy and the dialog, with an action of our own.
func TestExternalCallEndToEnd(t *testing.T) {
	a := extFixture(t)
	var ran int
	a.extS().reg = actions.New(&actions.Env{Host: a},
		actions.Action{Domain: "t", Op: "read", Summary: "read", Risk: risk.Low,
			Run: func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
				return actions.Result{Summary: "read ok"}, nil
			}},
		actions.Action{Domain: "t", Op: "change", Summary: "change", Risk: risk.Medium,
			Describe: func(actions.Args) string { return "改动一件事" },
			Run: func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
				ran++
				return actions.Result{Summary: "changed"}, nil
			}},
	)
	a.saveBool(keyMCPEnabled, true)
	a.syncControl()
	if on, errMsg := a.controlStatus(); !on {
		t.Fatalf("not listening: %s", errMsg)
	}
	rwTok, err := a.tokenStore().Create("rw", tokensOpts(true))
	if err != nil {
		t.Fatal(err)
	}
	roTok, _ := a.tokenStore().Create("ro", tokensOpts(false))
	ctx := context.Background()
	ro := ipc.NewClient(a.controlPath(), roTok)
	rw := ipc.NewClient(a.controlPath(), rwTok)

	if _, err := ipc.NewClient(a.controlPath(), "vpsm_nope").List(ctx); ipc.CodeOf(err) != "unauthorized" {
		t.Errorf("bad token: %v", err)
	}
	if l, err := ro.List(ctx); err != nil || len(l) != 2 {
		t.Fatalf("list: %v %v", l, err)
	}
	if res, err := ro.Call(ctx, "t.read", nil); err != nil || res.Summary != "read ok" {
		t.Fatalf("read: %v %v", res, err)
	}
	if _, err := ro.Call(ctx, "t.change", nil); ipc.CodeOf(err) != "not_allowed" || ran != 0 {
		t.Fatalf("a read-only token changed something: %v", err)
	}

	// a write: waits for the dialog
	tt := ui.NewTester(a.View, 900, 700)
	done := make(chan error, 1)
	go func() { _, err := rw.Call(ctx, "t.change", nil); done <- err }()
	for deadline := time.Now().Add(3 * time.Second); ; {
		if k, _ := a.frontAsk(); k != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no dialog")
		}
		time.Sleep(5 * time.Millisecond)
	}
	settle(tt)
	if !tt.HasText("改动一件事") || !tt.HasText("令牌 rw") {
		t.Errorf("dialog: %q", tt.Texts())
	}
	if err := tt.Click("批准"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err != nil || ran != 1 {
		t.Fatalf("approved write: %v ran %d", err, ran)
	}

	// with the policy set to medium the dialog is skipped
	a.saveSetting(keyApproveExternal, "medium")
	if _, err := rw.Call(ctx, "t.change", nil); err != nil || ran != 2 {
		t.Fatalf("auto-approved: %v ran %d", err, ran)
	}
	log := a.actionLog()
	if len(log) < 4 || log[len(log)-1].Verdict != "auto" || log[len(log)-1].Token != "rw" {
		t.Errorf("audit trail: %+v", log)
	}

	// switching off closes the socket
	a.saveBool(keyMCPEnabled, false)
	a.syncControl()
	if _, err := ipc.NewClient(a.controlPath(), rwTok).List(ctx); !errors.Is(err, ipc.ErrNotRunning) {
		t.Errorf("after switching off: %v", err)
	}
}

func tokensOpts(write bool) tokens.Options { return tokens.Options{Write: write} }
