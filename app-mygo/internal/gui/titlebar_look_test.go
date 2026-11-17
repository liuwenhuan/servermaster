package gui

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// titleBarButtons are the accessible names of the title bar's buttons, left to right.
func titleBarButtons(a *App) []string {
	return []string{a.lookTip(), tr("设置"), tr("最小化"), tr("最大化"), tr("关闭")}
}

// The title bar's buttons are squares of titleBtnSize, titleBarGap apart (the separator aside), in the window and
// not overlapping; the separate glass button is gone.
func TestTitleBarButtonsAreSquare(t *testing.T) {
	for _, lang := range []string{"zh", "en"} {
		a, tt, done := qselSetup(t, MinWindowWidth, lang, false)
		var prev ui.Rect
		for i, n := range titleBarButtons(a) {
			in, ok := tt.AccessByRole(ui.RoleButton, n)
			if !ok {
				t.Fatalf("%s: %q not in the title bar", lang, n)
			}
			r := in.Bounds
			if r.Y > titleBarHeight || r.W != titleBtnSize || r.H != titleBtnSize {
				t.Errorf("%s: %q is %+v, want a %d square in the title bar", lang, n, r, titleBtnSize)
			}
			if r.X+r.W > float32(MinWindowWidth) {
				t.Errorf("%s: %q leaves the %d wide window: %+v", lang, n, MinWindowWidth, r)
			}
			if i > 0 {
				gap := r.X - (prev.X + prev.W)
				want := float32(titleBarGap)
				if i == 2 { // the separator before the window's buttons
					want = 2*titleBarGap + 1 + 2*4
				}
				if gap < 0 || gap > want+0.5 {
					t.Errorf("%s: %q is %v after the button before it, want %v", lang, n, gap, want)
				}
			}
			prev = r
		}
		for _, old := range []string{tr("液态玻璃"), tr("切换浅色/深色")} {
			if _, ok := tt.AccessByRole(ui.RoleButton, old); ok {
				t.Errorf("%s: the title bar still has %q", lang, old)
			}
		}
		done()
	}
}

