package gui

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// These tests run the adapters against the real core packages on a temporary database. Nothing
// leaves the machine: latency probes a listener this test opens, and there are no SSH-backed runs.

func TestRealServicesAreWired(t *testing.T) {
	a := fixture(t)
	if a.svc.tests == nil || a.svc.billing == nil || a.svc.traffic == nil {
		t.Fatalf("services %+v", a.svc)
	}
	// Main builds the App before the Core: Load fills the services in.
	b := New(nil)
	b.Core = a.Core
	if err := b.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b.svc.tests == nil || b.svc.billing == nil || b.svc.traffic == nil {
		t.Fatalf("Load did not wire the services: %+v", b.svc)
	}
}

func TestRealTargetsAndSettings(t *testing.T) {
	a := fixture(t)
	ts := a.svc.tests
	def := ts.Targets()
	carriers := map[string]bool{}
	for _, x := range def {
		carriers[x.Carrier] = true
	}
	if len(def) < 3 || !carriers["ct"] || !carriers["cu"] || !carriers["cm"] {
		t.Fatalf("default targets %v", def)
	}
	if ts.DefaultSpeedURL() == "" {
		t.Error("no default speed URL")
	}
	if err := ts.SaveTargets([]routeTarget{{Carrier: "cu", Name: "我的联通", Host: "cu.mine.example"}}); err != nil {
		t.Fatal(err)
	}
	if got := ts.Targets(); len(got) != 1 || got[0].Host != "cu.mine.example" || got[0].Carrier != "cu" {
		t.Errorf("saved targets %v", got)
	}
	if err := ts.SaveTargets(nil); err != nil {
		t.Fatal(err)
	}
	if got := ts.Targets(); len(got) != len(def) {
		t.Errorf("reset targets %v", got)
	}
}

