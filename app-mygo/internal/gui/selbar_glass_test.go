package gui

import (
	"fmt"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The batch bar of the selection follows the glass look: with it on, the bar is a pane of glass that shows what is
// behind it, not the fixed inverse (Fg) block it is with the look off. The bar is drawn alone over a fixed field of
// vivid stripes (no glass backdrop of the app, which would change the pixels by itself), at every level, in both
// themes and in a normal and a narrow width, so that only the bar's own surface can change the pixels measured.

// selbarStripes paints the fixed backdrop: vivid vertical bands, the same with the glass on and off.
func selbarStripes(c *ui.Context) {
	cols := []ui.Color{ui.RGB(235, 60, 60), ui.RGB(60, 190, 90), ui.RGB(60, 110, 235), ui.RGB(240, 200, 50)}
	ui.Box(c.Key("selbar-stripes")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().
		Draw(func(p *ui.Painter, r ui.Rect) {
			for i, x := 0, r.X; x < r.X+r.W; i, x = i+1, x+24 {
				p.Fill(ui.Rect{X: x, Y: r.Y, W: 24, H: r.H}, cols[i%len(cols)], 0)
			}
		})
}

// selbarRig shows the batch bar of two selected hosts at the bottom of a w wide view.
func selbarRig(a *App, w, h int) *ui.Tester {
	a.sel = map[string]bool{"tokyo-web-01": true, "fra-db-01": true}
	return ui.NewTesterWith(func(c *ui.Context) {
		tk := a.tokens()
		c.SetTheme(uiTheme(tk, c.Preferences()))
		ui.Column(c).Fill().Background(tk.Win).Font(fontUI).FontSize(13).TextColor(tk.Fg).Children(func() {
			selbarStripes(c)
			ui.Column(c.Key("selbar-over-stripes")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() {
				ui.Spacer(c)
				a.selectionBar(c, tk, float32(w))
			})
		})
	}, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
}

func selbarLum(r, g, b uint8) float64 {
	ch := func(v uint8) float64 {
		f := float64(v) / 255
		if f <= 0.03928 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(r) + 0.7152*ch(g) + 0.0722*ch(b)
}

// selbarContrast is the contrast ratio between the lightest and the darkest pixel of the box r: where a text sits,
// that is the text against what is under it.
func selbarContrast(tt *ui.Tester, logicalW float32, r ui.Rect) float64 {
	px := glassRegion(tt, logicalW, r)
	lo, hi := 2.0, -1.0
	for i := 0; i+2 < len(px); i += 3 {
		l := selbarLum(px[i], px[i+1], px[i+2])
		lo, hi = min(lo, l), max(hi, l)
	}
	if hi < 0 {
		return 0
	}
	return (hi + 0.05) / (lo + 0.05)
}

func selbarRect(t *testing.T, tt *ui.Tester, s string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(s)
	if !ok {
		t.Fatalf("%q not shown: %q", s, tt.Texts())
	}
	return r
}

// A click on a button of the bar still reaches it: select all selects every host, clear empties the selection.
func selbarClickable(t *testing.T, a *App, tt *ui.Tester, tag string) {
	t.Helper()
	if err := tt.Click(tr("全选")); err != nil {
		t.Errorf("%s: select all can't be clicked: %v", tag, err)
	} else if len(a.sel) != len(a.servers) {
		t.Errorf("%s: select all selected %d of %d", tag, len(a.sel), len(a.servers))
	}
	settle(tt)
	if err := tt.Click(tr("清除选择")); err != nil {
		t.Errorf("%s: clear can't be clicked: %v", tag, err)
	} else if len(a.sel) != 0 {
		t.Errorf("%s: clear left %d selected", tag, len(a.sel))
	}
	a.sel = map[string]bool{"tokyo-web-01": true, "fra-db-01": true}
	settle(tt)
}

func TestSelectionBarFollowsGlass(t *testing.T) {
	for _, w := range []float32{900, 360} {
		for _, dark := range []bool{false, true} {
			name := fmt.Sprintf("%s-%.0f", map[bool]string{false: "light", true: "dark"}[dark], w)
			t.Run(name, func(t *testing.T) {
				a := fixture(t)
				tt := selbarRig(a, int(w), 140)
				glassDark(a, tt, dark)
				settle(tt)

				// Where the bar's own surface shows: from its left edge to its text, over the text's height.
				at := func(lvl int) []uint8 {
					t.Helper()
					a.setGlass(lvl)
					settle(tt)
					txt := selbarRect(t, tt, "2 台")
					if c := selbarContrast(tt, w, txt); c < 3 {
						t.Errorf("glass %s: the count is hard to read (contrast %.1f)", glassNames[lvl], c)
					}
					if w >= 760 {
						if c := selbarContrast(tt, w, selbarRect(t, tt, tr("执行指令"))); c < 3 {
							t.Errorf("glass %s: the label is hard to read (contrast %.1f)", glassNames[lvl], c)
						}
					}
					selbarClickable(t, a, tt, glassNames[lvl])
					txt = selbarRect(t, tt, "2 台")
					return glassRegion(tt, w, ui.Rect{X: txt.X - 6, Y: txt.Y - 4, W: txt.W + 6, H: txt.H + 8})
				}
				off := at(glassOff)
				shot(t, tt, "selbar-glass-"+name+"-off")
				for _, lvl := range []int{glassRegular, glassClear} {
					on := at(lvl)
					shot(t, tt, "selbar-glass-"+name+"-"+glassNames[lvl])
					if d := glassMeanDiff(off, on); d < 1.5 {
						t.Errorf("the batch bar looks the same with the glass %s as with it off (mean difference %.2f)", glassNames[lvl], d)
					}
				}
				if d := glassMeanDiff(off, at(glassOff)); d > 0.5 {
					t.Errorf("the look off is not what it was (mean difference %.2f)", d)
				}
			})
		}
	}
}

// Over a panel that covers the window the bar floats in a shell of its own: with the glass on, the shell lets what is
// behind it show (the margin around the bar is the window's, with the field of the glass look), instead of an opaque
// block of the window colour.
func TestSelectionBarOverCoveringPanelFollowsGlass(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTesterWith(a.View, 420, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	a.sel = map[string]bool{"tokyo-web-01": true, "fra-db-01": true}
	a.openDetail("tokyo-web-01")
	settle(tt)
	if !a.panelOpen() || a.docks(420) {
		t.Fatalf("the detail should cover the window (open %v)", a.panelOpen())
	}
	clr, ok := tt.Access(tr("清除选择"))
	if !ok {
		t.Fatalf("the batch bar is not shown: %q", tt.Texts())
	}
	// The shell's margin to the left of the bar (8 wide at this width), over the bar's height.
	strip := ui.Rect{X: 0, Y: clr.Bounds.Y - 6, W: 6, H: clr.Bounds.H + 12}
	at := func(lvl int) []uint8 {
		t.Helper()
		a.setGlass(lvl)
		settle(tt)
		return glassRegion(tt, 420, strip)
	}
	off := at(glassOff)
	shot(t, tt, "selbar-glass-cover-off")
	for _, lvl := range []int{glassRegular, glassClear} {
		on := at(lvl)
		shot(t, tt, "selbar-glass-cover-"+glassNames[lvl])
		if d := glassMeanDiff(off, on); d < 1.5 {
			t.Errorf("the shell of the bar over a covering panel hides what is behind it with the glass %s (mean difference %.2f)", glassNames[lvl], d)
		}
	}
	if d := glassMeanDiff(off, at(glassOff)); d > 0.5 {
		t.Errorf("the look off is not what it was (mean difference %.2f)", d)
	}
}
