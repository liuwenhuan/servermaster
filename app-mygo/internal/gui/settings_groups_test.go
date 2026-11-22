package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// The settings pages are in groups: 外观 (with 分组), 网络 (代理 and 终端) and AI助手; the server pages (监控与告警 with
// the host agent, 网络测试参数, 指令, 插件); the records (费用, 指令执行记录, 助手对话记录, 导入与导出); and 关于与更新
// alone at the bottom. The nav lists a group's pages one after the other, so a group is never split.
func TestSettingsPagesAreGrouped(t *testing.T) {
	want := [][]string{
		{"外观", "网络", "AI助手"},
		{"监控与告警", "网络测试参数", "指令", "插件"},
		{"费用", "指令执行记录", "助手对话记录", "导入与导出"},
		{"关于与更新"},
	}
	tabs := settingsTabs()
	i := 0
	for gi, g := range want {
		for pi, p := range g {
			if i >= len(tabs) || tabs[i].label != p {
				t.Fatalf("page %d is %+v, want %q", i, tabs[min(i, len(tabs)-1)], p)
			}
			if newGroup := i > 0 && tabs[i].group != tabs[i-1].group; newGroup != (pi == 0 && gi > 0) {
				t.Errorf("%q: starts a group %v, want %v", p, newGroup, pi == 0 && gi > 0)
			}
			i++
		}
	}
	if i != len(tabs) {
		t.Errorf("%d pages are not in the list: %+v", len(tabs)-i, tabs[i:])
	}
	for _, tb := range tabs {
		switch tb.label {
		case "模型", "AI 与自动化", "测试", "主机监控", "主机监控代理", "分组", "代理", "终端", "执行记录":
			t.Errorf("%q is gone: it was renamed or merged into another page", tb.label)
		}
	}
}

// The nav shows dividers between the groups, not the groups' names.
func TestSettingsNavHasNoGroupNames(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 1000)
	a.openSettings("外观")
	settle(tt)
	for _, g := range []string{"通用", "服务器运维", "数据"} {
		if tt.HasText(g) {
			t.Errorf("the group name %q is shown", g)
		}
	}
	about, ok1 := tt.Find("关于与更新")
	data, ok2 := tt.Find("导入与导出")
	if !ok1 || !ok2 || about.Y <= data.Y {
		t.Errorf("关于与更新 (%v %v) is not below the last page (%v %v)", about, ok1, data, ok2)
	}
}

// A page merged into another opens that page, which holds the old page's settings under its title.
func TestMergedSettingsPages(t *testing.T) {
	for _, c := range []struct{ old, page, part string }{
		{"分组", "外观", "新建分组"},
		{"代理", "网络", "代理方式"},
		{"终端", "网络", "断线重连"},
		{"执行记录", "指令执行记录", "指令执行记录"},
		{"主机监控代理", "监控与告警", "下发到主机"},
	} {
		a := fixture(t)
		tt := ui.NewTester(a.View, 1100, 3000)
		a.openSettings(c.old)
		settle(tt)
		if got := settingsTabs()[a.settings.tab].label; got != c.page {
			t.Errorf("%q opened %q, want %q", c.old, got, c.page)
			continue
		}
		if !hasPrefixText(tt, c.part) {
			t.Errorf("%q: the page lacks %q: %q", c.page, c.part, tt.Texts())
		}
	}
}

// 「AI助手」 holds both what the models page and the external-access page held: the models, the assistant's behaviour,
// the automatic approval right after it, the access of external programs and the tokens; how redaction works is in the
// page's description (no block of its own), and the log of recent calls is not on the page. Asking for it by the English name opens it as well (the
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
		var prev float32
		for _, want := range []string{"添加模型", "助手行为", "自动批准", "外部接入", "访问令牌"} {
			r, ok := tt.Find(tr(want))
			if !ok {
				t.Errorf("%q page: %q is missing: %q", name, tr(want), tt.Texts())
				continue
			}
			if r.Y <= prev {
				t.Errorf("%q page: %q is not below the block before it", name, tr(want))
			}
			prev = r.Y
		}
		for _, gone := range []string{"关于脱敏", "最近的调用"} {
			if tt.HasText(tr(gone)) {
				t.Errorf("%q page still shows %q", name, gone)
			}
		}
		if !hasPrefixText(tt, tr("模型需支持 OpenAI 兼容接口；每个修改动作默认都会弹窗问你。")+aiRedactNote()) {
			t.Errorf("%q page: the description lacks the redaction note: %q", name, tt.Texts())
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
