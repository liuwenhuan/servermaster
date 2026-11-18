package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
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

// seedSamples stores n ping samples of a carrier (the newest now, one every 30 seconds back), all with the given reply time.
func seedSamples(t *testing.T, a *App, id, car, name string, n int, ms float64) {
	t.Helper()
	for i := 0; i < n; i++ {
		c := store.CarrierSample{ServerID: id, Carrier: car, TS: time.Now().Add(-time.Duration(i) * 30 * time.Second).Unix(), Target: name, Sent: 3, Recv: 3, AvgMS: ms}
		if err := a.Core.Store.AddCarrierSample(context.Background(), c); err != nil {
			t.Fatal(err)
		}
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
	seedSamples(t, a, "tokyo-web-01", "ct", "上海电信", 30, 166)
	seedSamples(t, a, "tokyo-web-01", "cu", "上海联通", 12, 161)
	seedSamples(t, a, "tokyo-web-01", "cm", "上海移动", 30, 38)
	for i, c := range []store.CarrierSample{ // a few worse samples among the good ones: they show only in the color
		{Carrier: "cu", Target: "上海联通", AvgMS: 236, Sent: 3, Recv: 3}, {Carrier: "cm", Target: "上海移动", AvgMS: 412, Sent: 3, Recv: 3},
		{Carrier: "cm", Target: "上海移动", AvgMS: 0, Sent: 3, Recv: 0}, {Carrier: "ct", Target: "上海电信", AvgMS: 190, Sent: 3, Recv: 2},
	} {
		c.ServerID, c.TS = "tokyo-web-01", time.Now().Add(-time.Duration(5+i)*time.Minute).Unix()
		if err := a.Core.Store.AddCarrierSample(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	tt := ui.NewTester(a.View, 1300, 760)
	settle(tt)
	texts := strings.Join(tt.Texts(), "|")
	for _, s := range []string{
		"在线 41 天", "JP · 东京", "本周期 ↑183.1G ↓155.2G", "已用 338.3 GB / ∞", "硬盘", "内存", "CPU", "负载",
		"三网 · 回程", "最近 30 次 · 现在 / 平均", "延迟", "丢包", "166ms", "161ms", "CN2", "0.0%", "还没有测试数据", "立即进行测试",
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
	seedSamples(t, a, "tokyo-web-01", "ct", "上海电信", 5, 166)
	tt := ui.NewTester(a.View, 1300, 760)
	settle(tt)
	if a.cardNetOn() || tt.HasText("三网 · 回程") || tt.HasText("166ms") {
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
	if !tt.HasText("回程线路测试间隔") {
		t.Errorf("the interval shows once it is on: %q", tt.Texts())
	}
	if tt.HasText("延迟和丢包测试间隔") {
		t.Errorf("the reply time and loss follow the monitor beat and have no interval: %q", tt.Texts())
	}
	a.settings = nil
	settle(tt)
	if !tt.HasText("三网 · 回程") || !tt.HasText("166ms") {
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

// The interval picker sets the route interval the scheduler reads, through settings.set; a value the assistant set that
// is not a stop is shown as it is.
func TestCardNetIntervalPicker(t *testing.T) {
	a := fixture(t)
	a.cardNet = true
	tt := ui.NewTester(a.View, 1300, 900)
	a.openSettings("外观")
	settle(tt)
	if err := tt.Click("12 小时"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.setting(nettest.KeyCardNetRouteHours, "") != "12" {
		t.Errorf("stored %q", a.setting(nettest.KeyCardNetRouteHours, ""))
	}
	if _, err := a.formAction("settings.set", map[string]any{"key": nettest.KeyCardNetRouteHours, "value": "10"}); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("10") {
		t.Errorf("the page says what is in force: %q", tt.Texts())
	}
}

// The rows are read from the store once per netCacheTTL, not on every frame.
func TestNetStatsAreCached(t *testing.T) {
	a := fixture(t)
	seedSamples(t, a, "tokyo-web-01", "ct", "上海电信", 3, 166)
	if first := a.netStats("tokyo-web-01"); first[0].Has || !first[1].Has || len(first[1].Lat) != 3 {
		t.Fatalf("only 电信 has samples: %+v", first)
	}
	seedSamples(t, a, "tokyo-web-01", "cu", "上海联通", 2, 161)
	if second := a.netStats("tokyo-web-01"); second[0].Has {
		t.Errorf("a sample stored within the TTL should not show yet: %+v", second[0])
	}
	a.netCache["tokyo-web-01"] = netEntry{at: time.Now().Add(-2 * netCacheTTL), rows: a.netCache["tokyo-web-01"].rows}
	if third := a.netStats("tokyo-web-01"); !third[0].Has {
		t.Errorf("after the TTL the stored samples are read again: %+v", third[0])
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
	a.Core.LatencySampler = func(context.Context, string, int) nettest.Latency {
		return nettest.Latency{Sent: 10, Recv: 10, Avg: 42}
	}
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
	a.netCache = nil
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
	if !rows[0].Has || func() bool { ms, _ := rows[0].Cur(); return ms != 166 }() || !rows[1].Has || !rows[2].Has {
		t.Errorf("the rows show the new results: %+v", rows)
	}
	pumpUntil(t, a, tt, "the card to show them", func() bool { return tt.HasText("166ms") })
}

// A host name too long for the card is cut, and hovering it shows the whole name in a tooltip (cards and list rows).
func TestLongHostNameShowsInATooltip(t *testing.T) {
	const long = "tokyo-web-01-with-a-name-far-too-long-to-fit-on-one-card-line-0123456789"
	for _, list := range []bool{false, true} {
		a := fixture(t)
		sv, _ := a.Core.Server("tokyo-web-01")
		sv.Alias = long
		if err := a.Core.Store.SaveServer(context.Background(), sv); err != nil {
			t.Fatal(err)
		}
		a.reloadServers(context.Background())
		a.listView = list
		tt := ui.NewTester(a.View, 1100, 900)
		settle(tt)
		count := func() int {
			n := 0
			for _, s := range tt.Texts() {
				if s == long {
					n++
				}
			}
			return n
		}
		before := count()
		r, ok := tt.Find(long)
		if !ok || before == 0 {
			t.Fatalf("list=%v: the host is not shown: %q", list, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Advance(1500 * time.Millisecond)
		tt.Frame()
		if after := count(); after <= before {
			t.Errorf("list=%v: no tooltip with the whole name (%d before, %d after)", list, before, after)
		}
	}
}

// The speeds and the period totals stay on one line, even with large figures in the narrowest card.
func TestTrafficLineStaysOnOneLine(t *testing.T) {
	a := fixture(t)
	sn := a.snaps["tokyo-web-01"]
	sn.TXBps, sn.RXBps = 371.1e3, 1.5e6
	a.apply(map[string]monitor.Snapshot{"tokyo-web-01": sn}) // a refresh of the snapshots re-reads the traffic: set it after
	a.trafficCache = map[string]trafficInfo{"tokyo-web-01": {Used: 338_300_000_000, RX: 155_200_000_000, TX: 183_100_000_000,
		Start: time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local), End: time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)}}
	for _, w := range []int{MinWindowWidth + 20, 700, 1300} {
		tt := ui.NewTester(a.View, w, 900)
		settle(tt)
		shot(t, tt, fmt.Sprintf("trafficline-%d", w))
		cyc, ok := tt.Find("本周期 ↑183.1G ↓155.2G")
		if !ok {
			t.Fatalf("w=%d: the period totals were cut: %q", w, tt.Texts())
		}
		var speed ui.Rect
		found := false
		for _, n := range tt.AccessAll() {
			if strings.Contains(n.Name, "371.1K/s") {
				speed, found = n.Bounds, true
			}
		}
		if !found {
			t.Fatalf("w=%d: no speed text: %q", w, tt.Texts())
		}
		if d := cyc.Y - speed.Y; d > 6 || d < -6 {
			t.Errorf("w=%d: the totals (%+v) are not on the speeds' line (%+v)", w, cyc, speed)
		}
		if speed.X+speed.W > cyc.X {
			t.Errorf("w=%d: the speeds (%+v) run into the totals (%+v)", w, speed, cyc)
		}
	}
}

// seedLocal stores n samples from this machine to a host, the newest now, all with the given reply time.
func seedLocal(t *testing.T, a *App, id string, n int, ms float64) {
	t.Helper()
	for i := 0; i < n; i++ {
		l := store.LatencySample{ServerID: id, TS: time.Now().Add(-time.Duration(i) * 30 * time.Second).Unix(), Sent: 10, Recv: 10, AvgMS: ms}
		if err := a.Core.Store.AddLatencySample(context.Background(), l); err != nil {
			t.Fatal(err)
		}
	}
}

// The block has a row for this machine under the three carriers, and a carrier target that answered nothing is "不响应"
// in grey, not a red 100% loss.
func TestCardShowsTheLocalRowAndASilentTarget(t *testing.T) {
	a := fixture(t)
	a.cardNet = true
	seedSamples(t, a, "tokyo-web-01", "ct", "上海电信", 10, 4)
	seedSamples(t, a, "tokyo-web-01", "cu", "上海联通", 10, 5)
	for i := 0; i < 10; i++ { // the mobile target never answers
		c := store.CarrierSample{ServerID: "tokyo-web-01", Carrier: "cm", Target: "上海移动", Sent: 10, Recv: 0, TS: time.Now().Add(-time.Duration(i) * 30 * time.Second).Unix()}
		if err := a.Core.Store.AddCarrierSample(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	seedLocal(t, a, "tokyo-web-01", 12, 31)
	tt := ui.NewTester(a.View, 1300, 900)
	settle(tt)
	for _, s := range []string{"本机", "到主机", "31ms", "4ms", "5ms", "不响应"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
	if tt.HasText("无回应") {
		t.Errorf("a target that never answers is not a red outage: %q", tt.Texts())
	}
	shot(t, tt, "card-local-silent")
}