// The appearance button steps light → light glass → dark → dark glass → light, saving the theme and the glass as the
// settings page does (which shows the same), with an icon and a tip for each; the choice survives a restart.
func TestLookButtonCycles(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	type st struct {
		theme, glass string
		look         int
		tip          string
	}
	want := []st{
		{"light", "regular", lookLightGlass, "外观：浅色·玻璃（点击切换到 深色）"},
		{"dark", "off", lookDark, "外观：深色（点击切换到 深色·玻璃）"},
		{"dark", "regular", lookDarkGlass, "外观：深色·玻璃（点击切换到 浅色）"},
		{"light", "off", lookLight, "外观：浅色（点击切换到 浅色·玻璃）"},
	}
	if a.look() != lookLight || a.lookTip() != want[3].tip {
		t.Fatalf("starts at %d %q", a.look(), a.lookTip())
	}
	for i, w := range want {
		if err := tt.Click(a.lookTip()); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if a.look() != w.look || a.setting(keyTheme, "") != w.theme || a.setting(keyGlass, "") != w.glass || a.lookTip() != w.tip {
			t.Fatalf("click %d: look %d theme %q glass %q tip %q, want %+v", i+1, a.look(), a.setting(keyTheme, ""), a.setting(keyGlass, ""), a.lookTip(), w)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, w.tip); !ok {
			t.Fatalf("click %d: no button named %q", i+1, w.tip)
		}
		shot(t, tt, fmt.Sprintf("look-%d", w.look))
	}

	// The settings page shows what the button chose, and what is chosen there the button goes on from.
	if err := tt.Click(a.lookTip()); err != nil { // light glass
		t.Fatal(err)
	}
	a.openSettings("外观")
	settle(tt)
	if a.settings.themeIdx != int(ThemeLight) || a.settings.glassIdx != glassRegular {
		t.Fatalf("settings show theme %d glass %d", a.settings.themeIdx, a.settings.glassIdx)
	}
	if err := tt.Click("清透"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	a.settings = nil
	settle(tt)
	for range 2 { // dark, then dark glass: back at the level last used, clear
		if err := tt.Click(a.lookTip()); err != nil {
			t.Fatal(err)
		}
		settle(tt)
	}
	if a.look() != lookDarkGlass || a.glass != glassClear {
		t.Fatalf("look %d glass %d, want dark glass at clear", a.look(), a.glass)
	}

	// A restart comes back the same.
	b := New(a.Core)
	b.isDark = func() bool { return false }
	b.loadPrefs()
	if b.look() != lookDarkGlass || b.glass != glassClear || b.themeMode != ThemeDark {
		t.Fatalf("after a restart: look %d glass %d theme %d", b.look(), b.glass, b.themeMode)
	}

	// Restarted with the glass off, the button still turns it back on at clear.
	b.cycleLook() // light, glass off
	if b.look() != lookLight || b.setting(keyGlassLast, "") != "clear" {
		t.Fatalf("look %d, remembered %q", b.look(), b.setting(keyGlassLast, ""))
	}
	c := New(a.Core)
	c.isDark = func() bool { return false }
	c.loadPrefs()
	ct := ui.NewTester(c.View, 1100, 760)
	settle(ct)
	if err := ct.Click(c.lookTip()); err != nil {
		t.Fatal(err)
	}
	settle(ct)
	if c.look() != lookLightGlass || c.glass != glassClear || c.setting(keyGlass, "") != "clear" {
		t.Fatalf("after a restart with the glass off: look %d glass %d", c.look(), c.glass)
	}
	// Glass set by the assistant (ui.glass, then a reload) is what comes back next.
	c.saveSetting(keyGlass, "regular")
	c.loadPrefs()
	c.setGlass(glassOff)
	c.loadPrefs()
	if c.glassLast != glassRegular || c.setting(keyGlassLast, "") != "regular" {
		t.Fatalf("glassLast %d saved %q after the assistant chose regular", c.glassLast, c.setting(keyGlassLast, ""))
	}
}

// With the theme following the system the button starts from what the system shows, and makes it explicit.
func TestLookButtonFromSystemTheme(t *testing.T) {
	for _, sysDark := range []bool{false, true} {
		a := fixture(t)
		a.isDark = func() bool { return sysDark }
		a.setTheme(ThemeSystem)
		tt := ui.NewTester(a.View, 1100, 760)
		settle(tt)
		start := lookLight
		if sysDark {
			start = lookDark
		}
		if a.look() != start {
			t.Fatalf("system dark %v: look %d", sysDark, a.look())
		}
		a.themeAnimAt = time.Time{}
		if err := tt.Click(a.lookTip()); err != nil {
			t.Fatal(err)
		}
		if a.look() != start+1 || a.themeMode == ThemeSystem || a.dark() != sysDark {
			t.Fatalf("system dark %v: after a click look %d theme %d", sysDark, a.look(), a.themeMode)
		}
		if !a.themeAnimAt.IsZero() {
			t.Errorf("system dark %v: following the system → explicit %v faded although nothing changed", sysDark, sysDark)
		}
	}
}

// minWidthTexts are texts of the bars that must show whole at the minimum width: as wide as in a roomier window.
func minWidthTexts() []string {
	return []string{"ServerMaster", tr("全部"), "4/5", tr("添加"), tr("费用"), tr("终端"), tr("AI助手"), fmt.Sprintf(tr("%d 台"), 2)}
}

// At the minimum width — Chinese and English, cards and list, dark glass, 150% — nothing of the title bar, the tool
// row, the batch bar or the status bar leaves the window, overlaps or is cut short.
func TestMinimumWidthCutsNothing(t *testing.T) {
	type kase struct {
		lang      string
		list      bool
		darkGlass bool
		zoom      float32
	}
	var ks []kase
	for _, lang := range []string{"zh", "en"} {
		for _, list := range []bool{false, true} {
			ks = append(ks, kase{lang, list, false, 0}, kase{lang, list, true, 0}, kase{lang, list, false, 1.5})
		}
	}
	for _, k := range ks {
		name := fmt.Sprintf("%s/list=%v/darkglass=%v/zoom=%v", k.lang, k.list, k.darkGlass, k.zoom)
		t.Run(name, func(t *testing.T) {
			z := float32(1)
			if k.zoom != 0 {
				z = k.zoom
			}
			widths := map[string]float32{}
			for _, w := range []int{scaledMin(399, z), minWindowFor(z)} { // 399: the status bar's labels are the same
				a, tt, done := qselSetup(t, w, k.lang, k.darkGlass)
				if k.darkGlass {
					a.glass = glassRegular
				}
				if k.zoom != 0 {
					a.textScale, a.textScaleSet = k.zoom, true
				}
				a.listView = k.list
				a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
				settle(tt)
				for _, s := range minWidthTexts() {
					r, ok := tt.Find(s)
					if !ok {
						t.Fatalf("w=%d: %q not shown", w, s)
					}
					if w == minWindowFor(z) {
						if r.W < widths[s]-0.5 {
							t.Errorf("%q is cut short at the minimum width: %v wide, %v at %d", s, r.W, widths[s], scaledMin(399, z))
						}
						if r.X < 0 || r.X+r.W > float32(w)+0.5 {
							t.Errorf("%q leaves the window: %+v", s, r)
						}
					} else {
						widths[s] = r.W
					}
				}
				if w == minWindowFor(z) {
					flcAudit(t, tt, w, 760, z, name)
					qselFits(t, tt, 760/z, float32(w)/z, z, name)
					shot(t, tt, "minw-"+fmt.Sprint(k.lang, "-", k.list, "-", k.darkGlass, "-", k.zoom))
				}
				done()
			}
		})
	}
}
