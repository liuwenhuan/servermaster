package traffic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/shared"
)

type vec struct {
	Kind       string          `json:"kind"`
	Name       string          `json:"name"`
	BillingDay int             `json:"billing_day"`
	At         string          `json:"at"`
	Now        string          `json:"now"`
	Mode       string          `json:"mode"`
	RX         int64           `json:"rx"`
	TX         int64           `json:"tx"`
	Used       int64           `json:"used"`
	Quota      int64           `json:"quota"`
	Tiers      []int           `json:"tiers"`
	Notified   []int           `json:"notified"`
	Samples    []sample        `json:"samples"`
	Expect     json.RawMessage `json:"expect"`
}

type sample struct {
	At    string `json:"at"`
	Iface string `json:"iface"`
	Boot  string `json:"boot"`
	RX    int64  `json:"rx"`
	TX    int64  `json:"tx"`
}

func vectors(t *testing.T) []vec {
	t.Helper()
	b, err := shared.TestData.ReadFile("testdata/traffic/cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var out []vec
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var v vec
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if len(out) < 40 {
		t.Fatalf("only %d vectors", len(out))
	}
	return out
}

const wall = "2006-01-02T15:04:05"

func parseAt(t *testing.T, s string, loc *time.Location) time.Time {
	t.Helper()
	at, err := time.ParseInLocation(wall, s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

type expectAcc struct {
	Periods map[string]struct{ RX, TX int64 }
	State   map[string]struct {
		Boot   string
		RX, TX int64
	}
}

func (e *expectAcc) UnmarshalJSON(b []byte) error {
	var raw struct {
		Periods map[string]struct {
			RX int64 `json:"rx"`
			TX int64 `json:"tx"`
		} `json:"periods"`
		State map[string]struct {
			Boot string `json:"boot"`
			RX   int64  `json:"rx"`
			TX   int64  `json:"tx"`
		} `json:"state"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	e.Periods = map[string]struct{ RX, TX int64 }{}
	for k, v := range raw.Periods {
		e.Periods[k] = struct{ RX, TX int64 }{v.RX, v.TX}
	}
	e.State = map[string]struct {
		Boot   string
		RX, TX int64
	}{}
	for k, v := range raw.State {
		e.State[k] = struct {
			Boot   string
			RX, TX int64
		}{v.Boot, v.RX, v.TX}
	}
	return nil
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SaveServer(context.Background(), store.Server{ID: "s1", Alias: "hk-1", Host: "h", Username: "u", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestVectors(t *testing.T) {
	kinds := map[string]int{}
	for _, v := range vectors(t) {
		kinds[v.Kind]++
		t.Run(v.Kind+"/"+v.Name, func(t *testing.T) {
			switch v.Kind {
			case "period":
				var want struct{ Start, End string }
				json.Unmarshal(v.Expect, &want)
				start := PeriodStart(parseAt(t, v.At, time.UTC), v.BillingDay)
				if got := start.Format("2006-01-02"); got != want.Start {
					t.Errorf("start %s want %s", got, want.Start)
				}
				if got := PeriodEnd(start, v.BillingDay).Format("2006-01-02"); got != want.End {
					t.Errorf("end %s want %s", got, want.End)
				}
			case "used":
				var want struct{ Used int64 }
				json.Unmarshal(v.Expect, &want)
				if got := Used(v.Mode, v.RX, v.TX); got != want.Used {
					t.Errorf("used %d want %d", got, want.Used)
				}
			case "predict":
				var want struct{ Projected *int64 }
				json.Unmarshal(v.Expect, &want)
				got, ok := Predict(v.Used, v.BillingDay, parseAt(t, v.Now, time.UTC))
				if ok != (want.Projected != nil) || (ok && got != *want.Projected) {
					t.Errorf("projected %d,%v want %v", got, ok, want.Projected)
				}
			case "threshold":
				var want struct {
					Fire *int
					Mark []int
				}
				json.Unmarshal(v.Expect, &want)
				done := map[int]bool{}
				for _, n := range v.Notified {
					done[n] = true
				}
				fire, mark, ok := Crossed(v.Quota, v.Used, v.Tiers, done)
				if ok != (want.Fire != nil) || (ok && fire != *want.Fire) {
					t.Errorf("fire %d,%v want %v", fire, ok, want.Fire)
				}
				if len(mark) != len(want.Mark) || (len(mark) > 0 && !reflect.DeepEqual(mark, want.Mark)) {
					t.Errorf("mark %v want %v", mark, want.Mark)
				}
			case "calibrate":
				var want struct{ RX, TX int64 }
				json.Unmarshal(v.Expect, &want)
				rx, tx := Calibrate(v.Mode, v.RX, v.TX, v.Used)
				if rx != want.RX || tx != want.TX {
					t.Errorf("calibrate %d,%d want %d,%d", rx, tx, want.RX, want.TX)
				}
			case "accumulate":
				var want expectAcc
				if err := json.Unmarshal(v.Expect, &want); err != nil {
					t.Fatal(err)
				}
				// 1. through the pure functions
				state := map[string]Counter{}
				periods := map[string][2]int64{}
				for _, s := range v.Samples {
					key := PeriodStart(parseAt(t, s.At, time.UTC), v.BillingDay).Format("2006-01-02")
					p := periods[key]
					cur := Counter{BootID: s.Boot, RX: s.RX, TX: s.TX}
					var prev *Counter
					if old, ok := state[s.Iface]; ok {
						prev = &old
					}
					a, b := Delta(prev, cur)
					periods[key] = [2]int64{p[0] + a, p[1] + b}
					state[s.Iface] = cur
				}
				for k, w := range want.Periods {
					if got := periods[k]; got != [2]int64{w.RX, w.TX} {
						t.Errorf("pure: period %s = %v want %v", k, got, w)
					}
				}
				if len(periods) != len(want.Periods) {
					t.Errorf("pure: %d periods, want %d", len(periods), len(want.Periods))
				}
				// 2. through the tracker and the store, one collect per sample
				ctx := context.Background()
				st := openStore(t)
				if err := st.SaveBilling(ctx, store.Billing{ServerID: "s1", Price: 1, Currency: "CNY", CycleMonths: 1, NextDue: "2030-01-01", BillingDay: v.BillingDay}); err != nil {
					t.Fatal(err)
				}
				tr := &Tracker{Store: st}
				for _, s := range v.Samples {
					c := remote.Collect{TS: parseAt(t, s.At, time.Local).Unix(), BootID: s.Boot, Net: []remote.Iface{{Name: s.Iface, RX: s.RX, TX: s.TX}}}
					if err := tr.Record(ctx, "s1", c); err != nil {
						t.Fatal(err)
					}
				}
				months, _ := st.TrafficMonths(ctx, "s1", 100)
				if len(months) != len(want.Periods) {
					t.Errorf("store: %d periods, want %d", len(months), len(want.Periods))
				}
				for _, m := range months {
					w, ok := want.Periods[m.PeriodStart]
					if !ok || m.RX != w.RX || m.TX != w.TX || m.Source != SourceCounters {
						t.Errorf("store: period %+v want %+v", m, w)
					}
				}
				cs, _ := st.TrafficCounters(ctx, "s1")
				for iface, w := range want.State {
					if g := cs[iface]; g.BootID != w.Boot || g.RX != w.RX || g.TX != w.TX {
						t.Errorf("store: counter %s = %+v want %+v", iface, g, w)
					}
				}
			default:
				t.Fatalf("unknown kind %q", v.Kind)
			}
		})
	}
	for _, k := range []string{"period", "used", "accumulate", "predict", "threshold", "calibrate"} {
		if kinds[k] == 0 {
			t.Errorf("no %s vectors", k)
		}
	}
}

func TestTrackerStatusCalibrateAlerts(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	const GB = int64(1000 * 1000 * 1000)
	if err := st.SaveBilling(ctx, store.Billing{ServerID: "s1", Price: 5, Currency: "USD", CycleMonths: 1, NextDue: "2030-01-01",
		TrafficQuota: 500 * GB, TrafficMode: "out", BillingDay: 1}); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 11, 16, 12, 0, 0, 0, time.Local)
	tr := &Tracker{Store: st, Now: func() time.Time { return clock }}

	// nothing yet
	if s, err := tr.Status(ctx, "s1"); err != nil || s.HasData || s.PeriodStart != "2026-11-01" || s.PeriodEnd != "2026-12-01" || s.Quota != 500*GB {
		t.Fatalf("empty status %+v %v", s, err)
	}
	// manual calibration: the panel says 300 GB out so far
	if err := tr.Calibrate(ctx, "s1", 300*GB); err != nil {
		t.Fatal(err)
	}
	s, _ := tr.Status(ctx, "s1")
	if s.Used != 300*GB || s.Source != SourceManual || s.CalibratedAt != clock.Unix() || s.Percent != 60 {
		t.Fatalf("after calibrate %+v", s)
	}
	if !s.HasProjected || !s.OverQuota || s.ResetIn != 15 {
		t.Fatalf("projection: %+v (expected an over-quota prediction, reset in 15 days)", s)
	}
	// counters keep adding on top: first sample = baseline, second adds 150 GB out
	base := remote.Collect{TS: clock.Unix(), BootID: "b", Net: []remote.Iface{{Name: "eth0", RX: 10, TX: 20}}}
	if err := tr.Record(ctx, "s1", base); err != nil {
		t.Fatal(err)
	}
	more := base
	more.TS += 60
	more.Net = []remote.Iface{{Name: "eth0", RX: 10, TX: 20 + 150*GB}}
	if err := tr.Record(ctx, "s1", more); err != nil {
		t.Fatal(err)
	}
	s, _ = tr.Status(ctx, "s1")
	if s.Used != 450*GB || s.Source != SourceManual {
		t.Fatalf("calibration + counters: %+v", s)
	}
	// alerts: 90% crosses 80 only; once. Then 96% crosses 95 only; 80 stays quiet.
	al, err := tr.CheckAlerts(ctx)
	if err != nil || len(al) != 1 || al[0].Tier != 80 || al[0].Percent != 90 || al[0].Name != "hk-1" {
		t.Fatalf("alerts %+v %v", al, err)
	}
	if want := "hk-1 本月流量已用 90%（450 GB / 500 GB）"; al[0].Text() != want {
		t.Fatalf("text %q", al[0].Text())
	}
	if al, _ = tr.CheckAlerts(ctx); len(al) != 0 {
		t.Fatalf("repeated alert: %+v", al)
	}
	more.TS += 60
	more.Net = []remote.Iface{{Name: "eth0", RX: 10, TX: 20 + 180*GB}}
	_ = tr.Record(ctx, "s1", more)
	if al, _ = (&Tracker{Store: st, Now: tr.Now}).CheckAlerts(ctx); len(al) != 1 || al[0].Tier != 95 {
		t.Fatalf("second alert %+v", al)
	}
	// next period: the records no longer apply and usage starts over
	clock = time.Date(2026, 12, 2, 0, 0, 0, 0, time.Local)
	if s, _ = tr.Status(ctx, "s1"); s.HasData || s.PeriodStart != "2026-12-01" {
		t.Fatalf("new period %+v", s)
	}
}

func TestFormatAndParseBytes(t *testing.T) {
	for _, c := range []struct {
		n    int64
		want string
	}{{0, "0 B"}, {999, "999 B"}, {1500, "1.5 KB"}, {2000000, "2 MB"}, {410e9, "410 GB"}, {1536e9, "1.54 TB"}} {
		if got := FormatBytes(c.n); got != c.want {
			t.Errorf("FormatBytes(%d) = %q want %q", c.n, got, c.want)
		}
	}
	for in, want := range map[string]int64{"500": 500e9, "500GB": 500e9, "1.5 TB": 1500e9, "800 MB": 800e6, "1tib": 1 << 40, " 2g ": 2e9, "0": 0} {
		if got, err := ParseBytes(in); err != nil || got != want {
			t.Errorf("ParseBytes(%q) = %d,%v want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "-5GB", "12x", "GB"} {
		if _, err := ParseBytes(bad); err == nil {
			t.Errorf("ParseBytes(%q) should fail", bad)
		}
	}
}

// fakeVnstat writes a vnstat executable that prints daily rows for the two most recent days and the day before the period.
func TestVnstatScriptAndRefresh(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	today := time.Now()
	row := func(d time.Time, rx, tx int) string {
		return fmt.Sprintf(`{"id":1,"date":{"year":%d,"month":%d,"day":%d},"rx":%d,"tx":%d}`, d.Year(), int(d.Month()), d.Day(), rx, tx)
	}
	// billing day 1: the period starts on the 1st of this month; the row from the previous month must not count
	prevMonth := time.Date(today.Year(), today.Month(), 1, 12, 0, 0, 0, time.Local).AddDate(0, 0, -1)
	first := time.Date(today.Year(), today.Month(), 1, 12, 0, 0, 0, time.Local)
	js := fmt.Sprintf(`{"vnstatversion":"2.9","jsonversion":"2","interfaces":[{"name":"eth0","traffic":{"day":[%s,%s,%s]}}]}`,
		row(prevMonth, 1000, 2000), row(first, 10, 20), row(today, 100, 200))
	if first.Day() == today.Day() {
		js = fmt.Sprintf(`{"vnstatversion":"2.9","jsonversion":"2","interfaces":[{"name":"eth0","traffic":{"day":[%s,%s]}}]}`, row(prevMonth, 1000, 2000), row(today, 110, 220))
	}
	fake := filepath.Join(dir, "vnstat")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\ncat <<'EOF'\n"+js+"\nEOF\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
		cmd := exec.CommandContext(ctx, "sh", "-c", sc.Command)
		cmd.Stdin = bytes.NewReader(sc.Stdin)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		out, err := cmd.Output()
		return out, 0, err
	}
	ctx := context.Background()
	v, err := ReadVnstat(ctx, run, remote.Linux, 1)
	if err != nil || !v.Installed || v.RX != 110 || v.TX != 220 || len(v.Ifaces) != 1 {
		t.Fatalf("vnstat %+v %v", v, err)
	}
	st := openStore(t)
	tr := &Tracker{Store: st}
	got, err := tr.Refresh(ctx, "s1", run, remote.Linux)
	if err != nil || !got {
		t.Fatalf("refresh %v %v", got, err)
	}
	s, _ := tr.Status(ctx, "s1")
	if s.Source != SourceVnstat || s.RX != 110 || s.TX != 220 || s.CalibratedAt == 0 {
		t.Fatalf("status %+v", s)
	}
	// not installed -> nothing applied
	nv, err := ParseVnstat([]byte(`__VPSM__{"v":1,"kind":"vnstat","installed":false}` + "\n"))
	if err != nil || nv.Installed {
		t.Fatalf("not installed: %+v %v", nv, err)
	}
	if err := tr.ApplyVnstat(ctx, "s1", nv); err != nil {
		t.Fatal(err)
	}
	if s2, _ := tr.Status(ctx, "s1"); s2.RX != 110 {
		t.Fatalf("not-installed overwrote data: %+v", s2)
	}
}
