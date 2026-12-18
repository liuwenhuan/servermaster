package gui

import (
	"strconv"

	"github.com/egoist/mygo/ui"
)

// Sizes the user dragged the docked panels to. They are pure layout preferences, stored in the setting table
// (registered as not-open in the actions package: they are not something the assistant should change).
const (
	keyWAI     = "ui.w_ai"      // docked assistant / tests / agent log sheet width
	keyWSheet  = "ui.w_sheet"   // docked detail / form / billing sheet width
	keyWTermAI = "ui.w_term_ai" // the assistant beside a terminal
	keyHInput  = "ui.h_input"   // the assistant's input area height
)

const (
	minSheetW   = 320
	minMainW    = 360 // what the overview keeps when a sheet is docked
	minTermAIW  = 280
	minInputH   = 40
	defInputMax = 120
	gripSize    = 7
)

// panelSizes holds the dragged sizes (0 = the default) and the window width last seen.
type panelSizes struct {
	loaded                  bool
	ai, sheet, termAI, inpH float32
	winW, termW             float32 // the window, and the terminal window the assistant sits in
	inpNow                  float32 // the input's height as last laid out
	drag                    string  // key of the grip being dragged; its size is saved when the drag ends
}

func (a *App) sizes() *panelSizes {
	s := &a.psz
	if !s.loaded {
		s.loaded = true
		s.ai = float32(a.settingFloat(keyWAI, 0))
		s.sheet = float32(a.settingFloat(keyWSheet, 0))
		s.termAI = float32(a.settingFloat(keyWTermAI, 0))
		s.inpH = float32(a.settingFloat(keyHInput, 0))
	}
	return s
}

func (a *App) saveSize(key string, v float32) {
	if v <= 0 {
		v = 0
	}
	a.saveSetting(key, strconv.FormatFloat(float64(v), 'f', 0, 32))
}

// sheetMax is the widest a docked sheet may be: it never takes the overview's last minMainW.
func (s *panelSizes) sheetMax(def float32) float32 {
	if s.winW <= 0 {
		return max(def, 720)
	}
	return max(minSheetW, s.winW-minMainW)
}

func clampF(v, lo, hi float32) float32 { return max(lo, min(v, hi)) }

// aiSheetKind reports whether the docked panel is the wide kind (assistant, tests, agent log).
func (a *App) aiSheetKind() bool { return a.ai != nil || a.test != nil || a.agt.log != nil }

// sheetWidth is the docked panel width: the assistant, settings and tests get the wider sheet; the user may drag it.
func (a *App) sheetWidth() float32 {
	if a.phoneSplit() {
		return a.phoneSheetWidth()
	}
	s := a.sizes()
	def, user := layout.SheetWidth, s.sheet
	if a.aiSheetKind() {
		def, user = layout.AISheetWidth, s.ai
		if p := a.ai; p != nil && p.slotW > 0 {
			user = p.slotW // in the place of the docked terminals: their width (termswap.go)
		}
	}
	if user <= 0 {
		if s.winW >= layout.DockBreakpoint && a.settings == nil {
			return s.sheetMax(def) // docked: the overview keeps its narrowest, the panel takes the rest
		}
		return def
	}
	return clampF(user, minSheetW, s.sheetMax(def))
}

// termPanelWidth is the assistant beside a terminal in a window total wide.
func (a *App) termPanelWidth(total float32) float32 {
	def := min(layout.TerminalPanelWidth, total)
	u := a.sizes().termAI
	if u <= 0 {
		return def
	}
	return clampF(u, minTermAIW, max(minTermAIW, total-320))
}

// inputHeights is the min and max height of the assistant's input.
func (a *App) inputHeights(winH float32) (lo, hi float32) {
	u := a.sizes().inpH
	if u <= 0 {
		return minInputH, defInputMax
	}
	u = clampF(u, minInputH, a.inputMax(winH))
	return u, u
}

// inputMax keeps at least a third of the window (and 180px) for the conversation.
func (a *App) inputMax(winH float32) float32 {
	if winH <= 0 {
		return 360
	}
	return max(minInputH, min(480, winH-max(winH/3, 180)-150))
}

