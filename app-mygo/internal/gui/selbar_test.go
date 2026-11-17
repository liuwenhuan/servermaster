package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// The batch bar of a multi-selection stays while the detail, the assistant or docked terminals are beside the list.
func TestSelectionBarStaysWithPanelsBesideTheList(t *testing.T) {
	a := fixture(t)
	a.maximized = func() bool { return true }
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	defer func() { newWindow = old }()
	tt := ui.NewTester(a.View, 1400, 760)
	settle(tt)
	a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
	settle(tt)
	if !tt.HasText("2 台") {
		t.Fatal("no batch bar to begin with")
	}
	a.openDetail("hk-cn2-gia")
	settle(tt)
	if !tt.HasText("执行指令") {
		t.Error("batch bar is gone while the detail is open")
	}
	a.closeDetail()
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeSelection, IDs: a.selectedIDs()})
	settle(tt)
	if !tt.HasText("执行指令") || !tt.HasText("选中 2 台") {
		t.Errorf("assistant open: %q", tt.Texts())
	}
	shot(t, tt, "selbar-assistant")
	tip := a.hostsTip(a.ai.scope.IDs)
	lines := strings.Split(tip, "\n")
	if len(lines) != 2 || !strings.Contains(tip, "生产 · tokyo-web-01 · 127.0.0.1") || !strings.Contains(tip, "生产 · fra-db-01 · 127.0.0.1") {
		t.Errorf("tooltip %q", tip)
	}
	a.closeAI()
	a.openTerminal("la-backup")
	settle(tt)
	if !tt.HasText("执行指令") {
		t.Errorf("docked terminal: %q", tt.Texts())
	}
	shot(t, tt, "selbar-terminal")
}

// With a window too narrow to show the list beside a panel, the batch bar floats above the panel; an action closes the
// panel and opens what was asked for.
func TestSelectionBarOverNarrowPanelClosesIt(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 640, 760)
	settle(tt)
	a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
	a.openDetail("hk-cn2-gia")
	settle(tt)
	if !tt.HasText("执行指令") {
		t.Fatalf("no batch bar over the detail: %q", tt.Texts())
	}
	shot(t, tt, "selbar-narrow-detail")
	if err := tt.Click("执行指令"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.detail != "" || a.batch == nil || len(a.batch.targets) != 2 {
		t.Fatalf("detail %q batch %+v", a.detail, a.batch)
	}

	a.closePanel()
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	settle(tt)
	if err := tt.Click("测试"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.ai != nil || a.test == nil {
		t.Errorf("assistant %v, tests %v", a.ai != nil, a.test != nil)
	}
}
