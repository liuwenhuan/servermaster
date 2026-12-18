package gui

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// Setting keys for the 测试 page. Route targets hold the user's edited list; empty = the shipped defaults.
const (
	keyTestCount = "test.latency_count" // shared with the core, which clamps it
	keyTestURL   = "tests.speed_url"
	keyTestSecs  = "tests.speed_seconds"
	keyTestMaxMB = "tests.speed_max_mb"
)

const (
	defaultLatencyCount = 20
	defaultSpeedSecs    = 10
	defaultSpeedMaxMB   = 100
	hopStep             = 90 * time.Millisecond // one route hop appears per step
)

var carrierOrder = []string{"ct", "cu", "cm"}
var carrierName = map[string]string{"ct": tr("电信"), "cu": tr("联通"), "cm": tr("移动"), localCarrier: tr("本机")}

// testCfg reads the persisted test parameters.
func (a *App) testCfg() testConfig {
	cfg := testConfig{
		Count:        int(a.settingFloat(keyTestCount, defaultLatencyCount)),
		SpeedURL:     a.setting(keyTestURL, ""),
		SpeedSeconds: int(a.settingFloat(keyTestSecs, defaultSpeedSecs)),
		SpeedMaxMB:   int(a.settingFloat(keyTestMaxMB, defaultSpeedMaxMB)),
	}
	if cfg.SpeedURL == "" && a.svc.tests != nil {
		cfg.SpeedURL = a.svc.tests.DefaultSpeedURL()
	}
	return cfg
}

// routeTargets is the user's list when they edited it, else the shipped defaults.
func (a *App) routeTargets() []routeTarget {
	if a.svc.tests == nil {
		return nil
	}
	return a.svc.tests.Targets()
}

func (a *App) saveRouteTargets(l []routeTarget) {
	if a.svc.tests != nil {
		if err := a.svc.tests.SaveTargets(l); err != nil {
			log.Printf("save route targets: %v", err)
		}
		a.dropNetStats() // the cards' 三网 rows follow the new list
	}
}

// resultSet is everything known about one server's tests.
type resultSet struct {
	Lat    *latencyRes
	Routes map[string]*routeRes // by carrier
	Speed  *speedRes
	Bench  *benchRes
	Rep    map[int]*nettest.RepResult   // by IP version
	Media  map[int]*nettest.MediaResult // by IP version
}

// serverRun is one server's progress through a test run. Main thread only.
type serverRun struct {
	id      string
	stage   string // queued | latency | route | speed | bench | done | cancelled
	steps   []string
	done    map[string]bool
	errs    map[string]string
	pings   []float64
	lost    int
	lat     *latencyRes
	routes  []routeRes
	routeAt time.Time // when the newest route arrived: hops appear from here, one per hopStep
	routeN  int       // route targets of this run (for "n/m" while tracing)
	live    []float64 // speed samples while downloading
	speed   *speedRes
	bench   *benchRes
	rep     *nettest.RepResult
	media   *nettest.MediaResult
	mprog   [2]int              // media probes done / total
	stageAt time.Time           // when the running step began, for the elapsed time
	repRows []nettest.RepSource // reputation sources that have answered so far (when the backend streams them)
	mItems  []nettest.MediaItem // streaming services probed so far (when the backend streams them)
	prev    *resultSet          // what was known before this run, for 与上次对比
}

// testPanel is the state of the network-test sidebar.
type testPanel struct {
	ids       []string
	cfg       testConfig
	runCfg    testConfig      // what the running / last run was started with (a single card's retest differs from cfg)
	ipVer     int             // IP family segment of the two cards: 0 IPv4, 1 IPv6
	mediaSel  map[string]bool // services ticked for a partial re-test
	repNotes  bool
	natureWhy bool
	cardRun   bool            // the run is only IP purity / streaming: the cards stay on screen and show it
	prevOpen  map[string]bool // earlier results of kinds this run did not test, unfolded
	phase     string          // setup | run | done
	runs      map[string]*serverRun
	focus     string // server whose results are shown
	cancel    context.CancelFunc
	tab       int // carrier tab of the route result
	hist      bool
	cache     map[string]*resultSet
	recs      map[string][]testRecord
	share     *shareState
	err       string
}

