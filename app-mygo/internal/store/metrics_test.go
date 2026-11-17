package store

import (
	"context"
	"path/filepath"
	"testing"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.SaveServer(context.Background(), Server{ID: "a", Alias: "a", Host: "h", Username: "u", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTestResultsOrderLimitPrune(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t)
	for i := int64(1); i <= 5; i++ {
		if _, err := s.AddTestResult(ctx, "a", "latency", 100+i, []byte(`{"avg":1}`)); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = s.AddTestResult(ctx, "a", "bench", 50, []byte(`{}`))
	got, err := s.TestResults(ctx, "a", "latency", 3)
	if err != nil || len(got) != 3 || got[0].TS != 105 || got[2].TS != 103 || got[0].Kind != "latency" {
		t.Fatalf("latest three: %+v %v", got, err)
	}
	if all, _ := s.TestResults(ctx, "a", "", 0); len(all) != 6 {
		t.Fatalf("all kinds: %d", len(all))
	}
	if err := s.PruneTestResults(ctx, "a", "latency", 2); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.TestResults(ctx, "a", "latency", 10); len(got) != 2 || got[0].TS != 105 || got[1].TS != 104 {
		t.Fatalf("after prune: %+v", got)
	}
	if b, _ := s.TestResults(ctx, "a", "bench", 10); len(b) != 1 {
		t.Fatal("prune touched another kind")
	}
	if err := s.DeleteTestResult(ctx, got[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.TestResults(ctx, "a", "latency", 10); len(got) != 1 {
		t.Fatalf("after delete: %+v", got)
	}
	// results disappear with their server
	if err := s.DeleteServer(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.TestResults(ctx, "a", "", 0); len(all) != 0 {
		t.Fatalf("results survived the server: %d", len(all))
	}
}

func TestTrafficTables(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t)
	if err := s.RecordTraffic(ctx, "a", []TrafficCounter{{Iface: "eth0", BootID: "b1", RX: 10, TX: 20, TS: 1}}, "2026-11-01", 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordTraffic(ctx, "a", []TrafficCounter{{Iface: "eth0", BootID: "b1", RX: 110, TX: 320, TS: 2}, {Iface: "eth1", BootID: "b1", RX: 1, TX: 1, TS: 2}}, "2026-11-01", 100, 300); err != nil {
		t.Fatal(err)
	}
	cs, err := s.TrafficCounters(ctx, "a")
	if err != nil || len(cs) != 2 || cs["eth0"].RX != 110 || cs["eth0"].TS != 2 || cs["eth1"].BootID != "b1" {
		t.Fatalf("counters %+v %v", cs, err)
	}
	m, ok, err := s.TrafficMonth(ctx, "a", "2026-11-01")
	if err != nil || !ok || m.RX != 100 || m.TX != 300 || m.Source != "counters" || m.CalibratedAt != 0 {
		t.Fatalf("month %+v %v %v", m, ok, err)
	}
	if _, ok, _ := s.TrafficMonth(ctx, "a", "2026-10-01"); ok {
		t.Fatal("phantom month")
	}
	// calibration overwrites and stamps; later increments add on top and keep the source
	if err := s.SetTrafficMonth(ctx, TrafficMonth{ServerID: "a", PeriodStart: "2026-11-01", RX: 1000, TX: 2000, Source: "manual", CalibratedAt: 99}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordTraffic(ctx, "a", nil, "2026-11-01", 5, 6); err != nil {
		t.Fatal(err)
	}
	m, _, _ = s.TrafficMonth(ctx, "a", "2026-11-01")
	if m.RX != 1005 || m.TX != 2006 || m.Source != "manual" || m.CalibratedAt != 99 {
		t.Fatalf("after calibrate+record %+v", m)
	}
	_ = s.RecordTraffic(ctx, "a", nil, "2026-12-01", 1, 1)
	ms, _ := s.TrafficMonths(ctx, "a", 5)
	if len(ms) != 2 || ms[0].PeriodStart != "2026-12-01" {
		t.Fatalf("months %+v", ms)
	}
}

func TestBillingGetDelete(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t)
	if _, ok, err := s.Billing(ctx, "a"); ok || err != nil {
		t.Fatalf("empty: %v %v", ok, err)
	}
	b := Billing{ServerID: "a", Price: 36, Currency: "CNY", CycleMonths: 12, NextDue: "2027-01-01", AutoRenew: true, RemindDays: []int{14, 3}, TrafficQuota: 5e11, TrafficMode: "out", BillingDay: 15}
	if err := s.SaveBilling(ctx, b); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Billing(ctx, "a")
	if err != nil || !ok || got.Price != 36 || !got.AutoRenew || len(got.RemindDays) != 2 || got.RemindDays[0] != 14 || got.TrafficQuota != 5e11 || got.TrafficMode != "out" || got.BillingDay != 15 {
		t.Fatalf("got %+v %v %v", got, ok, err)
	}
	if err := s.DeleteBilling(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Billing(ctx, "a"); ok {
		t.Fatal("not deleted")
	}
}
