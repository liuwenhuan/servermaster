package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// With several hosts selected, the "…" menu cannot open one host's detail, edit it or delete it.
func TestMoreMenuDisabledWhenSeveralSelected(t *testing.T) {
	for _, list := range []bool{false, true} {
		a := fixture(t)
		a.listView = list
		tt := ui.NewTesterWith(a.View, 1300, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		settle(tt)
		enabled := func(name string) (bool, bool) {
			for _, in := range tt.AccessAll() {
				if in.Name == name && in.Bounds.H > 0 {
					return !in.Disabled, true
				}
			}
			return false, false
		}
		check := func(label string, want bool) {
			t.Helper()
			if err := tt.Click("更多操作"); err != nil {
				t.Fatalf("list=%v %s: %v", list, label, err)
			}
			settle(tt)
			for _, n := range []string{"查看详情", "编辑连接信息", "删除主机"} {
				en, ok := enabled(n)
				if !ok {
					t.Fatalf("list=%v %s: no item %q", list, label, n)
				}
				if en != want {
					t.Errorf("list=%v %s: %q enabled=%v, want %v", list, label, n, en, want)
				}
			}
			if en, ok := enabled("执行指令…"); !ok || !en {
				t.Errorf("list=%v %s: 执行指令… should stay available (%v %v)", list, label, ok, en)
			}
			tt.Key(0, ui.KeyEscape)
			settle(tt)
		}
		check("none selected", true)
		a.sel["tokyo-web-01"] = true
		settle(tt)
		check("one selected", true)
		a.sel["fra-db-01"] = true
		settle(tt)
		check("two selected", false)
		delete(a.sel, "fra-db-01")
		settle(tt)
		check("back to one", true)
	}
}
