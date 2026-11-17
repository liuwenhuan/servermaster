package gui

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/i18n"
)

type qselPanel struct {
	name string
	open func(a *App)
	// shut reports whether the panel is closed again.
	open_ func(a *App) bool
}

func qselPanels() []qselPanel {
	return []qselPanel{
		{"none", func(a *App) {}, func(a *App) bool { return true }},
		{"detail", func(a *App) { a.openDetail("hk-cn2-gia") }, func(a *App) bool { return a.detail != "" }},
		{"assistant", func(a *App) { a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll}) }, func(a *App) bool { return a.ai != nil }},
		{"batch", func(a *App) { a.openBatch([]string{"hk-cn2-gia"}) }, func(a *App) bool { return a.batch != nil && !a.batch.minimized }},
		{"tests", func(a *App) { a.openTests([]string{"hk-cn2-gia"}) }, func(a *App) bool { return a.test != nil }},
		{"form", func(a *App) { a.openForm("") }, func(a *App) bool { return a.form != nil }},
		{"billing", func(a *App) { a.openBilling() }, func(a *App) bool { return a.bill != nil }},
		{"agentlog", func(a *App) { a.openAgentLog("hk-cn2-gia") }, func(a *App) bool { return a.agt.log != nil }},
	}
}

func qselSetup(t *testing.T, w int, lang string, dark bool) (*App, *ui.Tester, func()) {
	a := fixture(t)
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	if lang != "zh" {
		a.setLang(lang)
	}
	if dark {
		a.themeMode = ThemeDark
	}
	// ReduceMotion: no entry animations, so the frames that settle runs (each one rasterised in software, which is
	// where nearly all the time of these tests goes) are a few instead of a few dozen; the layout checked is the same.
	tt := ui.NewTesterWith(a.View, w, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	return a, tt, func() { newWindow = old; i18n.Set(i18n.ZH) }
}

// qselVisibleWidths are the widths of the visibility matrix: every breakpoint around the compact bar (760), the docked
// panel (900) and the minimum, and fewer under -race, where each case costs ten times more.
func qselVisibleWidths() []int {
	if raceOn {
		return []int{MinWindowWidth, 760}
	}
	return []int{MinWindowWidth, 500, 600, 640, 720, 759, 760, 899, 900, 1400}
}

func qselDarkWidth(w int) bool {
	if raceOn { // under -race a case costs seconds: colours are checked without it
		return false
	}
	return w == 640 || w == 760
}

func qselClickWidths() []int {
	if raceOn {
		return []int{MinWindowWidth}
	}
	return []int{MinWindowWidth, 640, 899}
}

// qselClickPanels are the panels the click matrix opens. Under -race three of them stand for the seven (the one with
// the same text as the bar, the one that opens beside it, and a plain one): the race detector has nothing to find in
// the others, which only differ in what they draw, and each case costs seconds there.
func qselClickPanels() []qselPanel {
	all := qselPanels()[1:]
	if !raceOn {
		return all
	}
	var out []qselPanel
	for _, p := range all {
		if p.name == "detail" || p.name == "assistant" || p.name == "batch" {
			out = append(out, p)
		}
	}
	return out
}

func qselLabels() []string {
	return []string{tr("执行指令"), tr("助手"), tr("测试"), tr("打开终端"), tr("全选")}
}

// qselCheckBar fails when a button of the bar is cut off by the window or overlaps its neighbour.
func qselCheckBar(t *testing.T, tt *ui.Tester, w int, tag string) {
	t.Helper()
	var prev ui.Rect
	for i, l := range qselLabels() {
		r, ok := tt.Find(l)
		if !ok {
			t.Errorf("%s: %q not shown", tag, l)
			continue
		}
		if r.X < 0 || r.X+r.W > float32(w)+0.5 {
			t.Errorf("%s: %q leaves the window: %+v (window %d)", tag, l, r, w)
		}
		if i > 0 && r.X < prev.X+prev.W-0.5 && r.Y < prev.Y+prev.H && prev.Y < r.Y+r.H {
			t.Errorf("%s: %q overlaps the previous button: %+v vs %+v", tag, l, r, prev)
		}
		prev = r
		if l == tr("全选") && r.X+r.W+4+30+6+14 > float32(w)+0.5 { // the clear button (30 wide) and the bar's right margin
			t.Errorf("%s: the clear button is cut off by the window edge (select-all ends at %v of %d)", tag, r.X+r.W, w)
		}
	}
	if r, ok := tt.Find(fmt.Sprintf(tr("%d 台"), 2)); ok && r.H > 24 {
		t.Errorf("%s: the count wraps onto several lines: %+v", tag, r)
	}
}

// The batch bar of a selection is on screen, whole and unoverlapped, for every panel at every width, theme and language.
func TestQselBarVisibleEverywhere(t *testing.T) {
	for _, lang := range []string{"zh", "en"} {
		for _, w := range qselVisibleWidths() {
			for _, dark := range []bool{false, true} {
				if dark && !qselDarkWidth(w) { // dark changes colours, not geometry: a few widths are enough
					continue
				}
				for _, p := range qselPanels() {
					tag := fmt.Sprintf("%s/%d/dark=%v/%s", lang, w, dark, p.name)
					t.Run(tag, func(t *testing.T) {
						a, tt, done := qselSetup(t, w, lang, dark)
						defer done()
						a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
						p.open(a)
						settle(tt)
						qselCheckBar(t, tt, w, tag)
						if !tt.HasText(fmt.Sprintf(tr("%d 台"), 2)) {
							t.Errorf("%s: no count: %q", tag, tt.Texts())
						}
						if dir := os.Getenv("VPSM_SHOTS"); dir != "" && (dark == (w == 640 || w == 760)) {
							shot(t, tt, fmt.Sprintf("qsel-%s-%d-%s-%s", lang, w, map[bool]string{false: "light", true: "dark"}[dark], p.name))
						}
					})
				}
			}
		}
	}
}

// With a docked terminal (maximized window) the bar stays too.
func TestQselBarWithDockedTerminal(t *testing.T) {
	for _, lang := range []string{"zh", "en"} {
		for _, w := range []int{900, 1400} {
			tag := fmt.Sprintf("%s/%d/terminal", lang, w)
			t.Run(tag, func(t *testing.T) {
				a, tt, done := qselSetup(t, w, lang, false)
				defer done()
				a.maximized = func() bool { return true }
				a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
				a.openTerminal("la-backup")
				settle(tt)
				qselCheckBar(t, tt, w, tag)
				shot(t, tt, fmt.Sprintf("qsel-%s-%d-terminal", lang, w))
			})
		}
	}
}

// A real click on each button of the bar floating over a panel reaches the bar, closes the panel and does the action;
// the selection stays.
func TestQselNarrowClickGoesThrough(t *testing.T) {
	type btn struct {
		label func() string
		ok    func(a *App) bool
	}
	btns := []btn{
		{func() string { return tr("执行指令") }, func(a *App) bool { return a.batch != nil && !a.batch.minimized && len(a.batch.targets) == 2 }},
		{func() string { return tr("助手") }, func(a *App) bool {
			return a.ai != nil && a.ai.scope.Kind == assistant.ScopeSelection && len(a.ai.scope.IDs) == 2
		}},
		{func() string { return tr("测试") }, func(a *App) bool { return a.test != nil && len(a.test.ids) == 2 }},
		{func() string { return tr("全选") }, func(a *App) bool { return len(a.sel) == 5 }},
	}
	for _, lang := range []string{"zh", "en"} {
		for _, w := range qselClickWidths() {
			for _, p := range qselClickPanels() {
				for bi, b := range btns {
					tag := fmt.Sprintf("%s/%d/%s/btn%d", lang, w, p.name, bi)
					t.Run(tag, func(t *testing.T) {
						a, tt, done := qselSetup(t, w, lang, false)
						defer done()
						a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
						p.open(a)
						settle(tt)
						switch {
						case p.name == "assistant" && bi == 1, p.name == "batch" && bi == 0:
							// the panel's own title shows the same text, and Click would take it: click the bar by position
							row, ok := tt.Find(tr("全选"))
							if !ok {
								t.Fatal("no bar")
							}
							if bi == 1 {
								l, _ := tt.Find(tr("执行指令"))
								r, _ := tt.Find(tr("测试"))
								tt.ClickAt((l.X+l.W+r.X)/2, row.Y+row.H/2)
							} else {
								// the leftmost button of the bar: step in from the left edge until a click reaches it
								before := a.batch
								// One Frame per step, not settle: settle advances time and rasterises every frame in
								// software, which made this loop (up to ~60 steps) most of the matrix's running time.
								for x := float32(20); x < row.X && a.batch == before; x += 8 {
									tt.ClickAt(x, row.Y+row.H/2)
									tt.Frame()
								}
							}
						default:
							if err := tt.Click(b.label()); err != nil {
								t.Fatalf("%s: click %q: %v", tag, b.label(), err)
							}
						}
						settle(tt)
						if bi == 3 { // select all is not an opener: the panel stays where it is
							if len(a.sel) != 5 || !p.open_(a) {
								t.Errorf("%s: sel %d, panel open %v", tag, len(a.sel), p.open_(a))
							}
							return
						}
						if !b.ok(a) {
							t.Errorf("%s: action of %q did not happen (detail %q batch %v ai %v test %v sel %d)", tag, b.label(), a.detail, a.batch != nil, a.ai != nil, a.test != nil, len(a.sel))
						}
						// the panel that was open is gone unless it is the one the action opened
						if p.name != "batch" || bi != 0 {
							if p.open_(a) && !b.ok(a) {
								t.Errorf("%s: previous panel still open", tag)
							}
						}
						if a.form != nil || a.bill != nil || a.agt.log != nil || a.detail != "" {
							t.Errorf("%s: panel left behind: form=%v bill=%v log=%v detail=%q", tag, a.form != nil, a.bill != nil, a.agt.log != nil, a.detail)
						}
						if bi != 3 && len(a.sel) != 2 {
							t.Errorf("%s: selection changed to %d", tag, len(a.sel))
						}
					})
				}
			}
		}
	}
}

// Clear (the x button) at narrow width removes the bar and keeps the panel.
func TestQselNarrowClearSelection(t *testing.T) {
	a, tt, done := qselSetup(t, 640, "zh", false)
	defer done()
	a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
	a.openDetail("hk-cn2-gia")
	settle(tt)
	r, ok := tt.Find(tr("全选"))
	if !ok {
		t.Fatal("no bar")
	}
	tt.ClickAt(r.X+r.W+10+15, r.Y+r.H/2) // the x button after "全选"
	settle(tt)
	if len(a.sel) != 0 || a.detail == "" {
		t.Errorf("sel %d detail %q", len(a.sel), a.detail)
	}
	if tt.HasText(tr("执行指令")) {
		t.Error("bar still shown")
	}
}

// The count in the bar and the assistant's scope chip follow the selection: one host, several, a whole group.
func TestQselCountsAndTip(t *testing.T) {
	a, tt, done := qselSetup(t, 1400, "zh", false)
	defer done()
	a.sel["tokyo-web-01"] = true
	settle(tt)
	if !tt.HasText("1 台") {
		t.Errorf("one: %q", tt.Texts())
	}
	a.sel["fra-db-01"], a.sel["hk-cn2-gia"] = true, true
	settle(tt)
	if !tt.HasText("3 台") {
		t.Errorf("group: %q", tt.Texts())
	}
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeSelection, IDs: a.selectedIDs()})
	settle(tt)
	if !tt.HasText("选中 3 台") {
		t.Errorf("chip: %q", tt.Texts())
	}
	tip := a.hostsTip(a.ai.scope.IDs)
	for _, want := range []string{"生产 · tokyo-web-01 · 127.0.0.1", "生产 · fra-db-01 · 127.0.0.1", "生产 · hk-cn2-gia · 127.0.0.1"} {
		if !strings.Contains(tip, want) {
			t.Errorf("tip %q lacks %q", tip, want)
		}
	}
	if err := tt.Click("全选"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("5 台") {
		t.Errorf("all: %q", tt.Texts())
	}
}
