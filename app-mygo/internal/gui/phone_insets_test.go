package gui

import (
	"testing"

	"github.com/egoist/mygo"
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

// The terminals that cover a phone are not a modal overlay: Android asks at once whether the content took its back, and the
// toolkit counts only the window's own Escape shortcut for that (a modal overlay switches those off, and an overlay's own
// shortcut is not counted), so the app would go to the background as well. Back is taken by the window instead, and
// does what it did: sets the terminals aside, sessions kept.
func TestPhoneTerminalBackIsTakenByTheWindow(t *testing.T) {
	a, tt, _, _ := phoneRig(t)
	if !a.termsDocked() || !a.isPhone() {
		t.Fatal("the rig has the terminals open on a phone")
	}
	if !a.backHasWork(390) {
		t.Fatal("with the terminals open there is something to go back from")
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if !a.terms.hidden || len(a.terms.tabs) != 1 {
		t.Fatalf("back should set the terminal aside and keep the session: hidden=%v tabs=%d", a.terms.hidden, len(a.terms.tabs))
	}
	if a.backHasWork(390) {
		t.Error("nothing is left to go back from: the next back leaves the app")
	}
	// the controls of the terminal still work without a modal layer: the key row and the tab bar are there and tappable
	a.showTerminals()
	settle(tt)
	if _, ok := tt.Find("Esc"); !ok {
		t.Fatalf("the key row is missing: %q", tt.Texts())
	}
	// and the overview below does not take the taps meant for the terminal
	for _, n := range tt.AccessAll() {
		if n.Name == "添加" && n.Role == ui.RoleButton && n.Bounds.Y < 90 && n.Bounds.W > 0 {
			// the add button of the overview lies under the terminal's tab bar: it must not be reachable
			if err := tt.Click("添加"); err == nil && a.form != nil {
				t.Error("a tap meant for the terminal's tab bar reached the overview below")
			}
		}
	}
}

// On a phone the detail's three buttons use short words; on a desktop the long one.
func TestDetailTerminalButtonWordByPlatform(t *testing.T) {
	for _, phone := range []bool{true, false} {
		a := fixture(t)
		old := onPhone
		onPhone = func() bool { return phone }
		t.Cleanup(func() { onPhone = old })
		tt := ui.NewTester(a.View, 390, 1500)
		a.openDetail("tokyo-web-01")
		settle(tt)
		// the card's own icon button (small, behind a phone's covering panel) is named 打开终端 too: only the wide text
		// buttons of the detail count
		wide := func(name string) bool {
			for _, r := range byName(tt, name) {
				if r.W > 60 {
					return true
				}
			}
			return false
		}
		short, long := wide("终端"), wide("打开终端")
		if phone && (!short || long) {
			t.Errorf("phone: the short word, not the long one (short=%v long=%v)", short, long)
		}
		if !phone && (short && !long) {
			t.Errorf("desktop keeps 打开终端 (short=%v long=%v)", short, long)
		}
	}
}

// The cycle totals lose their label on a phone and keep it on a desktop.
func TestCycleTextByPlatform(t *testing.T) {
	a := fixture(t)
	ti := trafficInfo{RX: 155_200_000_000, TX: 183_100_000_000}
	old := onPhone
	t.Cleanup(func() { onPhone = old })
	onPhone = func() bool { return false }
	if got := a.cycleTextFor(ti, true); got != "本周期 ↑183.1G ↓155.2G" {
		t.Errorf("desktop: %q", got)
	}
	onPhone = func() bool { return true }
	if got := a.cycleTextFor(ti, true); got != "↑183.1G ↓155.2G" {
		t.Errorf("phone: %q", got)
	}
	if got := a.cycleTextFor(ti, false); got != "↑— ↓—" {
		t.Errorf("phone without data: %q", got)
	}
}

// A panel that covers the phone's window (the detail, a form, the tests) is left by the window's Escape, which is what the
// system back key sends: an overlay's own shortcut is not seen by it, and back would leave the app instead.
func TestPhoneBackClosesTheCoveringPanel(t *testing.T) {
	old := onPhone
	onPhone = func() bool { return true }
	t.Cleanup(func() { onPhone = old })
	a := fixture(t)
	tt := ui.NewTester(a.View, 390, 800)
	settle(tt)
	if a.backHasWork(390) {
		t.Fatal("at the overview back is left to the system")
	}
	a.openDetail("tokyo-web-01")
	settle(tt)
	if !a.backHasWork(390) {
		t.Fatal("with the detail open there is something to go back from")
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if a.detail != "" {
		t.Fatalf("back should close the detail, still %q", a.detail)
	}
	if a.backHasWork(390) {
		t.Error("nothing is left to go back from")
	}
	a.openForm("")
	settle(tt)
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if a.form != nil {
		t.Error("back should close the form")
	}
}

// The system bars' icons follow what is under them: light over the dark theme and over the terminals, dark otherwise.
func TestPhoneSystemBarIconsFollowWhatIsUnderThem(t *testing.T) {
	old := onPhone
	onPhone = func() bool { return true }
	t.Cleanup(func() { onPhone = old })
	a := fixture(t)
	var asked []mygo.BarStyle
	a.setBars = func(s mygo.BarStyle) { asked = append(asked, s) }
	a.themeMode = ThemeLight
	tt := ui.NewTester(a.View, 390, 800)
	settle(tt)
	if len(asked) != 1 || asked[0] != mygo.BarStyleDark {
		t.Fatalf("a light overview wants dark icons, asked %v", asked)
	}
	a.themeMode = ThemeDark
	settle(tt)
	if got := asked[len(asked)-1]; got != mygo.BarStyleLight {
		t.Errorf("the dark theme wants light icons, asked %v", asked)
	}
	a.themeMode = ThemeLight
	settle(tt)
	n := len(asked)
	settle(tt)
	if len(asked) != n {
		t.Errorf("an unchanged style must not be asked again: %v", asked)
	}
}

func TestPhoneSystemBarIconsAreLightOverTheTerminal(t *testing.T) {
	a, tt, _, _ := phoneRig(t)
	var asked []mygo.BarStyle
	a.setBars = func(s mygo.BarStyle) { asked = append(asked, s) }
	a.themeMode = ThemeLight
	a.barStyle = ""
	settle(tt)
	if len(asked) == 0 || asked[len(asked)-1] != mygo.BarStyleLight {
		t.Errorf("the terminal covers the window: light icons, asked %v", asked)
	}
}
