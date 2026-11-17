package gui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// liveExec writes each server's output in chunks through the output callback (as the SSH executor does) and ends a
// command only when the test opens that server's gate.
type liveExec struct {
	guiExec
	mu     sync.Mutex
	chunks []string
	gates  map[string]chan struct{}
	code   int
}

func (e *liveExec) gate(id string) chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gates == nil {
		e.gates = map[string]chan struct{}{}
	}
	g := e.gates[id]
	if g == nil {
		g = make(chan struct{})
		e.gates[id] = g
	}
	return g
}

func (e *liveExec) release(id string) { close(e.gate(id)) }

func (e *liveExec) Command(ctx context.Context, id, command string) (assistant.CmdResult, error) {
	out := actions.ExecOutputFrom(ctx)
	var all strings.Builder
	for _, c := range e.chunks {
		c = strings.ReplaceAll(c, "$H", id)
		if out != nil {
			out([]byte(c))
		}
		all.WriteString(c)
	}
	select {
	case <-e.gate(id):
	case <-ctx.Done():
		return assistant.CmdResult{ExitCode: -1, Output: all.String()}, ctx.Err()
	}
	return assistant.CmdResult{ExitCode: e.code, Output: all.String()}, nil
}

// liveClock is the panel's clock in these tests: it moves only when the test says.
type liveClock struct{ t time.Time }

func (c *liveClock) now() time.Time      { return c.t }
func (c *liveClock) add(d time.Duration) { c.t = c.t.Add(d) }
func newLiveClock() *liveClock           { return &liveClock{t: time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)} }
func lastTool(p *aiPanel) *aiMsg         { return lastOf(p, aiTool) }
func lastConfirm(p *aiPanel) *aiMsg      { return lastOf(p, aiConfirm) }
func hasOutput(m *aiMsg) bool {
	return m != nil && m.live != nil && len(m.live.hosts) > 0 && m.live.hosts[0].out.String() != ""
}
func liveTexts(tt *ui.Tester) string         { return strings.Join(tt.Texts(), " | ") }
func exactText(tt *ui.Tester, s string) bool { _, ok := tt.Find(s); return ok }

func lastOf(p *aiPanel, k aiMsgKind) *aiMsg {
	for i := len(p.msgs) - 1; i >= 0; i-- {
		if p.msgs[i].kind == k {
			return p.msgs[i]
		}
	}
	return nil
}

// liveApp is aiApp with the streaming executor; the conversation is open and its clock is the test's.
func liveApp(t *testing.T, w, h int, opts ui.TesterOptions, ex *liveExec, steps ...func([]llm.Message) llm.Message) (*App, *ui.Tester, *liveClock) {
	t.Helper()
	a := fixture(t)
	m := &scriptModel{steps: steps}
	ex.guiExec = guiExec{a}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		s, err := assistant.New(ctx, assistant.Config{Scope: sc, Model: m, Executor: ex, Terminal: term})
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	tt := ui.NewTesterWith(a.View, w, h, opts)
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	clk := newLiveClock()
	a.ai.nowFn = clk.now
	return a, tt, clk
}

