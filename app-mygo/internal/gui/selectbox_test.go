package gui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// Only the box on a card or a row selects a host: a click on the card or the row does nothing, whatever is
// selected (the details open from its 更多操作 menu), and the buttons that open a terminal, the assistant or the details leave the selection alone.
func TestOnlyTheBoxSelectsAHost(t *testing.T) {
	for _, list := range []bool{false, true} {
		a := fixture(t)
		a.listView = list
		tt := ui.NewTester(a.View, 1300, 760)
		settle(tt)
		if err := tt.Click("tokyo-web-01"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if len(a.sel) != 0 || a.detail != "" {
			t.Fatalf("list=%v: a click on the host: selection %v, detail %q (it should do nothing)", list, a.sel, a.detail)
		}
		// with another host selected, a click does not add or swap the selection either
		a.sel = map[string]bool{"fra-db-01": true}
		settle(tt)
		if err := tt.Click("tokyo-web-01"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if len(a.sel) != 1 || !a.sel["fra-db-01"] || a.detail != "" {
			t.Fatalf("list=%v: a click with fra-db-01 selected: selection %v, detail %q", list, a.sel, a.detail)
		}
	}
	a := fixture(t)
	a.askServer("tokyo-web-01")
	a.openDetail("tokyo-web-01")
	a.clickHost("tokyo-web-01")
	if len(a.sel) != 0 {
		t.Fatalf("the assistant or the details selected a host: %v", a.sel)
	}
	a.toggleSel("tokyo-web-01") // the box
	if !a.sel["tokyo-web-01"] {
		t.Fatal("the box does not select")
	}
}

// With a panel open at the right (the details, the assistant of one host, the network tests, the command panel), a
// click on another host's card or row shows that host in it. The clicked host carries a mark that is not a selection.
func TestClickingAHostSwitchesThePanel(t *testing.T) {
	for _, list := range []bool{false, true} {
		a := fixture(t)
		a.listView = list
		tt := ui.NewTester(a.View, 1500, 900)
		settle(tt)
		click := func(id string) {
			t.Helper()
			r, ok := a.rects[id]
			if !ok || r.W == 0 {
				t.Fatalf("list=%v: no rect for %s", list, id)
			}
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			settle(tt)
		}
		// nothing open: it marks, and opens nothing
		click("fra-db-01")
		if a.picked != "fra-db-01" || a.panelOpen() || len(a.sel) != 0 {
			t.Fatalf("list=%v: nothing open: picked %q, panel %v, selection %v", list, a.picked, a.panelOpen(), a.sel)
		}
		shot(t, tt, fmt.Sprintf("picked-%v", list))
		// the details
		a.openDetail("fra-db-01")
		settle(tt)
		click("tokyo-web-01")
		if a.detail != "tokyo-web-01" || a.picked != "tokyo-web-01" || len(a.sel) != 0 {
			t.Fatalf("list=%v: details: %q picked %q selection %v", list, a.detail, a.picked, a.sel)
		}
		shot(t, tt, fmt.Sprintf("picked-detail-%v", list))
		a.closeDetail()
		// the assistant of one host follows; the one of all hosts does not
		a.askServer("fra-db-01")
		settle(tt)
		click("tokyo-web-01")
		if a.ai == nil || a.ai.scope.Kind != assistant.ScopeServer || len(a.ai.scope.IDs) != 1 || a.ai.scope.IDs[0] != "tokyo-web-01" {
			t.Fatalf("list=%v: the assistant did not follow: %+v", list, a.ai)
		}
		a.closeAI()
		a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
		settle(tt)
		click("tokyo-web-01")
		if a.ai == nil || a.ai.scope.Kind != assistant.ScopeAll {
			t.Fatalf("list=%v: the assistant of all hosts was replaced", list)
		}
		a.closeAI()
		// the network tests
		a.openTests([]string{"fra-db-01"})
		settle(tt)
		click("tokyo-web-01")
		if a.test == nil || len(a.test.ids) != 1 || a.test.ids[0] != "tokyo-web-01" {
			t.Fatalf("list=%v: the tests did not follow: %+v", list, a.test)
		}
		a.closeTest()
		// the command panel
		a.openBatch([]string{"fra-db-01"})
		settle(tt)
		click("tokyo-web-01")
		if a.batch == nil || len(a.batch.targets) != 1 || a.batch.targets[0] != "tokyo-web-01" {
			t.Fatalf("list=%v: the command panel did not follow: %+v", list, a.batch)
		}
	}
}
