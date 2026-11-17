package gui

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/share"
)

// fakeTests is a scripted testBackend: instant, deterministic and offline. Results are kept as
// history the way the real core stores them.
type fakeTests struct {
	mu    sync.Mutex
	hist  map[string][]testRecord // id|kind, newest first
	calls []string
	// block makes Speed wait for cancellation (to test cancel).
	block     bool
	speedProg []float64
	routeErr  error
	failSpeed error
	targets   []routeTarget
	hops      map[string][]hopRes // replaces fakeHops for a carrier
}

func newFakeTests() *fakeTests {
	return &fakeTests{hist: map[string][]testRecord{}, speedProg: []float64{120, 480, 760, 902, 941}}
}

func (f *fakeTests) note(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fakeTests) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeTests) put(id string, r testRecord) {
	f.mu.Lock()
	k := id + "|" + r.Kind
	f.hist[k] = append([]testRecord{r}, f.hist[k]...)
	f.mu.Unlock()
}

func (f *fakeTests) SaveTargets(l []routeTarget) error {
	f.mu.Lock()
	f.targets = l
	f.mu.Unlock()
	return nil
}

func (f *fakeTests) LatencyCount() int { return 20 }

func (f *fakeTests) Targets() []routeTarget {
	f.mu.Lock()
	custom := f.targets
	f.mu.Unlock()
	if len(custom) > 0 {
		return custom
	}
	return []routeTarget{
		{Carrier: "ct", Name: "上海电信", Host: "ct.example.net"},
		{Carrier: "cu", Name: "广州联通", Host: "cu.example.net"},
		{Carrier: "cm", Name: "北京移动", Host: "cm.example.net"},
	}
}

func (f *fakeTests) DefaultSpeedURL() string { return "http://speed.example.net/100MB.bin" }

func (f *fakeTests) Latency(ctx context.Context, id string, n int, tick func(float64, bool)) (latencyRes, error) {
	f.note("latency:" + id)
	res := latencyRes{Sent: n, Recv: n - 1, Lost: 1, Min: 36.2, Avg: 38.4, Max: 44.9, Jitter: 1.9, At: time.Now()}
	for i := 0; i < n; i++ {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if tick != nil {
			tick(36+float64(i%4), i != 3)
		}
	}
	f.put(id, testRecord{Kind: kindLatency, At: res.At, Lat: &res})
	return res, nil
}

var fakeHops = map[string][]hopRes{
	"ct": {
		{N: 1, IP: "10.10.0.1", ASN: "", Tag: "内网", Loc: "内网", RTT: 0.38, Private: true},
		{N: 2, IP: "203.0.113.1", ASN: "AS136038", Tag: "AS136038", TagKind: "pv", Loc: "香港 · DMIT", RTT: 0.71},
		{N: 3, IP: "59.43.180.106", ASN: "AS4809", Tag: "CN2 GIA", TagKind: "cn2", Loc: "香港", RTT: 1.92},
		{N: 4, IP: "59.43.248.214", ASN: "AS4809", Tag: "CN2 GIA", TagKind: "cn2", Loc: "上海", RTT: 28.4},
		{N: 5, IP: "101.95.120.86", ASN: "AS4812", Tag: "电信", TagKind: "ct", Loc: "上海 · 电信", RTT: 31.02},
		{N: 6, IP: "202.101.21.13", ASN: "AS4812", Tag: "电信", TagKind: "ct", Loc: "上海 · 电信", RTT: 31.6},
	},
	"cu": {
		{N: 1, IP: "203.0.113.1", ASN: "AS136038", Tag: "AS136038", TagKind: "pv", Loc: "香港 · DMIT", RTT: 0.69},
		{N: 2, IP: "218.105.2.153", ASN: "AS10099", Tag: "10099", TagKind: "cu", Loc: "香港 · 联通国际", RTT: 1.4},
		{N: 3, IP: "112.64.250.198", ASN: "AS17621", Tag: "联通", TagKind: "cu", Loc: "上海 · 联通", RTT: 34.9},
	},
	"cm": {
		{N: 1, IP: "223.120.2.97", ASN: "AS58453", Tag: "CMI", TagKind: "cm", Loc: "香港 · CMI", RTT: 2.1},
		{N: 2, IP: "120.204.198.33", ASN: "AS24400", Tag: "移动", TagKind: "cm", Loc: "上海 · 移动", RTT: 41.3},
	},
}

var fakeVerdict = map[string]string{
	"ct": "回程走 CN2 GIA，全程 AS4809，没有绕路",
	"cu": "回程走 AS4837，经香港直连，没有经过美国",
	"cm": "回程走 CMI，香港直连移动，延迟偏高",
}

