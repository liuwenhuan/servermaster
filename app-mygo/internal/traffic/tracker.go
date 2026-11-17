package traffic

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// Setting keys (table setting).
const (
	KeyTiers    = "traffic.tiers"    // JSON [80,95]: usage percentages that trigger a notification
	KeyNotified = "traffic.notified" // JSON object serverID -> ["2026-11-01:80", ...] (period start : tier)
)

// DefaultTiers are the notification thresholds when none are configured.
var DefaultTiers = []int{80, 95}

// Source names stored in traffic_month.source.
const (
	SourceCounters = "counters"
	SourceVnstat   = "vnstat"
	SourceManual   = "manual"
	SourceAgent    = "agent" // the host monitoring service (see agent.go)
)

// Priority of the sources of a period's figures: a manual calibration beats the host monitoring service, which
// beats vnstat, which beats the interface counters. Each reading only overwrites a figure of a lower source.
func sourceRank(s string) int {
	switch s {
	case SourceManual:
		return 4
	case SourceAgent:
		return 3
	case SourceVnstat:
		return 2
	}
	return 1
}

// Tracker keeps the monthly traffic of every server in the store. Now is replaceable in tests.
type Tracker struct {
	Store *store.Store
	Now   func() time.Time
}

// NewTracker returns a Tracker using the wall clock.
func NewTracker(st *store.Store) *Tracker { return &Tracker{Store: st, Now: time.Now} }

func (t *Tracker) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

const dateLayout = "2006-01-02"

// plan returns the billing day, mode and quota of a server (defaults when it has no billing row).
func (t *Tracker) plan(ctx context.Context, serverID string) (billingDay int, mode string, quota int64, err error) {
	b, ok, err := t.Store.Billing(ctx, serverID)
	if err != nil {
		return 0, "", 0, err
	}
	if !ok {
		return 1, ModeBoth, 0, nil
	}
	return max(b.BillingDay, 1), b.TrafficMode, b.TrafficQuota, nil
}

// Record adds the traffic between the stored counters and the sample c (one monitor poll) to the period the sample
// falls in. Call it for every successful collect, in order, per server. Interfaces seen for the first time only
// establish their baseline.
func (t *Tracker) Record(ctx context.Context, serverID string, c remote.Collect) error {
	if len(c.Net) == 0 {
		return nil
	}
	bd, _, _, err := t.plan(ctx, serverID)
	if err != nil {
		return err
	}
	prev, err := t.Store.TrafficCounters(ctx, serverID)
	if err != nil {
		return err
	}
	at := time.Unix(c.TS, 0)
	var drx, dtx int64
	counters := make([]store.TrafficCounter, 0, len(c.Net))
	for _, n := range c.Net {
		cur := Counter{BootID: c.BootID, RX: n.RX, TX: n.TX}
		var p *Counter
		if old, ok := prev[n.Name]; ok {
			p = &Counter{BootID: old.BootID, RX: old.RX, TX: old.TX}
		}
		a, b := Delta(p, cur)
		drx, dtx = drx+a, dtx+b
		counters = append(counters, store.TrafficCounter{Iface: n.Name, BootID: c.BootID, RX: n.RX, TX: n.TX, TS: c.TS})
	}
	return t.Store.RecordTraffic(ctx, serverID, counters, PeriodStart(at, bd).Format(dateLayout), drx, dtx)
}

// Status is a server's traffic in its current billing period.
type Status struct {
	ServerID     string `json:"server_id"`
	PeriodStart  string `json:"period_start"` // YYYY-MM-DD
	PeriodEnd    string `json:"period_end"`   // exclusive
	ResetIn      int    `json:"reset_in"`     // whole days until the period resets (0 = today)
	RX           int64  `json:"rx"`
	TX           int64  `json:"tx"`
	Mode         string `json:"mode"`
	Used         int64  `json:"used"`  // per Mode
	Quota        int64  `json:"quota"` // 0 = unlimited
	Percent      int    `json:"percent"`
	Projected    int64  `json:"projected"`     // valid when HasProjected
	HasProjected bool   `json:"has_projected"` // false: not enough data to predict
	OverQuota    bool   `json:"over_quota"`    // the prediction exceeds the quota
	HasData      bool   `json:"has_data"`
	Source       string `json:"source"`        // counters | vnstat | manual; "" without data
	CalibratedAt int64  `json:"calibrated_at"` // Unix seconds of the last vnstat/manual overwrite, 0 if none
}

