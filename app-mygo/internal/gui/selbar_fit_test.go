package gui

import (
	"fmt"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// qselBarItems are the accessible names of everything the batch bar shows for a selection of n: the count, each action
// and the clear button.
func qselBarItems(n int) []string {
	return append([]string{fmt.Sprintf(tr("%d 台"), n)}, append(qselLabels(), tr("清除选择"))...)
}

// qselBarRects finds the bar's items by their accessible names: the bar sits at the bottom of the window (above the
// status bar), which tells its "打开终端" from the detail panel's one. Bounds come in window pixels: z (the app's zoom)
// turns them back into the layout's DIPs.
func qselBarRects(tt *ui.Tester, h float32, n int, z float32) map[string]ui.Rect {
	out := map[string]ui.Rect{}
	for _, it := range tt.AccessAll() {
		b := ui.Rect{X: it.Bounds.X / z, Y: it.Bounds.Y / z, W: it.Bounds.W / z, H: it.Bounds.H / z}
		for _, l := range qselBarItems(n) {
			if it.Name == l && b.Y > h-statusBarHeight-80 && b.Y < h {
				out[l] = b
			}
		}
	}
	return out
}

// qselFits fails when an item of the bar is missing, empty, outside [0, right) or overlaps its neighbour.
func qselFits(t *testing.T, tt *ui.Tester, h, right, z float32, tag string) map[string]ui.Rect {
	t.Helper()
	rs := qselBarRects(tt, h, 2, z)
	var prev ui.Rect
	for i, l := range qselBarItems(2) {
		r, ok := rs[l]
		if !ok {
			t.Errorf("%s: %q not in the bar", tag, l)
			continue
		}
		if r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > right+0.5 {
			t.Errorf("%s: %q is cut off: %+v (area ends at %v)", tag, l, r, right)
		}
		if i > 0 && r.X < prev.X+prev.W-0.5 {
			t.Errorf("%s: %q overlaps the one before it: %+v vs %+v", tag, l, r, prev)
		}
		if l == qselBarItems(2)[0] && r.H > 24 {
			t.Errorf("%s: the count wraps: %+v", tag, r)
		}
		prev = r
	}
	return rs
}

type qselFitCase struct {
	lang        string
	w           int
	list, dark  bool
	glass       bool
	zoom        float32
	panel, term bool
	wideSheet   bool // the user dragged the docked assistant as wide as it goes: the list keeps minMainW
}

func (k qselFitCase) String() string {
	s := fmt.Sprintf("%s/%d/list=%v", k.lang, k.w, k.list)
	if k.dark {
		s += "/dark"
	}
	if k.glass {
		s += "/glass"
	}
	if k.zoom != 0 {
		s += fmt.Sprintf("/zoom=%v", k.zoom)
	}
	if k.panel {
		s += "/assistant"
	}
	if k.term {
		s += "/terminal"
	}
	if k.wideSheet {
		s += "/widest"
	}
	return s
}

func qselFitCases() []qselFitCase {
	var out []qselFitCase
	widths := []int{MinWindowWidth, 420, 560, 900, 1000, 1200}
	if raceOn {
		widths = []int{MinWindowWidth, 1000}
	}
	for _, lang := range []string{"zh", "en"} {
		for _, list := range []bool{true, false} {
			for _, w := range widths {
				out = append(out, qselFitCase{lang: lang, w: w, list: list})
				if w >= 900 { // the docked assistant leaves the list less than the window
					out = append(out, qselFitCase{lang: lang, w: w, list: list, panel: true})
				}
			}
			out = append(out,
				qselFitCase{lang: lang, w: MinWindowWidth, list: list, dark: true},
				qselFitCase{lang: lang, w: MinWindowWidth, list: list, glass: true},
				qselFitCase{lang: lang, w: minWindowFor(1.5), list: list, zoom: 1.5},
				qselFitCase{lang: lang, w: 1400, list: list, panel: true, zoom: 1.5},
				qselFitCase{lang: lang, w: 1400, list: list, term: true},
				qselFitCase{lang: lang, w: 1000, list: list, panel: true, wideSheet: true},
			)
		}
	}
	return out
}

// The batch bar fits the area it is in — the window, or what a docked assistant or terminal leaves of it — in both
// views, at the minimum width, in English, at 150%, dark and glass: every item is whole and the count stays.
func TestQselBarFitsArea(t *testing.T) {
	for _, k := range qselFitCases() {
		t.Run(k.String(), func(t *testing.T) {
			a, tt, done := qselSetup(t, k.w, k.lang, k.dark)
			defer done()
			if k.glass {
				a.glass = glassRegular
			}
			if k.zoom != 0 {
				a.textScale, a.textScaleSet = k.zoom, true
			}
			a.listView = k.list
			a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
			if k.wideSheet {
				a.sizes().ai = 5000
			}
			if k.panel {
				a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
			}
			if k.term {
				a.maximized = func() bool { return true }
				a.openTerminal("la-backup")
			}
			settle(tt)
			z := float32(1)
			if k.zoom != 0 {
				z = k.zoom
			}
			w, h := float32(k.w)/z, float32(760)/z
			right := a.mainWidth(w)
			if k.panel && right >= w {
				t.Fatalf("assistant not docked: main %v of %v", right, w)
			}
			qselFits(t, tt, h, right, z, k.String())
			if dir := os.Getenv("VPSM_SHOTS"); dir != "" && (k.w == MinWindowWidth || k.panel || k.zoom != 0) {
				shot(t, tt, "qselfit-"+fmt.Sprint(k.lang, "-", k.w, "-", k.list, "-", k.dark, "-", k.glass, "-", k.zoom, "-", k.panel, "-", k.term))
			}
		})
	}
}

// Each item of the fitted bar takes a real click at its centre, in the narrow cases above.
func TestQselBarFitsClick(t *testing.T) {
	type btn struct {
		label func() string // after the language is set
		ok    func(a *App) bool
	}
	for _, k := range []qselFitCase{
		{lang: "en", w: MinWindowWidth, list: true},
		{lang: "zh", w: MinWindowWidth, list: true},
		{lang: "en", w: 900, list: true, panel: true},
		{lang: "en", w: minWindowFor(1.5), list: false, zoom: 1.5},
	} {
		btns := []btn{
			{func() string { return tr("执行指令") }, func(a *App) bool { return a.batch != nil && len(a.batch.targets) == 2 }},
			{func() string { return tr("助手") }, func(a *App) bool { return a.ai != nil && a.ai.scope.Kind == assistant.ScopeSelection }},
			{func() string { return tr("测试") }, func(a *App) bool { return a.test != nil && len(a.test.ids) == 2 }},
			{func() string { return tr("打开终端") }, func(a *App) bool { return a.terms != nil && len(a.terms.tabs) == 2 }},
			{func() string { return tr("全选") }, func(a *App) bool { return len(a.sel) == len(a.servers) }},
			{func() string { return tr("清除选择") }, func(a *App) bool { return len(a.sel) == 0 }},
		}
		for _, b := range btns {
			tag := k.String() + "/" + b.label()
			t.Run(tag, func(t *testing.T) {
				a, tt, done := qselSetup(t, k.w, k.lang, false)
				defer done()
				if k.zoom != 0 {
					a.textScale, a.textScaleSet = k.zoom, true
				}
				a.listView = k.list
				a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
				if k.panel {
					a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
				}
				settle(tt)
				z := float32(1)
				if k.zoom != 0 {
					z = k.zoom
				}
				r, ok := qselBarRects(tt, 760/z, 2, z)[b.label()]
				if !ok {
					t.Fatalf("%s: not in the bar", tag)
				}
				tt.ClickAt((r.X+r.W/2)*z, (r.Y+r.H/2)*z) // ClickAt takes window pixels, as the bounds came
				settle(tt)
				if !b.ok(a) {
					t.Errorf("%s: click at %+v did nothing (sel %d)", tag, r, len(a.sel))
				}
			})
		}
	}
}

// The widest docked sheet leaves the list exactly minMainW: the case above really is the narrowest area.
func TestQselBarWidestSheetLeavesMin(t *testing.T) {
	a, tt, done := qselSetup(t, 1000, "en", false)
	defer done()
	a.sizes().ai = 5000
	a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	settle(tt)
	if m := a.mainWidth(1000); m != minMainW {
		t.Errorf("main %v, want %v", m, float32(minMainW))
	}
}
