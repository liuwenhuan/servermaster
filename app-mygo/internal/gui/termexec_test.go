package gui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

// shellConn is the far end of a terminal: a wrapped command typed into it is answered like a shell would answer, after
// `hold` is released (nil: at once).
type shellConn struct {
	out    chan []byte
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	typed  []string
	hold   chan struct{}
	output string
	code   int
}

var gnonce = regexp.MustCompile(`BEG_([0-9a-f]{16})`)

func newShellConn() *shellConn {
	return &shellConn{out: make(chan []byte, 64), done: make(chan struct{})}
}

func (s *shellConn) Read(p []byte) (int, error) {
	select {
	case b := <-s.out:
		return copy(p, b), nil
	case <-s.done:
		return 0, fmt.Errorf("EOF")
	}
}

func (s *shellConn) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.typed = append(s.typed, string(p))
	hold, output, code := s.hold, s.output, s.code
	s.mu.Unlock()
	if x := gnonce.FindStringSubmatch(string(p)); x != nil {
		n := x[1]
		go func() {
			s.out <- []byte(strings.TrimSuffix(string(p), "\r") + "\r\n")
			s.out <- []byte("__VPSM_BEG_" + n + "\r\n")
			if hold != nil {
				select {
				case <-hold:
				case <-s.done:
					return
				}
			}
			s.out <- []byte(strings.ReplaceAll(output, "\n", "\r\n") + "\r\n__VPSM_END_" + n + "_" + fmt.Sprint(code) + "__\r\ndeploy@tokyo:~$ ")
		}()
	}
	return len(p), nil
}

func (s *shellConn) Close() error { s.once.Do(func() { close(s.done) }); return nil }

func (s *shellConn) typedLines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.typed...)
}

type termExecEnv struct {
	a    *App
	tw   *TermWindow
	tab  *termTab
	conn *shellConn
	tt   *ui.Tester
	p    *aiPanel
}

