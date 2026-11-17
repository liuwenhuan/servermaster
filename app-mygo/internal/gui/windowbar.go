package gui

import (
	"math"
	"reflect"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The window has no system title bar: the app draws its own bar and its own minimize / maximize / close
// buttons, so they can never sit on top of the tool buttons. Two things follow from that.
//   - The tool buttons live in the bar, and a button swallows the press, so the bar cannot be dragged from
//     there. barState lets a press on a tool button that moves more than a few pixels move the window
//     instead (and then it is no click).
//   - Window controls are drawn at the far right and always reserve their own width.

var iRestore = icon(`<rect x="3.5" y="5.5" width="7" height="7" rx="1"/><path d="M5.5 5.5v-2h7v7h-2"/>`, ``)

const dragSlop = 4 // pixels a press may move before it becomes a window drag

// barState tracks a press-and-move that started on a tool button of a title bar.
type barState struct {
	win    *mygo.Window
	sum    float32 // how far the current press has moved
	moved  bool    // that press became a window drag: it is no click
	native bool    // the window manager took the drag over
}

// startNativeDrag hands the window to the window manager's own move, as a press on a bare bar does. mygo keeps
// that behind the window's unexported native handle, so it is reached by reflection; false when it is not there.
func startNativeDrag(win *mygo.Window) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	f := reflect.ValueOf(win).Elem().FieldByName("native")
	if !f.IsValid() || f.IsNil() {
		return false
	}
	n := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
	m := n.MethodByName("StartDrag")
	if !m.IsValid() {
		return false
	}
	m.Call(nil)
	return true
}

// drag is called for every tool button of a bar, after it was built.
func (s *barState) drag(b ui.Element) {
	if s == nil || s.win == nil {
		return
	}
	dx, dy, ok := b.Dragged()
	if !ok {
		if !b.Pressed() {
			s.sum, s.moved, s.native = 0, false, false
		}
		return
	}
	s.sum += float32(math.Abs(float64(dx)) + math.Abs(float64(dy)))
	if s.sum <= dragSlop {
		return
	}
	s.moved = true
	if s.native {
		return // the window manager is moving it
	}
	if startNativeDrag(s.win) {
		s.native = true
		return
	}
	x, y := s.win.Position() // fallback: follow the pointer ourselves
	s.win.SetPosition(x+int(math.Round(float64(dx))), y+int(math.Round(float64(dy))))
}

// clicked is Clicked for a tool button of a bar: a press that dragged the window is not a click.
func (s *barState) clicked(b ui.Element) bool {
	return b.Clicked() && (s == nil || !s.moved)
}

// windowControls draws minimize, maximize/restore and close in the app's own style.
func windowControls(c *ui.Context, tk *Tokens, win *mygo.Window, fg, hover ui.Color) {
	ui.Box(c).Size(1, 16).Shrink(0).Background(tk.Line).Margin(0, 4)
	btn := func(svg *ui.SVG, tip string, danger bool) bool {
		b := ui.ButtonBase(c).Size(titleBtnSize, titleBtnSize).Radius(7).Shrink(0).Tooltip(tip).Cursor(ui.CursorPointer).Center()
		col := fg
		if b.Hovered() {
			if danger {
				b.Background(tk.Bad)
				col = ui.RGBA(255, 255, 255, 255)
			} else {
				b.Background(hover)
			}
		}
		b.Children(func() { ui.Icon(c, svg).FontSize(14).TextColor(col) })
		b.Label(tip)
		return b.Clicked()
	}
	if btn(iMin, tr("最小化"), false) && win != nil {
		win.Minimize()
	}
	max, tip := iMax, tr("最大化")
	if win != nil && win.IsMaximized() {
		max, tip = iRestore, tr("还原")
	}
	if btn(max, tip, false) && win != nil {
		win.ToggleMaximize()
	}
	if btn(iX, tr("关闭"), true) && win != nil {
		win.Close()
	}
}
