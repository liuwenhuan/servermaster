package gui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/groupby"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// mouseDrag presses at the middle of from, moves in steps to the middle of to (dy lower) and lets go: a real
// press-move-release sequence.
func mouseDrag(t *testing.T, tt *ui.Tester, from, to string, dy float32) {
	t.Helper()
	f, ok1 := tt.Find(from)
	d, ok2 := tt.Find(to)
	if !ok1 || !ok2 {
		t.Fatalf("no %q (%v) or %q (%v) on screen", from, ok1, to, ok2)
	}
	x0, y0 := f.X+f.W/2, f.Y+f.H/2
	x1, y1 := d.X+d.W/2, d.Y+d.H/2+dy
	tt.Press(x0, y0)
	tt.Frame()
	for i := 1; i <= 8; i++ {
		k := float32(i) / 8
		tt.Move(x0+(x1-x0)*k, y0+(y1-y0)*k)
		tt.Frame()
	}
	tt.Release(x1, y1)
	settle(tt)
}

// dragFixture is the fixture with two hosts in 日本 and two at Vultr, so every way has a section of two.
func dragFixture(t *testing.T) *App {
	a := fixture(t)
	editHosts(t, a, func(s *store.Server) {
		switch s.ID {
		case "fra-db-01":
			s.Country = "JP"
		case "win-build":
			s.Provider = "Vultr"
		}
	})
	return a
}

