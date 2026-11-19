package gui

// A folded-out phone is as wide as a small tablet: the list of hosts and a panel (the detail, the assistant, a form, the
// tests) go side by side like on a desktop, half and half, where on a folded phone the panel covers the window. The
// terminals still cover it: a terminal needs the width.
const phoneSheetMin = 300 // dp: the panel of the split is never narrower than this

// docks says whether a panel sits beside the list in a window of width w, rather than covering it: on a desktop from the
// dock breakpoint, on a phone when one card column (as the list is laid out) and a panel both fit.
func (a *App) docks(w float32) bool {
	return w >= layout.DockBreakpoint || a.isPhone() && w >= layout.CardMinWidth+listPad+phoneSheetMin
}

// phoneSplit says whether the panel is docked on a phone (its width is then half the window).
func (a *App) phoneSplit() bool { return a.isPhone() && a.docks(a.sizes().winW) }

// phoneSheetWidth is the docked panel's width on a phone: half the window, and the list keeps at least the other half.
func (a *App) phoneSheetWidth() float32 {
	w := a.sizes().winW
	return clampF(w/2, phoneSheetMin, max(phoneSheetMin, w-phoneSheetMin))
}
