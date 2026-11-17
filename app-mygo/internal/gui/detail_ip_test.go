package gui

import (
	"github.com/vpsmaster/app-mygo/internal/traffic"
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
	a.openSettings("模型")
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

// Without a traffic quota the card shows the uptime, and hovering it tells this month's traffic.
func TestUptimeHoverShowsMonthTraffic(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.trafficCache = map[string]trafficInfo{"tokyo-web-01": {Used: 53 << 30}} // no quota
	a.Win = nil
	tt.Frame()
	r, ok := tt.Find("运行 41 天")
	if !ok {
		t.Fatalf("no uptime text: %q", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Advance(1500 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("本月流量 " + traffic.FormatBytes(53<<30)) {
		t.Fatalf("no traffic tooltip: %q", tt.Texts())
	}
}

// A double click on a card is two clicks on it: it shows the detail and opens no terminal.
func TestDoubleClickOnACardShowsTheDetail(t *testing.T) {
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
	if a.detail == "" {
		t.Fatal("the detail did not open")
	}
	if len(a.terms.tabs) != opened {
		t.Fatalf("a terminal was opened: %d tabs", len(a.terms.tabs))
	}
}
