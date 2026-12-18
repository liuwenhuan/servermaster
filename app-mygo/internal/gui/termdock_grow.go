package gui

import (
	"math"

	"github.com/egoist/mygo"
)

// Docking the terminals into a main window that is too narrow for them would squeeze the overview: in a window at its
// minimum width the hosts would be left a sliver. Instead the window grows by the width of the terminals, so the
// overview keeps the width it had, and while they are docked the window cannot be made narrower than the overview's
// minimum plus the narrowest the terminals go. When they leave (popped out or all closed) a window that grew for them,
// and was not resized since, goes back to the width it had.

// dockSplitW is the divider between the overview and the docked terminals.
const dockSplitW = 7

// winGeom is what docking needs of the main window: its bounds in screen DIPs, the width its content lays out at,
// its minimum size, and the work area of the screen it is on. Tests replace it (App.geom).
type winGeom interface {
	Bounds() mygo.Rectangle
	SetBounds(r mygo.Rectangle)
	SetMinimumSize(w, h int)
	WorkArea(r mygo.Rectangle) mygo.Rectangle // the zero Rectangle when unknown
}

type realGeom struct{ w *mygo.Window }

func (g realGeom) Bounds() mygo.Rectangle     { return g.w.Bounds() }
func (g realGeom) SetBounds(r mygo.Rectangle) { g.w.SetBounds(r) }
func (g realGeom) SetMinimumSize(w, h int)    { g.w.SetMinimumSize(w, h) }
func (g realGeom) WorkArea(r mygo.Rectangle) mygo.Rectangle {
	return mygo.Screen.DisplayMatching(r).WorkArea
}

// winGeometry is the main window's geometry, or nil when there is no window (tests without a fake).
func (a *App) winGeometry() winGeom {
	if a.geom != nil {
		return a.geom
	}
	if a.Win == nil || a.Win.IsDestroyed() {
		return nil
	}
	return realGeom{a.Win}
}

// dockGrowth is a widening of the main window made for the docked terminals.
type dockGrowth struct {
	before, after mygo.Rectangle // the bounds before, and what they became
	fromW         float32        // the layout width before: the first frame at another width reads after again
	seen          bool
}

// termsDocked says whether the terminals are shown beside the overview.
func (a *App) termsDocked() bool {
	return a.terms != nil && a.terms.docked && !a.terms.hidden && (len(a.terms.tabs) > 0 || a.terms.waiting)
}

// mainMinWidth is the narrowest the main window may be, in layout units: with the terminals docked the overview
// keeps its minimum and the terminals theirs.
func (a *App) mainMinWidth() int {
	if a.fmBeside() {
		return minMainW + fmDockMin
	}
	if a.termsBeside() {
		return dockMainW + dockMinW
	}
	return MinWindowWidth
}

// zoom is the main window's interface zoom as of the last frame.
func (a *App) zoom() float32 {
	if a.winZoom > 0 {
		return a.winZoom
	}
	return 1
}

// growForDock widens the main window, if it has to, before the terminals dock into it: the overview keeps at least
// its minimum width (and its width now, when that is less). curW is the window's layout width now; float is the
// width (layout units) of the terminal window they come from, 0 when there is none. Maximized windows are left alone.
func (a *App) growForDock(curW, float float32) {
	tw := a.terms
	g := a.winGeometry()
	if tw == nil || g == nil || a.isMaximized() || curW <= 0 {
		return
	}
	sheet := func(w float32) float32 {
		if a.panelOpen() && w >= layout.DockBreakpoint {
			return a.sheetWidth()
		}
		return 0
	}
	hostMin := float32(MinWindowWidth)
	avail := curW - sheet(curW)
	want := tw.dockW
	if want == 0 {
		want = max(dockMinW, avail*0.45) // what dockWidth would choose
	}
	if avail-want-dockSplitW >= hostMin {
		return // there is room
	}
	d := tw.dockW
	if d == 0 {
		d = float
	}
	if d == 0 {
		d = layout.TerminalWidth
	}
	d = max(dockMinW, d)
	need := hostMin + d + dockSplitW
	if a.panelOpen() && need >= layout.DockBreakpoint {
		need += a.sheetWidth() // at that width the panel docks too and takes its share
	}
	z := a.zoom()
	b := g.Bounds()
	nb := b
	nb.Width += int(math.Ceil(float64((need - curW) * z)))
	if wa := g.WorkArea(b); wa.Width > 0 {
		if over := nb.Width - wa.Width; over > 0 {
			nb.Width = wa.Width // no wider than the screen: the terminals give way, down to their minimum
			d = max(dockMinW, d-float32(over)/z)
		}
		if r := wa.X + wa.Width; nb.X+nb.Width > r {
			nb.X = r - nb.Width // move left so the window stays on the screen
		}
		nb.X = max(nb.X, wa.X)
	}
	tw.dockW = d
	if nb == b {
		return
	}
	a.applyMinSizeFor(dockMainW + dockMinW)
	g.SetBounds(nb)
	tw.grew = &dockGrowth{before: b, after: nb, fromW: curW}
}

// applyMinSizeFor sets the minimum width mw (layout units) at once.
func (a *App) applyMinSizeFor(mw int) {
	g := a.winGeometry()
	a.minW = mw
	if g == nil {
		return
	}
	z := a.zoom()
	a.minZoom = z
	g.SetMinimumSize(scaledMin(mw, z), scaledMin(480, z))
}

// noteDockGrowth runs every frame: the first frame at the grown width reads the bounds the window really got (the
// window manager may have adjusted them), which is what a later restore compares with.
func (a *App) noteDockGrowth(w float32) {
	tw := a.terms
	if tw == nil || tw.grew == nil || tw.grew.seen || w == tw.grew.fromW {
		return
	}
	tw.grew.seen = true
	if g := a.winGeometry(); g != nil {
		tw.grew.after = g.Bounds()
	}
}

// leaveDock is the terminals leaving the main window (popped out, or all closed): the minimum width goes back, and
// a window that grew for them and was not resized (or maximized) since goes back to the width it had.
func (tw *TermWindow) leaveDock() {
	tw.setDocked(false)
	a := tw.app
	gr := tw.grew
	tw.grew = nil
	a.applyMinSizeFor(MinWindowWidth)
	g := a.winGeometry()
	if gr == nil || g == nil || a.isMaximized() {
		return
	}
	cur := g.Bounds()
	if cur.Width != gr.after.Width || cur.Height != gr.after.Height {
		return // the user resized it since: their size stays
	}
	r := cur
	r.Width = gr.before.Width
	if cur.X == gr.after.X {
		r.X = gr.before.X // not moved since: back where it was
	}
	g.SetBounds(r)
}