// In the list view, every way of grouping reorders hosts in a section and (but 不分组) sections by dragging their
// header; a host dragged into another country / provider is refused. Each order is kept for its way.
func TestListDragAllWays(t *testing.T) {
	type tc struct {
		by          groupby.By
		host, onto  string   // a host dragged onto another of its section
		sec         string   // the section whose host order is checked
		wantHosts   []string // its hosts after the drag
		head, ontoH string   // a section header dragged onto another header
		wantSecs    []string // the sections after it
		refuse      string   // a host of another section (refused drop), "" for none
	}
	cases := []tc{
		{groupby.Group, "hk-cn2-gia", "tokyo-web-01", "生产", []string{"hk-cn2-gia", "tokyo-web-01", "fra-db-01"},
			"备份", "生产", []string{"备份", "生产"}, ""},
		{groupby.Country, "tokyo-web-01", "fra-db-01", "JP", []string{"fra-db-01", "tokyo-web-01"},
			"美国 US", "中国香港 HK", []string{"JP", "SG", "HK", "US"}, "hk-cn2-gia"},
		{groupby.Provider, "win-build", "tokyo-web-01", "Vultr", []string{"win-build", "tokyo-web-01"},
			"Vultr", "DMIT", []string{"Vultr", "DMIT", "Hetzner", "RackNerd"}, "la-backup"},
		{groupby.None, "la-backup", "tokyo-web-01", "", []string{"la-backup", "tokyo-web-01", "fra-db-01", "hk-cn2-gia", "win-build"},
			"", "", nil, ""},
	}
	for _, list := range []bool{true, false} {
		for _, c := range cases {
			name := fmt.Sprintf("list=%v/%s", list, c.by)
			a := dragFixture(t)
			a.listView = list
			a.setGroupBy(c.by, true)
			tt := ui.NewTester(a.View, 1300, 1700)
			settle(tt)
			mouseDrag(t, tt, c.host, c.onto, 0)
			if got := hostsIn(a, c.sec); !slices.Equal(got, c.wantHosts) {
				t.Fatalf("%s: hosts after the drag %v, want %v", name, got, c.wantHosts)
			}
			if a.detail != "" || len(a.sel) != 0 {
				t.Fatalf("%s: the drag also clicked", name)
			}
			if c.head != "" {
				if _, ok := tt.Find("拖动调整「" + c.head + "」的位置"); !ok {
					t.Fatalf("%s: the header %q has no drag handle", name, c.head)
				}
				mouseDrag(t, tt, "拖动调整「"+c.head+"」的位置", c.ontoH, 0)
				if got := sections(a); !slices.Equal(got, c.wantSecs) {
					t.Fatalf("%s: sections after dragging %s: %v, want %v", name, c.head, got, c.wantSecs)
				}
				shot(t, tt, fmt.Sprintf("groupby-headdrag-%s-list%v", c.by, list))
			}
			if c.refuse != "" {
				before := hostsIn(a, c.sec)
				mouseDrag(t, tt, c.wantHosts[0], c.refuse, 20)
				if got := hostsIn(a, c.sec); !slices.Equal(got, before) {
					t.Fatalf("%s: a drop into another section changed %v -> %v", name, before, got)
				}
			}
			// kept for the way: a restart shows the same
			b := New(a.Core)
			b.isDark = func() bool { return false }
			if err := b.Load(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := hostsIn(b, c.sec); !slices.Equal(got, c.wantHosts) {
				t.Fatalf("%s: hosts after a restart %v", name, got)
			}
			if c.wantSecs != nil && !slices.Equal(sections(b), c.wantSecs) {
				t.Fatalf("%s: sections after a restart %v", name, sections(b))
			}
		}
	}
}

// A list sorted by a column shows the order made by hand once a host is dragged in it.
func TestListDragClearsColumnSort(t *testing.T) {
	a := dragFixture(t)
	a.listView = true
	a.setGroupBy(groupby.Country, true)
	tt := ui.NewTester(a.View, 1300, 1700)
	settle(tt)
	a.clickSort("JP", "cpu") // fra-db-01 (84 %) before tokyo-web-01 (23 %)
	settle(tt)
	if got := hostsIn(a, "JP"); !slices.Equal(got, []string{"tokyo-web-01", "fra-db-01"}) {
		t.Fatalf("saved order %v", got)
	}
	mouseDrag(t, tt, "tokyo-web-01", "fra-db-01", 0) // shown as fra, tokyo: tokyo is moved up, before fra
	if _, sorted := a.listSort["JP"]; sorted {
		t.Fatal("the column sort is still on after a drag")
	}
	if got := hostsIn(a, "JP"); !slices.Equal(got, []string{"tokyo-web-01", "fra-db-01"}) {
		t.Fatalf("after moving tokyo up in the sorted list: %v, want tokyo first", got)
	}
	// and the same in the groups' own order
	a.setGroupBy(groupby.Group, true)
	settle(tt)
	a.clickSort("生产", "cpu") // shown fra (84 %), tokyo (23 %), hk (8 %)
	settle(tt)
	mouseDrag(t, tt, "hk-cn2-gia", "fra-db-01", 0)
	if got := hostsIn(a, "生产"); !slices.Equal(got, []string{"hk-cn2-gia", "fra-db-01", "tokyo-web-01"}) {
		t.Fatalf("group 生产 after the drag in the sorted list: %v", got)
	}
}

// mouseDragTo is mouseDrag to a point.
func mouseDragTo(tt *ui.Tester, x0, y0, x1, y1 float32) {
	tt.Press(x0, y0)
	tt.Frame()
	for i := 1; i <= 12; i++ {
		k := float32(i) / 12
		tt.Move(x0+(x1-x0)*k, y0+(y1-y0)*k)
		tt.Frame()
	}
	tt.Release(x1, y1)
	settle(tt)
}

// A lifted section is dropped anywhere on another section: its column titles in the list, the blank room beside its
// cards, not only its heading line or one of its hosts. (Found in the real app: drops on the list's column titles and
// beside the cards did nothing.)
func TestSectionDropsAnywhereOnTheSection(t *testing.T) {
	for _, list := range []bool{true, false} {
		for _, viaHandle := range []bool{true, false} {
			a := fixture(t)
			a.listView = list
			tt := ui.NewTester(a.View, 1300, 1700)
			settle(tt)
			// 备份 is lifted, and let go on 生产 away from its heading and its hosts
			from := "拖动调整「备份」的位置"
			if !viaHandle {
				for _, s := range a.servers {
					if groupOf(s) == "备份" {
						a.sel[s.ID] = true
					}
				}
				settle(tt)
				from = "la-backup"
			}
			f, _ := tt.Find(from)
			h := a.heads["生产"]
			var x1, y1 float32
			if list {
				x1, y1 = h.X+h.W/2, h.Y+h.H+16 // the column titles of 生产's table
			} else {
				x1, y1 = h.X+h.W-60, h.Y+h.H+120 // the blank room right of 生产's cards
			}
			mouseDragTo(tt, f.X+f.W/2, f.Y+f.H/2, x1, y1)
			if got := sections(a); len(got) < 2 || got[0] != "备份" {
				t.Fatalf("list=%v handle=%v: 备份 was not moved before 生产: %v", list, viaHandle, got)
			}
		}
	}
}

// In the list view a section's column-title row (服务器 · CPU · 内存 …) is a handle too: pressing it, on a column
// name or beside, and moving past the drag threshold moves the whole section and does not sort; a click on a column
// name still sorts. 不分组 has no section to move.
func TestListColumnTitlesDragTheSection(t *testing.T) {
	for _, by := range []groupby.By{groupby.Group, groupby.Country, groupby.None} {
		for _, at := range []string{"blank", "name"} {
			a := dragFixture(t)
			a.listView = true
			a.setGroupBy(by, true)
			tt := ui.NewTester(a.View, 1300, 1700)
			settle(tt)
			secs := sections(a)
			last, first := secs[len(secs)-1], secs[0]
			body := a.bodies[last]
			x0, y0 := body.X+body.W*0.35, body.Y+14 // inside the 服务器 title, away from its text
			if at == "name" {
				x0 = body.X + 60 // on the text 服务器
			}
			h := a.heads[first]
			x1, y1 := h.X+h.W/2, h.Y+h.H/2+30
			tt.Press(x0, y0)
			tt.Frame()
			for i := 1; i <= 12; i++ {
				k := float32(i) / 12
				tt.Move(x0+(x1-x0)*k, y0+(y1-y0)*k)
				tt.Frame()
				// held: nothing is dropped before the pointer lets go (the header's grip once ended it early)
				if by != groupby.None && i > 2 && (!a.dragging() || !slices.Equal(sections(a), secs)) {
					t.Fatalf("%s/%s: step %d: dragging %v, sections %v", by, at, i, a.dragging(), sections(a))
				}
			}
			tt.Release(x1, y1)
			settle(tt)
			if len(a.listSort) != 0 {
				t.Fatalf("%s/%s: the drag sorted the list: %v", by, at, a.listSort)
			}
			got := sections(a)
			if by == groupby.None {
				if !slices.Equal(got, secs) || a.dnd != nil {
					t.Fatalf("不分组: something moved %v -> %v", secs, got)
				}
				continue
			}
			if got[0] != last {
				t.Fatalf("%s/%s: %q was not moved first by its column titles: %v -> %v", by, at, last, secs, got)
			}
			// a click on a column name still sorts
			b := a.bodies[got[0]]
			tt.Advance(time.Second)
			tt.ClickAt(b.X+60, b.Y+14)
			settle(tt)
			if ls := a.listSort[got[0]]; ls.col != "name" {
				t.Fatalf("%s/%s: a click on 服务器 did not sort: %+v", by, at, a.listSort)
			}
		}
	}
}
