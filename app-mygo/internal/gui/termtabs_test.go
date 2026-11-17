package gui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// With more tabs than the strip can show, the active one is scrolled into view, and a list offers every tab.
func TestManyTerminalTabsStayReachable(t *testing.T) {
	a := fixture(t)
	tw := &TermWindow{app: a}
	for i := 1; i <= 12; i++ {
		tw.tabs = append(tw.tabs, &termTab{id: i, serverID: "tokyo-web-01", title: fmt.Sprintf("server-number-%02d", i), err: "x"})
	}
	tw.active, tw.nextID = 11, 12
	tt := ui.NewTester(tw.view, 640, 520)
	settle(tt)
	r, ok := tt.Find("server-number-12")
	if !ok || r.X < 0 || r.X+r.W > 640 {
		t.Fatalf("the active (last) tab is not in view: %+v ok=%v", r, ok)
	}
	shot(t, tt, "term-tabs-12")
	// the list: choose the first tab, and it is scrolled into view too
	if err := tt.Click("全部标签（12）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("server-number-01"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tw.active != 0 {
		t.Fatalf("active = %d, want 0", tw.active)
	}
	if r, ok := tt.Find("server-number-01"); !ok || r.X < 0 || r.X+r.W > 640 {
		t.Fatalf("the chosen tab is not in view: %+v", r)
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
	w0 := a.terms.dockW
	if w0 < 600 || w0 > 700 {
		t.Fatalf("default width %v, want about 45%% of 1400", w0)
	}
	x := 1400 - w0 - 7 + 3.5
	tt.Press(x, 300)
	tt.Frame()
	tt.Move(x-60, 300)
	tt.Frame()
	tt.Move(x-120, 300)
	tt.Frame()
	tt.Release(x-120, 300)
	settle(tt)
	if a.terms.dockW < w0+100 {
		t.Fatalf("dragging the divider left did not widen the terminals: %v -> %v", w0, a.terms.dockW)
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