// A changing command: the row waits for the approval, then runs with a live title, timer and output; the card says it
// is running; at the end the row folds into one line with the time it took and the card says it ran.
func TestAIRunningCommandLive(t *testing.T) {
	ex := &liveExec{chunks: []string{"Stopping nginx…\n", "\x1b[32mStarting nginx…\x1b[0m\n"}}
	a, tt, clk := liveApp(t, 1100, 720, ui.TesterOptions{}, ex,
		call("c1", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl restart nginx", "reason": "重启 nginx"}, ""),
		say("已经重启了 nginx。"),
	)
	p := a.ai
	typeAndSend(t, tt, "重启 tokyo 的 nginx")
	pumpUntil(t, a, tt, "confirm", func() bool { return lastConfirm(p) != nil })
	settle(tt)
	if !tt.HasText("等待确认") {
		t.Errorf("the row does not say it waits: %s", liveTexts(tt))
	}
	clk.add(10 * time.Second) // waiting for the user is not running time
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "output", func() bool {
		return hasOutput(lastTool(p)) && strings.Contains(lastTool(p).live.hosts[0].out.String(), "Starting")
	})
	settle(tt)
	tool := lastTool(p)
	if !tool.open || !tool.live.autoOpen {
		t.Errorf("a command that writes output opens by itself: open=%v", tool.open)
	}
	for _, s := range []string{"正在执行", "systemctl restart nginx", "· tokyo-web-01", "正在执行…", "Starting nginx…"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q: %s", s, liveTexts(tt))
		}
	}
	if tt.HasText("\x1b[") || tt.HasText("run_command({") {
		t.Errorf("raw escape codes or the call's JSON shown: %s", liveTexts(tt))
	}
	if !exactText(tt, "0s") {
		t.Errorf("timer does not start at 0s: %s", liveTexts(tt))
	}
	clk.add(3 * time.Second)
	tt.Frame()
	if !exactText(tt, "3s") {
		t.Errorf("timer does not move: %s", liveTexts(tt))
	}
	shot(t, tt, "ai-running-live-light")
	clk.add(2 * time.Second)
	ex.release("tokyo-web-01")
	pumpUntil(t, a, tt, "done", func() bool { return !p.busy })
	settle(tt)
	if tool.open || toolPhase(tool) != "ok" {
		t.Errorf("finished row: open=%v phase=%s", tool.open, toolPhase(tool))
	}
	if !tt.HasText("执行了") || !exactText(tt, "5s") || !exactText(tt, "已执行 · 用时 5s") {
		t.Errorf("finished texts: %s", liveTexts(tt))
	}
	if tt.HasText("正在执行") || tt.HasText("已批准，正在执行") {
		t.Errorf("still says running after the end: %s", liveTexts(tt))
	}
	clk.add(10 * time.Second)
	tt.Frame()
	if !exactText(tt, "5s") || exactText(tt, "15s") {
		t.Errorf("the time did not stay at 5s: %s", liveTexts(tt))
	}
	shot(t, tt, "ai-running-done-light")

	// opened by hand: the whole output, and "收起详情" below it
	if err := tt.Click("run_command"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tool.open || !tt.HasText("Starting nginx…") || !tt.HasText("成功 · 退出码 0") {
		t.Fatalf("opened row: %s", liveTexts(tt))
	}
	out, _ := findContaining(tt, "Starting nginx…")
	fold, ok := tt.Find("收起详情")
	if !ok || fold.Y < out.Y+out.H {
		t.Errorf("收起详情 is not below the output: %+v %+v", out, fold)
	}
	a.themeMode = ThemeDark
	a.themeAnimAt = time.Time{}
	settle(tt)
	shot(t, tt, "ai-running-open-dark")
	if err := tt.Click("收起详情"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tool.open {
		t.Error("收起详情 did not close the row")
	}
}

func findContaining(tt *ui.Tester, s string) (ui.Rect, bool) {
	for _, x := range tt.Texts() {
		if strings.Contains(x, s) {
			return tt.Find(x)
		}
	}
	return ui.Rect{}, false
}

// A row the user opened or closed while it ran stays as the user left it.
func TestAIRunningManualOpenStays(t *testing.T) {
	ex := &liveExec{chunks: []string{"Nov 16 app[1]: ready\n"}}
	a, tt, _ := liveApp(t, 1100, 720, ui.TesterOptions{}, ex,
		call("c1", "run_command", map[string]any{"servers": []string{"fra-db-01"}, "command": "journalctl -u app -n 20"}, ""),
		say("日志正常。"),
	)
	p := a.ai
	typeAndSend(t, tt, "看看 app 的日志")
	pumpUntil(t, a, tt, "output", func() bool { return hasOutput(lastTool(p)) })
	settle(tt)
	tool := lastTool(p)
	if !tool.open {
		t.Fatal("did not open by itself")
	}
	for i := 0; i < 2; i++ { // close, then open again
		if err := tt.Click("run_command"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
	}
	ex.release("fra-db-01")
	pumpUntil(t, a, tt, "done", func() bool { return !p.busy })
	settle(tt)
	if !tool.open {
		t.Error("a row the user opened was folded at the end")
	}
}

// A command that fails: the card says so, the row stays open with the exit code.
func TestAIRunningFailure(t *testing.T) {
	ex := &liveExec{chunks: []string{"Job for nginx.service failed.\n"}, code: 1}
	a, tt, clk := liveApp(t, 1100, 720, ui.TesterOptions{}, ex,
		call("c1", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl restart nginx", "reason": "重启 nginx"}, ""),
		say("重启失败了。"),
	)
	p := a.ai
	typeAndSend(t, tt, "重启 nginx")
	pumpUntil(t, a, tt, "confirm", func() bool { return lastConfirm(p) != nil })
	settle(tt)
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "output", func() bool { return hasOutput(lastTool(p)) })
	clk.add(2 * time.Second)
	ex.release("tokyo-web-01")
	pumpUntil(t, a, tt, "done", func() bool { return !p.busy })
	settle(tt)
	tool, card := lastTool(p), lastConfirm(p)
	if toolPhase(tool) != "failed" || !tool.open || card.state != "runfail" {
		t.Errorf("phase %s open %v card %q", toolPhase(tool), tool.open, card.state)
	}
	for _, s := range []string{"执行失败 · 用时 2s", "失败 · 退出码 1", "失败"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q: %s", s, liveTexts(tt))
		}
	}
	shot(t, tt, "ai-running-failed-light")
}

// Stop while a command runs: the row and the card say it was stopped, and the command's context is cancelled.
func TestAIRunningStop(t *testing.T) {
	ex := &liveExec{chunks: []string{"Downloading…\n"}}
	a, tt, clk := liveApp(t, 1100, 720, ui.TesterOptions{}, ex,
		call("c1", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "apt-get upgrade -y", "reason": "升级"}, ""),
		say("不会走到这里。"),
	)
	p := a.ai
	typeAndSend(t, tt, "升级软件包")
	pumpUntil(t, a, tt, "confirm", func() bool { return lastConfirm(p) != nil })
	settle(tt)
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "output", func() bool { return hasOutput(lastTool(p)) })
	clk.add(4 * time.Second)
	if err := tt.Click("停止"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "turn end", func() bool { return !p.busy })
	settle(tt)
	tool, card := lastTool(p), lastConfirm(p)
	if tool.state != "stopped" || card.state != "stopped" {
		t.Errorf("tool %q card %q", tool.state, card.state)
	}
	if tt.HasText("正在执行") {
		t.Errorf("still running after stop: %s", liveTexts(tt))
	}
	if !exactText(tt, "4s") {
		t.Errorf("the stopped row does not keep its time: %s", liveTexts(tt))
	}
	shot(t, tt, "ai-running-stopped-light")
}

