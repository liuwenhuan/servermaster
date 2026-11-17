package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Card mode: each group in its own frame, frames following one another. List mode: columns that drop out with the
// width, sortable titles, and the assistant / terminal / menu buttons on every row.
func TestGroupFramesAndListColumns(t *testing.T) {
	a := fixture(t)
	for _, w := range []int{1100, 700, 380} {
		tt := ui.NewTester(a.View, w, 760)
		a.listView = false
		settle(tt)
		shot(t, tt, "frames-cards-"+itoa(w))
		a.listView = true
		settle(tt)
		shot(t, tt, "frames-list-"+itoa(w))
	}
	a.listView = true
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	if err := tt.Click("CPU"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(a.listSort) == 0 {
		t.Fatalf("sort not set: %v", a.listSort)
	}
	shot(t, tt, "frames-list-sorted")
}

func itoa(n int) string {
	return string(rune('0'+n/1000%10)) + string(rune('0'+n/100%10)) + string(rune('0'+n/10%10)) + string(rune('0'+n%10))
}

func TestDeleteHostFromMenu(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	a.delHost = &delHostDialog{id: "la-backup", name: "la-backup"}
	settle(tt)
	shot(t, tt, "frames-delete")
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "host deleted", func() bool { _, ok := a.Core.Server("la-backup"); return !ok })
}

func TestListColumnsDropOutWithWidth(t *testing.T) {
	prev := -1
	for _, w := range []float32{1400, 1100, 900, 700, 500, 380} {
		n := len(shownColumns(w, 0))
		if prev >= 0 && n > prev {
			t.Errorf("width %v shows %d columns, a wider one showed %d", w, n, prev)
		}
		prev = n
	}
	if len(shownColumns(380, 0)) < 1 || len(shownColumns(1400, 0)) != 6 {
		t.Errorf("380 shows %d, 1400 shows %d", len(shownColumns(380, 0)), len(shownColumns(1400, 0)))
	}
}
