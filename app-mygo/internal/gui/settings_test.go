package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSettingsAppearancePersists(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.settings == nil || !tt.HasText("界面主题") {
		t.Fatalf("settings not open: %q", tt.Texts())
	}
	shot(t, tt, "settings-look-light")
	if err := tt.Click("深色"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.themeMode != ThemeDark {
		t.Fatalf("theme mode %v", a.themeMode)
	}
	if got := a.setting(keyTheme, ""); got != "dark" {
		t.Fatalf("persisted %q", got)
	}
	a.themeAnimAt = time.Time{}
	settle(tt)
	shot(t, tt, "settings-look-dark")
	// A new App on the same store reads it back.
	b := New(a.Core)
	b.loadPrefs()
	if b.themeMode != ThemeDark {
		t.Fatalf("reload gave %v", b.themeMode)
	}
	// Esc closes the docked sheet.
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if a.settings != nil {
		t.Fatal("Esc should close settings")
	}
}

func TestSettingsMonitorPersists(t *testing.T) {
	a := fixture(t)
	a.openSettings("监控与告警")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if !tt.HasText("告警阈值") {
		t.Fatalf("no thresholds: %q", tt.Texts())
	}
	shot(t, tt, "settings-monitor")
	if err := tt.Click("1 分钟"); err != nil {
		t.Fatal(err)
	}
	if a.pollSec != 60 || a.setting(keyPoll, "") != "60" {
		t.Fatalf("poll %d %q", a.pollSec, a.setting(keyPoll, ""))
	}
	a.settings.cpu = 55
	settle(tt)
	if a.th.CPU != 55 || a.setting(keyThCPU, "") != "55" {
		t.Fatalf("threshold %v %q", a.th, a.setting(keyThCPU, ""))
	}
	b := New(a.Core)
	b.loadPrefs()
	if b.th.CPU != 55 || b.pollSec != 60 {
		t.Fatalf("reload: %+v %d", b.th, b.pollSec)
	}
}

func TestGroupManagement(t *testing.T) {
	a := fixture(t)
	a.openSettings("分组")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	shot(t, tt, "settings-groups")
	if len(a.groups) != 2 || a.groups[0] != "生产" {
		t.Fatalf("groups %v", a.groups)
	}
	if err := a.newGroup("  "); err == nil {
		t.Fatal("empty name accepted")
	}
	if err := a.newGroup("生产"); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err := a.newGroup("测试"); err != nil {
		t.Fatal(err)
	}
	a.shiftGroup("测试", -1)
	if a.groups[1] != "测试" {
		t.Fatalf("order %v", a.groups)
	}
	if err := a.moveToGroup([]string{"la-backup"}, "测试"); err != nil {
		t.Fatal(err)
	}
	if s, _ := a.Core.Server("la-backup"); s.Group != "测试" {
		t.Fatalf("moved server in group %q", s.Group)
	}
	if err := a.renameGroup("测试", "灰度"); err != nil {
		t.Fatal(err)
	}
	if s, _ := a.Core.Server("la-backup"); s.Group != "灰度" {
		t.Fatalf("renamed group of server %q", s.Group)
	}
	if want := []string{"生产", "灰度", "备份"}; !equal(a.groups, want) {
		t.Fatalf("groups %v want %v", a.groups, want)
	}
	// Persisted order survives a reload.
	b := New(a.Core)
	b.loadPrefs()
	list, _ := a.Core.Reload(t.Context())
	b.setServers(list)
	if !equal(b.groups, a.groups) {
		t.Fatalf("reloaded %v want %v", b.groups, a.groups)
	}
	if err := a.deleteGroup("灰度"); err != nil {
		t.Fatal(err)
	}
	if s, _ := a.Core.Server("la-backup"); s.Group != "" {
		t.Fatalf("server should be ungrouped, got %q", s.Group)
	}
	settle(tt)
	shot(t, tt, "settings-groups-after")
}

func TestGroupInlineRenameAndCardMenu(t *testing.T) {
	a := fixture(t)
	a.openSettings("分组")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if err := tt.Click("重命名"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.settings.renaming == "" {
		t.Fatal("rename mode not entered")
	}
	a.settings.renameTo = "线上"
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.groups[0] != "线上" {
		t.Fatalf("groups %v", a.groups)
	}
	// Card menu: move a server.
	a.settings = nil
	settle(tt)
	a.moveServers([]string{"tokyo-web-01"}, "备份")
	if s, _ := a.Core.Server("tokyo-web-01"); s.Group != "备份" {
		t.Fatalf("got %q", s.Group)
	}
}

func TestSettingsNarrow(t *testing.T) {
	a := fixture(t)
	a.openSettings("分组")
	tt := ui.NewTester(a.View, 400, 720)
	settle(tt)
	shot(t, tt, "settings-narrow")
	if err := tt.Click("关闭设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settings != nil {
		t.Fatal("back should close")
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