// Status reads the current period of a server.
func (t *Tracker) Status(ctx context.Context, serverID string) (Status, error) {
	bd, mode, quota, err := t.plan(ctx, serverID)
	if err != nil {
		return Status{}, err
	}
	now := t.now()
	start := PeriodStart(now, bd)
	end := PeriodEnd(start, bd)
	s := Status{ServerID: serverID, PeriodStart: start.Format(dateLayout), PeriodEnd: end.Format(dateLayout), Mode: mode, Quota: quota,
		ResetIn: int(end.Sub(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())).Hours()/24 + 0.5)}
	m, ok, err := t.Store.TrafficMonth(ctx, serverID, s.PeriodStart)
	if err != nil {
		return s, err
	}
	if !ok {
		return s, nil
	}
	s.HasData, s.RX, s.TX, s.Source, s.CalibratedAt = true, m.RX, m.TX, m.Source, m.CalibratedAt
	s.Used = Used(mode, m.RX, m.TX)
	if quota > 0 {
		s.Percent = int(float64(s.Used) * 100 / float64(quota))
	}
	if p, ok := Predict(s.Used, bd, now); ok {
		s.Projected, s.HasProjected = p, true
		s.OverQuota = quota > 0 && p > quota
	}
	return s, nil
}

// Calibrate sets the current period's total to what the provider's panel shows (in the billing mode's metric). The
// counters keep adding on top of it afterwards.
func (t *Tracker) Calibrate(ctx context.Context, serverID string, used int64) error {
	if used < 0 {
		return fmt.Errorf("used traffic must not be negative")
	}
	bd, mode, _, err := t.plan(ctx, serverID)
	if err != nil {
		return err
	}
	now := t.now()
	period := PeriodStart(now, bd).Format(dateLayout)
	cur, _, err := t.Store.TrafficMonth(ctx, serverID, period)
	if err != nil {
		return err
	}
	rx, tx := Calibrate(mode, cur.RX, cur.TX, used)
	return t.Store.SetTrafficMonth(ctx, store.TrafficMonth{ServerID: serverID, PeriodStart: period, RX: rx, TX: tx, Source: SourceManual, CalibratedAt: now.Unix()})
}

// Alert is a usage threshold notification that is due.
type Alert struct {
	ServerID string `json:"server_id"`
	Name     string `json:"name"`
	Tier     int    `json:"tier"` // 80 / 95
	Used     int64  `json:"used"`
	Quota    int64  `json:"quota"`
	Percent  int    `json:"percent"`
}

// Text is the notification text, e.g. "hk-1 本月流量已用 82%（410 GB / 500 GB）".
func (a Alert) Text() string {
	return fmt.Sprintf(i18n.Tr("%s 本月流量已用 %d%%（%s / %s）"), a.Name, a.Percent, FormatBytes(a.Used), FormatBytes(a.Quota))
}