func (a *App) openTests(ids []string) {
	if a.denyView() {
		return
	}
	if len(ids) == 0 {
		return
	}
	a.takeSlot()
	if p := a.testInProgress(ids); p != nil {
		a.test = p
		return
	}
	key := testTargetsKey(ids)
	if p := a.tests[key]; p != nil {
		p.cfg = a.testCfg()
		a.loadSel(&p.cfg)
		for _, id := range p.ids {
			p.cache[id] = a.loadResults(id)
		}
		a.test = p
		return
	}
	p := &testPanel{ids: append([]string(nil), ids...), cfg: a.testCfg(), phase: "setup", runs: map[string]*serverRun{},
		focus: ids[0], cache: map[string]*resultSet{}, recs: map[string][]testRecord{}, prevOpen: map[string]bool{}}
	a.loadSel(&p.cfg)
	for _, id := range ids {
		p.cache[id] = a.loadResults(id)
	}
	if a.tests == nil {
		a.tests = map[string]*testPanel{}
	}
	a.tests[key] = p
	a.test = p
}

// testTargetsKey identifies a target set regardless of selection order. The panel keeps its original queue order.
func testTargetsKey(ids []string) string {
	ordered := append([]string(nil), ids...)
	sort.Strings(ordered)
	return strings.Join(ordered, "\x00")
}

// ownsTest allows progress to reach a hidden panel, but not one discarded by switching to 查看 mode.
func (a *App) ownsTest(p *testPanel) bool {
	return a.test == p || a.tests[testTargetsKey(p.ids)] == p
}

// runningTests includes hidden tests, counting the visible panel only once.
func (a *App) runningTests() []*testPanel {
	var running []*testPanel
	if p := a.test; p != nil && p.cancel != nil {
		running = append(running, p)
	}
	for _, p := range a.tests {
		if p != a.test && p.cancel != nil {
			running = append(running, p)
		}
	}
	return running
}

// testInProgress finds a task already testing any target, so single-host and batch panels cannot compete on it.
func (a *App) testInProgress(ids []string) *testPanel {
	running := a.runningTests()
	for _, id := range ids {
		for _, p := range running {
			if slices.Contains(p.ids, id) {
				return p
			}
		}
	}
	return nil
}

// cancelTests is an explicit stop of all tasks, including hidden ones, when leaving 管理 mode.
func (a *App) cancelTests() {
	for _, p := range a.runningTests() {
		p.cancel()
		p.cancel = nil
		p.phase = "done"
		for _, r := range p.runs {
			if r.stage != "done" {
				r.stage = "cancelled"
			}
		}
	}
	a.test, a.tests = nil, nil
}

// dropSheets hides the sheets that share the docked slot; network tests keep running.
func (a *App) dropSheets() {
	a.closeTest()
	a.bill = nil
	a.agt.log = nil
}

// takeSlot clears everything else out of the docked slot before a sidebar opens: every opener calls it, so a
// panel opened over another replaces it instead of stacking on it (which took one close click per layer).
func (a *App) takeSlot() {
	a.fmStow() // the docked file window gives way too
	s := a.sizes()
	s.ai, s.sheet = 0, 0 // what opens takes all the overview leaves: a width dragged before does not stay
	a.dropSheets()
	a.parkAI()
	if a.detail != "" {
		a.closeDetail()
	}
	a.form, a.settings = nil, nil
	if a.batch != nil && !a.batch.minimized {
		a.batch.minimized = true
	}
}

// closeTest only hides the panel. The Cancel button stops a task; reopening its targets restores the progress.
func (a *App) closeTest() { a.test = nil }

// loadResults reads the newest stored result of every kind for a server.
func (a *App) loadResults(id string) *resultSet {
	rs := &resultSet{Routes: map[string]*routeRes{}, Rep: map[int]*nettest.RepResult{}, Media: map[int]*nettest.MediaResult{}}
	b := a.svc.tests
	if b == nil {
		return rs
	}
	if h := b.History(id, kindLatency, 1); len(h) > 0 {
		rs.Lat = h[0].Lat
	}
	for _, rec := range b.History(id, kindRoute, 12) {
		if rec.Route != nil && rs.Routes[rec.Route.Carrier] == nil {
			rs.Routes[rec.Route.Carrier] = rec.Route
		}
	}
	if h := b.History(id, kindSpeed, 1); len(h) > 0 {
		rs.Speed = h[0].Speed
	}
	if h := b.History(id, kindBench, 1); len(h) > 0 {
		rs.Bench = h[0].Bench
	}
	for _, rec := range b.History(id, kindRep, 8) {
		if rec.Rep != nil && rs.Rep[rec.Rep.Version] == nil {
			rs.Rep[rec.Rep.Version] = rec.Rep
		}
	}
	for _, rec := range b.History(id, kindMedia, 8) {
		if rec.Media != nil && rs.Media[rec.Media.Version] == nil {
			rs.Media[rec.Media.Version] = rec.Media
		}
	}
	return rs
}

