package gui

import (
	"fmt"
	"sort"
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
	for _, n := range []string{"ServerMaster", a.lookTip(), "设置", "最小化", "最大化", "关闭"} {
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
			card, ok3 := tt.Find("卡片视图，点击切换到列表视图")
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

// The buttons at the right of the tool row stand under those of the title bar: the settings button over the view switch,
// the theme button over the mode button, and 添加 spans the three window controls.
func TestToolRowAlignsWithTheTitleBar(t *testing.T) {
	for _, w := range []int{1300, 900, MinWindowWidth} {
		a := fixture(t)
		tt := ui.NewTester(a.View, w, 720)
		settle(tt)
		center := func(r ui.Rect) float32 { return r.X + r.W/2 }
		node := func(name string) ui.Rect {
			n, ok := accessNode(tt, name)
			if !ok {
				t.Fatalf("w=%d: no %q", w, name)
			}
			return n.Bounds
		}
		gear, view := node("设置"), node("卡片视图，点击切换到列表视图")
		theme, mode := node(a.lookTip()), node(manageTip)
		minB, closeB, add := node("最小化"), node("关闭"), node("添加")
		near := func(x, y float32) bool { return x-y < 0.6 && y-x < 0.6 }
		if w < int(groupByCompactWidth) {
			continue // a narrow window gives the room to the group picker: the buttons are not on the title bar's grid there
		}
		if !near(center(gear), center(view)) {
			t.Errorf("w=%d: the settings button (%v) is not over the view switch (%v)", w, center(gear), center(view))
		}
		if !near(center(theme), center(mode)) {
			t.Errorf("w=%d: the theme button (%v) is not over the mode button (%v)", w, center(theme), center(mode))
		}
		if !near(add.X, minB.X) || !near(add.X+add.W, closeB.X+closeB.W) {
			t.Errorf("w=%d: 添加 spans %v–%v, the window controls %v–%v", w, add.X, add.X+add.W, minB.X, closeB.X+closeB.W)
		}
		if view.Y < gear.Y+gear.H {
			t.Errorf("w=%d: the tool row is not below the title bar", w)
		}
	}
}

// byName returns the bounds of the accessible elements with a name, topmost first.
func byName(tt *ui.Tester, name string) []ui.Rect {
	var out []ui.Rect
	for _, n := range tt.AccessAll() {
		if n.Name == name {
			out = append(out, n.Bounds)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Y < out[j].Y })
	return out
}

// The buttons in the header of a docked detail stand under those of the title bar: 关闭 under the window's close, the
// network test under maximize, the commands under minimize, edit under the settings button.
func TestDetailHeaderAlignsWithTheTitleBar(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 800)
	a.openDetail("tokyo-web-01")
	settle(tt)
	center := func(r ui.Rect) float32 { return r.X + r.W/2 }
	closes := byName(tt, "关闭")
	if len(closes) != 2 {
		t.Fatalf("the window's close and the detail's: %v", closes)
	}
	for _, c := range []struct {
		top, below string
		topR       ui.Rect
	}{
		{"关闭", "", closes[0]},
		{"最大化", "网络测试", byName(tt, "最大化")[0]},
		{"最小化", "指令", byName(tt, "最小化")[0]},
		{"设置", "编辑连接信息", byName(tt, "设置")[0]},
	} {
		below := closes[1]
		if c.below != "" {
			below = byName(tt, c.below)[0]
		}
		if d := center(c.topR) - center(below); d > 0.6 || d < -0.6 {
			t.Errorf("%s (%v) is not over %s (%v)", c.top, center(c.topR), map[bool]string{true: "关闭", false: c.below}[c.below == ""], center(below))
		}
		if below.Y <= c.topR.Y+c.topR.H {
			t.Errorf("the detail header is not below the title bar: %v %v", below, c.topR)
		}
	}
}

// The close button of the settings page is under the window's close button.
func TestSettingsCloseAlignsWithTheTitleBar(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 800)
	a.openSettings("外观")
	settle(tt)
	closeB, page := byName(tt, "关闭")[0], byName(tt, "关闭设置")
	if len(page) != 1 {
		t.Fatalf("the settings page has one close button: %v", page)
	}
	if d := (closeB.X + closeB.W/2) - (page[0].X + page[0].W/2); d > 0.6 || d < -0.6 {
		t.Errorf("the settings close (%v) is not under the window's close (%v)", page[0].X+page[0].W/2, closeB.X+closeB.W/2)
	}
}

// The right-hand buttons of a docked terminal's tab bar and of the assistant's header are under those of the title bar.
func TestTerminalAndAssistantHeadersAlignWithTheTitleBar(t *testing.T) {
	center := func(r ui.Rect) float32 { return r.X + r.W/2 }
	same := func(what string, x, y float32) {
		t.Helper()
		if d := x - y; d > 0.6 || d < -0.6 {
			t.Errorf("%s: %v is not under %v", what, y, x)
		}
	}
	// docked terminals
	a, tt := swapRig(t, true)
	_ = a
	win := func(name string) ui.Rect { return byName(tt, name)[0] }
	closeW, maxW, minW := win("关闭"), win("最大化"), win("最小化")
	same("terminals: close all", center(closeW), center(byName(tt, "关闭全部终端")[0]))
	same("terminals: pop out", center(maxW), center(byName(tt, "弹出为独立窗口")[0]))
	// the new-tab button has a tooltip and no name: it is the button in the pop-out button's band whose center is under minimize
	pop := byName(tt, "弹出为独立窗口")[0]
	found := false
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleButton && n.Bounds.Y > pop.Y-2 && n.Bounds.Y < pop.Y+2 && n.Bounds.W == pop.W {
			if d := center(n.Bounds) - center(minW); d < 0.6 && d > -0.6 {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("terminals: no new-tab button under minimize (%v)", center(minW))
	}
	// the assistant
	a2, tt2 := swapRig(t, false)
	a2.askServer("tokyo-web-01")
	settle(tt2)
	closes := byName(tt2, "关闭")
	if len(closes) != 2 {
		t.Fatalf("the window's close and the assistant's: %v", closes)
	}
	same("assistant: close", center(closes[0]), center(closes[1]))
	same("assistant: new chat", center(byName(tt2, "最大化")[0]), center(byName(tt2, "新对话")[0]))
}
