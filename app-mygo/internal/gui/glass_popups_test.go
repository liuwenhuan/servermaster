package gui

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The popups added with the assistant's input box, the file window, the costs and the grouping are glass when the
// look is on, and unchanged when it is off. Each popup is opened once and drawn at every level: off, regular and
// clear. Glass shows the backdrop through a frosted, tinted pane, so the box of a text on the popup differs from the
// same box drawn with the look off, where it is the opaque panel colour.

// glassRegion is the pixels of the logical rectangle r of the tester's image.
func glassRegion(tt *ui.Tester, logicalW float32, r ui.Rect) []uint8 {
	img := tt.Image()
	sc := float32(img.Bounds().Dx()) / logicalW
	var out []uint8
	for y := int(r.Y * sc); y < int((r.Y+r.H)*sc); y++ {
		for x := int(r.X * sc); x < int((r.X+r.W)*sc); x++ {
			if !(image.Point{X: x, Y: y}).In(img.Bounds()) {
				continue
			}
			o := img.PixOffset(x, y)
			out = append(out, img.Pix[o], img.Pix[o+1], img.Pix[o+2])
		}
	}
	return out
}

// glassMeanDiff is the mean difference of two regions, per channel.
func glassMeanDiff(a, b []uint8) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	sum := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		sum += d
	}
	return float64(sum) / float64(len(a))
}

// glassPopup draws an open popup at every level and checks that the box r (where the popup's surface shows) changes
// when the look is on, and that off it is what it was. name names the screenshots.
func glassPopup(t *testing.T, a *App, tt *ui.Tester, logicalW float32, name string, r func() ui.Rect) {
	t.Helper()
	glassPopupAgain(t, a, tt, logicalW, name, nil, nil, r)
}

// glassPopupAgain is glassPopup for a popup that is opened again at each level (open), and closed before the level
// changes (shut): a menu, which closes as the window around its button is built anew.
func glassPopupAgain(t *testing.T, a *App, tt *ui.Tester, logicalW float32, name string, open, shut func(), r func() ui.Rect) {
	t.Helper()
	at := func(lvl int) []uint8 {
		t.Helper()
		if shut != nil {
			shut()
			settle(tt)
		}
		a.setGlass(lvl)
		settle(tt)
		if open != nil {
			open()
			settle(tt)
		}
		box := r()
		if box.W <= 0 || box.H <= 0 {
			t.Fatalf("%s: nothing to measure", name)
		}
		return glassRegion(tt, logicalW, box)
	}
	off := at(glassOff)
	shot(t, tt, "glass-"+name+"-off")
	least := 1.5
	if name == "ai-auto-light" {
		least = 0.5 // the menu lies on the plain white of the wide assistant: little of the backdrop shows through
	}
	for _, lvl := range []int{glassRegular, glassClear} {
		on := at(lvl)
		shot(t, tt, "glass-"+name+"-"+glassNames[lvl])
		if d := glassMeanDiff(off, on); d < least {
			t.Errorf("%s: the popup looks the same with the glass %s as with it off (mean difference %.2f)", name, glassNames[lvl], d)
		}
	}
	if d := glassMeanDiff(off, at(glassOff)); d > 0.5 {
		t.Errorf("%s: the look off is not what it was (mean difference %.2f)", name, d)
	}
}

func glassFind(t *testing.T, tt *ui.Tester, s string) func() ui.Rect {
	return func() ui.Rect {
		t.Helper()
		r, ok := tt.Find(s)
		if !ok {
			t.Fatalf("%q not shown: %q", s, tt.Texts())
		}
		return r
	}
}

// glassMenuItem is the box of an item of the menu drawn in the window.
func glassMenuItem(t *testing.T, tt *ui.Tester, name string) func() ui.Rect {
	return func() ui.Rect {
		t.Helper()
		for _, r := range []ui.Role{ui.RoleMenuItem, ui.RoleMenuItemCheckBox, ui.RoleMenuItemRadio} {
			if info, ok := tt.AccessByRole(r, name); ok {
				return info.Bounds
			}
		}
		t.Fatalf("menu item %q not on screen", name)
		return ui.Rect{}
	}
}

func glassAccess(t *testing.T, tt *ui.Tester, name string) func() ui.Rect {
	return func() ui.Rect {
		t.Helper()
		info, ok := tt.Access(name)
		if !ok {
			t.Fatalf("%q not on screen", name)
		}
		return info.Bounds
	}
}

func glassThemes(t *testing.T, fn func(t *testing.T, dark bool, tag string)) {
	for _, dark := range []bool{false, true} {
		tag := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(tag, func(t *testing.T) { fn(t, dark, tag) })
	}
}

func glassDark(a *App, tt *ui.Tester, dark bool) {
	if dark {
		a.setTheme(ThemeDark)
		tt.SetDark(true)
		settle(tt)
	}
}

