package gui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
)

// At the smallest window width every button of the title bar is in view (the close button included) and none
// overlaps its neighbour.
func TestTitleBarFitsAtTheMinimumWidth(t *testing.T) {
	if layout.WindowMinWidth != MinWindowWidth {
		t.Fatalf("tokens say %v, the app says %d", layout.WindowMinWidth, MinWindowWidth)
	}
	a := fixture(t)
	tt := ui.NewTester(a.View, MinWindowWidth, 720)
	settle(tt)
	prev := float32(0)
	for _, n := range []string{"ServerMaster", "液态玻璃", "切换浅色/深色", "设置", "最小化", "最大化", "关闭"} {
		r, ok := tt.Find(n)
		if !ok {
			t.Fatalf("%q is not shown", n)
		}
		if r.X < prev || r.X+r.W > MinWindowWidth {
			t.Fatalf("%q at %+v overlaps its neighbour (ends at %v) or leaves the %d wide window", n, r, prev, MinWindowWidth)
		}
		prev = r.X + r.W
	}
	for _, n := range []string{"AI助手", "费用与续费"} { // no longer in the title bar
		if r, ok := tt.Find(n); ok && r.Y < titleBarHeight {
			t.Fatalf("%q is still in the title bar", n)
		}
	}
	if r, ok := tt.Find("终端"); !ok || r.Y < 600 {
		t.Fatalf("the terminals button is not in the status bar: %+v %v", r, ok)
	}
	if !tt.HasText("AI助手") {
		t.Fatal("the status bar has no assistant button")
	}
	shot(t, tt, "min-width")
}

// The tool row stays on one line at any width: the group picker (which carries the online count of the group) gives
// way, the buttons after it do not.
func TestToolRowStaysOnOneLine(t *testing.T) {
	a := fixture(t)
	if err := a.newGroup("一个非常非常长的分组名称一个非常非常长的分组名称"); err != nil {
		t.Fatal(err)
	}
	for _, long := range []bool{false, true} {
		for i, g := range a.groups {
			if long && g == "一个非常非常长的分组名称一个非常非常长的分组名称" {
				a.groupIdx = i + 1
			}
		}
		for _, w := range []int{1100, 700, MinWindowWidth} {
			tt := ui.NewTester(a.View, w, 720)
			settle(tt)
			pick, ok1 := tt.Find("按分组筛选")
			add, ok2 := tt.Find("添加")
			card, ok3 := tt.Find("卡片")
			attn, ok4 := tt.Find("有 1 台主机需关注")
			if !ok1 || !ok2 || !ok3 || !ok4 {
				t.Fatalf("w=%d: parts missing (%v %v %v %v)", w, ok1, ok2, ok3, ok4)
			}
			for _, r := range []ui.Rect{add, card, attn} {
				if r.Y < pick.Y-12 || r.Y > pick.Y+pick.H {
					t.Fatalf("w=%d long=%v: the row wrapped: picker %+v, other %+v", w, long, pick, r)
				}
			}
			if add.X+add.W > float32(w) || pick.X+pick.W > attn.X {
				t.Fatalf("w=%d long=%v: cramped: picker %+v attention %+v add %+v", w, long, pick, attn, add)
			}
			if tt.HasText("需关注") && tt.HasText("· 1 台需关注") {
				t.Fatal("the attention count is still written after the online count")
			}
			shot(t, tt, fmt.Sprintf("toolrow-%d-%v", w, long))
		}
		a.groupIdx = 0
	}
	if !ui.NewTester(a.View, 900, 720).HasText("4/5") {
		t.Fatal("no online/total in the picker")
	}
}

// In the list view at the narrowest window a long host name is cut off instead of running into the CPU column.
func TestListRowNameDoesNotReachCPU(t *testing.T) {
	a := fixture(t)
	a.listView = true
	a.servers[0].Alias = "tokyo-web-01-with-a-really-long-host-name-for-testing"
	tt := ui.NewTester(a.View, MinWindowWidth, 720)
	settle(tt)
	shot(t, tt, "list-narrow-long-name")
}
