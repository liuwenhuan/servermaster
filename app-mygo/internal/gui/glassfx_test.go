package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The glass comes back at the level last on (the appearance button turns it on at that level).
func TestGlassToggleRemembersLevel(t *testing.T) {
	a := fixture(t)
	if a.glassOn() {
		t.Fatal("the glass look starts off")
	}
	a.toggleGlass()
	if a.glass != glassRegular || a.setting(keyGlass, "") != "regular" {
		t.Fatalf("glass %d saved %q", a.glass, a.setting(keyGlass, ""))
	}
	a.toggleGlass()
	if a.glassOn() || a.setting(keyGlass, "") != "off" {
		t.Fatalf("glass %d saved %q", a.glass, a.setting(keyGlass, ""))
	}
	a.setGlass(glassClear)
	a.toggleGlass()
	a.toggleGlass()
	if a.glass != glassClear {
		t.Fatalf("the toggle should return to clear, got %d", a.glass)
	}
}

func TestGlassSettingPageAndDarkAndPanels(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 760)
	a.openSettings("外观")
	settle(tt)
	wantTexts(t, tt, "液态玻璃", "玻璃效果", "关", "标准", "清透")
	if err := tt.Click("标准"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.glass != glassRegular {
		t.Fatalf("glass %d", a.glass)
	}
	shot(t, tt, "glass-settings")
	a.settings = nil
	a.setTheme(ThemeDark)
	a.openDetail("tokyo-web-01")
	settle(tt)
	shot(t, tt, "glass-regular-dark-detail")
	a.setGlass(glassClear)
	settle(tt)
	shot(t, tt, "glass-clear-dark-detail")
	a.setTheme(ThemeLight)
	a.openForm("")
	settle(tt)
	shot(t, tt, "glass-clear-light-form")
}

func TestGlassSettingByActionReloads(t *testing.T) {
	a := fixture(t)
	a.saveSetting(keyGlass, "clear")
	a.loadPrefs() // what ReloadSettings runs on the UI thread after settings.set
	if a.glass != glassClear {
		t.Fatalf("glass %d", a.glass)
	}
	a.saveSetting(keyGlass, "nonsense")
	a.loadPrefs()
	if a.glass != glassOff {
		t.Fatalf("an unknown value means off, got %d", a.glass)
	}
}