// results is what the panel shows for a server: the finished run when there is one, else what was stored.
func (p *testPanel) results(id string) *resultSet {
	base := p.cache[id]
	if base == nil {
		base = &resultSet{Routes: map[string]*routeRes{}}
	}
	r := p.runs[id]
	if r == nil || p.phase != "run" {
		return base
	}
	rs := &resultSet{Lat: base.Lat, Speed: base.Speed, Bench: base.Bench, Routes: map[string]*routeRes{},
		Rep: map[int]*nettest.RepResult{}, Media: map[int]*nettest.MediaResult{}}
	for k, v := range base.Rep {
		rs.Rep[k] = v
	}
	for k, v := range base.Media {
		rs.Media[k] = v
	}
	for k, v := range base.Routes {
		rs.Routes[k] = v
	}
	if r.lat != nil {
		rs.Lat = r.lat
	}
	if r.speed != nil {
		rs.Speed = r.speed
	}
	if r.bench != nil {
		rs.Bench = r.bench
	}
	if r.rep != nil {
		rs.Rep[r.rep.Version] = r.rep
	}
	if r.media != nil {
		rs.Media[r.media.Version] = mergeMedia(rs.Media[r.media.Version], r.media, p.runCfg.MediaOnly)
	}
	for i := range r.routes {
		rt := r.routes[i]
		rs.Routes[rt.Carrier] = &rt
	}
	return rs
}

// loadHistory fills the history list of a server (newest first, all kinds).
func (a *App) loadHistory(p *testPanel, id string) {
	b := a.svc.tests
	if b == nil {
		return
	}
	var all []testRecord
	for _, k := range []string{kindLatency, kindRoute, kindSpeed, kindBench, kindRep, kindMedia} {
		all = append(all, b.History(id, k, 8)...)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].At.After(all[j].At) })
	if len(all) > 20 {
		all = all[:20]
	}
	p.recs[id] = all
}

func newRun(id string, cfg testConfig, prev *resultSet) *serverRun {
	r := &serverRun{id: id, stage: "queued", done: map[string]bool{}, errs: map[string]string{}, prev: prev}
	if cfg.Latency {
		r.steps = append(r.steps, kindLatency)
	}
	if cfg.Route {
		r.steps = append(r.steps, kindRoute)
	}
	if cfg.Speed {
		r.steps = append(r.steps, kindSpeed)
	}
	if cfg.Rep {
		r.steps = append(r.steps, kindRep)
	}
	if cfg.Media {
		r.steps = append(r.steps, kindMedia)
	}
	if cfg.Bench {
		r.steps = append(r.steps, kindBench)
	}
	return r
}

func (r *serverRun) begin(kind string, now time.Time) {
	r.stage, r.stageAt = kind, now
	switch kind {
	case kindLatency:
		r.pings, r.lost = nil, 0
	case kindSpeed:
		r.live = nil
	}
}

func (r *serverRun) ping(ms float64, ok bool, now time.Time) {
	if !ok {
		r.lost++
		return
	}
	r.pings = append(r.pings, ms)
}

// hopsShown is how many hops of the newest route are visible at now (of those left after trimHops).
func (r *serverRun) hopsShown(now time.Time) int {
	if len(r.routes) == 0 {
		return 0
	}
	kept, _ := trimHops(r.routes[len(r.routes)-1].Hops)
	n := len(kept)
	k := int(now.Sub(r.routeAt)/hopStep) + 1
	return max(0, min(n, k))
}

func (r *serverRun) finish() { r.stage = "done" }

// startTests confirms the sidebar's choices and runs them server by server.
func (a *App) startTests(p *testPanel) {
	a.saveSel(p.cfg)
	a.startWith(p, p.cfg)
}

const keyTestSel = "tests.selected" // the ticks of 延迟 / 路由 / 测速 / 基准 from the last run, comma separated

// loadSel restores the ticks of the last run; with none stored latency and route start ticked. IP purity and
// streaming (they talk to third parties) are never remembered.
func (a *App) loadSel(cfg *testConfig) {
	v := a.setting(keyTestSel, "")
	if v == "" {
		cfg.Latency, cfg.Route = true, true
		return
	}
	for _, k := range strings.Split(v, ",") {
		switch strings.TrimSpace(k) {
		case kindLatency:
			cfg.Latency = true
		case kindRoute:
			cfg.Route = true
		case kindSpeed:
			cfg.Speed = true
		case kindBench:
			cfg.Bench = true
		}
	}
}

