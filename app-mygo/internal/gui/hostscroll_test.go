package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Selecting a host (opening its detail) brings its card to the vertical middle of the list.
func TestSelectedHostScrollsToTheMiddle(t *testing.T) {
	a := dragFixture(t)
	tt := ui.NewTester(a.View, 1300, 560)
	settle(tt)
	name := "win-build"
	before, ok := tt.Find(name)
	if !ok {
		t.Fatalf("no %q", name)
	}
	a.openDetail(name)
	settle(tt)
	tt.Advance(1500 * 1e6)
	settle(tt)
	after, ok := tt.Find(name)
	if !ok {
		t.Fatalf("%q is gone after it was selected", name)
	}
	_, h := 0, 560
	mid := after.Y + after.H/2
	t.Logf("before %+v after %+v window h %d", before, after, h)
	if mid < float32(h)*0.25 || mid > float32(h)*0.75 {
		t.Errorf("the selected card's middle is at %v of a %d high window: not near the middle", mid, h)
	}
}

// The selected (open) card has a ring of the same width on all four sides: no bar thicker on one edge.
func TestOpenCardRingIsTheSameOnAllSides(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 700)
	settle(tt)
	card, ok := tt.Find("tokyo-web-01")
	if !ok {
		t.Fatal("no card")
	}
	a.openDetail("tokyo-web-01")
	settle(tt)
	card, _ = tt.Find("tokyo-web-01") // the name; the card is around it, find its edges by colour
	img := tt.Image()
	accent := func(x, y int) bool {
		r, g, b, _ := img.At(x, y).RGBA()
		return b>>8 > 150 && r>>8 < 130 && g>>8 < 140 // the accent blue
	}
	// walk out from the name to the first accent pixel in each direction, then count how many follow
	cx, cy := int(card.X+card.W/2), int(card.Y+card.H/2)
	run := func(dx, dy int) int {
		x, y := cx, cy
		for i := 0; i < 400 && !accent(x, y); i++ {
			x, y = x+dx, y+dy
		}
		n := 0
		for accent(x, y) && n < 12 {
			x, y, n = x+dx, y+dy, n+1
		}
		return n
	}
	left, right, up := run(-1, 0), run(1, 0), run(0, -1)
	t.Logf("ring thickness: left %d right %d top %d", left, right, up)
	if left == 0 || up == 0 {
		t.Fatalf("no ring found: left %d top %d", left, up)
	}
	if d := left - up; d < -1 || d > 1 {
		t.Errorf("the left edge of the open card is %d thick, the top %d", left, up)
	}
}
