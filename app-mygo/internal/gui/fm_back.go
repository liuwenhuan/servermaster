package gui

import (
	"github.com/egoist/mygo/ui"
)

// On a phone the system's back key reaches the file window as its Escape (the window is a page of its own, the one in
// front, so it is the one asked). Without a shortcut of the window's own, back is left to the system, which sends the whole
// app to the background: the file window always has somewhere to go back to (a popup, a folder up, the main window), so on
// a phone it always takes the key. A desktop window is closed by its X, and Escape stays what it was there.

// fmCloseWindow closes the OS window of a file window (tests put a stand-in).
var fmCloseWindow = func(fw *fmWin) {
	if fw.app.fm.dock == fw.hostID {
		fw.app.fmCloseDock()
		return
	}
	fw.mu.Lock()
	w := fw.win
	fw.mu.Unlock()
	if w != nil {
		w.Close()
	}
}

// backKey takes the back key at the window's top level. Behind a dialog the framework does not register it (see claimBack).
func (fw *fmWin) backKey(c *ui.Context) {
	if onPhone() && c.Shortcut(0, ui.KeyEscape) {
		fw.back()
	}
}

// claimBack is called inside a dialog's backdrop: the backdrop's own Escape (an overlay's) closes the dialog, but only a
// shortcut of the window counts as the app taking the key, so this one tells the system that back was taken. The
// overlay's shortcut goes first, so this one only closes the dialog when that did not.
func (fw *fmWin) claimBack(c *ui.Context) {
	if onPhone() && c.Shortcut(0, ui.KeyEscape) {
		fw.back()
	}
}

// firstAsk is the question showing, nil when there is none.
func (fw *fmWin) firstAsk() *fmAsk {
	for _, q := range fw.asks {
		if !q.done {
			return q
		}
	}
	return nil
}

// back is what the back key does, in order: close the dialog on top, go up a folder in the pane that shows, close the window.
func (fw *fmWin) back() {
	defer fw.invalidate()
	switch q := fw.firstAsk(); {
	case fw.input != nil:
		fw.input = nil
	case fw.copyAsk != nil:
		fw.copyAsk = nil
	case q != nil:
		q.answer(fmNo)
	default:
		if p := fw.shownPane(); p.parent() != "" {
			p.open(p.parent())
			return
		}
		fmCloseWindow(fw)
	}
}

// shownPane is the pane the user is in: the one a narrow window shows, else the one used last.
func (fw *fmWin) shownPane() *fmPane {
	if fw.narrowView {
		return fw.panes[fw.narrow]
	}
	return fw.panes[fw.focus]
}
