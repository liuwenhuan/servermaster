package gui

import (
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// resetFontGlobals puts the package-wide font lists back after a test.
func resetFontGlobals(t *testing.T) {
	t.Helper()
	applyFontFamilies("", "")
	t.Cleanup(func() { applyFontFamilies("", "") })
}

func TestTextScaleClamp(t *testing.T) {
	cases := map[string]float32{"": 1, "abc": 1, "1": 1, "1.1": 1.1, "9": maxTextScale, "1.31": maxTextScale, "0.5": minTextScale, "-2": 1, "0": 1, "NaN": 1, "Inf": 1}
	for in, want := range cases {
		if got := parseTextScale(in); math.Abs(float64(got-want)) > 1e-6 {
			t.Errorf("parseTextScale(%q) = %v, want %v", in, got, want)
		}
	}
	if clampTextScale(2) != maxTextScale || clampTextScale(0.1) != minTextScale {
		t.Error("clampTextScale")
	}
	if textScalePercent(1.1) != "110%" || textScalePercent(0.9) != "90%" {
		t.Error(textScalePercent(1.1), textScalePercent(0.9))
	}
	for _, l := range textScaleLevels {
		if l.v < minTextScale || l.v > maxTextScale {
			t.Errorf("level %v outside the bounds", l.v)
		}
	}
}

func TestTextScalePersistsAndTamperedValueIsClamped(t *testing.T) {
	resetFontGlobals(t)
	a := fixture(t)
	a.setTextScale(1.2)
	if v := a.setting(keyTextScale, ""); v != "1.2" {
		t.Fatalf("stored %q", v)
	}
	a.setTextScale(5) // never stored out of range
	if v := a.setting(keyTextScale, ""); v != "1.3" {
		t.Fatalf("stored %q after 5", v)
	}
	// restart: a new App on the same store reads it back
	a.saveSetting(keyTextScale, "1.1")
	b := New(a.Core)
	b.loadPrefs()
	if b.textScale != 1.1 {
		t.Fatalf("after restart %v", b.textScale)
	}
	// a hand-edited value is clamped on load
	a.saveSetting(keyTextScale, "42")
	b.loadPrefs()
	if b.textScale != maxTextScale {
		t.Fatalf("tampered 42 -> %v", b.textScale)
	}
	a.saveSetting(keyTextScale, "junk")
	b.loadPrefs()
	if b.textScale != 1 {
		t.Fatalf("junk -> %v", b.textScale)
	}
}

func TestFontFamilyFallbackChainAndUnknownIgnored(t *testing.T) {
	resetFontGlobals(t)
	base := fontUI
	if applyFontFamilies("No Such Font 9000", "") {
		t.Fatal("an unknown family must change nothing")
	}
	if fontUI != base {
		t.Fatalf("fontUI %q", fontUI)
	}
	fams := fontChoices(false)
	if len(fams) == 0 {
		t.Skip("no system fonts here")
	}
	if !applyFontFamilies(fams[0], "") {
		t.Fatal("a real family should change the list")
	}
	if !strings.HasSuffix(fontUI, base) || !strings.HasPrefix(fontUI, fams[0]+", ") {
		t.Fatalf("the default list must stay behind the chosen family for CJK fallback: %q", fontUI)
	}
	if curFontUI != fams[0] {
		t.Fatal(curFontUI)
	}
	for _, n := range fontChoices(false) {
		if symbolFont.MatchString(n) {
			t.Errorf("symbol font %q listed", n)
		}
	}
	for _, n := range fontChoices(true) {
		if !fontFamilyExists(n, true) {
			t.Errorf("%q is not monospaced", n)
		}
	}
}

func TestTextScaleMakesTextBiggerInTester(t *testing.T) {
	resetFontGlobals(t)
	a := fixture(t)
	tt := ui.NewTesterWith(a.View, 1300, 2400, testTextScaleOpts(1))
	settle(tt)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	r1, ok := tt.Find("界面字体")
	if !ok {
		t.Fatalf("no 界面字体 in %q", tt.Texts())
	}
	a.setTextScale(1.3)
	settle(tt)
	r2, ok := tt.Find("界面字体")
	if !ok {
		t.Fatal("lost 界面字体")
	}
	if !(r2.H > r1.H*1.15) {
		t.Errorf("text did not grow: %v -> %v", r1, r2)
	}
	if !tt.HasText("130%") {
		t.Errorf("no percent shown in %q", tt.Texts())
	}
	// the desktop's own text scale (the helper's route) also zooms, until the user chooses
	b := fixture(t)
	t2 := ui.NewTesterWith(b.View, 1300, 2400, testTextScaleOpts(1.3))
	settle(t2)
	if err := t2.Click("设置"); err != nil {
		t.Fatal(err)
	}
	settle(t2)
	r3, _ := t2.Find("界面字体")
	if math.Abs(float64(r3.H-r2.H)) > 1 {
		t.Errorf("system scale 1.3 height %v vs setting 1.3 %v", r3.H, r2.H)
	}
	if testTextScaleOpts(9).Preferences.TextScale != maxTextScale {
		t.Error("helper must clamp")
	}
}

func TestFontSettingsPageFitsAtMaxAndNarrow(t *testing.T) {
	resetFontGlobals(t)
	for _, dark := range []bool{false, true} {
		for _, w := range []int{MinWindowWidth, 420, 700, 1300} {
			a := fixture(t)
			a.setTextScale(maxTextScale)
			if dark {
				a.themeMode = ThemeDark
			}
			tt := ui.NewTesterWith(a.View, w, 2600, testTextScaleOpts(1))
			settle(tt)
			if err := tt.Click("设置"); err != nil {
				t.Fatal(err)
			}
			settle(tt)
			_ = tt.Click("外观")
			settle(tt)
			for _, s := range []string{"字体大小", "恢复默认", "界面字体", "等宽字体", "特大", "130%"} {
				r, ok := tt.Find(s)
				if !ok {
					t.Errorf("w%d dark=%v: %q not on the page", w, dark, s)
					continue
				}
				if r.X < 0 || r.X+r.W > float32(w)+0.5 {
					t.Errorf("w%d dark=%v: %q at x=%v w=%v overflows the window", w, dark, s, r.X, r.W)
				}
			}
			if os.Getenv("VPSM_SHOTS") != "" && (w == MinWindowWidth || w == 1300) {
				name := "font-" + map[bool]string{false: "light", true: "dark"}[dark] + "-max-" + strconv.Itoa(w)
				shot(t, tt, name)
			}
		}
	}
}

func TestResetFonts(t *testing.T) {
	resetFontGlobals(t)
	a := fixture(t)
	a.setTextScale(1.2)
	a.resetFonts()
	if a.textScale != 1 || a.setting(keyTextScale, "") != "1" || a.setting(keyFont, "x") != "" {
		t.Fatal(a.textScale, a.setting(keyTextScale, ""))
	}
}

// The font pickers show "system default" in the language of the moment: switching the language relabels it (on a
// Chinese Windows the label stayed "System default" after switching from English).
func TestFontPickerDefaultFollowsTheLanguage(t *testing.T) {
	resetFontGlobals(t)
	a := fixture(t)
	a.setLang("en")
	t.Cleanup(func() { a.setLang("zh") })
	tt := ui.NewTester(a.View, 1300, 1600)
	settle(tt)
	if err := tt.Click("Settings"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	_ = tt.Click("Appearance")
	settle(tt)
	if a.settings.fontSel != [2]string{"System default", "Default monospaced font"} {
		t.Fatalf("english: %q", a.settings.fontSel)
	}
	a.setLang("zh")
	settle(tt)
	if a.settings.fontSel != [2]string{"系统默认", "默认等宽字体"} {
		t.Fatalf("after switching to Chinese: %q", a.settings.fontSel)
	}
	if a.setting(keyFont, "") != "" {
		t.Error("relabelling changed the font setting")
	}
	// A family chosen elsewhere (the assistant, "restore defaults") shows in the box too.
	fams := fontChoices(false)
	if len(fams) == 0 {
		t.Skip("no font families on this machine")
	}
	a.setFontFamily(false, fams[0])
	settle(tt)
	if a.settings.fontSel[0] != fams[0] {
		t.Errorf("box %q, font %q", a.settings.fontSel[0], fams[0])
	}
	a.resetFonts()
	settle(tt)
	if a.settings.fontSel[0] != "系统默认" {
		t.Errorf("after restore defaults the box shows %q", a.settings.fontSel[0])
	}
}
