package agent

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// histSeed fills the cache of s1 with `days` days of figures ending at the service's now (an hour boundary): a sample
// every 5 minutes (CPU 20 % with a spike of 90 % two hours ago, memory 50 %, disk 60 %), traffic of 1000 B/s down and
// 500 B/s up every hour, a two-hour outage ten days ago (when it lasted that long) and a one-hour one five hours ago.
func histSeed(t *testing.T, s *Service, days int) (now int64) {
	t.Helper()
	now = s.now().Unix() / 3600 * 3600
	s.Now = func() time.Time { return time.Unix(now, 0) }
	installed := now - int64(days)*86400
	rd := Read{Installed: true, Fmt: 2, Version: 2, InstallID: "aaaa", InstalledAt: installed, Scheduler: "systemd", LastSample: now}
	for ts := installed; ts < now; ts += 300 {
		cpu := 20.0
		if ts == now-2*3600 {
			cpu = 90
		}
		rd.Sys = append(rd.Sys, store.AgentSysRow{TS: ts, CPU: cpu, Load: 1, Mem: 50, Disk: 60})
	}
	for h := installed; h < now; h += 3600 {
		rd.Traffic = append(rd.Traffic, store.AgentTrafficRow{Hour: h, Iface: "eth0", RX: 1000 * 3600, TX: 500 * 3600})
	}
	ev := func(ts int64, kind, detail string) {
		rd.Events = append(rd.Events, store.AgentEventRow{TS: ts, Kind: kind, Target: "internet", Level: "critical", Summary: kind, Detail: detail})
	}
	if days >= 11 {
		a := now - 10*86400
		ev(a, EvNetDown, fmt.Sprintf(`{"started":%d}`, a))
		ev(a+7200, EvNetUp, fmt.Sprintf(`{"started":%d,"duration_s":7200}`, a))
	}
	b := now - 5*3600
	ev(b, EvNetDown, fmt.Sprintf(`{"started":%d}`, b))
	ev(b+3600, EvNetUp, fmt.Sprintf(`{"started":%d,"duration_s":3600}`, b))
	if _, err := s.Apply(context.Background(), "s1", rd); err != nil {
		t.Fatal(err)
	}
	return now
}

func near(a, b, eps float64) bool { return math.Abs(a-b) <= eps }

func TestHistoryRanges(t *testing.T) {
	s, _, _ := svcNewService(t)
	now := histSeed(t, s, 30)
	ctx := context.Background()
	at := time.Unix(now, 0)
	day := 86400.0
	for _, c := range []struct {
		name    string
		from    time.Time
		down    int64
		rec     float64 // seconds
		outages int
		coarse  time.Duration
	}{
		{"24 hours", at.Add(-24 * time.Hour), 3600, day, 1, time.Hour},
		{"7 days", at.AddDate(0, 0, -7), 3600, 7 * day, 1, 6 * time.Hour},
		{"30 days", at.AddDate(0, 0, -30), 3 * 3600, 30 * day, 2, 24 * time.Hour},
		{"since install", time.Time{}, 3 * 3600, 30 * day, 2, 24 * time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, err := s.History(ctx, "s1", c.from, time.Time{}, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !h.HasNet || h.OutageSec != c.down || h.Outages != c.outages || !near(h.Recorded.Seconds(), c.rec, 1) {
				t.Errorf("net: has=%v down=%d outages=%d recorded=%v", h.HasNet, h.OutageSec, h.Outages, h.Recorded)
			}
			if want := 1 - float64(c.down)/c.rec; !near(h.Availability, want, 1e-9) {
				t.Errorf("availability %v want %v", h.Availability, want)
			}
			if h.CoarseStep != c.coarse {
				t.Errorf("coarse step %v want %v", h.CoarseStep, c.coarse)
			}
			var sum int64
			for i, d := range h.NetDownSec {
				sum += d
				if h.Net[i] > 1 || h.Net[i] < -1 || (h.Net[i] < 0 && d != 0) {
					t.Errorf("bucket %d: %v", i, h.Net[i])
				}
			}
			if sum != c.down {
				t.Errorf("buckets add up to %d down seconds, want %d", sum, c.down)
			}
			if len(h.CPU) > MetricBuckets || len(h.Net) > CoarseBuckets {
				t.Errorf("too many buckets: %d / %d", len(h.CPU), len(h.Net))
			}
			if !h.HasSys || !h.HasTraffic {
				t.Fatal("no system or traffic figures")
			}
			avg, peak, _, _, ok := SeriesStats(h.CPU, h.CPUMax)
			if !ok || peak != 90 || avg < 20 || avg > 21 {
				// the spike is in the last 2 hours of every range; hourly rows (older than 14 days) only carry means
				t.Errorf("cpu avg %v peak %v", avg, peak)
			}
			if m, _, _, _, _ := SeriesStats(h.Mem, h.MemMax); !near(m, 50, 1e-9) {
				t.Errorf("mem %v", m)
			}
			if d, _, _, _, _ := SeriesStats(h.Disk, h.DiskMax); !near(d, 60, 1e-9) {
				t.Errorf("disk %v", d)
			}
			hours := int64(c.rec / 3600)
			if h.RXTotal != hours*3600*1000 || h.TXTotal != hours*3600*500 {
				t.Errorf("traffic totals %d / %d for %d hours", h.RXTotal, h.TXTotal, hours)
			}
			rx, _, _, _, _ := SeriesStats(h.RX, nil)
			if !near(rx, 1000, 1) {
				t.Errorf("rx rate %v want 1000 B/s", rx)
			}
		})
	}
}

