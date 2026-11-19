package gui

import (
	"sort"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// On a phone the title bar and the tool row are one line: no app icon and name, the group picker, the attention filter,
// the mode button, the view switch and 添加, then the theme and settings buttons last; all inside the window and clear of
// one another, and the group picker keeps its name.
func TestPhoneTitleBarIsOneLine(t *testing.T) {
	asPhone(t)
	for _, w := range []int{313, 340, 360, 390} {
		a := fixture(t)
		tt := ui.NewTester(a.View, w, 780)
		settle(tt)
		shot(t, tt, "bar-"+map[int]string{313: "313", 340: "340", 360: "360", 390: "390"}[w])
		if _, ok := tt.Find("ServerMaster"); ok {
			t.Errorf("width %d: the app name is still shown", w)
		}
		var row []ui.AccessInfo
		for _, n := range tt.AccessAll() {
			if n.Bounds.Y < float32(titleBarHeight) && n.Bounds.W > 0 && (n.Role == ui.RoleButton || n.Name == "按分组筛选") {
				row = append(row, n)
			}
		}
		if len(row) != 7 {
			names := []string{}
			for _, n := range row {
				names = append(names, n.Name)
			}
			t.Fatalf("width %d: %d controls in the bar, want the picker, 4 tools, theme and settings: %q", w, len(row), names)
		}
		sort.Slice(row, func(i, j int) bool { return row[i].Bounds.X < row[j].Bounds.X })
		for i, n := range row {
			b := n.Bounds
			if b.X < 0 || b.X+b.W > float32(w)+0.5 {
				t.Errorf("width %d: %q lies outside the window: %+v", w, n.Name, b)
			}
			if i > 0 && b.X < row[i-1].Bounds.X+row[i-1].Bounds.W-0.5 {
				t.Errorf("width %d: %q overlaps %q", w, n.Name, row[i-1].Name)
			}
		}
		last, prev := row[len(row)-1], row[len(row)-2]
		if last.Name != "设置" || prev.Name == "" || !strings.Contains(prev.Name, "外观") {
			t.Errorf("width %d: the bar ends with %q, %q; want the theme and settings buttons", w, prev.Name, last.Name)
		}
		if name, ok := tt.Find("全部"); !ok || name.W < 26 {
			t.Errorf("width %d: the group picker's name is cut: %+v", w, name)
		}
		// the whole bar is one line: the first thing under it is the list (or the attention banner), not a second tool row
		if _, ok := tt.Find("分组方式"); ok && w < 640 {
			t.Errorf("width %d: the grouping button is still in the bar", w)
		}
	}
}
