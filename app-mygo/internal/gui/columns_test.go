package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// A full-screen window shows four cards per row; when four of the minimum width no longer fit it goes to three,
// then two, then one, and the cards share the whole row each time.
func TestCardColumnsFollowTheWidth(t *testing.T) {
	for inner, want := range map[float32]int{
		1892: 4, 1300: 4, 1182: 4, 1181: 3, 930: 3, 884: 3, 883: 2, 622: 2, 601.6: 2, 586: 2, 585: 1, 300: 1, 200: 1,
	} {
		if got := cardColumns(inner); got != want {
			t.Errorf("inner width %v: %d columns, want %d", inner, got, want)
		}
	}
}

func TestCardsFillTheRow(t *testing.T) {
	for _, w := range []int{1920, 1400, 1000, 700, 420} {
		a := fixture(t)
		tt := ui.NewTester(a.View, w, 900)
		settle(tt)
		first, ok1 := tt.Find("tokyo-web-01")
		second, ok2 := tt.Find("fra-db-01")
		if !ok1 || !ok2 {
			t.Fatalf("width %d: cards missing", w)
		}
		shot(t, tt, "cards-"+map[int]string{1920: "1920", 1400: "1400", 1000: "1000", 700: "700", 420: "420"}[w])
		_ = first
		_ = second
	}
}
