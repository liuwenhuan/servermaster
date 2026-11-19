package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The group picker of the toolbar keeps its name on the narrowest phones (a folded phone at a large font scale has about
// 313 dp): two characters are not cut to "…" because the buttons beside the picker took the room.
func TestPhoneGroupPickerKeepsItsName(t *testing.T) {
	asPhone(t)
	for _, w := range []int{313, 340, 360, 390} {
		a := fixture(t)
		tt := ui.NewTester(a.View, w, 780)
		settle(tt)
		var chip ui.Rect
		for _, n := range tt.AccessAll() {
			if n.Name == "按分组筛选" {
				chip = n.Bounds
			}
		}
		if chip.W == 0 {
			t.Fatalf("width %d: no group picker", w)
		}
		name, ok := tt.Find("全部")
		t.Logf("width %d: picker %v name %v", w, chip.W, name.W)
		if !ok || name.W < 26 {
			t.Errorf("width %d: the picker's name is %v wide (cut short): %+v in %+v", w, name.W, name, chip)
		}
		shot(t, tt, "chip-"+map[int]string{313: "313", 340: "340", 360: "360", 390: "390"}[w])
	}
}