// Tiers returns the configured notification percentages (ascending, deduplicated, 1..200).
func (t *Tracker) Tiers(ctx context.Context) []int {
	var v []int
	if err := json.Unmarshal([]byte(t.Store.Setting(ctx, KeyTiers, "")), &v); err != nil || len(v) == 0 {
		return DefaultTiers
	}
	seen := map[int]bool{}
	var out []int
	for _, x := range v {
		if x >= 1 && x <= 200 && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	if len(out) == 0 {
		return DefaultTiers
	}
	sort.Ints(out)
	return out
}

// SaveTiers stores the notification percentages.
func (t *Tracker) SaveTiers(ctx context.Context, tiers []int) error {
	b, _ := json.Marshal(tiers)
	return t.Store.SetSetting(ctx, KeyTiers, string(b))
}

// CheckAlerts finds servers whose usage crossed a threshold in their current period, records the crossed tiers as
// notified (once per server, period and tier, surviving restarts) and returns one Alert per server (the highest tier).
func (t *Tracker) CheckAlerts(ctx context.Context) ([]Alert, error) {
	servers, err := t.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	tiers := t.Tiers(ctx)
	notified := map[string][]string{}
	_ = json.Unmarshal([]byte(t.Store.Setting(ctx, KeyNotified, "{}")), &notified)
	if notified == nil {
		notified = map[string][]string{}
	}
	next := map[string][]string{}
	var out []Alert
	for _, sv := range servers {
		st, err := t.Status(ctx, sv.ID)
		if err != nil {
			return nil, err
		}
		// keep only this period's records: older periods are inert
		have := map[int]bool{}
		for _, k := range notified[sv.ID] {
			if p, tier, ok := strings.Cut(k, ":"); ok && p == st.PeriodStart {
				var n int
				if _, err := fmt.Sscanf(tier, "%d", &n); err == nil {
					have[n] = true
					next[sv.ID] = append(next[sv.ID], k)
				}
			}
		}
		if !st.HasData || st.Quota <= 0 {
			continue
		}
		fire, mark, ok := Crossed(st.Quota, st.Used, tiers, have)
		if !ok {
			continue
		}
		for _, n := range mark {
			next[sv.ID] = append(next[sv.ID], fmt.Sprintf("%s:%d", st.PeriodStart, n))
		}
		out = append(out, Alert{ServerID: sv.ID, Name: sv.Alias, Tier: fire, Used: st.Used, Quota: st.Quota, Percent: st.Percent})
	}
	js, _ := json.Marshal(next)
	if err := t.Store.SetSetting(ctx, KeyNotified, string(js)); err != nil {
		return nil, err
	}
	return out, nil
}

// FormatBytes writes a byte count with decimal units (the unit providers use): "512 MB", "1.50 TB".
func FormatBytes(n int64) string {
	const k = 1000.0
	f := float64(n)
	switch {
	case f >= k*k*k*k:
		return fmt.Sprintf("%.2f TB", f/(k*k*k*k))
	case f >= k*k*k:
		return trimUnit(f/(k*k*k), "GB")
	case f >= k*k:
		return trimUnit(f/(k*k), "MB")
	case f >= k:
		return trimUnit(f/k, "KB")
	}
	return fmt.Sprintf("%d B", n)
}

func trimUnit(v float64, unit string) string {
	s := fmt.Sprintf("%.1f", v)
	s = strings.TrimSuffix(s, ".0")
	return s + " " + unit
}

// ParseBytes reads a size such as "500", "500GB", "1.5 TB", "800 MB" (decimal units; a bare number means GB, which is
// what quotas are quoted in). It is the inverse of FormatBytes for the UI's quota and calibration inputs.
func ParseBytes(s string) (int64, error) {
	s = strings.ToUpper(strings.TrimSpace(strings.ReplaceAll(s, " ", "")))
	mult := 1e9
	for _, u := range []struct {
		suffix string
		mult   float64
	}{{"TB", 1e12}, {"TIB", 1 << 40}, {"GB", 1e9}, {"GIB", 1 << 30}, {"MB", 1e6}, {"MIB", 1 << 20}, {"T", 1e12}, {"G", 1e9}, {"M", 1e6}, {"B", 1}} {
		if strings.HasSuffix(s, u.suffix) {
			s, mult = strings.TrimSuffix(s, u.suffix), u.mult
			break
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("cannot read %q as a size", s)
	}
	return int64(v*mult + 0.5), nil
}
