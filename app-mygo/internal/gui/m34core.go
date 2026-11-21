package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/billing"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/share"
)

// The adapters that map the real nettest, billing and traffic packages onto the gui seams (m34types.go).

func newCoreServices(c *core.Core) guiServices {
	if c == nil || c.Store == nil {
		return guiServices{}
	}
	s := guiServices{}
	if c.Tests != nil {
		s.tests = &coreTests{c}
	}
	if c.Billing != nil && c.Traffic != nil {
		s.billing = &coreBilling{c: c}
	}
	if c.Traffic != nil {
		s.traffic = &coreTraffic{c}
	}
	return s
}

// ---- tests ----

type coreTests struct{ c *core.Core }

func (t *coreTests) Targets() []routeTarget {
	var out []routeTarget
	for _, x := range nettest.RouteTargets(context.Background(), t.c.Store) {
		out = append(out, routeTarget{Carrier: x.Carrier, Name: x.Name, Host: x.Host})
	}
	return out
}

// SaveTargets stores the user's list; an empty list restores the shipped defaults.
func (t *coreTests) SaveTargets(l []routeTarget) error {
	var in []nettest.RouteTarget
	for i, x := range l {
		in = append(in, nettest.RouteTarget{ID: x.Carrier + "-" + strconv.Itoa(i+1), Carrier: x.Carrier, Name: x.Name, Host: x.Host})
	}
	return nettest.SaveRouteTargets(context.Background(), t.c.Store, in)
}

func (t *coreTests) DefaultSpeedURL() string {
	if l := nettest.SpeedTargets(context.Background(), t.c.Store); len(l) > 0 {
		return l[0].URL
	}
	return ""
}

func (t *coreTests) LatencyCount() int { return nettest.LatencyCount(context.Background(), t.c.Store) }

func (t *coreTests) Latency(ctx context.Context, id string, n int, tick func(float64, bool)) (latencyRes, error) {
	sv, ok := t.c.Server(id)
	if !ok {
		return latencyRes{}, fmt.Errorf(tr("服务器 %s 不存在"), id)
	}
	l, err := t.c.Tests.Latency(ctx, id, sv.Host, max(sv.Port, 1), n, func(p nettest.Probe) {
		if tick != nil {
			tick(p.MS, p.MS >= 0)
		}
	})
	return latencyRes{Sent: l.Sent, Recv: l.Recv, Lost: l.Lost, Min: l.Min, Avg: l.Avg, Max: l.Max, Jitter: l.Jitter, At: time.Now()}, err
}

func (t *coreTests) Route(ctx context.Context, id string, tg routeTarget, allowDownload bool) (routeRes, error) {
	r, err := t.c.TestRoute(ctx, id, tg.Name, tg.Host, allowDownload)
	return t.toRoute(r, time.Now(), t.Targets()), err
}

func (t *coreTests) Speed(ctx context.Context, id, url string, seconds, maxMB int, prog func(float64)) (speedRes, error) {
	name := ""
	for _, s := range nettest.SpeedTargets(ctx, t.c.Store) {
		if s.URL == url {
			name = s.Name
		}
	}
	s, err := t.c.TestSpeed(ctx, id, name, url, seconds, maxMB, prog)
	return toSpeed(s, time.Now()), err
}

func (t *coreTests) Bench(ctx context.Context, id string) (benchRes, error) {
	b, err := t.c.TestBench(ctx, id, nil)
	return toBench(b, time.Now()), err
}

func (t *coreTests) History(id, kind string, limit int) []testRecord {
	rs, err := t.c.Tests.History(context.Background(), id, kind, limit)
	if err != nil {
		return nil
	}
	var out []testRecord
	// The targets name the carrier of each route: read once for the whole history (the cards ask while the view builds,
	// and reading them per record cost a database read and a YAML parse each).
	var targets []routeTarget
	targetsRead := false
	for _, r := range rs {
		at := time.Unix(r.TS, 0)
		rec := testRecord{Kind: r.Kind, At: at}
		switch r.Kind {
		case nettest.KindLatency:
			var l nettest.Latency
			if json.Unmarshal([]byte(r.JSON), &l) != nil {
				continue
			}
			rec.Lat = &latencyRes{Sent: l.Sent, Recv: l.Recv, Lost: l.Lost, Min: l.Min, Avg: l.Avg, Max: l.Max, Jitter: l.Jitter, At: at}
		case nettest.KindRoute:
			var x nettest.RouteResult
			if json.Unmarshal([]byte(r.JSON), &x) != nil {
				continue
			}
			if !targetsRead {
				targets, targetsRead = t.Targets(), true
			}
			rr := t.toRoute(x, at, targets)
			rec.Route = &rr
		case nettest.KindSpeed:
			var x nettest.Speed
			if json.Unmarshal([]byte(r.JSON), &x) != nil {
				continue
			}
			s := toSpeed(x, at)
			rec.Speed = &s
		case nettest.KindBench:
			var x nettest.Bench
			if json.Unmarshal([]byte(r.JSON), &x) != nil {
				continue
			}
			b := toBench(x, at)
			rec.Bench = &b
		case nettest.KindReputation:
			var x nettest.RepResult
			if json.Unmarshal([]byte(r.JSON), &x) != nil {
				continue
			}
			if x.At.IsZero() {
				x.At = at
			}
			rec.Rep = &x
		case nettest.KindMedia:
			var x nettest.MediaResult
			if json.Unmarshal([]byte(r.JSON), &x) != nil {
				continue
			}
			if x.At.IsZero() {
				x.At = at
			}
			rec.Media = &x
		default:
			continue
		}
		out = append(out, rec)
	}
	return out
}

