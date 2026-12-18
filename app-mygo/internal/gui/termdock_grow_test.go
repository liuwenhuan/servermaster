package gui

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// fakeGeom stands in for the main window's geometry.
type fakeGeom struct {
	b, wa      mygo.Rectangle
	minW, minH int
	sets       int
}

func (g *fakeGeom) Bounds() mygo.Rectangle                 { return g.b }
func (g *fakeGeom) SetBounds(r mygo.Rectangle)             { g.b = r; g.sets++ }
func (g *fakeGeom) SetMinimumSize(w, h int)                { g.minW, g.minH = w, h }
func (g *fakeGeom) WorkArea(mygo.Rectangle) mygo.Rectangle { return g.wa }

// dockRig is an app with one terminal tab in a window of its own (none opens in tests), a main window w wide.
func dockRig(t *testing.T, w int, wa mygo.Rectangle, x int) (*App, *ui.Tester, *fakeGeom) {
	t.Helper()
	a := fixture(t)
	a.maximized = func() bool { return false }
	a.termPopped = true // the terminal opens in a window of its own: that is what the tests dock from
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	t.Cleanup(func() { newWindow = old })
	g := &fakeGeom{b: mygo.Rectangle{X: x, Y: 40, Width: w, Height: 700}, wa: wa}
	a.geom = g
	tt := ui.NewTester(a.View, w, 700)
	settle(tt)
	a.openTerminal("tokyo-web-01")
	settle(tt)
	if a.terms.docked {
		t.Fatal("docked before asked to")
	}
	return a, tt, g
}

// follow lays the tester out at the fake window's width, as the system would after a resize.
func follow(tt *ui.Tester, g *fakeGeom) {
	tt.SetSize(g.b.Width, g.b.Height)
	settle(tt)
}

// overviewW is the overview's width: where the divider of the docked terminals starts.
func overviewW(t *testing.T, tt *ui.Tester) float32 {
	t.Helper()
	r, ok := tt.Find("拖动调整终端宽度")
	if !ok {
		t.Fatalf("no divider: %q", tt.Texts())
	}
	return r.X
}

var bigScreen = mygo.Rectangle{X: 0, Y: 0, Width: 2560, Height: 1400}

// At its minimum width the main window grows by the terminals' width when they dock: the hosts keep their 380. While
// they are docked the window cannot be made narrower than both minimums, and popping them out gives the width back.
func TestDockGrowsNarrowWindow(t *testing.T) {
	a, tt, g := dockRig(t, MinWindowWidth, bigScreen, 100)
	if g.minW != MinWindowWidth {
		t.Fatalf("minimum width %d before docking, want %d", g.minW, MinWindowWidth)
	}
	a.terms.dockFromWindow()
	if !a.terms.docked {
		t.Fatal("not docked")
	}
	want := MinWindowWidth + dockSplitW + int(layout.TerminalWidth)
	if g.b.Width != want || g.b.X != 100 {
		t.Fatalf("window %+v, want %d wide at x 100", g.b, want)
	}
	follow(tt, g)
	if x := overviewW(t, tt); x < MinWindowWidth-0.5 || x > MinWindowWidth+0.5 {
		t.Fatalf("overview %v wide after docking, want %d", x, MinWindowWidth)
	}
	if g.minW != dockMainW+dockMinW {
		t.Fatalf("minimum width %d while docked, want %d", g.minW, dockMainW+dockMinW)
	}
	// Made as narrow as allowed, the overview still keeps its minimum.
	tt.SetSize(g.minW, 700)
	settle(tt)
	if x := overviewW(t, tt); x < MinWindowWidth-0.5 {
		t.Fatalf("overview %v wide at the minimum window, want %d", x, MinWindowWidth)
	}
	follow(tt, g)
	a.terms.popOut()
	if g.b.Width != MinWindowWidth || g.b.X != 100 {
		t.Fatalf("after popping out the window is %+v, want back to %d at x 100", g.b, MinWindowWidth)
	}
	if g.minW != MinWindowWidth {
		t.Fatalf("minimum width %d after popping out, want %d", g.minW, MinWindowWidth)
	}
}

// Closing all docked terminals gives the width back too; a window the user resized meanwhile keeps its size.
func TestDockGrowthRestoreOnlyIfUntouched(t *testing.T) {
	a, tt, g := dockRig(t, MinWindowWidth, bigScreen, 100)
	a.terms.dockFromWindow()
	follow(tt, g)
	for len(a.terms.tabs) > 0 {
		a.terms.closeTab(0)
	}
	settle(tt)
	if g.b.Width != MinWindowWidth {
		t.Fatalf("after closing all the window is %d wide, want %d", g.b.Width, MinWindowWidth)
	}

	a, tt, g = dockRig(t, MinWindowWidth, bigScreen, 100)
	a.terms.dockFromWindow()
	follow(tt, g)
	g.b.Width += 200 // the user made it wider
	follow(tt, g)
	resized := g.b
	a.terms.popOut()
	if g.b != resized {
		t.Fatalf("a resized window changed on popping out: %+v, was %+v", g.b, resized)
	}
}

// A window wide enough for both does not change.
func TestDockWideWindowUnchanged(t *testing.T) {
	a, tt, g := dockRig(t, 1600, bigScreen, 100)
	b := g.b
	a.terms.dockFromWindow()
	settle(tt)
	if g.b != b || g.sets != 0 {
		t.Fatalf("window changed: %+v, was %+v", g.b, b)
	}
	if x := overviewW(t, tt); x < MinWindowWidth {
		t.Fatalf("overview %v wide", x)
	}
	a.terms.popOut()
	if g.b != b || g.sets != 0 {
		t.Fatalf("window changed on popping out: %+v", g.b)
	}
}

// A maximized window is left as it is.
func TestDockMaximizedUnchanged(t *testing.T) {
	a, tt, g := dockRig(t, MinWindowWidth, bigScreen, 0)
	a.maximized = func() bool { return true }
	b := g.b
	a.terms.dockFromWindow()
	settle(tt)
	if g.b != b || g.sets != 0 {
		t.Fatalf("maximized window changed: %+v, was %+v", g.b, b)
	}
}

// Near the right edge of the screen the window grows to the left; on a small screen it stops at the screen's width
// and the terminals give way, not the hosts.
func TestDockGrowthStaysOnScreen(t *testing.T) {
	a, tt, g := dockRig(t, MinWindowWidth, bigScreen, 2000)
	a.terms.dockFromWindow()
	if r := g.b.X + g.b.Width; r > bigScreen.Width || g.b.Width != MinWindowWidth+dockSplitW+int(layout.TerminalWidth) {
		t.Fatalf("window %+v runs past the screen's %d", g.b, bigScreen.Width)
	}
	follow(tt, g)
	a.terms.popOut()
	if g.b.X != 2000 || g.b.Width != MinWindowWidth {
		t.Fatalf("not back where it was: %+v", g.b)
	}

	small := mygo.Rectangle{X: 0, Y: 0, Width: 900, Height: 700}
	a, tt, g = dockRig(t, MinWindowWidth, small, 400)
	a.terms.dockFromWindow()
	if g.b.X != 0 || g.b.Width != 900 {
		t.Fatalf("window %+v, want the whole 900 of the screen", g.b)
	}
	follow(tt, g)
	if x := overviewW(t, tt); x < MinWindowWidth-0.5 || x > MinWindowWidth+0.5 {
		t.Fatalf("overview %v wide on a small screen, want %d", x, MinWindowWidth)
	}
}