func (a *App) saveSel(cfg testConfig) {
	sel := []string{"none"}
	for _, k := range []struct {
		on   bool
		kind string
	}{{cfg.Latency, kindLatency}, {cfg.Route, kindRoute}, {cfg.Speed, kindSpeed}, {cfg.Bench, kindBench}} {
		if k.on {
			sel = append(sel, k.kind)
		}
	}
	a.saveSetting(keyTestSel, strings.Join(sel, ","))
}

// startKind runs one kind only (a card's own button), leaving the ticks of the setup page alone.
func (a *App) startKind(p *testPanel, kind string, only []string) {
	cfg := p.cfg
	cfg.Latency, cfg.Route, cfg.Speed, cfg.Bench, cfg.Rep, cfg.Media = false, false, false, false, false, false
	switch kind {
	case kindRep:
		cfg.Rep = true
	case kindMedia:
		cfg.Media, cfg.MediaOnly = true, only
	}
	a.startWith(p, cfg)
}

func (a *App) startWith(p *testPanel, cfg testConfig) {
	if a.denyView() {
		return
	}
	if running := a.testInProgress(p.ids); running != nil {
		a.test = running
		return
	}
	b := a.svc.tests
	switch {
	case b == nil:
		p.err = tr("测试功能还没有就绪")
		return
	case !cfg.Latency && !cfg.Route && !cfg.Speed && !cfg.Bench && !cfg.Rep && !cfg.Media:
		p.err = tr("请至少选择一项测试")
		return
	case cfg.Speed && cfg.SpeedURL == "":
		p.err = tr("还没有测速地址，请在设置的「网络测试参数」页里填写")
		return
	case (cfg.Rep || cfg.Media) && a.ipSvc() == nil:
		p.err = tr("IP 纯净度和流媒体测试还没有就绪")
		return
	}
	cfg.Count = max(cfg.Count, 1)
	cfg.Version = p.repVersion()
	p.runCfg, p.err, p.phase, p.hist = cfg, "", "run", false
	p.cardRun = !cfg.Latency && !cfg.Route && !cfg.Speed && !cfg.Bench
	p.prevOpen = map[string]bool{}
	a.ipsum = nil
	p.runs = map[string]*serverRun{}
	targets := a.routeTargets()
	for _, id := range p.ids {
		prev := p.cache[id]
		p.runs[id] = newRun(id, cfg, prev)
		p.runs[id].routeN = len(targets)
	}
	p.focus = p.ids[0]
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	ids := append([]string(nil), p.ids...)
	go func() {
		defer cancel()
		for i, id := range ids {
			if ctx.Err() != nil {
				a.update(func() {
					if a.ownsTest(p) {
						for _, rest := range ids[i:] {
							p.runs[rest].stage = "cancelled"
						}
					}
				})
				break
			}
			a.runOne(ctx, p, id, cfg, targets)
		}
		cancelled := ctx.Err() != nil
		a.update(func() {
			a.dropNetStats() // the cards' 三网 rows show what the run found
			if !a.ownsTest(p) {
				return
			}
			for _, id := range p.ids {
				p.cache[id] = p.results(id)
			}
			p.phase = "done"
			p.cancel = nil
			a.loadHistory(p, p.focus)
			a.toastMsg = a.testToast(p, cancelled)
		})
	}()
}

func (a *App) testToast(p *testPanel, cancelled bool) string {
	if cancelled {
		return tr("测试已取消")
	}
	if len(p.ids) > 1 {
		return fmt.Sprintf(tr("测试完成：%d 台"), len(p.ids))
	}
	rs := p.results(p.ids[0])
	if rs.Speed != nil {
		return fmt.Sprintf(tr("测试完成：下载 %.0f Mbps"), rs.Speed.Mbps)
	}
	return tr("测试完成")
}

