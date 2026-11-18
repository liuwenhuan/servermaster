package nettest

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"net/url"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/share"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// Result kinds (test_result.kind).
const (
	KindLatency = "latency"
	KindRoute   = "route"
	KindSpeed   = "speed"
	KindBench   = "bench"
)

// (KindReputation, the IP reputation test, is declared in rep_env.go.)

// keepPerKind is how many results of one kind are kept per server.
const keepPerKind = 50

// Tester runs tests and stores their results. Now is replaceable in tests.
type Tester struct {
	Store *store.Store
	Now   func() time.Time
	// ASNLookup maps a hop address to its origin AS number (0: unknown). When set, a route whose tool prints no AS numbers
	// (Windows tracert, plain traceroute) gets them from here so the verdict can name the backbone. Nil: no lookup.
	ASNLookup func(ctx context.Context, ip string) int
}

// NewTester returns a Tester using the wall clock.
func NewTester(st *store.Store) *Tester { return &Tester{Store: st, Now: time.Now} }

func (t *Tester) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// save stores a finished result and trims old ones.
func (t *Tester) save(ctx context.Context, serverID, kind string, v any) (store.TestResult, error) {
	js, err := json.Marshal(v)
	if err != nil {
		return store.TestResult{}, err
	}
	ts := t.now().Unix()
	id, err := t.Store.AddTestResult(ctx, serverID, kind, ts, js)
	if err != nil {
		return store.TestResult{}, err
	}
	keep := keepPerKind
	if kind == KindCarrierPing {
		keep = keepCarrierPing
	}
	_ = t.Store.PruneTestResults(ctx, serverID, kind, keep)
	return store.TestResult{ID: id, ServerID: serverID, Kind: kind, TS: ts, JSON: string(js)}, nil
}

// Latency measures connect latency to host:port and stores the result. A cancelled run is not stored.
func (t *Tester) Latency(ctx context.Context, serverID, host string, port, n int, onProbe func(Probe)) (Latency, error) {
	l, err := RunLatencyProgress(ctx, host, port, n, onProbe)
	if err != nil {
		return l, err
	}
	_, err = t.save(ctx, serverID, KindLatency, l)
	return l, err
}

// Route traces the route from the server to one target (name is the display name, e.g. 上海电信) and stores it.
func (t *Tester) Route(ctx context.Context, serverID string, run remote.Runner, fam remote.Family, name, target string, allowDownload bool) (RouteResult, error) {
	return t.route(ctx, serverID, name, func() (RouteResult, error) { return RunRoute(ctx, run, fam, target, allowDownload) })
}

// RouteInstalling is Route that installs nexttrace for the server's user when it is missing (see RunRouteInstalling).
func (t *Tester) RouteInstalling(ctx context.Context, serverID string, run remote.Runner, fam remote.Family, name, target string) (RouteResult, error) {
	return t.route(ctx, serverID, name, func() (RouteResult, error) { return RunRouteInstalling(ctx, run, fam, target) })
}

func (t *Tester) route(ctx context.Context, serverID, name string, trace func() (RouteResult, error)) (RouteResult, error) {
	r, err := trace()
	if err != nil {
		if ctx.Err() != nil {
			return r, ErrCancelled
		}
		return r, err
	}
	r.Name = name
	if r.Tool == "none" {
		return r, nil // nothing worth keeping
	}
	if t.ASNLookup != nil {
		if EnrichASN(ctx, r.Hops, t.ASNLookup) {
			r.Verdict = Verdict(r.Hops)
		}
	}
	stored := r
	stored.Raw = ""
	_, err = t.save(ctx, serverID, KindRoute, stored)
	return r, err
}

// Speed runs the download test against url (name is the display name of the test point) and stores it.
func (t *Tester) Speed(ctx context.Context, serverID string, run remote.Runner, fam remote.Family, name, rawURL string, seconds, maxMB int, onProgress func(mbps float64)) (Speed, error) {
	s, err := RunSpeed(ctx, run, fam, rawURL, seconds, maxMB, onProgress)
	if err != nil {
		return s, err
	}
	s.Name = name
	_, err = t.save(ctx, serverID, KindSpeed, s)
	return s, err
}