// Several servers: "n/3 台完成", one tab per server, and it all fits a narrow window at the largest text size.
func TestAIRunningMultiHost(t *testing.T) {
	cases := []struct {
		name  string
		w     int
		scale float32
		dark  bool
	}{
		{"wide", 1100, 1, false},
		{"narrow-1.3-dark", minWindowFor(1.3), 1.3, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := &liveExec{chunks: []string{" 10:00:01 up 41 days on $H\n", "load average: 0.10, 0.20, 0.30\n"}}
			servers := []string{"tokyo-web-01", "fra-db-01", "hk-cn2-gia"}
			a, tt, _ := liveApp(t, tc.w, 760, testTextScaleOpts(tc.scale), ex,
				call("c1", "run_command", map[string]any{"servers": servers, "command": "uptime"}, ""),
				say("三台都正常。"),
			)
			if tc.dark {
				a.themeMode = ThemeDark
				a.themeAnimAt = time.Time{}
			}
			p := a.ai
			typeAndSend(t, tt, "看看三台的负载")
			pumpUntil(t, a, tt, "three outputs", func() bool {
				m := lastTool(p)
				if m == nil || m.live == nil || len(m.live.hosts) != 3 {
					return false
				}
				for _, h := range m.live.hosts {
					if h.out.String() == "" {
						return false
					}
				}
				return true
			})
			settle(tt)
			if !exactText(tt, "0/3 台完成") {
				t.Errorf("no progress: %s", liveTexts(tt))
			}
			ex.release("tokyo-web-01")
			pumpUntil(t, a, tt, "one done", func() bool { d, _ := p.toolCount(lastTool(p)); return d == 1 })
			settle(tt)
			if !exactText(tt, "1/3 台完成") || !tt.HasText("3 台") {
				t.Errorf("progress after one: %s", liveTexts(tt))
			}
			for _, s := range servers {
				if _, ok := tt.Find(s); !ok {
					t.Errorf("no tab for %s: %s", s, liveTexts(tt))
				}
			}
			if err := tt.Click("查看 hk-cn2-gia 的输出"); err != nil {
				t.Fatal(err)
			}
			settle(tt)
			if !tt.HasText("on hk-cn2-gia") {
				t.Errorf("the picked server's output is not shown: %s", liveTexts(tt))
			}
			for _, s := range []string{"1/3 台完成", "0s"} {
				if r, ok := tt.Find(s); !ok || r.X < 0 || r.X+r.W > float32(tc.w)+0.5 {
					t.Errorf("%q outside the window (w=%d): %+v %v", s, tc.w, r, ok)
				}
			}
			shot(t, tt, fmt.Sprintf("ai-running-multi-%s", tc.name))
			ex.release("fra-db-01")
			ex.release("hk-cn2-gia")
			pumpUntil(t, a, tt, "done", func() bool { return !p.busy })
			settle(tt)
			if !exactText(tt, "3/3 台完成") || toolPhase(lastTool(p)) != "ok" {
				t.Errorf("end: %s", liveTexts(tt))
			}
		})
	}
}

