package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// scriptModel is a model that answers from a script: each step looks at the conversation and replies.
type scriptModel struct {
	mu    sync.Mutex
	steps []func(msgs []llm.Message) llm.Message
	i     int
	seen  [][]llm.Message
}

func (m *scriptModel) Stream(ctx context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seen = append(m.seen, append([]llm.Message(nil), msgs...))
	if m.i >= len(m.steps) {
		return llm.Message{Role: "assistant", Content: "（没有更多脚本）"}, nil
	}
	msg := m.steps[m.i](msgs)
	m.i++
	if msg.Content != "" {
		onDelta(llm.Delta{Content: msg.Content})
	}
	return msg, nil
}

func say(text string) func([]llm.Message) llm.Message {
	return func([]llm.Message) llm.Message { return llm.Message{Role: "assistant", Content: text} }
}

func call(id, name string, args any, text string) func([]llm.Message) llm.Message {
	return func([]llm.Message) llm.Message {
		b, _ := json.Marshal(args)
		tc := llm.ToolCall{ID: id, Type: "function"}
		tc.Function.Name, tc.Function.Arguments = name, string(b)
		return llm.Message{Role: "assistant", Content: text, ToolCalls: []llm.ToolCall{tc}}
	}
}

// fakeExec reads the fixture's servers but never opens a connection.
type fakeExec struct {
	guiExec
	mu   sync.Mutex
	ran  []string
	out  string
	code int
}

func (f *fakeExec) Command(ctx context.Context, id, command string) (assistant.CmdResult, error) {
	f.mu.Lock()
	f.ran = append(f.ran, id+": "+command)
	f.mu.Unlock()
	return assistant.CmdResult{ExitCode: f.code, Output: f.out}, nil
}

func (f *fakeExec) Status(ctx context.Context, id string) (any, error) {
	return map[string]any{"cpu_percent": 71, "load": []float64{2.91, 2.5, 2.1}, "note": "connected from 127.0.0.1"}, nil
}

func (f *fakeExec) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ran...)
}

// aiApp wires a fixture app to a scripted model.
func aiApp(t *testing.T, steps ...func([]llm.Message) llm.Message) (*App, *scriptModel, *fakeExec) {
	t.Helper()
	a := fixture(t)
	m := &scriptModel{steps: steps}
	ex := &fakeExec{guiExec: guiExec{a}, out: "ok 127.0.0.1"}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		s, err := assistant.New(ctx, assistant.Config{Scope: sc, Model: m, Executor: ex, Terminal: term})
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	return a, m, ex
}

// pumpUntil runs queued main-thread updates until cond holds.
func pumpUntil(t *testing.T, a *App, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	ch := updates[a]
	deadline := time.After(10 * time.Second)
	for !cond() {
		select {
		case fn := <-ch:
			fn()
			tt.Frame()
		case <-time.After(20 * time.Millisecond):
			tt.Frame()
		case <-deadline:
			t.Fatalf("timed out waiting for %s; texts: %q", what, tt.Texts())
		}
	}
}

func typeAndSend(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	tt.Frame()
	tt.Type(text)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
}

