package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// The settings pages are in four groups: 通用 (the AI assistant, models and external access in one page, before 关于与更新),
// 服务器运维 (监控与告警, 网络测试参数, 主机监控代理, 终端, 指令, 插件) and 数据 (费用, the two records and 导入与导出). The nav
// lists a group's pages one after the other, so a group is never split.
func TestSettingsPagesAreGrouped(t *testing.T) {
	want := []struct {
		group string
		pages []string
	}{
		{"通用", []string{"外观", "代理", "分组", "AI助手", "关于与更新"}},
		{"服务器运维", []string{"监控与告警", "网络测试参数", "主机监控代理", "终端", "指令", "插件"}},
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
		switch tb.label {
		case "模型", "AI 与自动化", "测试", "主机监控":
			t.Errorf("%q is gone: it was renamed or merged into another page", tb.label)
		}
		if tb.group == "服务与费用" || tb.group == "助手与指令" {
			t.Errorf("the group %q of %q is gone", tb.group, tb.label)
		}
	}
}

// 「AI助手」 holds both what the models page and the external-access page held: the models, the assistant's behaviour,
// the access of external programs and the automatic approval. Asking for it by the English name opens it as well (the
// callers pass tr("…")).
func TestAIPageHoldsModelsAndExternalAccess(t *testing.T) {
	for _, name := range []string{"AI助手", "AI assistant"} {
		a := fixture(t)
		tt := ui.NewTester(a.View, 1100, 1600)
		if name == "AI assistant" {
			i18n.Set(i18n.EN)
			t.Cleanup(func() { i18n.Set(i18n.ZH) })
		}
		a.openSettings(name)
		settle(tt)
		if tabs := settingsTabs(); tabs[a.settings.tab].label != "AI助手" {
			t.Fatalf("%q opened %q", name, tabs[a.settings.tab].label)
		}
		for _, want := range []string{"添加模型", "助手行为", "外部接入", "自动批准"} {
			if !tt.HasText(tr(want)) {
				t.Errorf("%q page: %q is missing: %q", name, tr(want), tt.Texts())
			}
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
