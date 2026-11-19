package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// holdThenDrag puts a finger on a card (a touch screen's, which a phone has), waits wait, then moves down in steps.
func holdThenDrag(t *testing.T, tt *ui.Tester, name string, wait time.Duration, dy float32) {
	t.Helper()
	f, ok := tt.Find(name)
	if !ok {
		t.Fatalf("no %q on screen", name)
	}
	x, y := f.X+f.W/2, f.Y+f.H/2
	asFinger := onPhone()
	if !asFinger {
		tt.Press(x, y)
	} else {
		tt.FingerDown(x, y)
	}
	tt.Frame()
	for w := time.Duration(0); w < wait; w += 16 * time.Millisecond {
		tt.Advance(16 * time.Millisecond)
	}
	for i := 1; i <= 8; i++ {
		if asFinger {
			tt.FingerMove(x, y+dy*float32(i)/8)
		} else {
			tt.Move(x, y+dy*float32(i)/8)
		}
		tt.Advance(16 * time.Millisecond)
	}
}

// On a phone a swipe over the cards scrolls the list: it must not pick a card up. Only a press held still picks it up.
func TestPhoneCardIsPickedUpByLongPressOnly(t *testing.T) {
	asPhone(t)
	a := fixture(t)
	tt := ui.NewTester(a.View, 390, 780)
	settle(tt)
	holdThenDrag(t, tt, "tokyo-web-01", 0, 120)
	if a.dragging() || a.lifted("tokyo-web-01") {
		t.Fatal("a swipe over a card picked it up: the list could not be scrolled")
	}
	f, _ := tt.Find("tokyo-web-01")
	tt.FingerUp(f.X+f.W/2, f.Y+f.H/2+120) // the finger lifts where the swipe ended
	settle(tt)
	if a.dnd != nil {
		t.Errorf("a swipe left a drag behind: %+v", a.dnd)
	}
	if a.detail != "" {
		t.Errorf("a swipe that ended on a card opened its detail: %q", a.detail)
	}

	a = fixture(t)
	tt = ui.NewTester(a.View, 390, 780)
	settle(tt)
	holdThenDrag(t, tt, "tokyo-web-01", holdToDrag+200*time.Millisecond, 120)
	if !a.dragging() {
		t.Fatal("a press held still, then moved, should pick the card up")
	}
	tt.FingerUp(200, 400)
	settle(tt)
}

// A mouse and a desktop window keep the plain drag: no waiting.
func TestDesktopCardIsPickedUpAtOnce(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 780)
	settle(tt)
	holdThenDrag(t, tt, "tokyo-web-01", 0, 120)
	if !a.dragging() {
		t.Fatal("on a desktop a card is picked up as soon as the pointer moves")
	}
	tt.Release(200, 400)
	settle(tt)
}
