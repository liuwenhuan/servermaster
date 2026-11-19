package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// On a phone the system draws over the top (status bar), the bottom (gesture bar) and, while it shows, the keyboard. What
// the app draws in an overlay has to stay clear of them, or its buttons lie under the system's and cannot be tapped.

func TestPhoneTerminalStaysClearOfTheSystemBars(t *testing.T) {
	a, tt, _, _ := phoneRig(t)
	_ = a
	const top, bottom = 28, 24
	tt.SetInsets(top, 0, bottom, 0)
	settle(tt)
	back := byName(tt, "返回")
	if len(back) == 0 {
		t.Fatalf("no back button: %q", tt.Texts())
	}
	if back[0].Y < top {
		t.Errorf("the tab bar starts at %v, under the status bar (%v)", back[0].Y, float32(top))
	}
	esc, ok := tt.Find("Esc")
	if !ok {
		t.Fatalf("no key row: %q", tt.Texts())
	}
	if esc.Y+esc.H > 780-bottom+0.5 {
		t.Errorf("the key row ends at %v, under the gesture bar (%v)", esc.Y+esc.H, float32(780-bottom))
	}
}

// With the keyboard up the key row sits right above it, still in sight.
func TestPhoneTerminalKeyRowIsAboveTheKeyboard(t *testing.T) {
	_, tt, _, _ := phoneRig(t)
	const keyboard = 310 // the bottom inset while the soft keyboard shows
	tt.SetInsets(28, 0, keyboard, 0)
	settle(tt)
	esc, ok := tt.Find("Esc")
	if !ok {
		t.Fatalf("the key row is gone with the keyboard up: %q", tt.Texts())
	}
	if esc.Y+esc.H > 780-keyboard+0.5 {
		t.Errorf("the key row (%v) is under the keyboard (starting at %v)", esc.Y+esc.H, float32(780-keyboard))
	}
	if esc.H < 20 {
		t.Errorf("the key row is squeezed: %v", esc)
	}
}

// A sheet that covers the window narrow (the detail, a panel) ends above the status bar, not under it.
func TestPhoneSheetEndsAboveTheStatusBar(t *testing.T) {
	a, tt, _, _ := phoneRig(t)
	a.terms.hidden = true
	tt.SetInsets(28, 0, 24, 0)
	a.openDetail("tokyo-web-01")
	settle(tt)
	r, ok := tt.Find("AI助手")
	if !ok {
		t.Fatalf("no status bar: %q", tt.Texts())
	}
	bar := []ui.Rect{r}
	for i := 0; i < 12; i++ { // scroll the sheet to its end
		tt.Wheel(200, 400, 0, 600)
		tt.Frame()
	}
	settle(tt)
	last := byName(tt, "传文件")
	if len(last) == 0 {
		t.Fatalf("no action buttons at the end of the detail: %q", tt.Texts())
	}
	b := last[len(last)-1]
	if b.Y+b.H > bar[0].Y+0.5 {
		t.Errorf("the last buttons end at %v, under the status bar that starts at %v", b.Y+b.H, bar[0].Y)
	}
}

// A phone shows no window controls.
func TestPhoneTitleBarHasNoWindowControls(t *testing.T) {
	_, tt, _, _ := phoneRig(t)
	tt.SetInsets(28, 0, 24, 0)
	settle(tt)
	for _, n := range []string{"最小化", "最大化", "关闭"} {
		if len(byName(tt, n)) != 0 {
			// the terminal's own close button is named 关闭全部终端; a bare 关闭 is the window's
			t.Errorf("%s: a phone has no window to control", n)
		}
	}
	_ = ui.Rect{}
}

// Escape is the system's back on a phone: taken while the terminals, a covering panel or the settings are open, and left
// to the system at the overview, so back there leaves the app.
func TestPhoneBackIsLeftToTheSystemAtTheOverview(t *testing.T) {
	a, tt, _, _ := phoneRig(t)
	a.terms.hidden = true
	settle(tt)
	if a.backHasWork(390) {
		t.Fatal("nothing to go back from at the overview")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.settings != nil || a.panelOpen() {
		t.Fatal("something opened")
	}
	// the terminal overlay takes it and sets itself aside
	a.showTerminals()
	settle(tt)
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if !a.terms.hidden {
		t.Error("back should set the terminal aside")
	}
	// a covering detail closes by it
	a.openDetail("tokyo-web-01")
	settle(tt)
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if a.detail != "" {
		t.Errorf("back should close the detail: %q", a.detail)
	}
	// so does the settings page
	a.openSettings("")
	settle(tt)
	if !a.backHasWork(390) {
		t.Error("the settings page has something to go back from")
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if a.settings != nil {
		t.Error("back should close the settings")
	}
}

// A settings row whose control is as wide as the row puts the control under the label, and the label keeps a line of its own
// (it used to be squeezed to a letter a line: "Int / erf / ac / e").
func TestSettingsRowDoesNotSqueezeTheLabelOnAPhone(t *testing.T) {
	a := fixture(t)
	a.setLang("en")
	tt := ui.NewTester(a.View, 340, 780) // a phone with a large font is this narrow in layout units
	a.openSettings("")
	settle(tt)
	r, ok := tt.Find("Interface theme")
	if !ok {
		t.Fatalf("no theme row: %q", tt.Texts())
	}
	if r.H > 40 {
		t.Errorf("the label is squeezed into %v lines (%+v)", int(r.H/16), r)
	}
	if r.W < 90 {
		t.Errorf("the label is only %v wide", r.W)
	}
}

// In view mode a host's status dot keeps its color (nothing can be selected, so it is no checkbox and not greyed).
func TestViewModeKeepsTheStatusDot(t *testing.T) {
	a := fixture(t)
	a.viewMode.Store(true)
	tt := ui.NewTester(a.View, 1100, 800)
	settle(tt)
	for _, n := range tt.AccessAll() {
		if n.Name == "选择" && n.Role == ui.RoleButton && !n.Disabled {
			t.Errorf("a select control is live in view mode: %+v", n.Bounds)
		}
	}
	a.toggleSel("tokyo-web-01")
	if len(a.sel) != 0 {
		t.Error("selected a host in view mode")
	}
}
