package gui

import (
	"fmt"
	"io"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// A terminal window of its own has tabs: one for each terminal, a list of them, the × of a tab, and a + that opens another
// terminal of the host on show (a copy of that tab). Ctrl+Tab goes to the next tab.
func TestTerminalWindowOfItsOwnHasTabs(t *testing.T) {
	a := fixture(t)
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	defer func() { newWindow = old }()
	tw := &TermWindow{app: a}
	a.terms = tw
	for i := 1; i <= 3; i++ {
		tw.tabs = append(tw.tabs, &termTab{id: i, serverID: "tokyo-web-01", title: fmt.Sprintf("server-number-%02d", i), err: "x"})
	}
	tw.active, tw.nextID = 2, 3
	tt := ui.NewTester(tw.view, 900, 520)
	settle(tt)
	for _, n := range []string{"server-number-01", "server-number-02", "server-number-03", "全部标签（3）"} {
		if !tt.HasText(n) {
			t.Fatalf("no %q in the window: %q", n, tt.Texts())
		}
	}
	shot(t, tt, "term-own-tabs")
	if err := tt.Click("server-number-01"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tw.active != 0 {
		t.Fatalf("a click on a tab chose %d", tw.active)
	}
	tt.Key(ui.Ctrl, ui.KeyTab)
	settle(tt)
	if tw.active != 1 {
		t.Fatalf("Ctrl+Tab went to %d", tw.active)
	}
	// + opens another terminal of the host of the tab on show
	plus := btnNamed(tt, tr("再开一个 ")+"tokyo-web-01")
	if len(plus) != 1 {
		t.Fatalf("the + button: %v", plus)
	}
	if err := tt.Click(tr("再开一个 ") + "tokyo-web-01"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(tw.tabs) != 4 || tw.tabs[3].serverID != "tokyo-web-01" || tw.active != 3 {
		t.Fatalf("tabs %d, active %d", len(tw.tabs), tw.active)
	}
	// the × of a tab closes that tab only
	tw.closeTab(0)
	if len(tw.tabs) != 3 {
		t.Fatalf("tabs after a close: %d", len(tw.tabs))
	}
}

// Beside the overview there are no tabs: the terminal on show is named, the status bar's 终端 menu switches.
func TestDockedTerminalHasNoTabStrip(t *testing.T) {
	a := fixture(t)
	a.maximized = func() bool { return true }
	tw := &TermWindow{app: a, docked: true}
	a.terms = tw
	for i := 1; i <= 3; i++ {
		tw.tabs = append(tw.tabs, &termTab{id: i, serverID: "tokyo-web-01", title: fmt.Sprintf("server-number-%02d", i), err: "x"})
	}
	tw.active, tw.nextID = 2, 3
	tt := ui.NewTester(a.View, 1400, 760)
	settle(tt)
	if !tt.HasText("server-number-03") || tt.HasText("server-number-01") || tt.HasText("server-number-02") {
		t.Fatalf("only the active terminal is named: %q", tt.Texts())
	}
	if tt.HasText("全部标签（3）") || len(btnNamed(tt, tr("再开一个 ")+"tokyo-web-01")) != 0 {
		t.Fatal("tabs or + in the docked terminal")
	}
	tt.Key(ui.Ctrl, ui.KeyTab)
	settle(tt)
	if tw.active != 2 {
		t.Fatalf("Ctrl+Tab switched to %d", tw.active)
	}
}

// samePlace fails when a button is not where it was (the buttons of the terminal's bar stay put when the assistant opens
// and closes: they move from the bar to the top of the assistant's column, at the same place).
func samePlace(t *testing.T, what string, was, now ui.Rect) {
	t.Helper()
	if d := was.X - now.X; d > 1 || d < -1 || was.W != now.W {
		t.Errorf("%s moved: was %+v, now %+v", what, was, now)
	}
	if d := was.Y - now.Y; d > 1 || d < -1 {
		t.Errorf("%s moved: was %+v, now %+v", what, was, now)
	}
}

// The assistant opened in a terminal window is a column beside the terminal, as tall as the window: the buttons of the
// bar (助手, back into the app window, the window's own) are at the top of that column, where they were, and 助手 shows
// pressed instead of the column saying it; a second click on it closes the assistant again.
func TestTerminalAssistantSplitsTheWholeWindow(t *testing.T) {
	a := fixture(t)
	tw := &TermWindow{app: a}
	tw.tabs = append(tw.tabs, &termTab{id: 1, serverID: "tokyo-web-01", title: "server-01", err: "x"})
	tw.active, tw.nextID = 0, 1
	tt := ui.NewTester(tw.view, 900, 520)
	settle(tt)
	names := []string{"助手", "嵌入应用窗口", "最小化", "最大化", "关闭"}
	was := map[string]ui.Rect{}
	for _, n := range names {
		r := btnNamed(tt, n)
		if len(r) != 1 {
			t.Fatalf("before: %d buttons named %q", len(r), n)
		}
		was[n] = r[0]
	}
	tw.aiOpen = true
	settle(tt)
	shot(t, tt, "term-ai-split")
	for _, n := range names {
		r := btnNamed(tt, n)
		if len(r) != 1 {
			t.Fatalf("with the assistant: %d buttons named %q", len(r), n)
		}
		samePlace(t, n, was[n], r[0])
	}
	if n := len(btnNamed(tt, "关闭终端")) + len(btnNamed(tt, "关闭标签")) + len(btnNamed(tt, "关闭终端和助手")); n != 0 {
		t.Errorf("a button to close the terminal or both (%d): the window's own close does it", n)
	}
	// the column starts at the top of the window, and the terminal's bar stops where it starts
	chip, ok := tt.Find("仅 tokyo-web-01")
	if !ok || chip.Y > 20 {
		t.Fatalf("the assistant's header is not at the window's top: %+v ok=%v", chip, ok)
	}
	name, ok := tt.Find("server-01")
	if !ok || name.X+name.W > chip.X {
		t.Errorf("the terminal's bar runs under the assistant: %+v vs %+v", name, chip)
	}
	// a second click on the 助手 button closes the assistant only
	btn := btnNamed(tt, "助手")[0]
	tt.ClickAt(btn.X+btn.W/2, btn.Y+btn.H/2)
	settle(tt)
	if tw.aiOpen || len(tw.tabs) != 1 {
		t.Errorf("after the second click: assistant open %v, %d terminals", tw.aiOpen, len(tw.tabs))
	}
	for _, n := range names {
		r := btnNamed(tt, n)
		if len(r) != 1 {
			t.Fatalf("after: %d buttons named %q", len(r), n)
		}
		samePlace(t, n, was[n], r[0])
	}
	// and the first opens it again
	btn = btnNamed(tt, "助手")[0]
	tt.ClickAt(btn.X+btn.W/2, btn.Y+btn.H/2)
	settle(tt)
	if !tw.aiOpen {
		t.Error("the assistant button did not open the assistant")
	}
}

// dockedRig is the terminals docked in the main window with n terminals, the last on show, the dock w wide (0: its default).
func dockedRig(t *testing.T, n int, w float32) (*App, *ui.Tester) {
	t.Helper()
	a, tt := swapRig(t, true)
	tw := a.terms
	for i := 2; i <= n; i++ {
		tw.tabs = append(tw.tabs, &termTab{id: i, serverID: "tokyo-web-01", title: fmt.Sprintf("tokyo-web-%02d", i), err: "x"})
	}
	tw.active, tw.nextID, tw.dockW = n-1, n, w
	settle(tt)
	return a, tt
}

// Docked in the main window: 助手, the pop-out button and the close button stay where they are when the assistant opens
// (the close button then closes the terminal on show and its assistant, and the terminals' own close-all is not there).
func TestDockedTerminalAssistantKeepsTheButtonsInPlace(t *testing.T) {
	a, tt := dockedRig(t, 1, 0)
	tw := a.terms
	was := map[string]ui.Rect{}
	for _, n := range []string{"助手", "弹出为独立窗口", "关闭全部终端"} {
		r := btnNamed(tt, n)
		if len(r) != 1 {
			t.Fatalf("before: %d buttons named %q", len(r), n)
		}
		was[n] = r[0]
	}
	tw.aiOpen = true
	settle(tt)
	shot(t, tt, "term-ai-docked")
	for from, to := range map[string]string{"助手": "助手", "弹出为独立窗口": "弹出为独立窗口", "关闭全部终端": "关闭终端和助手"} {
		r := btnNamed(tt, to)
		if len(r) != 1 {
			t.Fatalf("with the assistant: %d buttons named %q", len(r), to)
		}
		samePlace(t, to, was[from], r[0])
	}
	if n := len(btnNamed(tt, "关闭全部终端")); n != 0 {
		t.Errorf("close-all is still there with the assistant open (%d)", n)
	}
	// 助手 closes the assistant, and the terminals' close-all is back
	btn := btnNamed(tt, "助手")[0]
	tt.ClickAt(btn.X+btn.W/2, btn.Y+btn.H/2)
	settle(tt)
	if tw.aiOpen || len(tw.tabs) != 1 || len(btnNamed(tt, "关闭全部终端")) != 1 {
		t.Fatalf("after the second click: assistant open %v, %d terminals, close-all %d", tw.aiOpen, len(tw.tabs), len(btnNamed(tt, "关闭全部终端")))
	}
	samePlace(t, "关闭全部终端", was["关闭全部终端"], btnNamed(tt, "关闭全部终端")[0])
	// the close button with the assistant open closes both
	tw.aiOpen = true
	settle(tt)
	if err := tt.Click("关闭终端和助手"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(tw.tabs) != 0 || tw.aiOpen {
		t.Errorf("tabs %d, assistant open %v after the close button", len(tw.tabs), tw.aiOpen)
	}
}

// The close button with the assistant open, beside the terminal and over it (a dock too narrow to share), closes the
// terminal on show and its assistant; with two terminals the other one stays. The frame that closes the last one must
// not take the application down: it still builds the assistant.
func TestClosingTheTerminalWithItsAssistantOpen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		n     int
		dockW float32
	}{{"beside", 1, 0}, {"over", 1, 420}, {"beside, two", 2, 0}, {"over, two", 2, 420}} {
		a, tt := dockedRig(t, tc.n, tc.dockW)
		tw := a.terms
		tw.aiOpen = true
		settle(tt)
		if n := len(btnNamed(tt, "关闭终端")); n != 0 {
			t.Fatalf("%s: a close button on the terminal", tc.name)
		}
		if err := tt.Click("关闭终端和助手"); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		settle(tt)
		if len(tw.tabs) != tc.n-1 || tw.aiOpen {
			t.Fatalf("%s: %d terminals left, assistant open %v", tc.name, len(tw.tabs), tw.aiOpen)
		}
	}
}

// A shell that ends (exit) takes its terminal with it; closing a terminal that is gone already does nothing.
func TestAShellThatEndsClosesItsTerminal(t *testing.T) {
	a := fixture(t)
	tw := &TermWindow{app: a}
	one := &termTab{id: 1, serverID: "tokyo-web-01", title: "one", err: "x"}
	two := &termTab{id: 2, serverID: "tokyo-web-01", title: "two", err: "x"}
	tw.tabs = []*termTab{one, two}
	tw.active, tw.nextID = 1, 2
	tw.closeTabOf(two)
	tw.closeTabOf(two)
	if len(tw.tabs) != 1 || tw.tabs[0] != one || tw.active != 0 {
		t.Fatalf("tabs %d, active %d", len(tw.tabs), tw.active)
	}
	tw.closeTabOf(one)
	if len(tw.tabs) != 0 {
		t.Fatalf("%d terminals left", len(tw.tabs))
	}
}

// Opening a terminal while the app is maximized splits the main window instead of opening a window, and the divider
// between the overview and the terminals can be dragged.
func TestMaximizedTerminalDocksAndResizes(t *testing.T) {
	a := fixture(t)
	a.maximized = func() bool { return true }
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { t.Error("a window was opened"); return nil }
	defer func() { newWindow = old }()

	tt := ui.NewTester(a.View, 1400, 720)
	settle(tt)
	a.openTerminal("tokyo-web-01")
	if a.terms == nil || !a.terms.docked {
		t.Fatal("the terminal did not dock")
	}
	settle(tt)
	tab, ok := tt.Find("tokyo-web-01")
	_ = tab
	if !ok {
		t.Fatal("no tab in the main window")
	}
	shot(t, tt, "term-docked0")
	w0 := a.terms.dockWidth(1400)
	if w0 != 1400-minMainW-dockSplitW {
		t.Fatalf("default width %v, want all the overview leaves of 1400", w0)
	}
	a.terms.dockW = w0 // the drag below starts from what is shown
	x := 1400 - w0 - 7 + 3.5
	tt.Press(x, 300)
	tt.Frame()
	tt.Move(x+60, 300)
	tt.Frame()
	tt.Move(x+120, 300)
	tt.Frame()
	tt.Release(x+120, 300)
	settle(tt)
	if a.terms.dockW > w0-100 { // (as wide as it goes: it can only be dragged narrower)
		t.Fatalf("dragging the divider right did not narrow the terminals: %v -> %v", w0, a.terms.dockW)
	}
	shot(t, tt, "term-docked")
	// the same terminals can go into a window of their own
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	a.terms.popOut()
	if a.terms.docked {
		t.Fatal("still docked after popping out")
	}
}

// The 终端 button with no host chosen opens the terminals empty, saying to click a host; the next click on a host
// connects to it instead of opening its details.
func TestTerminalButtonWithoutHostWaitsForAClick(t *testing.T) {
	a := fixture(t)
	a.maximized = func() bool { return true }
	tt := ui.NewTester(a.View, 1400, 720)
	settle(tt)
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.terms == nil || !a.terms.docked || !a.terms.waiting {
		t.Fatalf("terminals not open and waiting: %+v", a.terms)
	}
	if !tt.HasText("点击任何一台主机") {
		t.Fatalf("no hint: %v", tt.Texts())
	}
	shot(t, tt, "term-waiting")
	if err := tt.Click("tokyo-web-01"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(a.terms.tabs) != 1 || a.terms.tabs[0].serverID != "tokyo-web-01" || a.terms.waiting {
		t.Fatalf("the click did not connect: %+v", a.terms)
	}
	if a.detail != "" {
		t.Fatalf("the details opened as well: %q", a.detail)
	}
}

// Terminals that were in a window of their own come into the main window, sessions and all, when the app is maximized.
func TestWindowedTerminalsDockOnMaximize(t *testing.T) {
	a := fixture(t)
	tw := &TermWindow{app: a, nextID: 2, active: 1}
	tw.tabs = []*termTab{{id: 1, serverID: "tokyo-web-01", title: "tokyo-web-01", err: "x"}, {id: 2, serverID: "fra-db-01", title: "fra-db-01", err: "x"}}
	a.terms = tw
	tw.docking = true
	tw.dockWindow()
	if !tw.docked || tw.docking || len(tw.tabs) != 2 || tw.active != 1 {
		t.Fatalf("not docked with its tabs: %+v", tw)
	}
	tt := ui.NewTester(a.View, 1400, 720)
	settle(tt)
	if _, ok := tt.Find("fra-db-01"); !ok || !tt.HasText("无法打开终端") {
		t.Fatalf("the terminals are not shown in the main window: %v", tt.Texts())
	}
}

// The terminal window has a button that brings its terminals back into the main window.
func TestWindowedTerminalsHaveAnEmbedButton(t *testing.T) {
	a := fixture(t)
	tw := &TermWindow{app: a, nextID: 2, active: 1}
	tw.tabs = []*termTab{{id: 1, serverID: "tokyo-web-01", title: "tokyo-web-01", err: "x"}, {id: 2, serverID: "fra-db-01", title: "fra-db-01", err: "x"}}
	a.terms = tw
	tv := ui.NewTester(tw.view, 900, 500)
	settle(tv)
	r, ok := tv.Find("嵌入应用窗口")
	if !ok {
		t.Fatalf("no embed button: %v", tv.Texts())
	}
	shot(t, tv, "term-window-embed")
	_ = r
	if err := tv.Click("嵌入应用窗口"); err != nil {
		t.Fatal(err)
	}
	settle(tv)
	if !tw.docked || tw.docking || len(tw.tabs) != 2 || tw.active != 1 {
		t.Fatalf("not embedded with its tabs: docked=%v docking=%v tabs=%d active=%d", tw.docked, tw.docking, len(tw.tabs), tw.active)
	}
	// and in the main window the terminals are there
	tt := ui.NewTester(a.View, 1400, 720)
	settle(tt)
	if _, ok := tt.Find("fra-db-01"); !ok {
		t.Fatalf("the terminals are not shown in the main window: %v", tt.Texts())
	}
}

// btnNamed is byName for the buttons only (a header's text or a tip may carry the same name).
func btnNamed(tt *ui.Tester, name string) []ui.Rect {
	var out []ui.Rect
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleButton && n.Name == name {
			out = append(out, n.Bounds)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Y < out[j].Y })
	return out
}

// onceConn is a shell's connection that ends (EOF) when the test says the shell exited.
type onceConn struct {
	exit chan struct{}
	once sync.Once
}

func (c *onceConn) Read([]byte) (int, error)    { <-c.exit; return 0, io.EOF }
func (c *onceConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *onceConn) Close() error                { c.once.Do(func() { close(c.exit) }); return nil }

// With the real terminal component: when the shell ends the terminal reports its exit and its tab goes; closing a tab
// by hand reports the exit too, and that must not close anything again.
func TestTerminalComponentExitClosesTheTab(t *testing.T) {
	a := fixture(t)
	tw := &TermWindow{app: a}
	mk := func(id int) (*termTab, *onceConn, *terminal.Terminal) {
		tab := &termTab{id: id, serverID: "tokyo-web-01", title: fmt.Sprintf("t%d", id)}
		conn := &onceConn{exit: make(chan struct{})}
		exited := make(chan struct{}, 4)
		term, err := terminal.New(terminal.Options{Conn: conn, Font: termFont(),
			OnExit: func(int) { exited <- struct{}{}; tw.closeTabOf(tab) }})
		if err != nil {
			t.Skipf("terminal library not available: %v", err)
		}
		tab.term = term
		tw.tabs = append(tw.tabs, tab)
		return tab, conn, term
	}
	one, conn1, _ := mk(1)
	two, _, _ := mk(2)
	tw.active = 1
	// the shell of the first one exits
	conn1.Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(tw.tabs) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(tw.tabs) != 1 || tw.tabs[0] != two || tw.active != 0 {
		t.Fatalf("the exited shell's tab is still there: %d tabs", len(tw.tabs))
	}
	_ = one
	// closing the second by hand: its exit report finds it closing, and nothing else happens
	tw.closeTab(0)
	time.Sleep(200 * time.Millisecond)
	if len(tw.tabs) != 0 {
		t.Fatalf("%d tabs left", len(tw.tabs))
	}
}
