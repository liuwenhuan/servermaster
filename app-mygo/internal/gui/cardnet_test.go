package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func hop(asn, tag string, rtt, loss float64, private bool) hopRes {
	return hopRes{ASN: asn, Tag: tag, RTT: rtt, Loss: loss, Private: private}
}

func routeRec(car, name string, at time.Time, hops ...hopRes) testRecord {
	return testRecord{Kind: nettest.KindRoute, At: at, Route: &routeRes{Carrier: car, Name: name, Hops: hops, At: at}}
}

func TestRouteLabelOfTheCardRows(t *testing.T) {
	hh := func(ip, asn string, rtt float64) hopRes { return hopRes{IP: ip, ASN: asn, RTT: rtt} }
	// a CN2 route whose hops have no AS printed (59.43.x.x) is CN2 GIA for a telecom target, and "via CN2" for a mobile one
	hops := []hopRes{hh("45.78.0.200", "AS25820", 17), {Private: true, IP: "10.0.0.1", RTT: 0.3}, hh("218.30.48.142", "AS4134", 0.8),
		hh("59.43.246.113", "", 130), hh("101.95.88.222", "AS4812", 131)}
	if got := routeLabel("ct", hops); got != "CN2 GIA" {
		t.Errorf("telecom: %q", got)
	}
	if got := routeLabel("cm", hops); got != "经 CN2" {
		t.Errorf("mobile over CN2: %q", got)
	}
	if got := routeLabel("cu", hops); got != "" {
		t.Errorf("a carrier with no line of its own in the route has no label: %q", got)
	}
	if got := routeLabel("ct", nil); got != "" {
		t.Errorf("no hops: %q", got)
	}
}

