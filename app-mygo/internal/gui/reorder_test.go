package gui

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func dragTo(t *testing.T, tt *ui.Tester, from, to string) {
	t.Helper()
	f, ok1 := tt.Find(from)
	d, ok2 := tt.Find(to)
	if !ok1 || !ok2 {
		t.Fatalf("no %q or %q on screen", from, to)
	}
	x0, y0 := f.X+f.W/2, f.Y+f.H/2
	x1, y1 := d.X+d.W/2, d.Y+d.H/2+20
	tt.Press(x0, y0)
	tt.Frame()
	for i := 1; i <= 6; i++ {
		k := float32(i) / 6
		tt.Move(x0+(x1-x0)*k, y0+(y1-y0)*k)
		tt.Frame()
	}
	tt.Release(x1, y1)
	settle(tt)
}

func aliasesOf(a *App, group string) []string {
	var out []string
	for _, s := range a.servers {
		if groupOf(s) == group {
			out = append(out, s.Alias)
		}
	}
	return out
}

// A card dragged onto another card of its group takes that place, and the order is kept; with the whole group selected
// the drag moves the group instead.
func TestDragReordersHostsAndGroups(t *testing.T) {
	for _, list := range []bool{false, true} {
		a := fixture(t)
		a.listView = list
		tt := ui.NewTester(a.View, 1300, 900)
		settle(tt)
		dragTo(t, tt, "tokyo-web-01", "hk-cn2-gia")
		if got := aliasesOf(a, "生产"); !slices.Equal(got, []string{"fra-db-01", "hk-cn2-gia", "tokyo-web-01"}) {
			t.Fatalf("list=%v: after moving tokyo down: %v", list, got)
		}
		if len(a.sel) != 0 || a.detail != "" {
			t.Fatalf("the drag also clicked: sel %v detail %q", a.sel, a.detail)
		}
		dragTo(t, tt, "tokyo-web-01", "fra-db-01")
		if got := aliasesOf(a, "生产"); !slices.Equal(got, []string{"tokyo-web-01", "fra-db-01", "hk-cn2-gia"}) {
			t.Fatalf("list=%v: after moving tokyo up: %v", list, got)
		}
		// the order is stored: a fresh load shows it
		if err := a.Load(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := aliasesOf(a, "生产"); !slices.Equal(got, []string{"tokyo-web-01", "fra-db-01", "hk-cn2-gia"}) {
			t.Fatalf("list=%v: not kept: %v", list, got)
		}
		// a whole group: select it, drag one of its hosts onto the other group
		for _, s := range a.servers {
			if groupOf(s) == "备份" {
				a.sel[s.ID] = true
			}
		}
		settle(tt)
		before := slices.Clone(a.groups)
		dragTo(t, tt, "la-backup", "tokyo-web-01")
		if len(before) < 2 || a.groups[0] != "备份" {
			t.Fatalf("list=%v: the group did not move: %v -> %v", list, before, a.groups)
		}
		if got := aliasesOf(a, "备份"); len(got) != 2 {
			t.Fatalf("hosts changed groups: %v", got)
		}
	}
}

// While a lifted group is held, a stack of as many cards as it has hosts follows the pointer and the group's own cards
// are gone from their places; Escape puts it back, and nothing moves.
func TestLiftedGroupShowsAStack(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 900)
	settle(tt)
	for _, s := range a.servers {
		if groupOf(s) == "生产" {
			a.sel[s.ID] = true
		}
	}
	settle(tt)
	f, _ := tt.Find("fra-db-01")
	x, y := f.X+f.W/2, f.Y+f.H/2
	tt.Press(x, y)
	tt.Frame()
	for i := 1; i <= 8; i++ {
		tt.Move(x+float32(i)*12, y+float32(i)*22)
		tt.Frame()
	}
	if !a.dragging() || len(a.dnd.ids) != 3 || !a.dnd.whole {
		t.Fatalf("not lifted as a group: %+v", a.dnd)
	}
	shot(t, tt, "drag-group")
	before := slices.Clone(a.groups)
	if !a.cancelDrag() {
		t.Fatal("escape did not cancel")
	}
	tt.Release(x+96, y+176)
	settle(tt)
	if !slices.Equal(before, a.groups) || a.dnd != nil {
		t.Fatalf("a cancelled drag moved something: %v -> %v", before, a.groups)
	}
	if a.detail != "" {
		t.Fatal("the release counted as a click")
	}
}
