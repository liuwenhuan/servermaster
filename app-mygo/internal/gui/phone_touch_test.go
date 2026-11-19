package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A finger needs about 38 DIP: on a phone the buttons of the app are at least that tall, and on a desktop they keep the
// sizes of the design.

// touchPhone sets onPhone for the test.
func touchPhone(t *testing.T, phone bool) {
	t.Helper()
	old := onPhone
	onPhone = func() bool { return phone }
	t.Cleanup(func() { onPhone = old })
}

// firstRect is the topmost accessible element with the name, or fails.
func firstRect(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	rs := byName(tt, name)
	if len(rs) == 0 {
		t.Fatalf("no %q: %q", name, tt.Texts())
	}
	return rs[0]
}

// The shared button helpers: 26 tall on a desktop, 38 on a phone.
func TestPhoneTouchButtonHelpers(t *testing.T) {
	for _, phone := range []bool{false, true} {
		touchPhone(t, phone)
		a := fixture(t)
		tt := ui.NewTester(func(c *ui.Context) {
			tk := a.tokens()
			c.SetTheme(uiTheme(tk, c.Preferences()))
			ui.Column(c).Fill().Background(tk.Panel).Font(fontUI).FontSize(13).TextColor(tk.Fg).Padding(20).Gap(10).Children(func() {
				smallButton(c, tk, "small", nil)
				accentButton(c, tk, "accent", nil)
				dangerButton(c, tk, "danger", false)
				chip(c, tk, "k", "chipped", false)
				pillTabs(c, tk, []string{"tab-a", "tab-b"}, 0)
			})
		}, 360, 640)
		settle(tt)
		for _, n := range []struct {
			name         string
			desktop, min float32
		}{{"small", 26, 38}, {"accent", 26, 38}, {"danger", 26, 38}, {"chipped", 26, 38}, {"tab-a", 28, 38}} {
			r := firstRect(t, tt, n.name)
			want := n.desktop
			if phone {
				want = n.min
			}
			if r.H != want {
				t.Errorf("phone=%v: %q is %v tall, want %v", phone, n.name, r.H, want)
			}
		}
	}
}

// The icon buttons of the title bar: 30x30 on a desktop (the grid of the window controls), 38x38 on a phone.
func TestPhoneTouchIconButtons(t *testing.T) {
	for _, phone := range []bool{false, true} {
		touchPhone(t, phone)
		a := fixture(t)
		w := 1300
		if phone {
			w = 390
		}
		tt := ui.NewTester(a.View, w, 780)
		settle(tt)
		r := firstRect(t, tt, "设置")
		want := float32(30)
		if phone {
			want = 38
		}
		if r.W != want || r.H != want {
			t.Errorf("phone=%v: the settings button is %vx%v, want %vx%v", phone, r.W, r.H, want, want)
		}
		if phone && r.Y+r.H > titleBarHeight {
			t.Errorf("the button (%+v) does not fit the %v tall title bar", r, titleBarHeight)
		}
	}
}

// The select dot of a card keeps its 18x18 look and a 36x36 hit area on a phone, and the card's header does not grow.
func TestPhoneTouchSelectDot(t *testing.T) {
	heights := map[bool]float32{}
	for _, phone := range []bool{false, true} {
		touchPhone(t, phone)
		a := fixture(t)
		w := 1300
		if phone {
			w = 390
		}
		tt := ui.NewTester(a.View, w, 780)
		settle(tt)
		dots := byName(tt, "选择")
		if len(dots) == 0 {
			t.Fatalf("phone=%v: no select dot: %q", phone, tt.Texts())
		}
		r := dots[0]
		want := float32(18)
		if phone {
			want = 36
		}
		if r.W != want || r.H != want {
			t.Errorf("phone=%v: the select dot is %vx%v, want %vx%v", phone, r.W, r.H, want, want)
		}
		name, ok := tt.Find("tokyo-web-01")
		if !ok {
			t.Fatalf("phone=%v: no host name", phone)
		}
		heights[phone] = name.H
		if phone && r.X < 0 {
			t.Errorf("the hit area leaves the window: %+v", r)
		}
		if phone && (name.X < r.X+r.W-9.5) {
			t.Errorf("the name (%+v) starts under the dot's hit area (%+v) by more than the 9 it spills", name, r)
		}
		// The dot itself lines up with the text under it, and the name follows at the usual gap: the hit area spills over
		// the card's padding and takes no room of the header.
		if ip, ok := tt.Find("127.0.0.1:1"); ok {
			if d := (r.X + r.W/2 - 9) - ip.X; d < -0.5 || d > 0.5 {
				t.Errorf("phone=%v: the dot starts at %v, the text below it at %v", phone, r.X+r.W/2-9, ip.X)
			}
			if gap := name.X - (ip.X + 18); phone && (gap < 7.5 || gap > 8.5) {
				t.Errorf("the name starts %v after the dot, want the header's gap of 8", gap)
			}
		}
		// Tapping the hit area outside the 18x18 dot still selects the card.
		if phone {
			tt.ClickAt(r.X+2, r.Y+r.H/2)
			settle(tt)
			if len(a.sel) != 1 {
				t.Errorf("a tap at the edge of the hit area selected %d hosts, want 1", len(a.sel))
			}
		}
	}
	if heights[true] != heights[false] {
		t.Errorf("the name's line is %v tall on a phone and %v on a desktop", heights[true], heights[false])
	}
}

