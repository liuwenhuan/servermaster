package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestNewTabsRenderDark renders every settings tab in dark mode at both widths.
func TestNewTabsRenderDark(t *testing.T) {
	a := fixture(t)
	seedJob(t, a)
	a.isDark = func() bool { return true }
	for _, size := range [][2]int{{1100, 720}, {420, 760}} {
		w := map[bool]string{true: "wide", false: "narrow"}[size[0] > 800]
		for _, tab := range []string{"指令执行记录", "指令", "导入与导出", "AI助手", "网络"} {
			a.openSettings(tab)
			tt := ui.NewTester(a.View, size[0], size[1])
			settle(tt)
			if !tt.HasText(tab) {
				t.Fatalf("%s: tab missing: %q", tab, tt.Texts())
			}
			shot(t, tt, "dark-"+tab+"-"+w)
		}
	}
}
