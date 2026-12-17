package gui

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A finger on a phone scrolling the overview from a card, a list row or a group header must pan the list as it does from
// empty space. The toolkit gives a finger to an element that reads Dragged/PointerPosition instead of to the Scroll around
// it, so a card that asked for drags all the time starved the scroll (reorder.go touchHold).

// swipeMoves moves a finger that went down at (x, y) up by dist in steps, with a sideways wobble, a frame apart, and
// leaves it down.
func swipeMoves(tt *ui.Tester, x, y, dist, wobble float32, steps int) {
	tt.FingerDown(x, y)
	tt.Advance(16 * time.Millisecond)
	for i := 1; i <= steps; i++ {
		w := wobble
		if i%2 == 0 {
			w = -wobble
		}
		tt.FingerMove(x+w, y-dist*float32(i)/float32(steps))
		tt.Advance(16 * time.Millisecond)
	}
}

// swipeFrom swipes up 150 dp from the point pick gives and returns how far the host moved up while the finger was still
// down, with the app and the tester.
func swipeFrom(t *testing.T, list bool, id string, pick func(a *App) (x, y float32), steps int, wobble float32) (float32, *App, *ui.Tester) {
	t.Helper()
	a := fixture(t)
	a.listView = list
	tt := ui.NewTester(a.View, 390, phoneHeight(list))
	settle(tt)
	before := a.rects[id].Y
	x, y := pick(a)
	swipeMoves(tt, x, y, 150, wobble, steps)
	moved := before - a.rects[id].Y
	tt.FingerUp(x, y-150)
	return moved, a, tt
}

// onHost starts a finger in the card or row of the host, offHost in the gutter beside the cards.
func onHost(id string) func(a *App) (float32, float32) {
	return func(a *App) (float32, float32) {
		r := a.rects[id]
		return r.X + r.W/2, r.Y + r.H/2
	}
}

// phoneHeight is the window's height: the list's rows are so short that a tall window holds them all and nothing scrolls.
func phoneHeight(list bool) int {
	if list {
		return 420
	}
	return 780
}

func offHost(a *App) (float32, float32) { return 4, 330 }

func TestPhoneSwipeOnCardScrolls(t *testing.T) {
	asPhone(t)
	for _, list := range []bool{false, true} {
		for _, steps := range []int{8, 12} {
			for _, wobble := range []float32{0, 4} {
				id := "tokyo-web-01"
				if list {
					id = "hk-cn2-gia"
				}
				off, _, _ := swipeFrom(t, list, id, offHost, steps, wobble)
				on, a, tt := swipeFrom(t, list, id, onHost(id), steps, wobble)
				t.Logf("list %v steps %d wobble %v: off %.0f, on %.0f", list, steps, wobble, off, on)
				if off < 120 || on < 120 {
					t.Errorf("list %v steps %d wobble %v: a swipe of 150 moved the list %.0f from the gutter, %.0f from a host", list, steps, wobble, off, on)
					continue
				}
				if math.Abs(float64(on-off)) > 12 {
					t.Errorf("list %v steps %d wobble %v: a swipe from a host moved the list %.0f, from empty space %.0f", list, steps, wobble, on, off)
				}
				settle(tt)
				if a.dragging() || a.dnd != nil || a.detail != "" {
					t.Errorf("a swipe on a host dragged or opened it: %+v %q", a.dnd, a.detail)
				}
			}
		}
	}
}

// The group header and its grip are part of the list for a finger too.
func TestPhoneSwipeFromGroupHeaderScrolls(t *testing.T) {
	asPhone(t)
	for _, list := range []bool{false, true} {
		a := fixture(t)
		a.listView = list
		tt := ui.NewTester(a.View, 390, phoneHeight(list))
		settle(tt)
		f, ok := tt.Find("生产")
		if !ok {
			t.Fatal("no group header")
		}
		before := a.rects["tokyo-web-01"].Y
		x, y := f.X+f.W/2, f.Y+f.H/2
		swipeMoves(tt, x, y, 100, 3, 10)
		moved := before - a.rects["tokyo-web-01"].Y
		tt.FingerUp(x, y-100)
		settle(tt)
		if moved < 85 {
			t.Errorf("list %v: a swipe from the group header moved the list %.0f of 100", list, moved)
		}
		if a.dnd != nil {
			t.Errorf("list %v: a swipe from the header picked the group up", list)
		}
	}
}

// A tap on a card does nothing: the details open from its menu, and only the box selects.
func TestPhoneTapOnCardDoesNothing(t *testing.T) {
	asPhone(t)
	for _, list := range []bool{false, true} {
		a := fixture(t)
		a.listView = list
		tt := ui.NewTester(a.View, 390, 780)
		settle(tt)
		x, y := onHost("tokyo-web-01")(a)
		tt.FingerDown(x, y)
		tt.Advance(60 * time.Millisecond)
		tt.FingerUp(x, y)
		settle(tt)
		if a.detail != "" || len(a.sel) != 0 {
			t.Errorf("list %v: a tap on a card did something: detail %q, selection %v", list, a.detail, a.sel)
		}
	}
}

// A finger held still on a card picks it up, and then follows the finger.
func TestPhoneFingerLongPressDragsCard(t *testing.T) {
	asPhone(t)
	a := fixture(t)
	tt := ui.NewTester(a.View, 390, 780)
	settle(tt)
	r := a.rects["tokyo-web-01"]
	x, y := onHost("tokyo-web-01")(a)
	tt.FingerDown(x, y)
	for i := 0; i < 40; i++ { // held still for 640 ms
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	for i := 1; i <= 10; i++ {
		tt.FingerMove(x, y+float32(i)*12)
		tt.Advance(16 * time.Millisecond)
	}
	if !a.dragging() || !a.lifted("tokyo-web-01") {
		t.Fatal("a finger held still, then moved, should pick the card up")
	}
	if now := a.rects["tokyo-web-01"]; now.Y != r.Y {
		t.Errorf("the list scrolled under a card being dragged: %v -> %v", r, now)
	}
	tt.FingerUp(x, y+120)
	settle(tt)
	if a.dnd != nil {
		t.Errorf("the drag was left behind: %+v", a.dnd)
	}
}
