package gui

// The windows that take the right of the main window — a host's terminal, an assistant, a host's file window — are
// remembered in the order they were shown, newest last. Opening one never closes the one it replaces: that one is set
// aside (the terminal stays connected, the assistant is parked, the file window keeps its folders and transfers). Closing
// the one on show brings back the one shown before it, and so on back, whatever order they were opened in.

// slotRef is one window of that list: kind "term" (the terminal of host key), "ai" (the assistant of scope key) or "file"
// (the file window of host key).
type slotRef struct{ kind, key string }

// slotPush notes that a window is shown now: it goes to the end of the list, once.
func (a *App) slotPush(kind, key string) {
	a.slotDrop(kind, key)
	a.slots = append(a.slots, slotRef{kind, key})
}

// slotDrop forgets a window: it is closed.
func (a *App) slotDrop(kind, key string) {
	out := a.slots[:0]
	for _, e := range a.slots {
		if e != (slotRef{kind, key}) {
			out = append(out, e)
		}
	}
	a.slots = out
}

// slotBack shows the window that was on show before the one that just closed: the newest of the list that is still there.
// Those that are gone are dropped on the way.
func (a *App) slotBack() {
	if a.isPhone() {
		return
	}
	for len(a.slots) > 0 {
		e := a.slots[len(a.slots)-1]
		if a.slotShow(e) {
			return
		}
		a.slots = a.slots[:len(a.slots)-1]
	}
}

// slotShow brings one window of the list back; false when it is not there any more.
func (a *App) slotShow(e slotRef) bool {
	switch e.kind {
	case "file":
		fw := a.fm.wins[e.key]
		if fw == nil || fw.hasWindow() {
			return false
		}
		a.fmDockOn(fw)
		a.picked = e.key
		return true
	case "term":
		tw := a.terms
		if tw == nil || !tw.docked {
			return false
		}
		for i, t := range tw.tabs {
			if t.serverID == e.key && !t.closing {
				tw.active = i
				a.terminalsTakeDock(true)
				a.picked = e.key
				return true
			}
		}
	case "ai":
		if p := a.aiParked[e.key]; p != nil {
			a.openAssistant(p.scope)
			if len(p.scope.IDs) == 1 {
				a.picked = p.scope.IDs[0]
			}
			return true
		}
	}
	return false
}

// slotPushTerm notes the terminal of the active tab as the one on show.
func (a *App) slotPushTerm() {
	if tw := a.terms; tw != nil && tw.active >= 0 && tw.active < len(tw.tabs) {
		a.slotPush("term", tw.tabs[tw.active].serverID)
	}
}

// closeAIShown is the user closing the assistant on show (its × or Esc): the window shown before it comes back.
func (a *App) closeAIShown() {
	p := a.ai
	a.closeAI()
	if p != nil {
		a.slotDrop("ai", scopeKey(p.scope))
		a.slotBack()
	}
}