func (f *fakeTests) Route(ctx context.Context, id string, t routeTarget, allowDownload bool) (routeRes, error) {
	f.note("route:" + id + ":" + t.Carrier)
	if f.routeErr != nil {
		return routeRes{}, f.routeErr
	}
	if err := ctx.Err(); err != nil {
		return routeRes{}, err
	}
	hops := fakeHops[t.Carrier]
	f.mu.Lock()
	if h, ok := f.hops[t.Carrier]; ok {
		hops = h
	}
	f.mu.Unlock()
	r := routeRes{Carrier: t.Carrier, Name: t.Name, Tool: "mtr", Verdict: fakeVerdict[t.Carrier], Hops: hops, At: time.Now()}
	if allowDownload {
		r.Tool = "nexttrace"
	}
	f.put(id, testRecord{Kind: kindRoute, At: r.At, Route: &r})
	return r, nil
}

func (f *fakeTests) Speed(ctx context.Context, id, url string, seconds, maxMB int, prog func(float64)) (speedRes, error) {
	f.note("speed:" + id + ":" + url)
	if f.failSpeed != nil {
		return speedRes{}, f.failSpeed
	}
	for _, v := range f.speedProg {
		if prog != nil {
			prog(v)
		}
	}
	if f.block {
		<-ctx.Done()
		return speedRes{}, ctx.Err()
	}
	r := speedRes{URL: url, Mbps: 941, Seconds: 10, Bytes: 100 << 20, Samples: f.speedProg, At: time.Now()}
	f.put(id, testRecord{Kind: kindSpeed, At: r.At, Speed: &r})
	return r, nil
}

func (f *fakeTests) Bench(ctx context.Context, id string) (benchRes, error) {
	f.note("bench:" + id)
	r := benchRes{CPUSingle: 1182, CPUMulti: 2214, DiskWrite: 1200, DiskRead: 1800, Disk4K: "186 MB/s", MemMBps: 9800, At: time.Now()}
	f.put(id, testRecord{Kind: kindBench, At: r.At, Bench: &r})
	return r, nil
}

