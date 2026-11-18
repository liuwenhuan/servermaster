package gui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/remote"
)

// seedRoute stores a return-route result for a host the way a test run does.
func seedRoute(t *testing.T, a *App, id, name string, ago time.Duration, rtt, loss float64) {
	t.Helper()
	r := nettest.RouteResult{Target: "203.0.113.1", Name: name, Tool: "nexttrace", Hops: []nettest.Hop{
		{N: 1, IP: "10.0.0.1", Tag: nettest.TagPrivate, RTTms: 0.4},
		{N: 2, IP: "202.97.1.1", ASN: "AS4809", Tag: "CN2", RTTms: rtt - 3},
		{N: 3, IP: "203.0.113.1", ASN: "AS4809", Tag: "CN2", RTTms: rtt, LossPct: loss},
	}}
	js, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Core.Store.AddTestResult(context.Background(), id, nettest.KindRoute, time.Now().Add(-ago).Unix(), js); err != nil {
		t.Fatal(err)
	}
}

// The card shows the uptime in the header, the country and city at the right of the address line, the period's totals
// next to the speeds, the four figures in two rows, and the 三网 table at the bottom.
func TestCardLayout(t *testing.T) {
	a := fixture(t)
	a.cardNet = true
	a.trafficCache = map[string]trafficInfo{"tokyo-web-01": {Used: 338_300_000_000, RX: 155_200_000_000, TX: 183_100_000_000,
		Start: time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local), End: time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)}}
	seedRoute(t, a, "tokyo-web-01", "上海电信", time.Hour, 166, 0)
	seedRoute(t, a, "tokyo-web-01", "上海电信", 3*time.Hour, 150, 0)
	seedRoute(t, a, "tokyo-web-01", "上海联通", time.Hour, 161, 0)
	tt := ui.NewTester(a.View, 1300, 760)
	settle(tt)
	texts := strings.Join(tt.Texts(), "|")
	for _, s := range []string{
		"在线 41 天", "JP · 东京", "本周期 ↑183.1G ↓155.2G", "已用 338.3 GB / ∞", "硬盘", "内存", "CPU", "负载",
		"三网", "回程", "走势", "延迟", "丢包", "166 ms", "161 ms", "CN2", "0.0%", "还没有测试数据", "立即进行测试",
	} {
		if !tt.HasText(s) {
			t.Errorf("missing %q in %q", s, texts)
		}
	}
	for _, s := range []string{"磁盘", "Mbps"} {
		if tt.HasText(s) {
			t.Errorf("the card should no longer show %q", s)
		}
	}
	shot(t, tt, "card-d-1300")
	a.themeMode = ThemeDark
	settle(tt)
	shot(t, tt, "card-d-dark")
	a.themeMode = ThemeLight
	tt.SetSize(380, 760)
	settle(tt)
	shot(t, tt, "card-d-380")
}

