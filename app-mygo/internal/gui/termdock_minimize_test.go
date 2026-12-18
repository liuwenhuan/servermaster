package gui

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Minimizing the window lays it out at a width of 0 (or nearly, on Windows); the docked terminals used to keep the
// clamped 320 from that frame and came back from the taskbar narrower. Their width must survive it, and a window
// made smaller for a while still clamps them as before.
func TestDockedTerminalWidthSurvivesMinimize(t *testing.T) {
	a := fixture(t)
	a.maximized = func() bool { return true }
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { t.Error("a window was opened"); return nil }
	defer func() { newWindow = old }()

	tt := ui.NewTester(a.View, 1600, 900)
	settle(tt)
	a.openTerminal("tokyo-web-01")
	settle(tt)
	a.terms.dockW = 720 // what the user dragged it to
	settle(tt)
	split := func() float32 {
		t.Helper()
		r, ok := tt.Find("拖动调整终端宽度")
		if !ok {
			t.Fatalf("no divider: %q", tt.Texts())
		}
		return r.X
	}
	x0 := split()
	if got := 1600 - x0 - 7; got < 719 || got > 721 {
		t.Fatalf("docked width %v, want 720", got)
	}
	for _, size := range [][2]int{{0, 0}, {1, 1}, {160, 28}} { // minimized, as different systems report it
		tt.SetSize(size[0], size[1])
		settle(tt)
		tt.SetSize(1600, 900)
		settle(tt)
		if a.terms.dockW != 720 {
			t.Fatalf("after a %dx%d frame the chosen width is %v, want 720", size[0], size[1], a.terms.dockW)
		}
		if x := split(); x != x0 {
			t.Fatalf("after a %dx%d frame the divider moved from %v to %v", size[0], size[1], x0, x)
		}
	}
	// A narrower window still clamps what is shown (the overview keeps its minimum, MinWindowWidth) …
	tt.SetSize(900, 900)
	settle(tt)
	if x := split(); x < MinWindowWidth-1 || x > MinWindowWidth+1 { // 900 - (900-dockMainW) - the divider's 7
		t.Fatalf("in a 900 wide window the divider is at %v, want %d", x, MinWindowWidth)
	}
	// … and the terminals are as wide as they were once the window is again.
	tt.SetSize(1600, 900)
	settle(tt)
	if x := split(); x != x0 {
		t.Fatalf("back to full width the divider is at %v, want %v", x, x0)
	}
}

// The default width is all the overview leaves, worked out from the window's size as it is now: nothing is fixed
// while the window is minimized (no size yet), and a window that changes size takes the terminals along.
func TestDockedTerminalDefaultWaitsForARealSize(t *testing.T) {
	tw := &TermWindow{}
	if w := tw.dockWidth(0); w != dockMinW || tw.dockW != 0 {
		t.Fatalf("at width 0: shown %v, chosen %v", w, tw.dockW)
	}
	if w := tw.dockWidth(1400); w != 1400-minMainW-dockSplitW || tw.dockW != 0 {
		t.Fatalf("at width 1400: shown %v, chosen %v", w, tw.dockW)
	}
}

// With a panel docked beside the overview the terminals take their width from what is left, not from the whole
// window: at 150% on Windows (a 1067 wide window, the terminals dragged wide before) the tab bar ran past the right
// edge and its buttons were cut off. (It was the assistant then; an assistant now takes the terminals' place instead
// (termswap.go), and so do a host's details; the other panels, the billing sheet for one, still dock beside them.)
func TestDockedTerminalFitsBesideTheAssistant(t *testing.T) {
	a := fixture(t)
	a.maximized = func() bool { return true }
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { t.Error("a window was opened"); return nil }
	defer func() { newWindow = old }()

	const w = 1067
	tt := ui.NewTester(a.View, w, 620)
	settle(tt)
	a.openTerminal("tokyo-web-01")
	settle(tt)
	a.terms.dockW = 720 // dragged wide earlier, in a bigger window
	settle(tt)
	a.openBilling()
	settle(tt)
	if !a.panelOpen() || !a.termsDocked() {
		t.Fatal("the panel and the terminals are not both open")
	}
	for _, label := range []string{"弹出为独立窗口", "关闭全部终端"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q: %q", label, tt.Texts())
		}
		if r.X+r.W > w+0.5 {
			t.Errorf("%q ends at %v, past the window's %v", label, r.X+r.W, w)
		}
	}
}
