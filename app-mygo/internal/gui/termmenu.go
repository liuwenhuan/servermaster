package gui

import (
	"github.com/egoist/mygo/ui"

	terminal "github.com/vpsmaster/app-mygo/internal/termui"
)

// termMenu is the menu a secondary click opened in a terminal in a tmux session (termmouse.go): where it was, what
// was on the clipboard of this computer then (read once, as the menu opens), and whether it is open.
type termMenu struct {
	at   mouseCell
	text string
	open bool
}

func (t *termTab) setRaw(f func([]byte)) {
	t.mu.Lock()
	t.raw = f
	t.mu.Unlock()
}

func (t *termTab) sendRaw(p []byte) {
	t.mu.Lock()
	f := t.raw
	t.mu.Unlock()
	if f != nil {
		f(p)
	}
}

// rightClickMenu is what a secondary click does in a terminal whose program takes the mouse (tmux): on the window's
// thread, a menu opens at the click.
func (tw *TermWindow) rightClickMenu(tab *termTab) func(at mouseCell) {
	return func(at mouseCell) {
		tw.update(func() { tab.rmenu = &termMenu{at: at, text: clipRead(), open: true} })
	}
}

// termMenu draws the menu of a secondary click, if one is open, from a point at the click over the terminal tv: Paste
// from this computer's clipboard (what is pasted is what was on it as the menu opened), and tmux's own menu, which is
// the click as the program would have had it.
func (tw *TermWindow) termMenu(c *ui.Context, tk *Tokens, t *termTab, tv ui.Element) {
	m := t.rmenu
	if m == nil {
		return
	}
	if !m.open { // closed by a choice, a press outside or Escape
		t.rmenu = nil
		return
	}
	var x, y float32
	if term := t.getTerm(); term != nil {
		cols, rows := terminal.GridSize(term)
		if b := tv.Bounds(); cols > 0 && rows > 0 {
			x = (float32(m.at.col) - 0.5) * b.W / float32(cols)
			y = (float32(m.at.row) - 0.5) * b.H / float32(rows)
		}
	}
	anchor := ui.Box(c.Key("tmenu")).Absolute().Left(x).Top(y).Size(1, 1)
	anchor.PopoverMenuButton(func(menu *ui.Menu) {
		if menu.Item(tr("粘贴")).Disabled(m.text == "").Chosen() {
			if term := t.getTerm(); term != nil {
				terminal.PasteText(term, m.text)
			}
		}
		menu.Separator()
		if menu.Item(tr("tmux 菜单…")).Chosen() {
			t.sendRaw(rightClickReport(m.at))
		}
	}, tw.menuOptions(tk, &m.open))
}

// menuOptions is the app's menu look, opened and closed by *open.
func (tw *TermWindow) menuOptions(tk *Tokens, open *bool) ui.PopoverMenuButtonOptions {
	o := tw.app.menuLook(tk)
	o.Open = open
	return o
}