func TestRealLatencyHistoryAndReport(t *testing.T) {
	a := fixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback listener:", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	s, _ := a.Core.Server("hk-cn2-gia")
	s.Host, s.Port = "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
	if err := a.Core.Store.SaveServer(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Core.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	var ticks, lost int
	res, err := a.svc.tests.Latency(t.Context(), "hk-cn2-gia", 4, func(ms float64, ok bool) {
		ticks++
		if !ok {
			lost++
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if ticks != 4 || res.Sent != 4 || res.Recv != 4 || res.Avg <= 0 {
		t.Errorf("ticks %d res %+v", ticks, res)
	}
	h := a.svc.tests.History("hk-cn2-gia", kindLatency, 5)
	if len(h) != 1 || h[0].Lat == nil || h[0].Lat.Sent != 4 {
		t.Fatalf("history %+v", h)
	}

	// A stored route, speed and benchmark come back decoded, carriers matched by target host.
	ctx := t.Context()
	put := func(kind string, v any, ts time.Time) {
		js, _ := json.Marshal(v)
		if _, err := a.Core.Store.AddTestResult(ctx, "hk-cn2-gia", kind, ts.Unix(), js); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	ct := a.svc.tests.Targets()[0]
	put(kindRoute, nettest.RouteResult{Target: ct.Host, Name: ct.Name, Tool: "mtr", Verdict: "回程走 CN2 GIA，全程 AS4809，没有绕路",
		Hops: []nettest.Hop{{N: 1, IP: "10.0.0.1", Tag: nettest.TagPrivate}, {N: 2, IP: "59.43.1.1", ASN: "AS4809", Tag: "CN2", RTTms: 1.9}}}, now)
	put(kindSpeed, nettest.Speed{URL: "http://speed.example/100MB.bin", Mbps: 612.4, Seconds: 10, Bytes: 100 << 20}, now)
	f := 1182.0
	put(kindBench, nettest.Bench{CPUSingle: &f, CPUMulti: &f}, now)

	rs := a.loadResults("hk-cn2-gia")
	if rs.Lat == nil || rs.Speed == nil || rs.Speed.Mbps != 612.4 || rs.Bench == nil || rs.Bench.CPUSingle != 1182 {
		t.Fatalf("results %+v", rs)
	}
	rt := rs.Routes["ct"]
	if rt == nil || len(rt.Hops) != 2 || !rt.Hops[0].Private || rt.Hops[1].TagKind != "cn2" || rt.Hops[1].Tag != "CN2" {
		t.Fatalf("route %+v", rt)
	}
	rep, err := a.svc.tests.Report("hk-cn2-gia")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Latency == nil || len(rep.Routes) != 1 || rep.Speed == nil || rep.Bench == nil {
		t.Errorf("report %+v", rep)
	}

	// The sidebar shows the stored results of the real core.
	tt := ui.NewTester(a.View, 1100, 1500)
	a.openTests([]string{"hk-cn2-gia"})
	settle(tt)
	wantTexts(t, tt, "回程路由", "回程走 CN2 GIA，全程 AS4809，没有绕路", "59.43.1.1", "延迟与丢包", "测速", "性能基准")
	shot(t, tt, "m3-real-stored")
}

func TestRealBillingTrafficAdapters(t *testing.T) {
	a := fixture(t)
	ctx := t.Context()
	today := time.Now()
	due := today.AddDate(0, 0, 3).Format("2006-01-02")
	save := func(id string, b store.Billing) {
		b.ServerID = id
		if err := a.Core.BillingSave(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	save("tokyo-web-01", store.Billing{Price: 6, Currency: "USD", CycleMonths: 1, NextDue: due, RemindDays: []int{7, 3, 1}, TrafficQuota: 1000 * gbyte, TrafficMode: "out", BillingDay: 1})
	save("hk-cn2-gia", store.Billing{Price: 120, Currency: "CNY", CycleMonths: 12, NextDue: today.AddDate(0, 3, 0).Format("2006-01-02"), AutoRenew: true})
	save("la-backup", store.Billing{Price: 500, Currency: "JPY", CycleMonths: 1, NextDue: today.AddDate(0, 0, 40).Format("2006-01-02")})

	bs := a.svc.billing
	if err := bs.SaveSettings(billSettings{Base: "CNY", Rates: map[string]float64{"USD": 7}, RemindDays: []int{14, 7}, TrafficWarns: []int{70, 90}}); err != nil {
		t.Fatal(err)
	}
	st := bs.Settings()
	if st.Base != "CNY" || st.Rates["USD"] != 7 || len(st.RemindDays) != 2 || st.RemindDays[0] != 14 || len(st.TrafficWarns) != 2 || st.TrafficWarns[1] != 90 {
		t.Fatalf("settings %+v", st)
	}
	sum, err := bs.Summary(today)
	if err != nil {
		t.Fatal(err)
	}
	// 6 USD*7 + 120/12 = 42 + 10 = 52 per month; JPY has no rate.
	if sum.Month != 52 || sum.Year != 624 || len(sum.MissingFor) != 1 || sum.MissingFor[0] != "JPY" || len(sum.Rows) != 3 {
		t.Fatalf("summary %+v", sum)
	}
	byID := map[string]billRow{}
	for _, r := range sum.Rows {
		byID[r.ServerID] = r
	}
	tok := byID["tokyo-web-01"]
	if tok.DaysLeft != 3 || tok.Group != "7d" || tok.Provider != "Vultr" || tok.RenewURL != "https://example.com/renew" || tok.Monthly != 42 {
		t.Errorf("tokyo %+v", tok)
	}
	if byID["la-backup"].NoRate != true || byID["hk-cn2-gia"].Auto != true {
		t.Errorf("rows %+v", byID)
	}
	csv, err := bs.CSV(today)
	if err != nil || !strings.Contains(string(csv), "tokyo-web-01") {
		t.Errorf("csv %q %v", csv, err)
	}

	// The window shows the totals.
	a.refreshBilling()
	tt := ui.NewTester(a.View, 1100, 1000)
	settle(tt)
	wantTexts(t, tt, "本月 ¥52.00", "3 天后到期")

	// Traffic: calibrate to what the provider panel shows, then read it back.
	ts := a.svc.traffic
	if err := ts.Calibrate("tokyo-web-01", 412*gbyte); err != nil {
		t.Fatal(err)
	}
	ti, ok := ts.Traffic("tokyo-web-01")
	if !ok || ti.Used != 412*gbyte || ti.Quota != 1000*gbyte || ti.Source != "manual" || ti.CalibratedAt.IsZero() || ti.Mode != "out" || ti.Start.IsZero() || !ti.End.After(ti.Start) {
		t.Errorf("traffic %+v", ti)
	}
	if _, ok := ts.Traffic("fra-db-01"); ok {
		t.Error("a server with no quota and no data should show no traffic")
	}
	a.refreshTraffic()
	tt.Frame()
	wantTexts(t, tt, "本月流量 41%")
}

func TestAttentionSummaryAndFilter(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1000)
	settle(tt)
	wantTexts(t, tt, "件事需要处理")
	items := a.attention()
	var titles []string
	for _, it := range items {
		titles = append(titles, it.title)
	}
	joined := strings.Join(titles, "|")
	for _, want := range []string{"la-backup 离线", "fra-db-01 CPU 偏高", "hk-cn2-gia 流量 78%", "tokyo-web-01 即将到期", "la-backup 即将到期"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %q", want, joined)
		}
	}
	if err := tt.Click("需要处理"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	wantTexts(t, tt, "hk-cn2-gia 流量 78%", "已用 780 GB / 1.00 TB · 按当前速度月底约 130%", "tokyo-web-01 即将到期", "还有 3 天到期", "la-backup 即将到期", "已过期 4 天")
	shot(t, tt, "m4-attention-open")
	// Due soon opens the billing sidebar.
	if err := tt.Click("tokyo-web-01 即将到期"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.bill == nil {
		t.Error("the due item should open the billing sidebar")
	}
	a.bill = nil
	// 只看需关注 keeps servers that only have a renewal or traffic issue.
	if !a.needsAttention("tokyo-web-01") || !a.needsAttention("hk-cn2-gia") || a.needsAttention("win-build") {
		t.Errorf("needsAttention tokyo=%v hk=%v win=%v", a.needsAttention("tokyo-web-01"), a.needsAttention("hk-cn2-gia"), a.needsAttention("win-build"))
	}
	a.attnOnly = true
	tt.Frame()
	noTexts(t, tt, "win-build")
	wantTexts(t, tt, "tokyo-web-01", "hk-cn2-gia")
}

func TestServerFormClearingBillingDeletesRow(t *testing.T) {
	a := fixture(t)
	ctx := t.Context()
	if err := a.Core.BillingSave(ctx, store.Billing{ServerID: "tokyo-web-01", Price: 6, Currency: "USD", CycleMonths: 1, NextDue: "2026-12-01"}); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(a.View, 1100, 900)
	a.openForm("tokyo-web-01")
	f := a.form
	if !f.bill.exists || f.bill.price != 6 {
		t.Fatalf("form %+v", f.bill)
	}
	f.bill.price, f.bill.due = 0, ""
	a.saveForm(f)
	pumpUntil(t, a, tt, "save", func() bool { return a.form == nil })
	if _, ok, _ := a.Core.BillingGet(ctx, "tokyo-web-01"); ok {
		t.Error("clearing the group should delete the billing row")
	}
	// A traffic plan without a date is kept (the core's validated path needs a date, the store does not).
	a.openForm("hk-cn2-gia")
	a.form.bill.quota = 1
	a.form.bill.unitIdx = 1
	a.saveForm(a.form)
	pumpUntil(t, a, tt, "save", func() bool { return a.form == nil })
	b, ok, _ := a.Core.BillingGet(ctx, "hk-cn2-gia")
	if !ok || b.TrafficQuota != 1*tbyte {
		t.Errorf("traffic-only row %+v %v", b, ok)
	}
}