// runOne runs the chosen tests on one server. It runs on a goroutine; state changes go through update.
func (a *App) runOne(ctx context.Context, p *testPanel, id string, cfg testConfig, targets []routeTarget) {
	b := a.svc.tests
	r := p.runs[id]
	set := func(f func()) {
		a.update(func() {
			if a.ownsTest(p) {
				f()
			}
		})
	}
	stop := func() bool {
		if ctx.Err() == nil {
			return false
		}
		set(func() { r.stage = "cancelled" })
		return true
	}
	errText := func(err error) string {
		if err == nil || ctx.Err() != nil {
			return ""
		}
		return shortErr(err.Error())
	}
	if cfg.Latency {
		set(func() { r.begin(kindLatency, a.fnow) })
		res, err := b.Latency(ctx, id, cfg.Count, func(ms float64, ok bool) {
			set(func() { r.ping(ms, ok, a.fnow) })
		})
		m := errText(err)
		set(func() {
			r.done[kindLatency] = true
			if err == nil {
				r.lat = &res
			} else if m != "" {
				r.errs[kindLatency] = m
			}
		})
		if stop() {
			return
		}
	}
	if cfg.Route {
		set(func() { r.begin(kindRoute, a.fnow) })
		for _, t := range targets {
			res, err := b.Route(ctx, id, t, cfg.AllowDownload)
			m := errText(err)
			set(func() {
				switch {
				case err != nil:
					if m != "" {
						r.errs[kindRoute] = m
					}
				default:
					if res.Carrier == "" {
						res.Carrier = t.Carrier
					}
					if res.Name == "" {
						res.Name = t.Name
					}
					r.routes = append(r.routes, res)
					r.routeAt = a.fnow
				}
			})
			if stop() {
				return
			}
		}
		set(func() { r.done[kindRoute] = true })
	}
	if cfg.Speed {
		set(func() { r.begin(kindSpeed, a.fnow) })
		res, err := b.Speed(ctx, id, cfg.SpeedURL, cfg.SpeedSeconds, cfg.SpeedMaxMB, func(mbps float64) {
			set(func() { r.live = append(r.live, mbps) })
		})
		m := errText(err)
		set(func() {
			r.done[kindSpeed] = true
			if err == nil {
				r.speed = &res
			} else if m != "" {
				r.errs[kindSpeed] = m
			}
		})
		if stop() {
			return
		}
	}
	if ip := a.ipSvc(); ip != nil && cfg.Rep {
		set(func() { r.begin(kindRep, a.fnow); r.repRows = nil })
		res, err := ip.Reputation(ctx, id, cfg.Version, func(s nettest.RepSource) {
			set(func() { r.repRows = appendRepRow(r.repRows, s) })
		})
		m := errText(err)
		set(func() {
			r.done[kindRep] = true
			if err == nil {
				r.rep = &res
			} else if m != "" {
				r.errs[kindRep] = m
			}
		})
		if stop() {
			return
		}
	}
	if ip := a.ipSvc(); ip != nil && cfg.Media {
		set(func() { r.begin(kindMedia, a.fnow); r.mprog, r.mItems = [2]int{}, nil })
		res, err := ip.Media(ctx, id, cfg.Version, cfg.MediaOnly, func(it nettest.MediaItem, done, total int) {
			set(func() {
				if total > 0 {
					r.mprog = [2]int{done, total}
				}
				if it.ID != "" { // an event without an item only moves n/m
					r.mItems = appendMediaItem(r.mItems, it)
				}
			})
		})
		m := errText(err)
		set(func() {
			r.done[kindMedia] = true
			if err == nil {
				r.media = &res
			} else if m != "" {
				r.errs[kindMedia] = m
			}
		})
		if stop() {
			return
		}
	}
	if cfg.Bench {
		set(func() { r.begin(kindBench, a.fnow) })
		res, err := b.Bench(ctx, id)
		m := errText(err)
		set(func() {
			r.done[kindBench] = true
			if err == nil {
				r.bench = &res
			} else if m != "" {
				r.errs[kindBench] = m
			}
		})
		if stop() {
			return
		}
	}
	set(func() { r.finish() })
}

// change is a percentage change from old to cur ("+12%"), ok=false when there is nothing to compare.
func change(cur, old float64) (pct float64, ok bool) {
	if old <= 0 {
		return 0, false
	}
	return (cur - old) / old * 100, true
}

func fmtPct(p float64) string {
	if p > -0.05 && p < 0.05 {
		return tr("持平")
	}
	return fmt.Sprintf("%+.1f%%", p)
}

// appendRepRow / appendMediaItem keep one entry per id: events may repeat or come out of order.
func appendRepRow(l []nettest.RepSource, s nettest.RepSource) []nettest.RepSource {
	for i := range l {
		if l[i].ID == s.ID {
			l[i] = s
			return l
		}
	}
	return append(l, s)
}

func appendMediaItem(l []nettest.MediaItem, it nettest.MediaItem) []nettest.MediaItem {
	for i := range l {
		if l[i].ID == it.ID {
			l[i] = it
			return l
		}
	}
	return append(l, it)
}