// The 三网 table is off until the user turns it on; turning it on asks first (it logs in to the hosts and installs a
// tool), and the assistant cannot turn it on at all.
func TestCardNetSwitch(t *testing.T) {
	a := fixture(t)
	seedRoute(t, a, "tokyo-web-01", "上海电信", time.Hour, 166, 0)
	tt := ui.NewTester(a.View, 1300, 760)
	settle(tt)
	if a.cardNetOn() || tt.HasText("三网") || tt.HasText("166 ms") {
		t.Fatalf("off by default: %q", tt.Texts())
	}
	a.openSettings("外观")
	settle(tt)
	if !tt.HasText("主机卡片") || tt.HasText("回程线路测试间隔") {
		t.Fatalf("the block is there, its intervals only while it is on: %q", tt.Texts())
	}
	// cancel: nothing changes
	if err := tt.Click("显示三网信息"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("开启三网信息") || !tt.HasText("nexttrace") && !strings.Contains(strings.Join(tt.Texts(), "|"), "nexttrace") {
		t.Fatalf("the dialog says what turning it on does: %q", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.cardNetOn() || a.setting(keyCardNet, "") == "true" || a.netConfirm {
		t.Fatalf("cancelled but on=%v stored=%q", a.cardNetOn(), a.setting(keyCardNet, ""))
	}
	// agree
	if err := tt.Click("显示三网信息"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click("开启并安装"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if v := a.setting(keyCardNet, ""); v != "true" || !a.cardNetOn() {
		t.Fatalf("agreed: stored %q on=%v", v, a.cardNetOn())
	}
	if !tt.HasText("回程线路测试间隔") || !tt.HasText("延迟和丢包测试间隔") {
		t.Errorf("the intervals show once it is on: %q", tt.Texts())
	}
	a.settings = nil
	settle(tt)
	if !tt.HasText("三网") || !tt.HasText("166 ms") {
		t.Errorf("the table shows: %q", tt.Texts())
	}
	// turning it off needs no question
	a.openSettings("外观")
	settle(tt)
	if err := tt.Click("显示三网信息"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.cardNetOn() || a.setting(keyCardNet, "") != "false" || a.netConfirm {
		t.Fatalf("off again: on=%v stored=%q", a.cardNetOn(), a.setting(keyCardNet, ""))
	}
	// the assistant cannot switch it on
	if _, err := a.formAction("settings.set", map[string]any{"key": keyCardNet, "value": "true"}); err == nil {
		t.Error("settings.set must refuse the 三网 switch")
	}
	a.loadPrefs()
	if a.cardNetOn() {
		t.Error("still off")
	}
}

// The interval pickers set the settings the scheduler reads, through settings.set.
func TestCardNetIntervalPickers(t *testing.T) {
	a := fixture(t)
	a.cardNet = true
	tt := ui.NewTester(a.View, 1300, 900)
	a.openSettings("外观")
	settle(tt)
	if err := tt.Click("12 小时"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("30 分钟"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.setting(nettest.KeyCardNetRouteHours, "") != "12" || a.setting(nettest.KeyCardNetPingMinutes, "") != "30" {
		t.Errorf("stored %q %q", a.setting(nettest.KeyCardNetRouteHours, ""), a.setting(nettest.KeyCardNetPingMinutes, ""))
	}
	// a value the assistant set that is not a stop is shown as it is
	if _, err := a.formAction("settings.set", map[string]any{"key": nettest.KeyCardNetPingMinutes, "value": "45"}); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("45") {
		t.Errorf("the page says what is in force: %q", tt.Texts())
	}
}

// The rows are read from the stored results once per netCacheTTL, not on every frame.
func TestNetStatsAreCached(t *testing.T) {
	a := fixture(t)
	seedRoute(t, a, "tokyo-web-01", "上海电信", time.Hour, 166, 0)
	if first := a.netStats("tokyo-web-01"); first[0].Has || !first[1].Has {
		t.Fatalf("only 电信 was tested: %+v", first)
	}
	seedRoute(t, a, "tokyo-web-01", "上海联通", time.Hour, 161, 0)
	if second := a.netStats("tokyo-web-01"); second[0].Has {
		t.Errorf("a result stored within the TTL should not show yet: %+v", second[0])
	}
	a.netCache["tokyo-web-01"] = netEntry{at: time.Now().Add(-2 * netCacheTTL), rows: a.netCache["tokyo-web-01"].rows}
	if third := a.netStats("tokyo-web-01"); !third[0].Has {
		t.Errorf("after the TTL the stored results are read again: %+v", third[0])
	}
	a.dropNetStats()
	if a.netCache != nil {
		t.Error("dropNetStats forgets the rows")
	}
}

// A host with no result has a button that runs the tests now (through the nettest.carrier action) and, when they end,
// shows what they found.
func TestCardNetRunNow(t *testing.T) {
	a := fixture(t)
	a.cardNet = true
	var calls []string
	a.Core.TestRunner = func(string) remote.Runner {
		return func(_ context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
			if strings.Contains(string(sc.Stdin), `"kind":"ping"`) {
				calls = append(calls, "ping")
				return []byte(`__VPSM__{"v":1,"kind":"ping","tool":"ping","target":"t","raw":"10 packets transmitted, 10 received, 0% packet loss, time 1ms\nrtt min/avg/max/mdev = 160.0/166.0/170.0/1.0 ms"}`), 0, nil
			}
			return []byte(`__VPSM__{"v":1,"kind":"route","tool":"none","target":"t","raw":""}`), 0, nil
		}
	}
	tt := ui.NewTester(a.View, 1300, 760)
	settle(tt)
	if rows := a.netStats("fra-db-01"); rows[0].Has {
		t.Fatalf("nothing is stored yet: %+v", rows)
	}
	a.runCarrierTest("fra-db-01")
	if !a.netRun["fra-db-01"] {
		t.Fatal("the run is marked as running")
	}
	a.runCarrierTest("fra-db-01") // a second click while it runs does nothing
	pumpUntil(t, a, tt, "the tests to end", func() bool { return !a.netRun["fra-db-01"] })
	if len(calls) != 3 {
		t.Errorf("one ping per carrier, not more: %v", calls)
	}
	rows := a.netStats("fra-db-01")
	if !rows[0].Has || rows[0].RTT != 166 || !rows[1].Has || !rows[2].Has {
		t.Errorf("the rows show the new results: %+v", rows)
	}
	pumpUntil(t, a, tt, "the card to show them", func() bool { return tt.HasText("166 ms") })
}
