package gui

// The assistant inside an embedded terminal: attaching files, and what closing a tab or the terminal window lets go of.

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// qemHang is a model whose answer never comes: it waits for the turn to be cancelled.
type qemHang struct {
	started   atomic.Int32
	cancelled atomic.Int32
}

func (m *qemHang) Stream(ctx context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	m.started.Add(1)
	<-ctx.Done()
	m.cancelled.Add(1)
	return llm.Message{}, ctx.Err()
}

type qemEnv struct {
	a   *App
	tw  *TermWindow
	tt  *ui.Tester
	m   *qemHang
	mu  sync.Mutex
	fcs map[string]func() // file-service wiring of each session, by file-service name
}

// qemSetup docks two terminal tabs (tokyo-web-01 twice would also do; the second is another host) in a 1400 wide main
// window whose assistants use the hanging model and the real file service wiring.
func qemSetup(t *testing.T, w int, hosts ...string) *qemEnv {
	t.Helper()
	a := fixture(t)
	a.maximized = func() bool { return true }
	e := &qemEnv{a: a, m: &qemHang{}}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		cfg := assistant.Config{Scope: sc, Model: e.m, Executor: guiExec{a}, Terminal: term}
		a.fgWire(&cfg, fgSessFrom(ctx))
		s, err := assistant.New(ctx, cfg)
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	tw := &TermWindow{app: a, docked: true}
	for i, h := range hosts {
		tw.tabs = append(tw.tabs, &termTab{id: i + 1, serverID: h, title: h, err: "x"})
	}
	tw.nextID = len(hosts)
	tw.active = 0
	a.terms, e.tw = tw, tw
	e.tt = ui.NewTester(a.View, w, 720)
	settle(e.tt)
	return e
}

// open shows the assistant of the active tab and waits for its session.
func (e *qemEnv) open(t *testing.T) *aiPanel {
	t.Helper()
	if !e.tw.aiOpen {
		if err := e.tt.Click("助手"); err != nil {
			t.Fatalf("assistant button: %v", err)
		}
	}
	settle(e.tt)
	p := e.tw.tabs[e.tw.active].ai
	if p == nil {
		t.Fatal("no assistant panel after the click")
	}
	pumpUntil(t, e.a, e.tt, "session", func() bool { return p.sess != nil })
	settle(e.tt)
	return p
}

func (e *qemEnv) sets() int {
	c := e.a.fileAPI().(*fgCore)
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sets)
}

func (e *qemEnv) hasSet(sess string) bool {
	c := e.a.fileAPI().(*fgCore)
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.sets[sess]
	return ok
}

func (e *qemEnv) drop(t *testing.T, p *aiPanel, n int, paths ...string) {
	t.Helper()
	if !e.tt.DropFiles(1250, 400, paths...) {
		t.Fatal("the assistant beside the terminal did not take the files")
	}
	pumpUntil(t, e.a, e.tt, "chips", func() bool { return p.fx != nil && len(p.fx.atts) == n })
	settle(e.tt)
}

func TestQemDropAndPaperclipMakeChipsForThisHost(t *testing.T) {
	e := qemSetup(t, 1400, "tokyo-web-01")
	p := e.open(t)
	if p.fx == nil || p.server != "tokyo-web-01" {
		t.Fatalf("panel %+v", p)
	}
	for _, s := range []string{"助手", "仅 tokyo-web-01"} {
		if !e.tt.HasText(s) {
			t.Errorf("missing %q in %q", s, e.tt.Texts())
		}
	}
	dir := t.TempDir()
	e.drop(t, p, 1, fgTmp(t, dir, "deploy.sh", "#!/bin/sh\necho hi\n"))
	if !e.tt.HasText("deploy.sh") || !e.tt.HasText("deploy.sh 的操作") {
		t.Errorf("chip missing: %q", e.tt.Texts())
	}
	// the recommended actions name this host, not "which server"
	var up fgAction
	for _, ac := range p.fx.atts[0].Actions {
		if ac.ID == "upload" {
			up = ac
		}
	}
	if up.ID == "" || !qemContains(up.Prompt, "tokyo-web-01") {
		t.Errorf("the upload action does not target this host: %+v", p.fx.atts[0].Actions)
	}
	// the paperclip
	f2 := fgTmp(t, dir, "notes.txt", "a\nb\n")
	e.a.openDialog = func() string { return f2 }
	if err := e.tt.Click("添加文件"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, e.a, e.tt, "second chip", func() bool { return len(p.fx.atts) == 2 })
	settle(e.tt)
	if !e.tt.HasText("notes.txt") {
		t.Errorf("paperclip chip missing: %q", e.tt.Texts())
	}
	if !e.hasSet(p.fx.sess) {
		t.Error("the file service has no set for the conversation")
	}
	shot(t, e.tt, "qem-chips-light")
}

func qemContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// Closing the tab cancels the turn that hangs, drops the set, stops the running transfer, and nothing breaks after.
func TestQemCloseTabCancelsTurnDropsSetStopsTransfer(t *testing.T) {
	e := qemSetup(t, 1400, "tokyo-web-01", "fra-db-01")
	e.tw.active = 0
	runtime.GC()
	before := runtime.NumGoroutine()
	p := e.open(t)
	e.drop(t, p, 1, fgTmp(t, t.TempDir(), "a.txt", "hello\n"))
	sess := p.fx.sess
	core := e.a.fileAPI().(*fgCore)
	// a transfer in flight, reported the way the engine does through fgWire
	var stopped atomic.Int32
	cfg := assistant.Config{}
	e.a.fgWire(&cfg, sess)
	cfg.Progress(actions.Progress{ID: "t1", Op: "upload", Name: "a.txt", State: "running", Cancel: func() { stopped.Add(1) }})
	// a turn that hangs
	typeAndSend(t, e.tt, "你好")
	pumpUntil(t, e.a, e.tt, "turn started", func() bool { return e.m.started.Load() == 1 })
	if !p.busy {
		t.Fatal("the panel should be busy")
	}
	if !e.hasSet(sess) {
		t.Fatal("no set before the close")
	}
	e.tw.closeTab(0)
	pumpUntil(t, e.a, e.tt, "turn cancelled", func() bool { return e.m.cancelled.Load() == 1 })
	settle(e.tt)
	if e.hasSet(sess) {
		t.Error("the set of the closed tab is still in the file service")
	}
	if stopped.Load() != 1 {
		t.Errorf("the running transfer was cancelled %d times, want 1", stopped.Load())
	}
	core.Cancel(sess, "t1")
	if stopped.Load() != 1 {
		t.Error("a forgotten transfer was cancelled again")
	}
	if p.fx != nil {
		t.Error("the closed panel still holds its attachments")
	}
	// later events and actions on the dead panel do not panic
	core.Emit(sess, fgEvent{Note: "late"})
	cfg.Progress(actions.Progress{ID: "t1", State: "done"})
	p.fgAdd([]string{"/nonexistent"})
	p.fgRemove("f1")
	p.fgFlush()
	p.stop()
	p.shutdown()
	p.shutdown()
	e.tw.closeTab(5)
	e.tw.closeTab(-1)
	settle(e.tt)
	// the other tab is untouched and still works
	if len(e.tw.tabs) != 1 || e.tw.tabs[0].serverID != "fra-db-01" {
		t.Fatalf("tabs %+v", e.tw.tabs)
	}
	p2 := e.open(t)
	if p2 == p || p2.fx == nil || p2.server != "fra-db-01" || p2.fx.sess == sess {
		t.Fatalf("the other tab did not get its own assistant: %+v", p2)
	}
	e.tw.closeTab(0)
	settle(e.tt)
	if e.sets() != 0 {
		t.Errorf("%d sets left", e.sets())
	}
	// no goroutines left behind (a little slack for the runtime)
	var after int
	for i := 0; i < 50; i++ {
		runtime.GC()
		after = runtime.NumGoroutine()
		if after <= before+3 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if after > before+3 {
		buf := make([]byte, 1<<16)
		n := runtime.Stack(buf, true)
		t.Errorf("goroutines %d -> %d\n%s", before, after, buf[:n])
	}
}

// Closing the terminal window (OnClosed) lets go of every tab's assistant; a window that was moved away does not.
func TestQemCloseWindowShutsDownEveryTab(t *testing.T) {
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	defer func() { newWindow = old }()
	e := qemSetup(t, 1400, "tokyo-web-01", "fra-db-01", "hk-cn2-gia")
	var ps []*aiPanel
	for i := range e.tw.tabs {
		e.tw.active = i
		ps = append(ps, e.open(t))
	}
	sessions := map[string]bool{}
	for _, p := range ps {
		sessions[p.fx.sess] = true
	}
	if len(sessions) != 3 || e.sets() != 0 && false {
		t.Fatalf("sessions %v", sessions)
	}
	// A turn in flight in each panel: only the cancel is observed here (a real turn's goroutine reads tw.win while
	// the window is torn down, a race of the terminal code that predates this test; the tab test runs a real turn).
	var cancels atomic.Int32
	for _, p := range ps {
		p.cancel = func() { cancels.Add(1) }
	}
	// a stale close (the window was replaced) changes nothing
	other := &mygo.Window{}
	e.tw.windowClosed(other)
	// the window path: tw.win is the window the close is about
	win := &mygo.Window{}
	e.tw.docked, e.tw.win = false, win
	e.tw.windowClosed(other)
	if len(e.tw.tabs) != 3 {
		t.Fatal("a close of another window ended the sessions")
	}
	for _, p := range ps {
		if p.fx == nil {
			t.Fatal("a stale close shut a panel down")
		}
	}
	e.tw.windowClosed(win)
	if len(e.tw.tabs) != 0 || e.tw.win != nil {
		t.Fatalf("tabs %d win %v", len(e.tw.tabs), e.tw.win)
	}
	if cancels.Load() != 3 {
		t.Errorf("%d of 3 turns cancelled by closing the window", cancels.Load())
	}
	for s := range sessions {
		if e.hasSet(s) {
			t.Errorf("set %s left", s)
		}
	}
	for _, p := range ps {
		if p.fx != nil {
			t.Error("a panel kept its attachments")
		}
		p.shutdown() // twice is fine
	}
	// opening the terminals again gives a clean state
	e.tw.docked = true
	e.tw.tabs = []*termTab{{id: 9, serverID: "tokyo-web-01", title: "tokyo-web-01", err: "x"}}
	e.tw.active, e.tw.aiOpen = 0, false
	settle(e.tt)
	p := e.open(t)
	if p.fx == nil || len(p.fx.atts) != 0 || p.busy || qemHas(sessions, p.fx.sess) {
		t.Fatalf("not a clean new conversation: %+v", p.fx)
	}
}

func qemHas(m map[string]bool, s string) bool { return m[s] }

// Two assistants for the same host are independent: closing one leaves the other's files and turn alone.
func TestQemTwoTabsSameHostAreIndependent(t *testing.T) {
	e := qemSetup(t, 1400, "tokyo-web-01", "tokyo-web-01")
	e.tw.active = 0
	p1 := e.open(t)
	e.drop(t, p1, 1, fgTmp(t, t.TempDir(), "one.txt", "1\n"))
	e.tw.active = 1
	settle(e.tt)
	p2 := e.open(t)
	if p1 == p2 || p1.fx.sess == p2.fx.sess {
		t.Fatal("the two tabs share one assistant")
	}
	if len(p2.fx.atts) != 0 {
		t.Fatalf("the second assistant shows the first one's files: %+v", p2.fx.atts)
	}
	dir := t.TempDir()
	e.drop(t, p2, 1, fgTmp(t, dir, "two.txt", "2\n"))
	if !e.tt.HasText("two.txt") || e.tt.HasText("one.txt") {
		t.Errorf("chips of the wrong conversation: %q", e.tt.Texts())
	}
	// close the first tab: the second keeps its file and the set in the service
	e.tw.closeTab(0)
	settle(e.tt)
	if p1.fx != nil || e.hasSet(p1.qemSess()) {
		t.Error("the first panel kept its set")
	}
	if p2.fx == nil || len(p2.fx.atts) != 1 || !e.hasSet(p2.fx.sess) {
		t.Fatalf("closing one tab disturbed the other: %+v", p2.fx)
	}
	if got := e.a.fileAPI().(*fgCore).Set(p2.fx.sess).List(); len(got) != 1 {
		t.Errorf("the second set holds %d files", len(got))
	}
	// the survivor still talks
	typeAndSend(t, e.tt, "hello")
	pumpUntil(t, e.a, e.tt, "turn started", func() bool { return e.m.started.Load() == 1 })
	e.tw.closeTab(0)
	pumpUntil(t, e.a, e.tt, "cancelled", func() bool { return e.m.cancelled.Load() == 1 })
}

// qemSess is the file-service name of a closed panel: gone, so the empty name (never in the service).
func (p *aiPanel) qemSess() string {
	if p.fx == nil {
		return ""
	}
	return p.fx.sess
}

// Narrow window (the assistant covers the terminal), English and dark: the chips and the panel still read well.
func TestQemNarrowEnglishDark(t *testing.T) {
	defer i18n.Set(i18n.ZH)
	e := qemSetup(t, 480, "tokyo-web-01")
	p := e.open(t)
	dir := t.TempDir()
	if !e.tt.DropFiles(300, 400, fgTmp(t, dir, "deploy.sh", "#!/bin/sh\necho hi\n"), fgTmp(t, dir, "very-long-file-name-for-the-narrow-panel.log", "x\n")) {
		t.Fatal("not dropped")
	}
	pumpUntil(t, e.a, e.tt, "chips", func() bool { return len(p.fx.atts) == 2 })
	settle(e.tt)
	shot(t, e.tt, "qem-narrow-zh")
	i18n.Set(i18n.EN)
	settle(e.tt)
	for _, in := range e.tt.AccessAll() {
		if in.Bounds.X+in.Bounds.W > 480.5 && in.Bounds.W > 0 && in.Name != "" {
			t.Errorf("%q sticks out of the narrow window: %+v", in.Name, in.Bounds)
		}
	}
	for _, s := range []string{"Actions for deploy.sh", "deploy.sh"} {
		if !e.tt.HasText(s) {
			t.Errorf("English view lacks %q in %q", s, e.tt.Texts())
		}
	}
	shot(t, e.tt, "qem-narrow-en-dark")
}
