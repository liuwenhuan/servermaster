package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The settings pages are in four groups: 通用, 助手与指令, 服务器运维 (监控与告警, 测试, 主机监控) and 数据 (费用, the
// two records and 导入与导出). The nav lists a group's pages one after the other, so a group is never split.
func TestSettingsPagesAreGrouped(t *testing.T) {
	want := []struct {
		group string
		pages []string
	}{
		{"通用", []string{"外观", "代理", "分组", "关于与更新"}},
		{"助手与指令", []string{"模型", "指令", "插件", "AI 与自动化"}},
		{"服务器运维", []string{"监控与告警", "测试", "主机监控"}},
		{"数据", []string{"费用", "执行记录", "助手对话记录", "导入与导出"}},
	}
	tabs := settingsTabs()
	i := 0
	for _, g := range want {
		for _, p := range g.pages {
			if i >= len(tabs) || tabs[i].label != p || tabs[i].group != g.group {
				t.Fatalf("page %d is %+v, want %q in %q", i, tabs[min(i, len(tabs)-1)], p, g.group)
			}
			i++
		}
	}
	if i != len(tabs) {
		t.Errorf("%d pages are not in the list: %+v", len(tabs)-i, tabs[i:])
	}
	for _, tb := range tabs {
		if tb.group == "服务与费用" {
			t.Errorf("the old group name is still used by %q", tb.label)
		}
	}
}

// The language block is the first one of the appearance page.
func TestAppearancePageStartsWithLanguage(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 800)
	a.openSettings("外观")
	settle(tt)
	lang, ok1 := tt.Find("语言")
	theme, ok2 := tt.Find("主题")
	if !ok1 || !ok2 {
		t.Fatalf("language (%v) or theme (%v) block missing: %q", ok1, ok2, tt.Texts())
	}
	if lang.Y >= theme.Y {
		t.Errorf("the language block (y=%v) is not above the theme block (y=%v)", lang.Y, theme.Y)
	}
}