func TestAssistantGlobalFlowMediumConfirm(t *testing.T) {
	a, model, ex := aiApp(t,
		call("c1", "get_status", map[string]any{"servers": []string{"tokyo-web-01"}}, "我先看一下状态。"),
		call("c2", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl restart nginx", "reason": "重启 nginx"}, ""),
		say("已经重启了 nginx。"),
	)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	for _, s := range []string{"全部服务器", "deepseek-chat · 已脱敏", "哪些服务器现在需要关注？"} { // the model chip says it is redacted
		if !tt.HasText(s) {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
	shot(t, tt, "ai-global-empty-light")

	typeAndSend(t, tt, "tokyo 的 nginx 有点问题，帮我处理")
	if a.ai.input != "" && len(a.ai.msgs) == 0 {
		t.Fatalf("enter did not send; input %q", a.ai.input)
	}
	pumpUntil(t, a, tt, "confirm", func() bool {
		m := a.ai.last()
		return m != nil && m.kind == aiConfirm
	})
	settle(tt)
	conf := a.ai.last()
	if conf.level.String() != "medium" || conf.command != "systemctl restart nginx" || len(conf.targets) != 1 || conf.targets[0] != "tokyo-web-01" {
		t.Fatalf("confirm %+v", conf)
	}
	if !tt.HasText("systemctl restart nginx") || !tt.HasText("中风险 · 重启 nginx") {
		t.Errorf("confirm card text missing: %q", tt.Texts())
	}
	if !tt.HasText("只读 · 自动") {
		t.Errorf("read-only tool should be tagged: %q", tt.Texts())
	}
	if len(ex.commands()) != 0 {
		t.Fatalf("command ran before approval: %v", ex.commands())
	}
	shot(t, tt, "ai-confirm-medium-light")
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	settle(tt)
	if got := ex.commands(); len(got) != 1 || got[0] != "tokyo-web-01: systemctl restart nginx" {
		t.Fatalf("executed %v", got)
	}
	if !tt.HasText("已经重启了 nginx。") {
		t.Errorf("final answer missing: %q", tt.Texts())
	}
	// The model never saw the real IP.
	for _, msgs := range model.seen {
		for _, m := range msgs {
			if strings.Contains(m.Content, "127.0.0.1") {
				t.Fatalf("real IP reached the model: %q", m.Content)
			}
		}
	}
	if a.ai.redacted == 0 || !tt.HasText(fmt.Sprintf("发送前替换了 %d 处", a.ai.redacted)) {
		t.Errorf("redaction notice missing (n=%d): %q", a.ai.redacted, tt.Texts())
	}
	if err := tt.Click("查看实际发送内容"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("收起") || !a.ai.showRaw {
		t.Fatalf("raw view not open")
	}
	// The "收起" link closes the view where reading it ends: below the raw text, not on the line above it.
	if tt.HasText("查看实际发送内容") {
		t.Errorf("the open link stays on the line above the open view: %q", tt.Texts())
	}
	raw := ""
	for _, s := range tt.Texts() {
		if strings.Contains(s, "占位符与真实值的对应只保存在本机") {
			raw = s
		}
	}
	rawBox, ok1 := tt.Find(raw)
	closeBox, ok2 := tt.Find("收起")
	if !ok1 || !ok2 || closeBox.Y < rawBox.Y+rawBox.H {
		t.Fatalf("收起 is not below the raw view: raw %+v (%v) close %+v (%v)", rawBox, ok1, closeBox, ok2)
	}
	shot(t, tt, "ai-done-raw-light")
	a.themeMode = ThemeDark
	a.themeAnimAt = time.Time{}
	settle(tt)
	shot(t, tt, "ai-done-raw-dark")
	err := tt.Click("收起")
	for i := 0; err != nil && i < 6; i++ { // a long raw view puts it below the fold: scroll the conversation
		tt.Wheel(rawBox.X+20, 300, 0, 400)
		settle(tt)
		err = tt.Click("收起")
	}
	if err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.ai.showRaw || !tt.HasText("查看实际发送内容") {
		t.Fatalf("收起 did not close the raw view")
	}
}

func TestAssistantHighRiskNeedsSecondConfirmAndDeny(t *testing.T) {
	a, _, ex := aiApp(t,
		call("c1", "run_command", map[string]any{"servers": []string{"fra-db-01"}, "command": "reboot", "reason": "重启服务器"}, ""),
		say("好的。"),
		call("c3", "run_command", map[string]any{"servers": []string{"fra-db-01"}, "command": "reboot", "reason": "重启服务器"}, ""),
		say("已重启。"),
	)
	a.askServer("fra-db-01")
	tt := ui.NewTester(a.View, 1100, 720)
	pumpUntil(t, a, tt, "session", func() bool { return a.ai.sess != nil })
	settle(tt)
	// The scope is in the header's chip and the composer's placeholder (the hint line above the input is gone).
	if !tt.HasText("仅 fra-db-01") || a.ai.placeholder() != "问关于 fra-db-01 的问题" {
		t.Errorf("single scope hints missing: %q (placeholder %q)", tt.Texts(), a.ai.placeholder())
	}
	shot(t, tt, "ai-single-empty")
	a.ai.send("重启一下")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	c1 := a.ai.last()
	if !c1.double || c1.level.String() != "high" {
		t.Fatalf("expected high-risk double confirm: %+v", c1)
	}
	// First click only asks again.
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if c1.state != "second" || !tt.HasText("确认执行") || len(ex.commands()) != 0 {
		t.Fatalf("state %q cmds %v texts %q", c1.state, ex.commands(), tt.Texts())
	}
	shot(t, tt, "ai-confirm-high-second")
	// Cancel at the second step denies.
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "turn end", func() bool { return !a.ai.busy })
	if c1.state != "denied" || len(ex.commands()) != 0 {
		t.Fatalf("deny failed: %q %v", c1.state, ex.commands())
	}
	// Second round: approve through both steps.
	a.ai.send("还是重启吧")
	pumpUntil(t, a, tt, "confirm 2", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm && m != c1 })
	settle(tt)
	tt.Click("执行")
	settle(tt)
	if err := tt.Click("确认执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "turn end 2", func() bool { return !a.ai.busy })
	if got := ex.commands(); len(got) != 1 || got[0] != "fra-db-01: reboot" {
		t.Fatalf("executed %v", got)
	}
}

func TestAssistantNarrowOverlayAndEsc(t *testing.T) {
	a, _, _ := aiApp(t)
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeSelection, IDs: []string{"tokyo-web-01", "fra-db-01"}})
	tt := ui.NewTester(a.View, 400, 720)
	pumpUntil(t, a, tt, "session", func() bool { return a.ai.sess != nil })
	settle(tt)
	if !tt.HasText("选中 2 台") || !tt.HasText("tokyo-web-01") {
		t.Errorf("selection scope missing: %q", tt.Texts())
	}
	shot(t, tt, "ai-selection-narrow")
	if err := tt.Click("返回"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.ai != nil {
		t.Fatal("back should close the assistant")
	}
	a.askServer("tokyo-web-01")
	tt.SetSize(1100, 720)
	settle(tt)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.ai != nil {
		t.Fatal("Esc should close the docked assistant")
	}
}

func TestAssistantNoModelConfigured(t *testing.T) {
	a := fixture(t) // no provider in the store, default session factory
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	tt := ui.NewTester(a.View, 1100, 720)
	pumpUntil(t, a, tt, "setup error", func() bool { return a.ai.setupErr != "" })
	settle(tt)
	if !tt.HasText("还没有配置模型") || !tt.HasText("去设置模型") {
		t.Errorf("no-model state missing: %q", tt.Texts())
	}
	shot(t, tt, "ai-no-model")
}

type fakeConn struct {
	mu   sync.Mutex
	in   []byte
	done chan struct{}
}

func (f *fakeConn) Read(p []byte) (int, error) { <-f.done; return 0, fmt.Errorf("EOF") }
func (f *fakeConn) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.in = append(f.in, p...)
	return len(p), nil
}
func (f *fakeConn) Close() error { close(f.done); return nil }
func (f *fakeConn) typed() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.in)
}

