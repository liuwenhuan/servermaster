package gui

import (
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func hop(asn, tag string, rtt, loss float64, private bool) hopRes {
	return hopRes{ASN: asn, Tag: tag, RTT: rtt, Loss: loss, Private: private}
}

func routeRec(car, name string, at time.Time, hops ...hopRes) testRecord {
	return testRecord{Kind: nettest.KindRoute, At: at, Route: &routeRes{Carrier: car, Name: name, Hops: hops, At: at}}
}

func TestLastReplySkipsPrivateAndSilentHops(t *testing.T) {
	hops := []hopRes{
		hop("", "内网", 0.3, 0, true),
		hop("AS4809", "CN2", 160, 0, false),
		hop("AS4809", "CN2", 166, 1.5, false),
		hop("", "", 0, 100, false), // the target does not answer
	}
	rtt, loss := lastReply(hops)
	if rtt != 166 || loss != 1.5 {
		t.Errorf("lastReply = %v ms, %v%%; want the last hop that answered (166, 1.5)", rtt, loss)
	}
	if rtt, loss := lastReply([]hopRes{hop("", "内网", 0.3, 0, true)}); rtt != 0 || loss != 0 {
		t.Errorf("only a private hop: %v, %v", rtt, loss)
	}
	if rtt, _ := lastReply(nil); rtt != 0 {
		t.Error("no hops")
	}
}

func TestRouteLabelPrefersPremiumBackbone(t *testing.T) {
	cn2 := hop("AS4809", "CN2 GIA", 150, 0, false)
	std := hop("AS4134", "163", 140, 0, false)
	acc := hop("AS4812", "电信上海", 170, 0, false) // an access network says nothing about the backbone
	cases := []struct {
		name string
		hops []hopRes
		want string
	}{
		{"premium after standard", []hopRes{std, cn2, acc}, "CN2 GIA"},
		{"standard only", []hopRes{acc, std}, "163"},
		{"nothing known", []hopRes{acc, hop("", "", 10, 0, false), hop("AS64512", "", 12, 0, false)}, ""},
		{"no hops", nil, ""},
	}
	for _, c := range cases {
		if got := routeLabel(c.hops); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCarrierStatsFollowTheFirstTestedTarget(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	targets := []routeTarget{
		{Carrier: "ct", Name: "上海电信"}, {Carrier: "ct", Name: "广州电信"},
		{Carrier: "cu", Name: "上海联通"}, {Carrier: "cm", Name: "上海移动"},
	}
	cn2 := func(rtt, loss float64) []hopRes {
		return []hopRes{hop("AS4809", "CN2", rtt-5, 0, false), hop("AS4809", "CN2", rtt, loss, false)}
	}
	recs := []testRecord{ // newest first
		routeRec("ct", "广州电信", now, cn2(190, 0)...),
		routeRec("ct", "上海电信", now.Add(-time.Minute), cn2(166, 0.5)...),
		routeRec("cu", "上海联通", now.Add(-time.Minute), hop("AS9929", "9929", 161, 0, false)),
		routeRec("ct", "上海电信", now.Add(-time.Hour), cn2(150, 0)...),
		routeRec("ct", "上海电信", now.Add(-2*time.Hour), cn2(158, 0)...),
	}
	rows := carrierStats(targets, recs)
	if len(rows) != 3 || rows[0].Carrier != "cu" || rows[1].Carrier != "ct" || rows[2].Carrier != "cm" {
		t.Fatalf("rows are in the order 联通, 电信, 移动: %+v", rows)
	}
	cu, ct, cm := rows[0], rows[1], rows[2]
	if !cu.Has || cu.RTT != 161 || cu.Route != "9929" || cu.Target != "上海联通" {
		t.Errorf("联通: %+v", cu)
	}
	// 电信 has two targets with results: the row sticks to the first of the list, not to the newest result
	if !ct.Has || ct.Target != "上海电信" || ct.RTT != 166 || ct.Loss != 0.5 || ct.Route != "CN2" {
		t.Errorf("电信: %+v", ct)
	}
	if want := []float64{158, 150, 166}; len(ct.Series) != 3 || ct.Series[0] != want[0] || ct.Series[1] != want[1] || ct.Series[2] != want[2] {
		t.Errorf("电信 trend should be that target's runs, oldest first: %v", ct.Series)
	}
	if !ct.At.Equal(now.Add(-time.Minute)) {
		t.Errorf("电信 tested at %v", ct.At)
	}
	if cm.Has {
		t.Errorf("移动 was never tested: %+v", cm)
	}
}

func TestCarrierStatsKeepsResultsOfARemovedTarget(t *testing.T) {
	rows := carrierStats([]routeTarget{{Carrier: "cm", Name: "北京移动"}},
		[]testRecord{routeRec("cm", "上海移动", time.Now(), hop("AS58807", "CMIN2", 171, 0, false))})
	if cm := rows[2]; !cm.Has || cm.Target != "上海移动" || cm.Route != "CMIN2" {
		t.Errorf("a result of a target that left the list still shows: %+v", cm)
	}
}

func TestCarrierStatsSeriesIsCapped(t *testing.T) {
	now := time.Now()
	var recs []testRecord
	for i := 0; i < 30; i++ {
		recs = append(recs, routeRec("ct", "上海电信", now.Add(-time.Duration(i)*time.Hour), hop("AS4809", "CN2", float64(100+i), 0, false)))
	}
	ct := carrierStats([]routeTarget{{Carrier: "ct", Name: "上海电信"}}, recs)[1]
	if len(ct.Series) != netSeriesLen {
		t.Fatalf("trend has %d points, want %d", len(ct.Series), netSeriesLen)
	}
	if ct.Series[len(ct.Series)-1] != 100 || ct.Series[0] != float64(100+netSeriesLen-1) {
		t.Errorf("the trend is the newest runs, oldest first: %v", ct.Series)
	}
}

func TestCarrierStatsIgnoresOtherKinds(t *testing.T) {
	rows := carrierStats(nil, []testRecord{{Kind: nettest.KindLatency, Lat: &latencyRes{Avg: 12}}, {Kind: nettest.KindRoute}})
	for _, r := range rows {
		if r.Has {
			t.Errorf("nothing to show: %+v", r)
		}
	}
}

func TestNetLevels(t *testing.T) {
	for ms, want := range map[float64]int{12: 0, 99.9: 0, 100: 1, 199: 1, 200: 2, 480: 2} {
		if got := netLevel(ms); got != want {
			t.Errorf("netLevel(%v) = %d, want %d", ms, got, want)
		}
	}
	for loss, want := range map[float64]int{0: 0, 0.1: 1, 4.9: 1, 5: 2, 100: 2} {
		if got := lossLevel(loss); got != want {
			t.Errorf("lossLevel(%v) = %d, want %d", loss, got, want)
		}
	}
}

func TestCardFormatters(t *testing.T) {
	for n, want := range map[int64]string{183_100_000_000: "183.1G", 512_000_000: "512M", 7_000: "7K", 512: "512B", 1_200_000_000_000: "1.20T", 0: "0B"} {
		if got := compactBytes(n); got != want {
			t.Errorf("compactBytes(%d) = %q, want %q", n, got, want)
		}
	}
	for bps, want := range map[float64]string{0: "0 B/s", -5: "0 B/s", 68_000: "68 KB/s", 1_500_000: "1.5 MB/s", 700: "700 B/s"} {
		if got := rateH(bps); got != want {
			t.Errorf("rateH(%v) = %q, want %q", bps, got, want)
		}
	}
	for s, want := range map[string]string{
		"US · 洛杉矶": cardLocation(store.Server{Country: "us", City: "洛杉矶"}),
		"US":       cardLocation(store.Server{Country: "US"}),
		"东京":       cardLocation(store.Server{City: " 东京 "}),
		"":         cardLocation(store.Server{}),
	} {
		if s != want {
			t.Errorf("cardLocation = %q, want %q", want, s)
		}
	}
}

func TestCycleTextAndTip(t *testing.T) {
	ti := trafficInfo{RX: 155_200_000_000, TX: 183_100_000_000,
		Start: time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local), End: time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)}
	if got := cycleText(ti, true); got != "本周期 ↑183.1G ↓155.2G" {
		t.Errorf("cycleText = %q", got)
	}
	if got := cycleText(trafficInfo{}, false); got != "本周期 ↑— ↓—" {
		t.Errorf("no data: %q", got)
	}
	if got := cycleTip(ti, true); got != "计费周期 11/1 – 11/30（没设置账单周期时按自然月）" {
		t.Errorf("cycleTip = %q", got)
	}
	if cycleTip(trafficInfo{}, true) != "" || cycleTip(ti, false) != "" {
		t.Error("no tip without a period")
	}
}

func pingRec(car, name string, at time.Time, avg, loss float64) testRecord {
	return testRecord{Kind: nettest.KindCarrierPing, At: at, Ping: &nettest.CarrierPing{Carrier: car, Name: name, Target: "t", Sent: 10, Recv: 10, Avg: avg, LossPct: loss}}
}

func TestCarrierStatsPreferPingsAndKeepTheRouteLabel(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	targets := []routeTarget{{Carrier: "ct", Name: "上海电信"}}
	recs := []testRecord{
		routeRec("ct", "上海电信", now.Add(-5*time.Hour), hop("AS4809", "CN2 GIA", 120, 0, false)),
		pingRec("ct", "上海电信", now.Add(-time.Minute), 166, 2.5),
		pingRec("ct", "上海电信", now.Add(-time.Hour), 150, 0),
		pingRec("ct", "上海电信", now.Add(-2*time.Hour), 158, 0),
		pingRec("cu", "北京联通", now.Add(-time.Minute), 0, 100), // all lost
	}
	ct := carrierStats(targets, recs)[1]
	if !ct.Has || ct.RTT != 166 || ct.Loss != 2.5 || !ct.LossOK || ct.Route != "CN2 GIA" {
		t.Errorf("the ping gives the figures, the route the backbone: %+v", ct)
	}
	if want := []float64{158, 150, 166}; len(ct.Series) != 3 || ct.Series[0] != want[0] || ct.Series[2] != want[2] {
		t.Errorf("the trend is the pings, oldest first: %v", ct.Series)
	}
	if !ct.At.Equal(now.Add(-time.Minute)) {
		t.Errorf("measured at %v", ct.At)
	}
	cu := carrierStats(targets, recs)[0]
	if !cu.Has || cu.RTT != 0 || cu.Loss != 100 || !cu.LossOK || len(cu.Series) != 0 {
		t.Errorf("a ping nothing answered is 100%% loss with no reply time: %+v", cu)
	}
}

func TestCarrierStatsRouteOnlyHasNoLossWithoutAReply(t *testing.T) {
	rows := carrierStats(nil, []testRecord{routeRec("cm", "上海移动", time.Now(), hop("", "", 0, 100, false))})
	if cm := rows[2]; !cm.Has || cm.LossOK || cm.RTT != 0 {
		t.Errorf("a route whose target never answered says nothing about loss: %+v", cm)
	}
}

func TestDueText(t *testing.T) {
	cases := []struct {
		r    billRow
		want string
	}{
		{billRow{DaysLeft: 336, Price: 102, Currency: "USD", CycleMonths: 12}, "剩 336 天 · $102 / 年"},
		{billRow{DaysLeft: 20, Price: 15.9, Currency: "USD", CycleMonths: 1}, "剩 20 天 · $15.9 / 月"},
		{billRow{DaysLeft: -4, Price: 49.99, Currency: "USD", CycleMonths: 12}, "已过期 4 天 · $49.99 / 年"},
		{billRow{DaysLeft: 5}, "剩 5 天"},
		{billRow{DaysLeft: 5, Price: 30, Currency: "USD"}, "剩 5 天 · $30"},
	}
	for _, c := range cases {
		if got := dueText(c.r); got != c.want {
			t.Errorf("dueText(%+v) = %q, want %q", c.r, got, c.want)
		}
	}
	r := billRow{Due: time.Date(2026, 12, 8, 0, 0, 0, 0, time.Local), Auto: true}
	if got := dueTip(r); got != "2026/12/08 到期 · 自动续费" {
		t.Errorf("dueTip = %q", got)
	}
}