// termExecSetup opens a terminal tab on tokyo-web-01 whose far end is a shellConn, with the assistant wired as in the app
// (the registry's terminal actions, the tee between the widget and the shell).
func termExecSetup(t *testing.T, w int, zoom float32, steps ...func([]llm.Message) llm.Message) *termExecEnv {
	t.Helper()
	a := fixture(t)
	m := &scriptModel{steps: steps}
	conn := newShellConn()
	tw := &TermWindow{app: a}
	tab := &termTab{id: 1, serverID: "tokyo-web-01", title: "tokyo-web-01"}
	mgr := termexec.NewManager(tabPane{tab}, termexec.Options{OnChange: func() { tw.update(func() {}) }})
	term, err := terminal.New(terminal.Options{Conn: &teeConn{rwc: conn, m: mgr}, Font: terminal.Font{Family: fontMono, Size: 13}})
	if err != nil {
		t.Skipf("terminal library not available: %v", err)
	}
	tab.setTerm(term)
	tab.setExec(mgr)
	termIndexAdd(a, tab)
	t.Cleanup(func() { term.Close(); termIndexDel(a, tab) })
	tw.tabs = []*termTab{tab}
	a.terms = tw
	a.newSession = func(ctx context.Context, sc assistant.Scope, tm assistant.Terminal) (aiSession, aiInfo, error) {
		cfg := assistant.Config{Scope: sc, Model: m, Executor: guiExec{a}, Terminal: tm, Actions: a.actionRegistry(),
			ActionAuto: func(r actions.Request) bool { return false }}
		wireTerm(&cfg, tm)
		s, err := assistant.New(ctx, cfg)
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	tt := ui.NewTesterWith(tw.view, w, 620, testTextScaleOpts(zoom))
	settle(tt)
	if err := tt.Click("助手"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	p := tab.ai
	if p == nil {
		t.Fatal("assistant panel not opened")
	}
	pumpUntil(t, a, tt, "session", func() bool { return p.sess != nil })
	settle(tt)
	return &termExecEnv{a: a, tw: tw, tab: tab, conn: conn, tt: tt, p: p}
}

func (e *termExecEnv) card() *termRunCard {
	for i := len(e.p.msgs) - 1; i >= 0; i-- {
		if m := e.p.msgs[i]; m.kind == aiTermRun {
			return m.trc
		}
	}
	return nil
}

func TestTermExecCardStripAndFinish(t *testing.T) {
	for _, tc := range []struct {
		name string
		w    int
		zoom float32
	}{{"wide", 1100, 1}, {"zoom13", 1100, 1.3}, {"narrow", 640, 1.3}} {
		strip := tc.name != "narrow" // below 560 wide the assistant covers the terminal: the card carries the same information
		t.Run(tc.name, func(t *testing.T) {
			e := termExecSetup(t, tc.w, tc.zoom,
				call("c1", "terminal", map[string]any{"op": "run", "command": "uptime"}, ""),
				say("负载很低。"))
			hold := make(chan struct{})
			e.conn.mu.Lock()
			e.conn.hold, e.conn.output = hold, " 10:00:01 up 3 days, load average: 0.01\nsecond line"
			e.conn.mu.Unlock()
			e.p.send("看下负载")
			pumpUntil(t, e.a, e.tt, "running card", func() bool { c := e.card(); return c != nil && c.State == "running" })
			// the begin marker must have come: the strip and the card say it is running
			if strip {
				pumpUntil(t, e.a, e.tt, "strip", func() bool { return e.tt.HasText("助手正在执行：uptime") })
			}
			settle(e.tt)
			if e.tab.assistantRunning() == nil {
				t.Fatal("the tab does not know the assistant is running")
			}
			for _, s := range []string{"运行中", "在终端中查看", "中断"} {
				if !e.tt.HasText(s) {
					t.Errorf("missing %q in %q", s, e.tt.Texts())
				}
			}
			e.checkInside(t, tc.w, "在终端中查看")
			if strip {
				e.checkInside(t, tc.w, "助手正在执行：uptime")
			}
			shot(t, e.tt, "termexec-running-"+tc.name)
			close(hold)
			pumpUntil(t, e.a, e.tt, "done card", func() bool { c := e.card(); return c != nil && c.State == "done" })
			pumpUntil(t, e.a, e.tt, "turn done", func() bool { return !e.p.busy })
			settle(e.tt)
			if !e.tt.HasText("已结束 · 退出码 0") || !e.tt.HasText("up 3 days") || !e.tt.HasText("second line") {
				t.Errorf("finished card: %q", e.tt.Texts())
			}
			if e.tt.HasText("助手正在执行：") {
				t.Error("the strip stays after the command ended")
			}
			if e.tab.assistantRunning() != nil {
				t.Error("still running")
			}
			e.checkInside(t, tc.w, "已结束 · 退出码 0", "在终端中查看")
			shot(t, e.tt, "termexec-done-"+tc.name)
			// what was typed: one wrapped line, with Enter, naming the command; nothing else
			lines := e.conn.typedLines()
			if len(lines) != 1 || !strings.Contains(lines[0], "{ uptime; }") || !strings.HasSuffix(lines[0], "\r") {
				t.Fatalf("typed %q", lines)
			}
		})
	}
}

// checkInside fails when a text is cut off by the window.
func (e *termExecEnv) checkInside(t *testing.T, w int, texts ...string) {
	t.Helper()
	for _, s := range texts {
		r, ok := e.tt.Find(s)
		if !ok {
			t.Errorf("%q not found", s)
			continue
		}
		if r.X < 0 || r.X+r.W > float32(w)+0.5 {
			t.Errorf("%q at x=%v w=%v is outside the %d wide window", s, r.X, r.W, w)
		}
	}
}

func TestTermExecInterruptButton(t *testing.T) {
	e := termExecSetup(t, 1100, 1,
		call("c1", "terminal", map[string]any{"op": "run", "command": "ping -c 100 x", "timeout": 1}, ""),
		say("它还在跑。"))
	e.conn.mu.Lock()
	e.conn.hold, e.conn.output = make(chan struct{}), "64 bytes from x"
	e.conn.mu.Unlock()
	e.p.send("ping 一下")
	pumpUntil(t, e.a, e.tt, "timeout card", func() bool { c := e.card(); return c != nil && c.State == "timeout" })
	pumpUntil(t, e.a, e.tt, "turn done", func() bool { return !e.p.busy })
	settle(e.tt)
	if !e.tt.HasText("超时 · 仍在运行") || e.tab.assistantRunning() == nil {
		t.Fatalf("a timed out command must stay marked as running: %q", e.tt.Texts())
	}
	shot(t, e.tt, "termexec-timeout")
	// the strip's button presses Ctrl+C
	if err := e.tt.Click("中断"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, e.a, e.tt, "Ctrl+C typed", func() bool {
		for _, l := range e.conn.typedLines() {
			if l == "\x03" {
				return true
			}
		}
		return false
	})
}

func TestTermRunCardStates(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, zoom := range []float32{1, 1.3} {
			a := fixture(t)
			if dark {
				a.themeMode = ThemeDark
			}
			p := &aiPanel{app: a, update: func(fn func()) { fn() }, follow: true}
			for i, st := range []string{"running", "done", "failed", "timeout", "interrupted", "closed", "not_started"} {
				e := actions.TermRunEvent{RunID: fmt.Sprint("r", i), Server: "tokyo-web-01", Command: "tar czf /backup/site-2026-11-15.tar.gz /var/www && echo finished", State: st,
					ExitCode: map[string]int{"failed": 137}[st], HasExit: st == "done" || st == "failed", Signal: map[string]string{"failed": "SIGKILL"}[st],
					Preview: "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nthe last line", Elapsed: 75 * time.Second}
				p.onTermRun(e, 1)
			}
			if len(p.msgs) != 7 {
				t.Fatalf("%d cards", len(p.msgs))
			}
			tt := ui.NewTesterWith(func(c *ui.Context) {
				tk := a.tokens()
				a.setUITheme(c, tk)
				ui.Column(c).Fill().Background(tk.Win).Padding(12).Gap(8).Children(func() {
					for _, m := range p.msgs {
						a.termRunLine(c, tk, p, m)
					}
				})
			}, 360, 1500, testTextScaleOpts(zoom))
			settle(tt)
			if !strings.Contains(strings.Join(tt.Texts(), "\n"), "the last line") {
				t.Errorf("dark=%v zoom=%v: no output preview", dark, zoom)
			}
			for _, s := range []string{"运行中", "已结束 · 退出码 0", "已结束 · 退出码 137（SIGKILL）", "超时 · 仍在运行", "已中断", "终端已关闭", "未开始"} {
				r, ok := tt.Find(s)
				if !ok {
					t.Errorf("dark=%v zoom=%v: %q missing in %q", dark, zoom, s, tt.Texts())
					continue
				}
				if r.X < 0 || r.X+r.W > 360.5 {
					t.Errorf("dark=%v zoom=%v: %q overflows (x=%v w=%v)", dark, zoom, s, r.X, r.W)
				}
			}
			shot(t, tt, fmt.Sprintf("termexec-cards-%s-%v", map[bool]string{false: "light", true: "dark"}[dark], zoom))
		}
	}
}

func TestTermRunCardSurvivesSaveAndReload(t *testing.T) {
	a := fixture(t)
	p := &aiPanel{app: a, update: func(fn func()) { fn() }}
	p.onTermRun(actions.TermRunEvent{RunID: "r1", Server: "s", Command: "sleep 100", State: "running", Preview: "x"}, 3)
	p.onTermRun(actions.TermRunEvent{RunID: "r2", Server: "s", Command: "ls", State: "done", HasExit: true, Preview: "a"}, 3)
	// an update of the same run changes the same card
	p.onTermRun(actions.TermRunEvent{RunID: "r2", Server: "s", Command: "ls", State: "done", HasExit: true, Preview: "a\nb"}, 3)
	if len(p.msgs) != 2 {
		t.Fatalf("%d messages", len(p.msgs))
	}
	var back []*aiMsg
	for _, m := range p.msgs {
		back = append(back, fromRec(toRec(m)))
	}
	if back[0].trc.State != "interrupted" || back[1].trc.State != "done" || back[1].trc.Preview != "a\nb" || back[0].trc.interupt != nil {
		t.Fatalf("%+v %+v", back[0].trc, back[1].trc)
	}
}

func TestTermServiceListsOpenTerminals(t *testing.T) {
	a := fixture(t)
	svc := termService{a}
	if len(svc.Terminals()) != 0 {
		t.Fatal("terminals before any is open")
	}
	tab := &termTab{id: 7, serverID: "tokyo-web-01", title: "t"}
	termIndexAdd(a, tab)
	defer termIndexDel(a, tab)
	if len(svc.Terminals()) != 0 {
		t.Fatal("a terminal that is still connecting is offered")
	}
	m := termexec.NewManager(tabPane{tab}, termexec.Options{})
	tab.setExec(m)
	got := svc.Terminals()
	if len(got) != 1 || got[0].ID != "t7" || got[0].Server != "tokyo-web-01" {
		t.Fatalf("%+v", got)
	}
	if mm, _, ok := svc.Terminal("t7"); !ok || mm != m {
		t.Fatal("lookup")
	}
	if _, _, ok := svc.Terminal("t8"); ok {
		t.Fatal("found a terminal that is not there")
	}
	// the registry the app builds knows the service: terminal.list sees it
	res, err := a.actionRegistry().Call(context.Background(), actions.Caller{Source: "test"}, "terminal.list", nil)
	if err != nil || !strings.Contains(fmt.Sprint(res.Data), "t7") {
		t.Fatalf("%v %v", res, err)
	}
}
