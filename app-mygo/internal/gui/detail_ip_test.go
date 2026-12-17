package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The detail panel shows where the server is — its IP or host name — in plain sight.
func TestDetailShowsTheServerAddress(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	s, _ := a.Core.Server("tokyo-web-01")
	a.openDetail(s.ID)
	settle(tt)
	if !tt.HasText("IP 地址") || !tt.HasText(hostPort(s)) {
		t.Fatalf("the detail does not show the address %q", hostPort(s))
	}
	shot(t, tt, "detail-ip")
}

// How many tool rounds the assistant may take in one turn is a setting; it defaults to 30.
func TestAssistantToolRoundsSetting(t *testing.T) {
	a := fixture(t)
	if got := a.aiSteps(); got != 30 {
		t.Fatalf("default = %d, want 30", got)
	}
	for in, want := range map[string]int{"12": 12, "500": maxAISteps, "0": 30, "abc": 30} {
		a.saveSetting(keyAISteps, in)
		if got := a.aiSteps(); got != want {
			t.Errorf("setting %q -> %d, want %d", in, got, want)
		}
	}
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.openSettings("AI助手")
	settle(tt)
	if !tt.HasText("每条消息最多调用工具的轮数") {
		t.Fatal("the models page does not offer the tool-rounds setting")
	}
	shot(t, tt, "settings-ai-steps")
}

// Every card and list row shows the server's address under or beside the name.
func TestCardsShowTheAddress(t *testing.T) {
	a := fixture(t)
	for _, list := range []bool{false, true} {
		a.listView = list
		tt := ui.NewTester(a.View, 1100, 720)
		settle(tt)
		s, _ := a.Core.Server("tokyo-web-01")
		if !tt.HasText(hostPort(s)) {
			t.Errorf("list=%v: no address on the cards: %q", list, tt.Texts())
		}
		shot(t, tt, map[bool]string{false: "cards-ip", true: "list-ip"}[list])
	}
}

// The card's 本周期 line shows what the host sent and received in the billing period, and hovering it tells which days
// the period covers (the calendar month when the host has no billing day).
func TestCycleTotalsHoverShowsThePeriod(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 1000)
	settle(tt)
	a.trafficCache = map[string]trafficInfo{"tokyo-web-01": {Used: 53 << 30, RX: 20_000_000_000, TX: 33_000_000_000,
		Start: time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local), End: time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)}} // no quota
	a.Win = nil
	tt.Frame()
	r, ok := tt.Find("↑33G ↓20G")
	if !ok {
		t.Fatalf("no period totals: %q", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Advance(1500 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("计费周期 11/1 – 11/30（没设置账单周期时按自然月）") {
		t.Fatalf("no period tooltip: %q", tt.Texts())
	}
}

// A double click on a card is two clicks on it: it opens neither the detail nor a terminal, and selects nothing.
func TestDoubleClickOnACardDoesNothing(t *testing.T) {
	a := fixture(t)
	opened := 0
	a.terms = &TermWindow{app: a}
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	r, ok := tt.Find("127.0.0.1:1")
	if !ok {
		t.Fatal("no card")
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	settle(tt)
	if a.detail != "" || len(a.sel) != 0 {
		t.Fatalf("a double click did something: detail %q, selection %v", a.detail, a.sel)
	}
	if len(a.terms.tabs) != opened {
		t.Fatalf("a terminal was opened: %d tabs", len(a.terms.tabs))
	}
}