func (t *coreTests) Report(id string) (share.TestReport, error) {
	return t.c.Tests.BuildReport(context.Background(), id, nil)
}

// carrierOf names the carrier a stored route belongs to: by its target host, else by the display name.
func carrierOf(r nettest.RouteResult, targets []routeTarget) string {
	for _, x := range targets {
		if x.Host == r.Target {
			return x.Carrier
		}
	}
	for car, word := range map[string]string{"ct": tr("电信"), "cu": tr("联通"), "cm": tr("移动")} {
		if strings.Contains(r.Name, word) {
			return car
		}
	}
	return ""
}

func (t *coreTests) toRoute(r nettest.RouteResult, at time.Time, targets []routeTarget) routeRes {
	out := routeRes{Carrier: carrierOf(r, targets), Name: r.Name, Tool: r.Tool, Verdict: r.Verdict, At: at}
	for _, h := range r.Hops {
		out.Hops = append(out.Hops, hopRes{N: h.N, IP: h.IP, ASN: h.ASN, Tag: h.Tag, TagKind: tagKind(h), Loc: h.Loc, RTT: h.RTTms, Loss: h.LossPct, Private: h.Private()})
	}
	return out
}

// tagKind picks the colour class of a hop label: premium backbones green, then the carrier's own colour.
func tagKind(h nettest.Hop) string {
	if h.ASN == "" {
		return "pv"
	}
	n, err := strconv.Atoi(strings.TrimPrefix(h.ASN, "AS"))
	if err != nil {
		return "pv"
	}
	t, ok := nettest.LookupASN(n)
	switch {
	case !ok:
		return "pv"
	case t.Role == "premium":
		return "cn2"
	}
	switch t.Carrier {
	case tr("电信"):
		return "ct"
	case tr("联通"):
		return "cu"
	case tr("移动"):
		return "cm"
	}
	return "pv"
}

func toSpeed(s nettest.Speed, at time.Time) speedRes {
	return speedRes{URL: s.URL, Mbps: s.Mbps, Seconds: s.Seconds, Bytes: s.Bytes, Samples: s.Samples, At: at}
}

func toBench(b nettest.Bench, at time.Time) benchRes {
	r := b.Report()
	f := func(p *float64) float64 {
		if p == nil {
			return 0
		}
		return *p
	}
	return benchRes{CPUSingle: r.CPUSingle, CPUMulti: r.CPUMulti, DiskWrite: f(b.SeqWrite), DiskRead: f(b.SeqRead), Disk4K: r.Disk4K, MemMBps: f(b.MemMBps), At: at}
}

// ---- billing ----

type coreBilling struct {
	c *core.Core
	// act, when set, runs an action as the window (App.formActionCtx): 立即更新 goes through billing.rates_refresh.
	act func(ctx context.Context, name string, args map[string]any) (map[string]any, error)
}

func (b *coreBilling) RefreshRates(ctx context.Context) error {
	if b.act != nil {
		_, err := b.act(ctx, "billing.rates_refresh", nil)
		return err
	}
	_, err := b.c.BillingRefreshRates(ctx)
	return err
}

func (b *coreBilling) RefreshRatesIfStale(ctx context.Context) (bool, error) {
	return b.c.Billing.RefreshIfStale(ctx)
}

