package traffic

import (
	"context"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func utc(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, time.UTC)
}

func hourRows(t *testing.T, st *store.Store, rows ...store.AgentTrafficRow) {
	t.Helper()
	if err := st.PutAgentTraffic(context.Background(), "s1", rows); err != nil {
		t.Fatal(err)
	}
}

func setAgent(t *testing.T, st *store.Store, installedAt time.Time) {
	t.Helper()
	if err := st.SaveAgentState(context.Background(), store.AgentStateRow{ServerID: "s1", Installed: true, Version: 2, Fmt: 2, InstallID: "x", InstalledAt: installedAt.Unix()}); err != nil {
		t.Fatal(err)
	}
}

func hr(ts time.Time, rx, tx int64) store.AgentTrafficRow {
	return store.AgentTrafficRow{Hour: ts.Unix() / 3600 * 3600, Iface: "eth0", RX: rx, TX: tx}
}

func TestAgentInstallMonthSplitAndLaterMonths(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	clock := utc(2026, 11, 20, 12, 0)
	tr := &Tracker{Store: st, Now: func() time.Time { return clock }}

	// Before the service: the app's own counters counted 500/700 in November.
	if err := tr.Record(ctx, "s1", remote.Collect{TS: utc(2026, 11, 2, 0, 0).Unix(), BootID: "b", Net: []remote.Iface{{Name: "eth0", RX: 0, TX: 0}}}); err != nil {
		t.Fatal(err)
	}
	if err := tr.Record(ctx, "s1", remote.Collect{TS: utc(2026, 11, 9, 0, 0).Unix(), BootID: "b", Net: []remote.Iface{{Name: "eth0", RX: 500, TX: 700}}}); err != nil {
		t.Fatal(err)
	}
	// Nothing from the host yet and no state: nothing happens.
	if err := tr.ApplyAgent(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if s, _ := tr.Status(ctx, "s1"); s.Source != SourceCounters || s.RX != 500 {
		t.Fatalf("before: %+v", s)
	}

	// Installed on the 10th at 08:30. The host recorded the hours from 08:00 on; older rows it still had (a reinstall
	// that kept its data) are not ours to count.
	setAgent(t, st, utc(2026, 11, 10, 8, 30))
	hourRows(t, st, hr(utc(2026, 11, 10, 7, 0), 9000, 9000), hr(utc(2026, 11, 10, 8, 0), 10, 20), hr(utc(2026, 11, 10, 9, 0), 30, 40))
	if err := tr.ApplyAgent(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	s, _ := tr.Status(ctx, "s1")
	if s.Source != SourceAgent || s.RX != 500+40 || s.TX != 700+60 || s.CalibratedAt != clock.Unix() {
		t.Fatalf("install month = before + host: %+v", s)
	}
	// Applying again, or after more hours, keeps the base and adds the new hours; a second interface adds up.
	_ = tr.ApplyAgent(ctx, "s1")
	hourRows(t, st, hr(utc(2026, 11, 10, 10, 0), 100, 200), store.AgentTrafficRow{Hour: utc(2026, 11, 10, 10, 0).Unix(), Iface: "eth1", RX: 1, TX: 2})
	_ = tr.ApplyAgent(ctx, "s1")
	if s, _ = tr.Status(ctx, "s1"); s.RX != 500+141 || s.TX != 700+262 {
		t.Fatalf("after more hours: %+v", s)
	}
	// The counters keep adding on top until the next reading, which replaces the sum.
	if err := tr.Record(ctx, "s1", remote.Collect{TS: utc(2026, 11, 20, 11, 0).Unix(), BootID: "b", Net: []remote.Iface{{Name: "eth0", RX: 600, TX: 900}}}); err != nil {
		t.Fatal(err)
	}
	if s, _ = tr.Status(ctx, "s1"); s.RX != 500+141+100 || s.Source != SourceAgent {
		t.Fatalf("counters on top: %+v", s)
	}
	_ = tr.ApplyAgent(ctx, "s1")
	if s, _ = tr.Status(ctx, "s1"); s.RX != 500+141 {
		t.Fatalf("the next reading replaces it: %+v", s)
	}

	// December: the host's records alone, whatever the app had counted of December itself.
	clock = utc(2026, 12, 3, 12, 0)
	if err := tr.Record(ctx, "s1", remote.Collect{TS: utc(2026, 12, 2, 0, 0).Unix(), BootID: "b", Net: []remote.Iface{{Name: "eth0", RX: 1, TX: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := tr.Record(ctx, "s1", remote.Collect{TS: utc(2026, 12, 2, 1, 0).Unix(), BootID: "b", Net: []remote.Iface{{Name: "eth0", RX: 5001, TX: 5001}}}); err != nil {
		t.Fatal(err)
	}
	hourRows(t, st, hr(utc(2026, 12, 1, 5, 0), 1000, 2000), hr(utc(2026, 12, 2, 5, 0), 1, 2), hr(utc(2026, 12, 3, 5, 0), 3, 4))
	_ = tr.ApplyAgent(ctx, "s1")
	if s, _ = tr.Status(ctx, "s1"); s.Source != SourceAgent || s.RX != 1004 || s.TX != 2006 || s.PeriodStart != "2026-12-01" {
		t.Fatalf("december: %+v", s)
	}
	// November was recomputed on the way and still has the base.
	if m, ok, _ := st.TrafficMonth(ctx, "s1", "2026-11-01"); !ok || m.RX != 500+141 || m.Source != SourceAgent {
		t.Fatalf("november: %+v", m)
	}
}

func TestAgentFirstMonthWithoutPriorFigures(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	tr := &Tracker{Store: st, Now: func() time.Time { return utc(2026, 11, 20, 12, 0) }}
	setAgent(t, st, utc(2026, 11, 10, 8, 30))
	hourRows(t, st, hr(utc(2026, 11, 10, 8, 0), 10, 20))
	if err := tr.ApplyAgent(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if s, _ := tr.Status(ctx, "s1"); s.Source != SourceAgent || s.RX != 10 || s.TX != 20 {
		t.Fatalf("%+v", s)
	}
	// installed after the period ended: that period is not touched
	if _, ok, _ := st.TrafficMonth(ctx, "s1", "2026-10-01"); ok {
		t.Error("the month before the install got a row")
	}
}

func TestAgentSourcePriority(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	clock := utc(2026, 11, 20, 12, 0)
	tr := &Tracker{Store: st, Now: func() time.Time { return clock }}
	setAgent(t, st, utc(2026, 11, 1, 0, 30))
	hourRows(t, st, hr(utc(2026, 11, 5, 5, 0), 1000, 2000))

	// vnstat < agent: the agent overwrites a vnstat reading and vnstat cannot take it back
	if err := tr.ApplyVnstat(ctx, "s1", Vnstat{Installed: true, RX: 7, TX: 8}); err != nil {
		t.Fatal(err)
	}
	if s, _ := tr.Status(ctx, "s1"); s.Source != SourceVnstat || s.RX != 7 {
		t.Fatalf("vnstat first: %+v", s)
	}
	_ = tr.ApplyAgent(ctx, "s1")
	if s, _ := tr.Status(ctx, "s1"); s.Source != SourceAgent || s.RX != 7+1000 {
		// the vnstat figure was what the app had at the install: the base. (The install here is in this period.)
		t.Fatalf("agent over vnstat: %+v", s)
	}
	if err := tr.ApplyVnstat(ctx, "s1", Vnstat{Installed: true, RX: 99999, TX: 99999}); err != nil {
		t.Fatal(err)
	}
	if s, _ := tr.Status(ctx, "s1"); s.Source != SourceAgent || s.RX != 1007 {
		t.Fatalf("vnstat over agent: %+v", s)
	}

	// manual > agent: a calibration holds, the agent leaves the period alone
	if err := tr.Calibrate(ctx, "s1", 5000); err != nil {
		t.Fatal(err)
	}
	s, _ := tr.Status(ctx, "s1")
	if s.Source != SourceManual {
		t.Fatalf("calibrate: %+v", s)
	}
	used := s.Used
	hourRows(t, st, hr(utc(2026, 11, 6, 5, 0), 100000, 100000))
	_ = tr.ApplyAgent(ctx, "s1")
	_ = tr.ApplyVnstat(ctx, "s1", Vnstat{Installed: true, RX: 1, TX: 1})
	if s, _ = tr.Status(ctx, "s1"); s.Source != SourceManual || s.Used != used {
		t.Fatalf("manual was overwritten: %+v", s)
	}
	// ... but the next period starts fresh and the agent is the source again
	clock = utc(2026, 12, 2, 0, 0)
	hourRows(t, st, hr(utc(2026, 12, 1, 5, 0), 11, 22))
	_ = tr.ApplyAgent(ctx, "s1")
	if s, _ = tr.Status(ctx, "s1"); s.Source != SourceAgent || s.RX != 11 || s.TX != 22 {
		t.Fatalf("december: %+v", s)
	}
}

func TestAgentBillingDayAndRemovedService(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	if err := st.SaveBilling(ctx, store.Billing{ServerID: "s1", Price: 1, Currency: "USD", CycleMonths: 1, NextDue: "2030-01-01", TrafficMode: "both", BillingDay: 15}); err != nil {
		t.Fatal(err)
	}
	tr := &Tracker{Store: st, Now: func() time.Time { return utc(2026, 11, 20, 12, 0) }}
	setAgent(t, st, utc(2026, 9, 1, 0, 0))
	hourRows(t, st, hr(utc(2026, 11, 14, 23, 0), 1, 1), hr(utc(2026, 11, 15, 0, 0), 10, 10), hr(utc(2026, 11, 19, 0, 0), 20, 20), hr(utc(2026, 10, 20, 0, 0), 300, 300))
	if err := tr.ApplyAgent(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	s, _ := tr.Status(ctx, "s1")
	if s.PeriodStart != "2026-11-15" || s.RX != 30 || s.TX != 30 {
		t.Fatalf("period from the 15th: %+v", s)
	}
	if m, ok, _ := st.TrafficMonth(ctx, "s1", "2026-10-15"); !ok || m.RX != 301 {
		t.Fatalf("previous period: %+v", m)
	}
	// the service was removed from the host: the cached figures still stand (and are not recomputed by the pass,
	// which only runs for hosts that have it)
	row, _, _ := st.AgentState(ctx, "s1")
	row.Installed = false
	_ = st.SaveAgentState(ctx, row)
	if s, _ = tr.Status(ctx, "s1"); s.RX != 30 || s.Source != SourceAgent {
		t.Fatalf("after removal: %+v", s)
	}
}