func TestCardFormatters(t *testing.T) {
	for n, want := range map[int64]string{183_100_000_000: "183.1G", 512_000_000: "512M", 7_000: "7K", 512: "512B", 1_200_000_000_000: "1.20T", 0: "0B"} {
		if got := compactBytes(n); got != want {
			t.Errorf("compactBytes(%d) = %q, want %q", n, got, want)
		}
	}
	for bps, want := range map[float64]string{0: "0B/s", -5: "0B/s", 68_000: "68K/s", 1_500_000: "1.5M/s", 700: "700B/s", 371_100: "371.1K/s"} {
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

func sample(car, name string, at time.Time, avg float64, sent, recv int) store.CarrierSample {
	return store.CarrierSample{ServerID: "a", Carrier: car, TS: at.Unix(), Target: name, Sent: sent, Recv: recv, AvgMS: avg}
}

// The rows follow the first target of a carrier that has anything, take the strips from its samples (oldest first)
// and the backbone from its latest route trace.
func TestCarrierStatsFromSamplesAndRoute(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	targets := []routeTarget{{Carrier: "ct", Name: "上海电信"}, {Carrier: "ct", Name: "广州电信"}, {Carrier: "cu", Name: "上海联通"}, {Carrier: "cm", Name: "上海移动"}}
	cn2 := []hopRes{hop("AS4809", "CN2 GIA", 150, 0, false)}
	routes := []testRecord{
		routeRec("ct", "广州电信", now, cn2...),
		routeRec("ct", "上海电信", now.Add(-time.Hour), cn2...),
	}
	samples := []store.CarrierSample{ // newest first within a carrier, as the store gives them
		sample("ct", "上海电信", now, 166, 3, 3),
		sample("ct", "上海电信", now.Add(-30*time.Second), 158, 3, 2),
		sample("ct", "上海电信", now.Add(-time.Minute), 0, 3, 0),
		sample("ct", "广州电信", now, 999, 3, 3), // another target of the same carrier: not the row's
		sample("cu", "上海联通", now, 161, 3, 3),
	}
	rows := carrierStats(targets, routes, samples)
	if len(rows) != 3 || rows[0].Carrier != "cu" || rows[1].Carrier != "ct" || rows[2].Carrier != "cm" {
		t.Fatalf("rows are in the order 联通, 电信, 移动: %+v", rows)
	}
	cu, ct, cm := rows[0], rows[1], rows[2]
	if !cu.Has || cu.Target != "上海联通" || len(cu.Lat) != 1 || cu.Route != "" {
		t.Errorf("联通 has a sample and no trace: %+v", cu)
	}
	if !ct.Has || ct.Target != "上海电信" || ct.Route != "CN2 GIA" {
		t.Errorf("电信 follows the first target of the list: %+v", ct)
	}
	if want := []float64{0, 158, 166}; len(ct.Lat) != 3 || ct.Lat[0] != want[0] || ct.Lat[1] != want[1] || ct.Lat[2] != want[2] {
		t.Errorf("the strip is that target's samples, oldest first: %v", ct.Lat)
	}
	if len(ct.Loss) != 3 || ct.Loss[0] != 100 || ct.Loss[2] != 0 || ct.Loss[1] < 33 || ct.Loss[1] > 34 {
		t.Errorf("loss per sample: %v", ct.Loss)
	}
	if avg := ct.AvgLoss(); avg < 44 || avg > 45 {
		t.Errorf("mean loss %v, want 4 of 9 pings", avg)
	}
	if ct.Sent != 9 || ct.Lost != 4 || ct.MinSent != 3 {
		t.Errorf("pings sent and lost: %+v", ct)
	}
	if ms, ok := ct.Cur(); !ok || ms != 166 || !ct.At.Equal(now) {
		t.Errorf("the newest sample is the current one: %v %v at %v", ms, ok, ct.At)
	}
	if cm.Has {
		t.Errorf("移动 has nothing: %+v", cm)
	}
	if _, ok := cm.Cur(); ok || cm.AvgLoss() != 0 {
		t.Error("no samples: no current value, no loss")
	}
}

func TestCarrierStatsKeepsOnlyTheNewestSamples(t *testing.T) {
	now := time.Now()
	var samples []store.CarrierSample
	for i := 0; i < 50; i++ { // newest first
		samples = append(samples, sample("ct", "上海电信", now.Add(-time.Duration(i)*time.Minute), float64(100+i), 3, 3))
	}
	ct := carrierStats([]routeTarget{{Carrier: "ct", Name: "上海电信"}}, nil, samples)[1]
	if len(ct.Lat) != netSampleN {
		t.Fatalf("%d samples, want %d", len(ct.Lat), netSampleN)
	}
	if ct.Lat[len(ct.Lat)-1] != 100 || ct.Lat[0] != float64(100+netSampleN-1) {
		t.Errorf("the newest ones, oldest first: %v", ct.Lat)
	}
}

func TestCarrierStatsKeepsResultsOfARemovedTarget(t *testing.T) {
	rows := carrierStats([]routeTarget{{Carrier: "cm", Name: "北京移动"}}, nil,
		[]store.CarrierSample{sample("cm", "上海移动", time.Now(), 171, 3, 3)})
	if cm := rows[2]; !cm.Has || cm.Target != "上海移动" || len(cm.Lat) != 1 {
		t.Errorf("a sample of a target that left the list still shows: %+v", cm)
	}
}

func TestCarrierStatsWithOnlyARouteHasNoStrip(t *testing.T) {
	rows := carrierStats([]routeTarget{{Carrier: "cm", Name: "上海移动"}},
		[]testRecord{routeRec("cm", "上海移动", time.Now(), hop("AS58807", "CMIN2", 171, 0, false))}, nil)
	if cm := rows[2]; !cm.Has || cm.Route != "CMIN2" || len(cm.Lat) != 0 {
		t.Errorf("a trace without samples shows the backbone and empty strips: %+v", cm)
	}
}

// The color scale: green under 100 ms, green turning to light red at 200, to dark red at 400 and no further; a loss
// is the same scale in steps.
func TestLatencyColorScale(t *testing.T) {
	for _, dark := range []bool{false, true} {
		rgb := func(ms float64) (r, g, b uint8) { c := latencyColor(ms, dark); return c.R, c.G, c.B }
		if latencyColor(10, dark) != latencyColor(100, dark) {
			t.Errorf("dark=%v: everything under 100 ms is the same green", dark)
		}
		if latencyColor(400, dark) != latencyColor(900, dark) {
			t.Errorf("dark=%v: from 400 ms it is the same dark red", dark)
		}
		r1, g1, _ := rgb(100)
		if g1 <= r1 {
			t.Errorf("dark=%v: 100 ms should be green: r %d g %d", dark, r1, g1)
		}
		r2, g2, _ := rgb(200)
		if r2 <= g2 {
			t.Errorf("dark=%v: 200 ms should be red: r %d g %d", dark, r2, g2)
		}
		// the scale moves: 100, 150, 200, 300 and 400 ms are five different colors
		seen := map[ui.Color]bool{}
		for _, ms := range []float64{100, 150, 200, 300, 400} {
			seen[latencyColor(ms, dark)] = true
		}
		if len(seen) != 5 {
			t.Errorf("dark=%v: the scale is not continuous: %d colors", dark, len(seen))
		}
		// dark red is darker than light red
		lum := func(c ui.Color) int { return int(c.R) + int(c.G) + int(c.B) }
		if lum(latencyColor(400, dark)) >= lum(latencyColor(200, dark)) {
			t.Errorf("dark=%v: 400 ms should be darker than 200 ms", dark)
		}
		if sampleLatencyColor(0, dark) != latencyColor(400, dark) {
			t.Errorf("dark=%v: a sample nothing answered is the worst color", dark)
		}
		steps := []struct {
			loss float64
			ms   float64
		}{{0, 0}, {0.5, 130}, {1.9, 130}, {2, 200}, {4.9, 200}, {5, 400}, {100, 400}}
		for _, s := range steps {
			if lossColor(s.loss, dark) != latencyColor(s.ms, dark) {
				t.Errorf("dark=%v: loss %v%% is the color of %v ms", dark, s.loss, s.ms)
			}
		}
	}
}

func TestHSLColor(t *testing.T) {
	for _, c := range []struct {
		h, s, l float64
		r, g, b uint8
	}{{0, 100, 50, 255, 0, 0}, {120, 100, 50, 0, 255, 0}, {240, 100, 50, 0, 0, 255}, {0, 0, 50, 128, 128, 128}} {
		if got := hslColor(c.h, c.s, c.l); got.R != c.r || got.G != c.g || got.B != c.b {
			t.Errorf("hsl(%v,%v,%v) = %v %v %v, want %v %v %v", c.h, c.s, c.l, got.R, got.G, got.B, c.r, c.g, c.b)
		}
	}
}

// The mean loss is over all the pings, not over the samples: one sample of ten and one of three are not equal.
func TestAvgLossIsOverThePings(t *testing.T) {
	now := time.Now()
	samples := []store.CarrierSample{ // newest first
		sample("ct", "上海电信", now, 100, 10, 9),
		sample("ct", "上海电信", now.Add(-time.Minute), 100, 10, 10),
		sample("ct", "上海电信", now.Add(-2*time.Minute), 100, 3, 3),
	}
	ct := carrierStats([]routeTarget{{Carrier: "ct", Name: "上海电信"}}, nil, samples)[1]
	if ct.Sent != 23 || ct.Lost != 1 || ct.MinSent != 3 {
		t.Fatalf("%+v", ct)
	}
	if got := ct.AvgLoss(); got < 4.3 || got > 4.4 {
		t.Errorf("1 of 23 pings = %v%%", got)
	}
	tip := netTip(ct)
	if !strings.Contains(tip, "最近 23 个包") || !strings.Contains(tip, "每次只发 3 个包") {
		t.Errorf("the tip says what the mean is over, and that this host sends fewer: %q", tip)
	}
	ct.MinSent = 10
	if strings.Contains(netTip(ct), "每次只发") {
		t.Error("a host that sends the full ten has no such note")
	}
}

func TestSampleLossColorSteps(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, c := range []struct {
			loss float64
			ms   float64
		}{{0, 0}, {10, 130}, {20, 200}, {30, 200}, {40, 400}, {100, 400}} {
			if sampleLossColor(c.loss, dark) != latencyColor(c.ms, dark) {
				t.Errorf("dark=%v: %v%% of one sample should be the color of %v ms", dark, c.loss, c.ms)
			}
		}
	}
}

// After a target that does not answer is replaced, the row follows the target of the newest sample.
func TestCarrierRowFollowsTheTargetInUse(t *testing.T) {
	now := time.Now()
	targets := []routeTarget{{Carrier: "cm", Name: "上海移动"}, {Carrier: "cm", Name: "广州移动"}}
	samples := []store.CarrierSample{ // newest first
		sample("cm", "广州移动", now, 40, 10, 10),
		sample("cm", "广州移动", now.Add(-30*time.Second), 41, 10, 10),
		sample("cm", "上海移动", now.Add(-5*time.Minute), 0, 10, 0),
	}
	cm := carrierStats(targets, nil, samples)[2]
	if cm.Target != "广州移动" || len(cm.Lat) != 2 || cm.Silent {
		t.Errorf("the target in use is the one of the newest sample, with only its samples: %+v", cm)
	}
}

// A target that answered none of at least five samples is silent; a recent answer, or too few samples, is not.
func TestSilentCarrierTarget(t *testing.T) {
	now := time.Now()
	targets := []routeTarget{{Carrier: "cm", Name: "上海移动"}}
	lost := func(n int) []store.CarrierSample {
		var out []store.CarrierSample
		for i := 0; i < n; i++ {
			out = append(out, sample("cm", "上海移动", now.Add(-time.Duration(i)*time.Minute), 0, 10, 0))
		}
		return out
	}
	if cm := carrierStats(targets, nil, lost(8))[2]; !cm.Silent || !cm.Has {
		t.Errorf("eight samples all lost: %+v", cm)
	}
	if cm := carrierStats(targets, nil, lost(3))[2]; cm.Silent {
		t.Errorf("three samples are not enough to say it is silent: %+v", cm)
	}
	withAnswer := append([]store.CarrierSample{sample("cm", "上海移动", now.Add(time.Second), 30, 10, 9)}, lost(8)...)
	if cm := carrierStats(targets, nil, withAnswer)[2]; cm.Silent {
		t.Errorf("an answer among them: %+v", cm)
	}
}

func TestLocalRow(t *testing.T) {
	now := time.Now()
	l := localRow([]store.LatencySample{ // newest first
		{TS: now.Unix(), Sent: 10, Recv: 9, AvgMS: 31},
		{TS: now.Add(-time.Minute).Unix(), Sent: 10, Recv: 10, AvgMS: 30},
	})
	if l.Carrier != localCarrier || !l.Has || len(l.Lat) != 2 || l.Lat[0] != 30 || l.Lat[1] != 31 || l.Sent != 20 || l.Lost != 1 {
		t.Errorf("%+v", l)
	}
	if ms, ok := l.Cur(); !ok || ms != 31 {
		t.Errorf("current %v %v", ms, ok)
	}
	if e := localRow(nil); e.Has || len(e.Lat) != 0 {
		t.Errorf("no samples: %+v", e)
	}
}

// The jump host errors are shown in a few words.
func TestShortErrOfJumpHosts(t *testing.T) {
	for in, want := range map[string]string{
		"jump host 1.2.3.4 does not allow forwarding (AllowTcpForwarding is off in its sshd_config)": "跳板机不允许转发（它的 sshd 设了 AllowTcpForwarding no）",
		"jump host 1.2.3.4 could not connect to the target 5.6.7.8:22: connect failed":               "跳板机连不上这台服务器",
	} {
		if got := shortErr(in); got != want {
			t.Errorf("shortErr(%q) = %q, want %q", in, got, want)
		}
	}
}