func (f *fakeTests) History(id, kind string, limit int) []testRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []testRecord
	if kind == "" {
		for _, k := range []string{kindLatency, kindRoute, kindSpeed, kindBench} {
			out = append(out, f.hist[id+"|"+k]...)
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	} else {
		out = append(out, f.hist[id+"|"+kind]...)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (f *fakeTests) Report(id string) (share.TestReport, error) {
	rep := share.TestReport{Server: share.Server{Alias: id, City: "香港", Provider: "DMIT", OS: "Ubuntu 24.04", IP: "203.0.113.9"}, Time: "2026-11-12 10:14（UTC+8）"}
	if h := f.History(id, kindLatency, 1); len(h) > 0 {
		l := h[0].Lat
		rep.Latency = &struct {
			Avg    float64 `json:"avg"`
			Jitter float64 `json:"jitter"`
			Lost   int     `json:"lost"`
			Sent   int     `json:"sent"`
		}{l.Avg, l.Jitter, l.Lost, l.Sent}
	}
	seen := map[string]bool{}
	recs := f.History(id, kindRoute, 12)
	sort.SliceStable(recs, func(i, j int) bool {
		return strings.Index("ct cu cm", recs[i].Route.Carrier) < strings.Index("ct cu cm", recs[j].Route.Carrier)
	})
	for _, rec := range recs {
		r := rec.Route
		if seen[r.Carrier] {
			continue
		}
		seen[r.Carrier] = true
		sr := share.Route{Target: r.Name, Verdict: r.Verdict}
		for _, h := range r.Hops {
			sr.Hops = append(sr.Hops, share.Hop{IP: h.IP, ASN: h.ASN, Location: h.Loc, Ms: h.RTT})
		}
		rep.Routes = append(rep.Routes, sr)
	}
	if h := f.History(id, kindSpeed, 1); len(h) > 0 {
		rep.Speed = &struct {
			Time string           `json:"time"`
			Tool string           `json:"tool"`
			Rows []share.SpeedRow `json:"rows"`
		}{Time: "11/12", Tool: "curl", Rows: []share.SpeedRow{{Node: "测速点", Down: h[0].Speed.Mbps}}}
	}
	return rep, nil
}

// ---- billing ----

type fakeBilling struct {
	mu        sync.Mutex
	st        billSettings
	rows      []billRow
	saved     []billSettings
	fx        billFx
	needFx    bool
	refreshes int   // RefreshRates calls
	stale     int   // RefreshRatesIfStale calls
	fxErr     error // what RefreshRates returns
}

func newFakeBilling() *fakeBilling {
	now := time.Now()
	day := func(n int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, n)
	}
	return &fakeBilling{
		st: billSettings{Base: "CNY", Rates: map[string]float64{"USD": 7.12, "EUR": 7.74}, AutoRates: true, RemindDays: []int{7, 3, 1}, TrafficWarns: []int{80, 95}},
		rows: []billRow{
			{ServerID: "tokyo-web-01", Alias: "tokyo-web-01", Provider: "Vultr", Price: 6, Currency: "USD", CycleMonths: 1, Due: day(3), DaysLeft: 3, Monthly: 42.72, Group: "7d", RenewURL: "https://example.com/renew"},
			{ServerID: "hk-cn2-gia", Alias: "hk-cn2-gia", Provider: "DMIT", Price: 15.9, Currency: "USD", CycleMonths: 1, Due: day(38), DaysLeft: 38, Monthly: 113.21, Group: "later"},
			{ServerID: "fra-db-01", Alias: "fra-db-01", Provider: "Hetzner", Price: 99, Currency: "CNY", CycleMonths: 12, Due: day(20), DaysLeft: 20, Auto: true, Monthly: 8.25, Group: "30d"},
			{ServerID: "la-backup", Alias: "la-backup", Provider: "RackNerd", Price: 49.99, Currency: "USD", CycleMonths: 12, Due: day(-4), DaysLeft: -4, Monthly: 29.66, Group: "expired"},
			{ServerID: "win-build", Alias: "win-build", Provider: "", Price: 500, Currency: "JPY", CycleMonths: 1, Due: day(60), DaysLeft: 60, NoRate: true, Group: "later"},
		},
	}
}

func (f *fakeBilling) Summary(time.Time) (billSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := billSummary{Base: f.st.Base, Rows: append([]billRow(nil), f.rows...), MissingFor: []string{"JPY"}, Fx: f.fx, NeedFx: f.needFx}
	s.Fx.Auto = f.st.AutoRates
	cur := map[string]*billCur{}
	var order []string
	for _, r := range f.rows {
		s.Month += r.Monthly
		t := cur[r.Currency]
		if t == nil {
			t = &billCur{Cur: r.Currency, NoRate: r.NoRate, Rate: f.st.Rates[r.Currency], Manual: true}
			cur[r.Currency], order = t, append(order, r.Currency)
		}
		t.Servers++
		t.Monthly += r.Price / float64(max(r.CycleMonths, 1))
		t.MonthlyBase += r.Monthly
	}
	for _, c := range []string{"CNY", "USD", "JPY"} {
		if t := cur[c]; t != nil {
			s.ByCur = append(s.ByCur, *t)
		}
	}
	for _, k := range sortedKeys(f.st.Rates) {
		s.Rates = append(s.Rates, billRate{Cur: k, Rate: f.st.Rates[k], Manual: true})
	}
	s.Year = s.Month * 12
	return s, nil
}

func (f *fakeBilling) RefreshRates(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshes++
	if f.fxErr != nil {
		return f.fxErr
	}
	f.fx.At, f.fx.Source = time.Now(), "Frankfurter (ECB)"
	return nil
}

func (f *fakeBilling) RefreshRatesIfStale(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stale++
	if !f.needFx {
		return false, nil
	}
	f.needFx = false
	f.fx.At, f.fx.Source = time.Now(), "Frankfurter (ECB)"
	return true, nil
}

func (f *fakeBilling) CSV(time.Time) ([]byte, error) {
	return []byte("服务器,价格\ntokyo-web-01,6\n"), nil
}
func (f *fakeBilling) Settings() billSettings { f.mu.Lock(); defer f.mu.Unlock(); return f.st }
func (f *fakeBilling) SaveSettings(s billSettings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st = s
	f.saved = append(f.saved, s)
	return nil
}

// ---- traffic ----

type fakeTraffic struct {
	mu    sync.Mutex
	info  map[string]trafficInfo
	calls []int64
	err   error
}

func (f *fakeTraffic) Traffic(id string) (trafficInfo, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.info[id]
	return t, ok
}

func (f *fakeTraffic) Calibrate(id string, used int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.calls = append(f.calls, used)
	t := f.info[id]
	t.Used, t.Source, t.CalibratedAt = used, "manual", time.Now()
	f.info[id] = t
	return nil
}

func newFakeTraffic() *fakeTraffic {
	now := time.Now()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, 1, 0)
	return &fakeTraffic{info: map[string]trafficInfo{
		"hk-cn2-gia":   {Used: 780 * gbyte, Quota: 1000 * gbyte, Projected: 1300 * gbyte, Source: "vnstat", Start: start, End: end, Mode: "both"},
		"tokyo-web-01": {Used: 412 * gbyte, Quota: 1000 * gbyte, Projected: 600 * gbyte, Source: "counters", Start: start, End: end, Mode: "out"},
		"fra-db-01":    {Used: 5 * gbyte, Source: "counters", Start: start, End: end, Mode: "both"},
	}}
}

var errFake = errors.New("fake failure")

// m34App is the fixture with all three fake backends installed.
func m34App(t *testing.T) (*App, *fakeTests, *fakeBilling, *fakeTraffic) {
	t.Helper()
	a := fixture(t)
	ft, fb, ftr := newFakeTests(), newFakeBilling(), newFakeTraffic()
	a.svc = guiServices{tests: ft, billing: fb, traffic: ftr}
	a.refreshBilling()
	a.refreshTraffic()
	return a, ft, fb, ftr
}