// Bench runs the benchmark and stores it.
func (t *Tester) Bench(ctx context.Context, serverID string, run remote.Runner, fam remote.Family, onStage func(string)) (Bench, error) {
	b, err := RunBench(ctx, run, fam, onStage)
	if err != nil {
		return b, err
	}
	_, err = t.save(ctx, serverID, KindBench, b)
	return b, err
}

// History lists stored results of a server, newest first (all kinds when kind is empty).
func (t *Tester) History(ctx context.Context, serverID, kind string, limit int) ([]store.TestResult, error) {
	return t.Store.TestResults(ctx, serverID, kind, limit)
}

// Change is one metric's difference between two runs of the same test.
type Change struct {
	Metric string  `json:"metric"` // latency_avg, speed_mbps, cpu_single, ...
	Label  string  `json:"label"`  // 平均延迟
	Old    float64 `json:"old"`
	New    float64 `json:"new"`
	Pct    float64 `json:"pct"`     // (new-old)/old*100, one decimal; valid when HasPct
	HasPct bool    `json:"has_pct"` // false when old is 0
	Better int     `json:"better"`  // 1 improved, -1 worse, 0 unchanged
	Note   string  `json:"note,omitempty"`
}

func change(metric, label string, old, cur float64, higherIsBetter bool) Change {
	c := Change{Metric: metric, Label: label, Old: old, New: cur}
	if old != 0 {
		c.Pct, c.HasPct = round1((cur-old)/old*100), true
	}
	switch {
	case cur == old:
	case (cur > old) == higherIsBetter:
		c.Better = 1
	default:
		c.Better = -1
	}
	return c
}

func num(f *float64) (float64, bool) {
	if f == nil {
		return 0, false
	}
	return *f, true
}

// Compare lists how the newer result b differs from the older result a (both JSON of the same kind).
func Compare(kind string, a, b json.RawMessage) ([]Change, error) {
	var out []Change
	switch kind {
	case KindLatency:
		var x, y Latency
		if err := unmarshal2(a, b, &x, &y); err != nil {
			return nil, err
		}
		out = append(out, change("latency_avg", i18n.Tr("平均延迟"), x.Avg, y.Avg, false),
			change("latency_jitter", i18n.Tr("抖动"), x.Jitter, y.Jitter, false),
			change("latency_lost", i18n.Tr("丢包"), float64(x.Lost), float64(y.Lost), false))
	case KindSpeed:
		var x, y Speed
		if err := unmarshal2(a, b, &x, &y); err != nil {
			return nil, err
		}
		out = append(out, change("speed_mbps", i18n.Tr("下载速度"), x.Mbps, y.Mbps, true))
	case KindBench:
		var x, y Bench
		if err := unmarshal2(a, b, &x, &y); err != nil {
			return nil, err
		}
		for _, m := range []struct {
			metric, label string
			o, n          *float64
		}{
			{"cpu_single", i18n.Tr("CPU 单核"), x.CPUSingle, y.CPUSingle}, {"cpu_multi", i18n.Tr("CPU 多核"), x.CPUMulti, y.CPUMulti},
			{"disk_seq_write", i18n.Tr("磁盘顺序写"), x.SeqWrite, y.SeqWrite}, {"disk_seq_read", i18n.Tr("磁盘顺序读"), x.SeqRead, y.SeqRead},
			{"disk_4k", i18n.Tr("磁盘 4K"), x.Disk4KMBps, y.Disk4KMBps}, {"mem", i18n.Tr("内存带宽"), x.MemMBps, y.MemMBps},
		} {
			o, ok1 := num(m.o)
			n, ok2 := num(m.n)
			if ok1 && ok2 {
				out = append(out, change(m.metric, m.label, o, n, true))
			}
		}
	case KindReputation:
		var x, y RepResult
		if err := unmarshal2(a, b, &x, &y); err != nil {
			return nil, err
		}
		c := change("rep_score", i18n.Tr("信誉值"), float64(x.Score), float64(y.Score), true)
		if x.IP != y.IP {
			c.Note = i18n.Tr("出口 IP 变化：") + x.IP + " → " + y.IP
			c.Better = 0
		}
		out = append(out, c)
	case KindRoute:
		var x, y RouteResult
		if err := unmarshal2(a, b, &x, &y); err != nil {
			return nil, err
		}
		c := change("route_hops", i18n.Tr("跳数"), float64(len(x.Hops)), float64(len(y.Hops)), false)
		if x.Verdict != y.Verdict {
			c.Note = i18n.Tr("判定变化：") + x.Verdict + " → " + y.Verdict
			c.Better = 0
		}
		out = append(out, c)
	default:
		return nil, fmt.Errorf("unknown test kind %q", kind)
	}
	return out, nil
}