// The composer's send and tool buttons: 28 (30 for send) on a desktop, 38 on a phone.
func TestPhoneTouchComposerButtons(t *testing.T) {
	for _, phone := range []bool{false, true} {
		touchPhone(t, phone)
		a, _ := composerApp(t)
		p := newComposerPanel(a, tokyo)
		tt := composerView(t, a, p, 420, 1)
		for _, n := range []struct {
			name           string
			desktop, phone float32
		}{{"添加文件", 28, 38}, {"历史消息", 28, 38}, {"发送", 30, 38}} {
			r := firstRect(t, tt, n.name)
			want := n.desktop
			if phone {
				want = n.phone
			}
			if r.W != want || r.H != want {
				t.Errorf("phone=%v: %q is %vx%v, want %vx%v", phone, n.name, r.W, r.H, want, want)
			}
		}
	}
}

// With samples the 三网 block has a visible 立即测试 button on a phone (and none on a desktop, where the context menu is);
// it is hidden while a test runs and in view mode, and runs the test; the tooltip says 长按.
func TestPhoneTouchCarrierTestButton(t *testing.T) {
	setup := func(phone bool) (*App, *ui.Tester) {
		touchPhone(t, phone)
		a := fixture(t)
		a.cardNet = true
		for _, c := range []string{"ct", "cu", "cm"} {
			seedSamples(t, a, "tokyo-web-01", c, "上海", 5, 40)
		}
		w := 1300
		if phone {
			w = 390
		}
		tt := ui.NewTester(a.View, w, 780)
		settle(tt)
		return a, tt
	}

	a, tt := setup(false)
	if tt.HasText("立即测试") {
		t.Errorf("a desktop has the context menu, not a button: %q", tt.Texts())
	}
	_ = a

	a, tt = setup(true)
	// The button sits inside the block's own button, so the accessibility tree has only the block: find it by its text.
	btn, ok := tt.Find("立即测试")
	if !ok {
		t.Fatalf("no 立即测试 button on the phone: %q", tt.Texts())
	}
	if btn.H < 36 {
		t.Errorf("the button is %v tall", btn.H)
	}
	if block := firstRect(t, tt, "三网回程与延迟"); btn.X < block.X || btn.X+btn.W > block.X+block.W {
		t.Errorf("the button %+v is outside its block %+v", btn, block)
	}
	tt.ClickAt(btn.X+btn.W/2, btn.Y+btn.H/2)
	if !a.netRun["tokyo-web-01"] {
		t.Errorf("the button did not start the test")
	}
	settle(tt)
	if tt.HasText("立即测试") {
		t.Errorf("the button stays while the test runs")
	}
	// The test ends (it cannot reach the fixture's hosts): the button is back; in view mode it is not.
	pumpUntil(t, a, tt, "test end", func() bool { return !a.netRun["tokyo-web-01"] })
	a.netCache = nil
	settle(tt)
	if !tt.HasText("立即测试") {
		t.Errorf("the button is not back after the test")
	}
	a.viewMode.Store(true)
	settle(tt)
	if tt.HasText("立即测试") {
		t.Errorf("view mode has no test button")
	}
}

// The block's tooltip names the touch gesture on a phone and the right button on a desktop.
func TestPhoneTouchNetTipSaysLongPress(t *testing.T) {
	for _, phone := range []bool{false, true} {
		touchPhone(t, phone)
		a := fixture(t)
		a.cardNet = true
		for _, c := range []string{"ct", "cu", "cm"} {
			seedSamples(t, a, "tokyo-web-01", c, "上海", 5, 40)
		}
		tt := ui.NewTester(a.View, 1300, 780)
		settle(tt)
		n, ok := accessNode(tt, "三网回程与延迟")
		if !ok {
			t.Fatalf("phone=%v: no block: %q", phone, tt.Texts())
		}
		if got, want := strings.Contains(n.Description, "长按"), phone; got != want {
			t.Errorf("phone=%v: tooltip %q", phone, n.Description)
		}
		if got, want := strings.Contains(n.Description, "右键"), !phone; got != want {
			t.Errorf("phone=%v: tooltip %q", phone, n.Description)
		}
	}
}
