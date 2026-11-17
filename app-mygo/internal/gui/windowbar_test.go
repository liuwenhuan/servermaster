package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The app draws its own window controls at the right end of the bar, after the tool buttons, so they can
// never cover them (the system's are hidden).
func TestOwnWindowControlsSitAfterTheToolButtons(t *testing.T) {
	for _, w := range []int{1100, 420} {
		a := fixture(t)
		tt := ui.NewTester(a.View, w, 720)
		settle(tt)
		gear, ok := tt.Find("设置")
		if !ok {
			t.Fatalf("width %v: no settings button", w)
		}
		prev := gear.X + gear.W
		for _, n := range []string{"最小化", "最大化", "关闭"} {
			r, ok := tt.Find(n)
			if !ok {
				t.Fatalf("width %v: no %q button in the title bar", w, n)
			}
			if r.X < prev {
				t.Errorf("width %v: %q at x=%v overlaps what is before it (ends at %v)", w, n, r.X, prev)
			}
			prev = r.X + r.W
		}
		if prev > float32(w) {
			t.Errorf("width %v: the controls run off the window (end at %v)", w, prev)
		}
		shot(t, tt, "windowbar-"+map[int]string{1100: "wide", 420: "narrow"}[w])
	}
}