func unmarshal2(a, b json.RawMessage, x, y any) error {
	if err := json.Unmarshal(a, x); err != nil {
		return err
	}
	return json.Unmarshal(b, y)
}

// CompareLatest compares the two newest results of a kind. ok is false when there are fewer than two.
func (t *Tester) CompareLatest(ctx context.Context, serverID, kind string) (changes []Change, ok bool, err error) {
	rs, err := t.Store.TestResults(ctx, serverID, kind, 2)
	if err != nil || len(rs) < 2 {
		return nil, false, err
	}
	changes, err = Compare(kind, json.RawMessage(rs[1].JSON), json.RawMessage(rs[0].JSON))
	return changes, err == nil, err
}

// zoneLabel writes a UTC offset the way reports do: UTC+8, UTC+5:30, UTC-3, UTC+0.
func zoneLabel(t time.Time) string {
	_, off := t.Zone()
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	h, m := off/3600, off%3600/60
	if m == 0 {
		return fmt.Sprintf("UTC%s%d", sign, h)
	}
	return fmt.Sprintf("UTC%s%d:%02d", sign, h, m)
}

// ReportTime formats a time as "2026-11-12 10:14（UTC+8）".
func ReportTime(t time.Time) string {
	return t.Format("2006-01-02 15:04") + i18n.Tr("（") + zoneLabel(t) + i18n.Tr("）")
}

func nodeName(s Speed) string {
	if s.Name != "" {
		return s.Name
	}
	if u, err := url.Parse(s.URL); err == nil && u.Host != "" {
		return u.Hostname()
	}
	return s.URL
}