// With less motion asked for, the running mark is still (no spinner) and the timer still counts.
func TestAIRunningReduceMotion(t *testing.T) {
	ex := &liveExec{chunks: []string{"x\n"}}
	a, tt, clk := liveApp(t, 1100, 720, testTextScaleOpts(1), ex,
		call("c1", "run_command", map[string]any{"servers": []string{"fra-db-01"}, "command": "df -h"}, ""),
		say("好。"),
	)
	p := a.ai
	typeAndSend(t, tt, "磁盘")
	pumpUntil(t, a, tt, "output", func() bool { return hasOutput(lastTool(p)) })
	clk.add(7 * time.Second)
	settle(tt)
	if !exactText(tt, "7s") {
		t.Errorf("timer: %s", liveTexts(tt))
	}
	shot(t, tt, "ai-running-reduced-light")
	ex.release("fra-db-01")
	pumpUntil(t, a, tt, "done", func() bool { return !p.busy })
}

// The output buffer keeps the head and the tail of a long output.
func TestLiveBufKeepsHeadAndTail(t *testing.T) {
	var b liveBuf
	b.write("HEAD\n")
	for i := 0; i < 4000; i++ {
		b.write(fmt.Sprintf("line %05d 中文\n", i))
	}
	s := b.String()
	if len(s) > liveHeadMax+liveTailMax+200 || !strings.HasPrefix(s, "HEAD\n") || !strings.HasSuffix(s, "line 03999 中文\n") || !strings.Contains(s, "中间省略") {
		t.Errorf("kept %d bytes: head %q tail %q", len(s), s[:20], s[len(s)-20:])
	}
}
