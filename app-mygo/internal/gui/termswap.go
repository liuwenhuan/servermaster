package gui

// The docked terminals, a docked assistant and a host's detail share one place at the right of the overview: opening
// one where another is replaces it instead of splitting the window into overview, detail and terminals. What gives way is set aside,
// never closed: the terminals stay connected (a running job goes on) and come back from the status bar's 终端 list;
// the assistant is parked as everywhere (the AI助手 list). The one that comes takes the width the other had, so the
// overview does not move and the window does not grow. The assistant inside a terminal tab is part of the terminals
// and keeps sharing their pane.

// termSlotW is the width the docked terminals take beside the overview now, their divider included (0: not docked).
func (a *App) termSlotW() float32 {
	if !a.termsBeside() {
		return 0
	}
	total := a.sizes().winW
	if a.panelOpen() && total >= layout.DockBreakpoint {
		total -= a.sheetWidth()
	}
	return a.terms.dockWidth(total) + dockSplitW
}

// stowTerminals sets the docked terminals aside for an assistant that opens in their place, and returns the width
// they had (0 when none were docked). Empty terminals waiting for a host are simply let go: there is nothing to keep.
func (a *App) stowTerminals() float32 {
	w := a.termSlotW()
	if w == 0 {
		return 0
	}
	tw := a.terms
	if len(tw.tabs) == 0 {
		tw.waiting = false
		return w
	}
	tw.hidden = true
	a.toastMsg = tr("终端已收起，可从右下角「终端」恢复")
	return w
}

// aiDockedNow says whether the assistant is the panel docked at the right of the window (not covering it).
func (a *App) aiDockedNow() bool {
	if a.ai == nil || a.test != nil || a.bill != nil || a.agt.log != nil {
		return false
	}
	w := a.sizes().winW
	if a.settings != nil {
		return a.authorBeside(w)
	}
	return w >= layout.DockBreakpoint
}

// terminalsTakeDock is the docked terminals being shown: set aside ones come back, settings that would cover them
// close (not when the window comes in by maximizing: then nothing else changes), and an assistant docked at the right is parked: the terminals take its place, and its width when width is
// set (a terminal opened from a host; a window brought in keeps the width the terminals had).
func (a *App) terminalsTakeDock(width bool) {
	tw := a.terms
	if tw == nil {
		return
	}
	if width && !a.termsBeside() {
		tw.dockW = 0 // opened now: all the overview leaves, not a width dragged before
	}
	tw.hidden = false
	a.slotPushTerm()
	a.fmStow() // the file window docked at the right gives way to them
	if !width && a.settings != nil {
		return // brought in by maximizing the app on the settings: they stay, with their writing assistant
	}
	p := a.ai
	a.settings = nil // the terminals show beside the overview, which the settings replace
	if a.detail != "" {
		a.closeDetail() // a host's detail gives way to the terminals the same way: they take its place
	}
	if p == nil {
		return
	}
	a.parkAI()
	if a.aiParked[scopeKey(p.scope)] == p {
		a.toastMsg = tr("助手已收起，可从右下角「AI助手」恢复")
	}
}

// termAI is the assistant of a terminal tab, as the status bar lists it.
type termAI struct {
	i   int
	tab *termTab
}

// termAIs lists the terminal tabs that have an assistant.
func (a *App) termAIs() []termAI {
	if a.terms == nil {
		return nil
	}
	var out []termAI
	for i, t := range a.terms.tabs {
		if t.ai != nil {
			out = append(out, termAI{i, t})
		}
	}
	return out
}

// termAILabel is the line of a terminal tab's assistant in the status bar's assistant list (the terminal list has the
// hosts' names only).
func termAILabel(t *termTab) string {
	s := t.title + " · " + tr("终端内助手")
	if t.ai.needsAnswer() {
		s += " · " + tr("等你确认")
	}
	return s
}

// showTermAI brings back the terminals on tab i with its assistant open.
func (a *App) showTermAI(i int) {
	tw := a.terms
	if tw == nil || i < 0 || i >= len(tw.tabs) {
		return
	}
	tw.active = i
	tw.aiOpen = true
	a.showTerminals()
}