func (b *coreBilling) Summary(time.Time) (billSummary, error) {
	rep, err := b.c.Billing.Report(context.Background())
	if err != nil {
		return billSummary{}, err
	}
	sum := billSummary{Base: rep.Base, Month: rep.Summary.MonthlyTotal, Year: rep.Summary.Yearly, OneOff: rep.Summary.OneOffTotal, MissingFor: rep.Missing}
	for _, t := range rep.ByCurrency {
		sum.ByCur = append(sum.ByCur, billCur{Cur: t.Currency, Servers: t.Servers, Monthly: t.Monthly, OneOff: t.OneOff, NoRate: !t.HasRate,
			Rate: t.Rate, MonthlyBase: t.MonthlyBase, Manual: t.Origin == billing.OriginManual})
	}
	for _, r := range rep.Rates {
		br := billRate{Cur: r.Currency, Rate: r.Rate, Manual: r.Origin == billing.OriginManual, Source: r.Source}
		if r.UpdatedAt > 0 {
			br.At = time.Unix(r.UpdatedAt, 0)
		}
		sum.Rates = append(sum.Rates, br)
	}
	sum.Fx = billFx{Auto: rep.Fx.Auto, Source: rep.Fx.SourceText(), Err: rep.Fx.Err}
	if rep.Fx.FetchedAt > 0 {
		sum.Fx.At = time.Unix(rep.Fx.FetchedAt, 0)
	}
	sum.NeedFx = b.c.Billing.FxStale(context.Background())
	for _, r := range rep.Rows {
		due, _ := billing.ParseDate(r.NextDue)
		row := billRow{ServerID: r.ServerID, Alias: r.Name, Price: r.Price, Currency: r.Currency, CycleMonths: r.CycleMonths, Due: due,
			DaysLeft: r.DaysLeft, Auto: r.AutoRenew, RenewURL: r.RenewURL, Group: r.Group}
		if r.HasMonthly {
			row.Monthly = r.Monthly
		}
		row.NoRate = !r.HasMonthly && r.CycleMonths > 0
		if sv, ok := b.c.Server(r.ServerID); ok {
			row.Provider = sv.Provider
		}
		sum.Rows = append(sum.Rows, row)
	}
	return sum, nil
}

func (b *coreBilling) CSV(time.Time) ([]byte, error) {
	rep, err := b.c.Billing.Report(context.Background())
	if err != nil {
		return nil, err
	}
	return []byte(billing.CSV(rep)), nil
}

const keyBillRemindDefault = "billing.remind_default"

func (b *coreBilling) Settings() billSettings {
	ctx := context.Background()
	cfg := b.c.Billing.Config(ctx)
	st := billSettings{Base: cfg.Base, Rates: cfg.Rates, AutoRates: b.c.Billing.AutoRates(ctx), RemindDays: []int{7, 3, 1}, TrafficWarns: b.c.Traffic.Tiers(ctx)}
	var d []int
	if json.Unmarshal([]byte(b.c.Store.Setting(ctx, keyBillRemindDefault, "")), &d) == nil && len(d) > 0 {
		st.RemindDays = d
	}
	return st
}

func (b *coreBilling) SaveSettings(s billSettings) error {
	ctx := context.Background()
	if err := b.c.Billing.SaveConfig(ctx, billing.Config{Base: s.Base, Rates: s.Rates}); err != nil {
		return err
	}
	if err := b.c.Billing.SetAutoRates(ctx, s.AutoRates); err != nil {
		return err
	}
	js, _ := json.Marshal(s.RemindDays)
	if err := b.c.Store.SetSetting(ctx, keyBillRemindDefault, string(js)); err != nil {
		return err
	}
	if len(s.TrafficWarns) > 0 {
		return b.c.Traffic.SaveTiers(ctx, s.TrafficWarns)
	}
	return nil
}

// ---- traffic ----

type coreTraffic struct{ c *core.Core }

func (t *coreTraffic) Traffic(id string) (trafficInfo, bool) {
	st, err := t.c.TrafficStatus(context.Background(), id)
	if err != nil || (!st.HasData && st.Quota <= 0) {
		return trafficInfo{}, false
	}
	ti := trafficInfo{Used: st.Used, Quota: st.Quota, RX: st.RX, TX: st.TX, Source: st.Source, Mode: st.Mode}
	if st.HasProjected {
		ti.Projected = st.Projected
	}
	if st.CalibratedAt > 0 {
		ti.CalibratedAt = time.Unix(st.CalibratedAt, 0)
	}
	ti.Start, _ = time.ParseInLocation("2006-01-02", st.PeriodStart, time.Local)
	ti.End, _ = time.ParseInLocation("2006-01-02", st.PeriodEnd, time.Local)
	return ti, true
}

func (t *coreTraffic) Calibrate(id string, used int64) error {
	return t.c.TrafficCalibrate(context.Background(), id, used)
}