// BuildReport gathers the newest result of each kind into the structure the share package renders: one route per
// target (targets of the configured list first), the newest latency, the newest speed per test point and the
// newest benchmark. Times use loc (nil = local).
func (t *Tester) BuildReport(ctx context.Context, serverID string, loc *time.Location) (share.TestReport, error) {
	if loc == nil {
		loc = time.Local
	}
	sv, err := t.Store.Server(ctx, serverID)
	if err != nil {
		return share.TestReport{}, err
	}
	rep := map[string]any{}
	osName := ""
	if js, _, err := t.Store.Sysinfo(ctx, serverID); err == nil {
		var si remote.Sysinfo
		if json.Unmarshal(js, &si) == nil {
			osName = si.OS.Name
		}
	}
	rep["server"] = map[string]string{"alias": sv.Alias, "city": sv.City, "provider": sv.Provider, "os": osName, "ip": sv.Host}
	var latest int64
	touch := func(ts int64) { latest = max(latest, ts) }

	if rs, err := t.Store.TestResults(ctx, serverID, KindLatency, 1); err != nil {
		return share.TestReport{}, err
	} else if len(rs) == 1 {
		var l Latency
		if json.Unmarshal([]byte(rs[0].JSON), &l) == nil {
			rep["latency"] = map[string]any{"avg": l.Avg, "jitter": l.Jitter, "lost": l.Lost, "sent": l.Sent}
			touch(rs[0].TS)
		}
	}

	routes, err := t.Store.TestResults(ctx, serverID, KindRoute, 30)
	if err != nil {
		return share.TestReport{}, err
	}
	seen := map[string]RouteResult{}
	var order []string
	for _, r := range routes { // newest first: the first one per target wins
		var rr RouteResult
		if json.Unmarshal([]byte(r.JSON), &rr) != nil {
			continue
		}
		key := rr.Target
		if _, ok := seen[key]; !ok {
			seen[key] = rr
			order = append(order, key)
			touch(r.TS)
		}
	}
	var routeOut []map[string]any
	emit := func(key string) {
		rr, ok := seen[key]
		if !ok {
			return
		}
		delete(seen, key)
		name := rr.Name
		if name == "" {
			name = rr.Target
		}
		kept, omitted := TrimHops(rr.Hops)
		hops := []map[string]any{}
		for _, h := range kept {
			hop := map[string]any{"ip": h.IP, "asn": h.ASN, "location": h.Loc, "ms": h.RTTms}
			switch {
			case h.IP == "":
				hop["ip"] = "*"
			case h.Private():
				hop["asn"], hop["location"] = i18n.Tr("私有地址"), i18n.Tr("内网")
			}
			hops = append(hops, hop)
		}
		rt := map[string]any{"target": name, "verdict": rr.Verdict, "hops": hops}
		if omitted > 0 {
			rt["hops_omitted"] = omitted
		}
		routeOut = append(routeOut, rt)
	}
	for _, tg := range RouteTargets(ctx, t.Store) {
		emit(tg.Host)
	}
	for _, key := range order {
		emit(key)
	}
	if len(routeOut) > 0 {
		rep["routes"] = routeOut
	}

	speeds, err := t.Store.TestResults(ctx, serverID, KindSpeed, 20)
	if err != nil {
		return share.TestReport{}, err
	}
	var rows []map[string]any
	seenURL := map[string]bool{}
	var speedTS int64
	for _, r := range speeds {
		var s Speed
		if json.Unmarshal([]byte(r.JSON), &s) != nil || seenURL[s.URL] {
			continue
		}
		seenURL[s.URL] = true
		rows = append(rows, map[string]any{"node": nodeName(s), "down": round1(s.Mbps), "up": 0, "ping": 0})
		speedTS = max(speedTS, r.TS)
	}
	if len(rows) > 0 {
		touch(speedTS)
		rep["speed"] = map[string]any{"time": time.Unix(speedTS, 0).In(loc).Format("01/02"), "tool": "curl", "rows": rows}
	}

	if rs, err := t.Store.TestResults(ctx, serverID, KindBench, 1); err != nil {
		return share.TestReport{}, err
	} else if len(rs) == 1 {
		var b Bench
		if json.Unmarshal([]byte(rs[0].JSON), &b) == nil {
			br := b.Report()
			rep["bench"] = map[string]any{"time": time.Unix(rs[0].TS, 0).In(loc).Format("01/02"), "cpu_single": br.CPUSingle,
				"cpu_multi": br.CPUMulti, "disk_4k": br.Disk4K, "disk_seq": br.DiskSeq}
			touch(rs[0].TS)
		}
	}
	if latest == 0 {
		latest = t.now().Unix()
	}
	rep["time"] = ReportTime(time.Unix(latest, 0).In(loc))

	js, _ := json.Marshal(rep)
	var out share.TestReport
	if err := json.Unmarshal(js, &out); err != nil {
		return share.TestReport{}, err
	}
	return out, nil
}

// SummaryLine is a one-line description of a stored result for history lists ("平均 38.4 ms · 丢包 0/20").
func SummaryLine(kind, js string) string {
	switch kind {
	case KindLatency:
		var l Latency
		if json.Unmarshal([]byte(js), &l) == nil {
			return fmt.Sprintf(i18n.Tr("平均 %.1f ms · 抖动 %.1f ms · 丢包 %d/%d"), l.Avg, l.Jitter, l.Lost, l.Sent)
		}
	case KindRoute:
		var r RouteResult
		if json.Unmarshal([]byte(js), &r) == nil {
			name := r.Name
			if name == "" {
				name = r.Target
			}
			return name + i18n.Tr("：") + r.Verdict
		}
	case KindSpeed:
		var s Speed
		if json.Unmarshal([]byte(js), &s) == nil {
			return fmt.Sprintf("%s · %.1f Mbps", nodeName(s), s.Mbps)
		}
	case KindReputation:
		return repSummary([]byte(js))
	case KindMedia:
		return MediaSummaryLine(js)
	case KindBench:
		var b Bench
		if json.Unmarshal([]byte(js), &b) == nil {
			r := b.Report()
			return strings.TrimSpace(fmt.Sprintf(i18n.Tr("CPU %d / %d · 磁盘 %s"), r.CPUSingle, r.CPUMulti, r.DiskSeq))
		}
	}
	return ""
}