func TestAssistantInTerminalTypesWithoutEnter(t *testing.T) {
	a, _, ex := aiApp(t,
		call("c1", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl restart nginx", "reason": "重启 nginx"}, ""),
		say("已经把命令交给你了。"),
	)
	conn := &fakeConn{done: make(chan struct{})}
	term, err := terminal.New(terminal.Options{Conn: conn, Font: terminal.Font{Family: fontMono, Size: 13}})
	if err != nil {
		t.Skipf("terminal library not available: %v", err)
	}
	t.Cleanup(func() { term.Close() })
	tw := &TermWindow{app: a}
	tw.tabs = []*termTab{{id: 1, serverID: "tokyo-web-01", title: "tokyo-web-01", term: term}}
	tt := ui.NewTester(tw.view, 900, 520)
	settle(tt)
	if err := tt.Click("助手"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tw.aiOpen || tw.tabs[0].ai == nil {
		t.Fatal("assistant panel not opened")
	}
	p := tw.tabs[0].ai
	pumpUntil(t, a, tt, "session", func() bool { return p.sess != nil })
	settle(tt)
	if !tt.HasText("仅 tokyo-web-01") {
		t.Errorf("scope chip missing: %q", tt.Texts())
	}
	shot(t, tt, "ai-terminal-empty")
	p.send("看一下 nginx 日志")
	pumpUntil(t, a, tt, "confirm", func() bool { m := p.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	if !tt.HasText("输入到终端") || !tt.HasText("直接执行") {
		t.Fatalf("terminal confirm buttons missing: %q", tt.Texts())
	}
	shot(t, tt, "ai-terminal-confirm")
	if err := tt.Click("输入到终端"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "turn end", func() bool { return !p.busy })
	settle(tt)
	if got := conn.typed(); got != "systemctl restart nginx" {
		t.Fatalf("typed %q (must have no Enter)", got)
	}
	if len(ex.commands()) != 0 {
		t.Fatalf("nothing should run on the server: %v", ex.commands())
	}
	if !tt.HasText("已输入到终端，检查后按回车执行") {
		t.Errorf("typed state missing: %q", tt.Texts())
	}
	shot(t, tt, "ai-terminal-typed")
	// A narrow terminal window lets the assistant cover the terminal.
	tt.SetSize(480, 520)
	settle(tt)
	shot(t, tt, "ai-terminal-narrow")
}

// A confirmation that waits for the user survives going to another assistant and back: the card is still there,
// the status bar points at it, and answering it runs the command.
func TestAssistantPendingConfirmSurvivesSwitchingAssistants(t *testing.T) {
	a, _, ex := aiApp(t,
		call("c2", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl restart nginx", "reason": "重启 nginx"}, ""),
		say("已经重启了 nginx。"),
	)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	typeAndSend(t, tt, "重启 nginx")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	global := a.ai

	a.askServer("fra-db-01") // the user goes to another assistant
	tt.Frame()
	if a.ai == global || a.ai.scope.Kind != assistant.ScopeServer {
		t.Fatalf("the other assistant did not open")
	}
	if global.last().state != "" {
		t.Fatalf("the waiting confirmation was answered by leaving: %q", global.last().state)
	}
	settle(tt)
	if err := tt.Click("AI助手"); err != nil { // the status bar button lists the open conversations
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText(global.label + " · 等你确认") {
		t.Fatalf("the waiting assistant is not listed as waiting: %q", tt.Texts())
	}
	if err := tt.Click(global.label + " · 等你确认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.ai != global {
		t.Fatalf("the waiting assistant did not come back")
	}
	if len(ex.commands()) != 0 {
		t.Fatalf("command ran without approval: %v", ex.commands())
	}
	settle(tt)
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	if got := ex.commands(); len(got) != 1 || got[0] != "tokyo-web-01: systemctl restart nginx" {
		t.Fatalf("executed %v", got)
	}
}