// The outage bucket is the only one that is not at 100 %, and the hour of it shows 0 %.
func TestHistoryOutageBucket(t *testing.T) {
	s, _, _ := svcNewService(t)
	now := histSeed(t, s, 30)
	h, err := s.History(context.Background(), "s1", time.Unix(now-24*3600, 0), time.Time{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	bad := 0
	for i, v := range h.Net {
		if v < 1 {
			bad++
			if h.NetDownSec[i] != 3600 || v != 0 {
				t.Errorf("bucket %d: %v %d", i, v, h.NetDownSec[i])
			}
		}
	}
	if bad != 1 {
		t.Errorf("%d buckets with downtime", bad)
	}
}

// The series for the assistant is cut to the bucket count asked for.
func TestHistoryDownsample(t *testing.T) {
	s, _, _ := svcNewService(t)
	now := histSeed(t, s, 30)
	h, err := s.History(context.Background(), "s1", time.Unix(now, 0).AddDate(0, 0, -30), time.Time{}, 48, 48)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.CPU) > 48 || len(h.Net) > 48 || len(h.RX) > 48 {
		t.Errorf("series %d / %d / %d", len(h.CPU), len(h.Net), len(h.RX))
	}
	if h.RXTotal != 30*24*3600*1000 {
		t.Errorf("total %d", h.RXTotal)
	}
}

func TestHistoryEmpty(t *testing.T) {
	s, _, _ := svcNewService(t)
	h, err := s.History(context.Background(), "s2", s.now().Add(-7*24*time.Hour), time.Time{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if h.HasNet || h.HasSys || h.HasTraffic || h.Outages != 0 {
		t.Errorf("nothing recorded: %+v", h)
	}
	for _, v := range h.CPU {
		if !math.IsNaN(v) {
			t.Fatal("empty CPU bucket must be NaN")
		}
	}
	for _, v := range h.Net {
		if v != -1 {
			t.Fatal("empty net bucket must be -1")
		}
	}
}

// Installed two days ago: the 30-day range only has the last two days, and the buckets before the install are empty.
func TestHistoryPartial(t *testing.T) {
	s, _, _ := svcNewService(t)
	now := histSeed(t, s, 2)
	h, err := s.History(context.Background(), "s1", time.Unix(now, 0).AddDate(0, 0, -30), time.Time{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !h.HasNet || !near(h.Recorded.Seconds(), 2*86400, 1) || h.OutageSec != 3600 || h.Outages != 1 {
		t.Errorf("net: %+v", h)
	}
	if !near(h.Availability, 1-3600.0/(2*86400), 1e-9) {
		t.Errorf("availability %v", h.Availability)
	}
	if h.Net[0] != -1 || h.Net[len(h.Net)-1] < 0 {
		t.Errorf("first bucket %v last %v", h.Net[0], h.Net[len(h.Net)-1])
	}
	if !math.IsNaN(h.CPU[0]) || math.IsNaN(h.CPU[len(h.CPU)-1]) || !math.IsNaN(h.RX[0]) {
		t.Errorf("cpu first %v last %v rx first %v", h.CPU[0], h.CPU[len(h.CPU)-1], h.RX[0])
	}
	if h.RXTotal != 2*24*3600*1000 {
		t.Errorf("rx total %d", h.RXTotal)
	}
}

func TestStepFor(t *testing.T) {
	for _, c := range []struct {
		span, min time.Duration
		n         int
		want      time.Duration
	}{
		{24 * time.Hour, time.Hour, 60, time.Hour},
		{7 * 24 * time.Hour, time.Hour, 60, 6 * time.Hour},
		{30 * 24 * time.Hour, time.Hour, 60, 24 * time.Hour},
		{400 * 24 * time.Hour, time.Hour, 60, 7 * 24 * time.Hour},
		{24 * time.Hour, 5 * time.Minute, 96, 30 * time.Minute},
		{time.Hour, 5 * time.Minute, 96, 5 * time.Minute},
	} {
		if got := StepFor(c.span, c.min, c.n); got != c.want {
			t.Errorf("StepFor(%v,%v,%d)=%v want %v", c.span, c.min, c.n, got, c.want)
		}
	}
}