// grip is a thin drag handle laid over an edge of its parent. It returns how far the pointer went since the last
// frame (dx for a vertical bar, dy for a horizontal one), whether the user double-clicked it, and saves through
// save(key) when a drag ends. place positions the handle inside its parent.
func (a *App) grip(c *ui.Context, tk *Tokens, key, label string, vertical bool, place func(ui.Element) ui.Element) (delta float32, reset bool) {
	g := ui.Box(c.Key(key))
	if vertical {
		g.Cursor(ui.CursorResizeEW)
	} else {
		g.Cursor(ui.CursorResizeNS)
	}
	g.Label(label)
	place(g)
	s := &a.psz
	dx, dy, dragging := g.Dragged()
	if dragging {
		s.drag = key
		if vertical {
			delta = dx
		} else {
			delta = dy
		}
	}
	on := g.Hovered() || dragging
	g.Children(func() {
		line := ui.Box(c.Key(key + "-line")).Absolute().Background(tk.Accent).Radius(1).PassThrough()
		if vertical {
			line.Left((gripSize - 2) / 2).Width(2).Top(0).Bottom(0)
		} else {
			line.Top((gripSize - 2) / 2).Height(2).Left(0).Right(0)
		}
		if on {
			line.Opacity(0.8)
		} else {
			line.Opacity(0)
		}
	})
	if !dragging && s.drag == key {
		s.drag = ""
		a.gripEnded(key)
	}
	return delta, g.DoubleClicked()
}

// gripEnded stores the size a drag ended on.
func (a *App) gripEnded(key string) {
	s := &a.psz
	switch key {
	case "grip-ai":
		a.saveSize(keyWAI, s.ai)
	case "grip-sheet":
		a.saveSize(keyWSheet, s.sheet)
	case "grip-termai":
		a.saveSize(keyWTermAI, s.termAI)
	case "grip-input":
		a.saveSize(keyHInput, s.inpH)
	}
}

// sheetGrip is the draggable left edge of the docked sheet.
func (a *App) sheetGrip(c *ui.Context, tk *Tokens) {
	s := a.sizes()
	ai := a.aiSheetKind()
	key := "grip-sheet"
	if ai {
		key = "grip-ai"
	}
	d, reset := a.grip(c, tk, key, tr("拖动调整面板宽度，双击恢复"), true, func(e ui.Element) ui.Element {
		return e.Absolute().Left(0).Top(0).Bottom(0).Width(gripSize)
	})
	w := a.sheetWidth()
	switch {
	case reset:
		if a.ai != nil {
			a.ai.slotW = 0
		}
		if ai {
			s.ai = 0
		} else {
			s.sheet = 0
		}
		a.gripEnded(key)
	case d != 0:
		w = clampF(w-d, minSheetW, s.sheetMax(w))
		if a.ai != nil {
			a.ai.slotW = 0 // dragged: the user's width from now on
		}
		if ai {
			s.ai = w
		} else {
			s.sheet = w
		}
	}
}

// inputGrip is the draggable line between the conversation and the input: up makes the input taller.
func (a *App) inputGrip(c *ui.Context, tk *Tokens, winH float32) {
	s := a.sizes()
	d, reset := a.grip(c, tk, "grip-input", tr("拖动调整输入框高度，双击恢复"), false, func(e ui.Element) ui.Element {
		return e.Absolute().Left(0).Right(0).Top(-3).Height(gripSize)
	})
	switch {
	case reset:
		s.inpH = 0
		a.gripEnded("grip-input")
	case d != 0:
		base := s.inpH
		if base <= 0 {
			base = max(s.inpNow, minInputH)
		}
		s.inpH = clampF(base-d, minInputH, a.inputMax(winH))
	}
}

// termGrip is the draggable left edge of the assistant beside a terminal.
func (a *App) termGrip(c *ui.Context, tk *Tokens, total float32) {
	s := a.sizes()
	d, reset := a.grip(c, tk, "grip-termai", tr("拖动调整助手宽度，双击恢复"), true, func(e ui.Element) ui.Element {
		return e.Absolute().Left(0).Top(0).Bottom(0).Width(gripSize)
	})
	switch {
	case reset:
		s.termAI = 0
		a.gripEnded("grip-termai")
	case d != 0:
		s.termAI = clampF(a.termPanelWidth(total)-d, minTermAIW, max(minTermAIW, total-320))
	}
}