// The assistant's menus and history panel, the status bar's menu, the group-by menu and its tip below.
func TestGlassPopupsAssistantAndOverview(t *testing.T) {
	glassThemes(t, func(t *testing.T, dark bool, tag string) {
		a, _ := composerApp(t)
		histSeed(t, a)
		tt := ui.NewTester(a.View, 1100, 760)
		glassDark(a, tt, dark)
		a.openAssistant(tokyo)
		pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
		settle(tt)
		p := a.ai

		// The auto-run menu (the model menu is the same panel: menuPanel).
		if err := tt.Click("自动执行：只读自动"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		glassPopup(t, a, tt, 1100, "ai-auto-"+tag, glassFind(t, tt, "本对话的自动执行"))
		p.comp.autoOpen = false

		// The history panel.
		p.comp.histOpen = true
		settle(tt)
		glassPopup(t, a, tt, 1100, "ai-hist-"+tag, glassFind(t, tt, tr("Enter 填入")))
		p.comp.histOpen = false
		settle(tt)

		// The status bar's menu of the open conversations.
		before := strings.Join(tt.Texts(), "\n")
		if err := tt.Click("AI助手"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		item := ""
		for _, s := range tt.Menu() {
			if s != "" && !strings.Contains(before, s) {
				item = s
				break
			}
		}
		if item == "" {
			t.Fatalf("no item of the status bar's menu to measure: %q", tt.Menu())
		}
		openAI := func() {
			if err := tt.Click("AI助手"); err != nil {
				t.Fatal(err)
			}
		}
		glassPopupAgain(t, a, tt, 1100, "statusbar-menu-"+tag, openAI, tt.CloseMenu, glassMenuItem(t, tt, item))
		tt.CloseMenu()
		settle(tt)
		a.closePanel()
		settle(tt)

		// The group-by menu.
		before = strings.Join(tt.Texts(), "\n")
		if err := tt.Click("分组方式"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		item = ""
		for _, s := range tt.Menu() {
			if s != "" && !strings.Contains(before, s) {
				item = s
				break
			}
		}
		if item == "" {
			t.Fatalf("no item of the group-by menu to measure: %q", tt.Menu())
		}
		openGB := func() {
			if err := tt.Click("分组方式"); err != nil {
				t.Fatal(err)
			}
		}
		glassPopupAgain(t, a, tt, 1100, "groupby-menu-"+tag, openGB, tt.CloseMenu, glassMenuItem(t, tt, item))
		tt.CloseMenu()
		settle(tt)

		// The group-by button's tip, shown below it.
		tt.Move(600, 740) // off the button, whose tip shows since the menu closed under the pointer
		settle(tt)
		tip := fmt.Sprintf(tr("分组方式：%s"), a.curGroupBy().Label())
		if got := strings.Join(hoverTip(t, tt, a.curGroupBy().Label()), "\n"); !strings.Contains(got, tip) {
			t.Fatalf("hover shows %q", got)
		}
		glassPopup(t, a, tt, 1100, "groupby-tip-"+tag, glassFind(t, tt, tip))
	})
}

// The cost entry's tooltip at the bottom left.
func TestGlassPopupsBillingTip(t *testing.T) {
	glassThemes(t, func(t *testing.T, dark bool, tag string) {
		a, _, _, _ := m34App(t)
		a.refreshBilling()
		tt := ui.NewTester(a.View, 1100, 700)
		glassDark(a, tt, dark)
		settle(tt)
		got := strings.Join(hoverTip(t, tt, "费用 · 本月 ¥193.84"), "\n")
		if !strings.Contains(got, "按币种：") {
			t.Fatalf("hover shows %q", got)
		}
		glassPopup(t, a, tt, 1100, "billing-tip-"+tag, glassFind(t, tt, billTip(a.billSum)))
	})
}

// The file window: its panes over the glass backdrop, the right pane's switch menu and a dialog.
func TestGlassPopupsFileWindow(t *testing.T) {
	glassThemes(t, func(t *testing.T, dark bool, tag string) {
		a, _, _ := fmRig(t)
		fw := a.fmGet("tokyo-web-01")
		tt := ui.NewTester(fw.view, 1100, 660)
		glassDark(a, tt, dark)
		fmPump(t, a, tt, "panes", fmLoaded(fw))
		settle(tt)

		// Without a backdrop the panes' glass only shows the plain window colour behind it.
		glassPopup(t, a, tt, 1100, "fm-window-"+tag, func() ui.Rect { return ui.Rect{X: 20, Y: 120, W: 300, H: 380} })

		before := strings.Join(tt.Texts(), "\n")
		if err := tt.Click("切换"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		item := ""
		for _, s := range tt.Menu() {
			if s != "" && !strings.Contains(before, s) {
				item = s
				break
			}
		}
		if item == "" {
			t.Fatalf("no item of the switch menu to measure: %q", tt.Menu())
		}
		openSw := func() {
			if err := tt.Click("切换"); err != nil {
				t.Fatal(err)
			}
		}
		glassPopupAgain(t, a, tt, 1100, "fm-switch-menu-"+tag, openSw, tt.CloseMenu, glassMenuItem(t, tt, item))
		tt.CloseMenu()
		settle(tt)

		fw.newFolder(fw.panes[0])
		settle(tt)
		glassPopup(t, a, tt, 1100, "fm-input-"+tag, glassAccess(t, tt, tr("新建文件夹")))
	})
}
