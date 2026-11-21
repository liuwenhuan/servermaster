package gui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Regression tests for "the network test loses its progress when the user switches host or page and comes back".
// Expectation: leaving the 测试 panel (another host, another sheet, or its 返回 button) never cancels a run; the
// callbacks keep updating the run while the panel is hidden; reopening the same target(s) restores the same
// progress object, running or done.

// navGate is one blocking point of the gated backend: reached closes when the backend arrives, open lets it go on.
type navGate struct {
	reached, open         chan struct{}
	reachedOnce, openOnce sync.Once
}

// gatedTests is a fakeTests whose Latency is scripted by gates, so a test decides when each step goes on.
// Latency of a host reports two probes, waits at "mid", reports two more, waits at "end", then returns.
// The probe values start at base[id], so what belongs to which host can be told apart.
type gatedTests struct {
	*fakeTests
	gmu       sync.Mutex
	gates     map[string]*navGate
	base      map[string]float64
	cancelled map[string]bool
	freed     bool
}

func newGatedTests() *gatedTests {
	return &gatedTests{fakeTests: newFakeTests(), gates: map[string]*navGate{}, base: map[string]float64{}, cancelled: map[string]bool{}}
}

func (g *gatedTests) gate(id, name string) *navGate {
	g.gmu.Lock()
	defer g.gmu.Unlock()
	k := id + "|" + name
	if g.gates[k] == nil {
		gt := &navGate{reached: make(chan struct{}), open: make(chan struct{})}
		if g.freed {
			gt.openOnce.Do(func() { close(gt.open) })
		}
		g.gates[k] = gt
	}
	return g.gates[k]
}

// release lets the backend pass the gate (now or when it gets there).
func (g *gatedTests) release(id, name string) {
	gt := g.gate(id, name)
	gt.openOnce.Do(func() { close(gt.open) })
}

// releaseAll opens every gate, present and future (test cleanup: no goroutine stays blocked).
func (g *gatedTests) releaseAll() {
	g.gmu.Lock()
	g.freed = true
	all := make([]*navGate, 0, len(g.gates))
	for _, gt := range g.gates {
		all = append(all, gt)
	}
	g.gmu.Unlock()
	for _, gt := range all {
		gt.openOnce.Do(func() { close(gt.open) })
	}
}

// awaitReached blocks until the backend of id is waiting at the gate.
func (g *gatedTests) awaitReached(t *testing.T, id, name string) {
	t.Helper()
	select {
	case <-g.gate(id, name).reached:
	case <-time.After(5 * time.Second):
		t.Fatalf("backend never reached %s/%s", id, name)
	}
}

func (g *gatedTests) wasCancelled(id string) bool {
	g.gmu.Lock()
	defer g.gmu.Unlock()
	return g.cancelled[id]
}

func (g *gatedTests) hold(ctx context.Context, id, name string) error {
	gt := g.gate(id, name)
	gt.reachedOnce.Do(func() { close(gt.reached) })
	select {
	case <-gt.open:
		return nil
	case <-ctx.Done():
		g.gmu.Lock()
		g.cancelled[id] = true
		g.gmu.Unlock()
		return ctx.Err()
	}
}

func (g *gatedTests) Latency(ctx context.Context, id string, n int, tick func(float64, bool)) (latencyRes, error) {
	g.note("latency:" + id)
	g.gmu.Lock()
	base, ok := g.base[id]
	g.gmu.Unlock()
	if !ok {
		base = 300
	}
	tick(base, true)
	tick(base+1, true)
	if err := g.hold(ctx, id, "mid"); err != nil {
		return latencyRes{}, err
	}
	tick(base+2, true)
	tick(base+3, true)
	if err := g.hold(ctx, id, "end"); err != nil {
		return latencyRes{}, err
	}
	res := latencyRes{Sent: 4, Recv: 4, Min: base, Avg: base + 1.5, Max: base + 3, At: time.Now()}
	g.put(id, testRecord{Kind: kindLatency, At: res.At, Lat: &res})
	return res, nil
}

// navApp is a fixture with the gated backend and a window; only latency is ticked so a run is one gated step.
func navApp(t *testing.T) (*App, *gatedTests, *ui.Tester) {
	t.Helper()
	a, _, _, _ := m34App(t)
	g := newGatedTests()
	g.base["hk-cn2-gia"], g.base["tokyo-web-01"], g.base["fra-db-01"] = 100, 200, 400
	a.svc.tests = g
	t.Cleanup(func() {
		a.cancelTests()
		g.releaseAll()
	})
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	return a, g, tt
}

// navStart opens the panel on ids and starts a latency-only run; it returns the panel.
func navStart(t *testing.T, a *App, ids ...string) *testPanel {
	t.Helper()
	a.openTests(ids)
	p := a.test
	if p == nil {
		t.Fatal("openTests did not open the panel")
	}
	p.cfg.Latency, p.cfg.Route, p.cfg.Speed, p.cfg.Bench = true, false, false, false
	a.startTests(p)
	if p.phase != "run" {
		t.Fatalf("run did not start: phase %q err %q", p.phase, p.err)
	}
	return p
}

// pumpNav applies the queued main-thread updates until cond holds (3 s at most).
func pumpNav(t *testing.T, a *App, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	ch := updates[a]
	deadline := time.After(3 * time.Second)
	for !cond() {
		select {
		case fn := <-ch:
			fn()
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	tt.Frame()
}

// wantRestored checks the panel the user gets back is the running/finished one, not a fresh setup page.
func wantRestored(t *testing.T, a *App, id string, run *serverRun, phase string) *testPanel {
	t.Helper()
	p := a.test
	if p == nil {
		t.Fatal("reopening the host did not open the test panel")
	}
	if p.phase != phase {
		t.Fatalf("reopened panel phase %q, want %q (progress lost)", p.phase, phase)
	}
	if got := p.runs[id]; got != run {
		t.Fatalf("reopened panel has run %p, want the same progress object %p", got, run)
	}
	return p
}

// Leaving the panel for another sheet must not stop the test; coming back shows the same run.
func TestTestNavSwitchPageKeepsRun(t *testing.T) {
	const id = "hk-cn2-gia"
	switchers := map[string]func(a *App){
		"detail of another host": func(a *App) { a.openDetail("tokyo-web-01") },
		"billing":                func(a *App) { a.openBilling() },
		"settings":               func(a *App) { a.openSettings("") },
		"detail of same host":    func(a *App) { a.openDetail(id) },
	}
	for name, away := range switchers {
		t.Run(name, func(t *testing.T) {
			a, g, tt := navApp(t)
			p := navStart(t, a, id)
			run := p.runs[id]
			g.awaitReached(t, id, "mid")
			pumpNav(t, a, tt, "first probes", func() bool { return len(run.pings) == 2 })

			away(a)
			tt.Frame()
			if g.wasCancelled(id) {
				t.Fatal("opening another sheet cancelled the running test")
			}

			// More probes arrive while another page is shown.
			g.release(id, "mid")
			g.awaitReached(t, id, "end")
			pumpNav(t, a, tt, "probes while away", func() bool { return len(run.pings) == 4 })

			a.openTests([]string{id})
			wantRestored(t, a, id, run, "run")
			if len(run.pings) != 4 || run.stage != kindLatency {
				t.Errorf("progress lost: %d pings, stage %q", len(run.pings), run.stage)
			}
			if g.wasCancelled(id) {
				t.Error("the test was cancelled")
			}
			if n := len(g.Calls()); n != 1 {
				t.Errorf("reopening restarted the test: calls %v", g.Calls())
			}
		})
	}
}

// 返回 / closing the panel only hides it: the run goes on, keeps getting its callbacks, and can be reopened.
func TestTestNavCloseKeepsRunningAndCallbacks(t *testing.T) {
	const id = "hk-cn2-gia"
	a, g, tt := navApp(t)
	p := navStart(t, a, id)
	run := p.runs[id]
	g.awaitReached(t, id, "mid")
	pumpNav(t, a, tt, "first probes", func() bool { return len(run.pings) == 2 })

	a.closeTest()
	if a.test != nil {
		t.Fatal("closeTest left the panel open")
	}
	g.release(id, "mid")
	g.awaitReached(t, id, "end")
	if g.wasCancelled(id) {
		t.Fatal("closing the panel cancelled the running test")
	}
	// The callbacks of the hidden run still land on its progress.
	pumpNav(t, a, tt, "callbacks while hidden", func() bool { return len(run.pings) == 4 })

	a.openTests([]string{id})
	wantRestored(t, a, id, run, "run")
	if got := run.pings; len(got) != 4 || got[0] != 100 || got[3] != 103 {
		t.Errorf("pings %v", got)
	}
}

// A run that finishes while hidden is not lost: reopening shows its result, with no second run started.
func TestTestNavCompletionWhileHiddenRecoverable(t *testing.T) {
	const id = "hk-cn2-gia"
	a, g, tt := navApp(t)
	p := navStart(t, a, id)
	run := p.runs[id]
	g.awaitReached(t, id, "mid")

	a.closeTest()
	g.release(id, "mid")
	g.release(id, "end")
	pumpNav(t, a, tt, "run finishing while hidden", func() bool { return p.phase == "done" })
	if g.wasCancelled(id) {
		t.Fatal("closing the panel cancelled the running test")
	}
	if run.lat == nil || run.lat.Avg != 101.5 {
		t.Fatalf("the hidden run did not keep its result: %+v", run.lat)
	}

	a.openTests([]string{id})
	rp := wantRestored(t, a, id, run, "done")
	if rs := rp.results(id); rs.Lat == nil || rs.Lat.Avg != 101.5 {
		t.Errorf("restored result %+v", rs.Lat)
	}
	if rp.cancel != nil {
		t.Error("a finished run still holds a cancel func")
	}
	tt.Frame()
	if !tt.HasText("再测一次") {
		t.Errorf("done view not shown: %q", tt.Texts())
	}
	if n := len(g.Calls()); n != 1 {
		t.Errorf("reopening restarted the test: calls %v", g.Calls())
	}
}

// Another host's panel is its own thing; the first host's run does not leak into it, and is back on return.
func TestTestNavHostsStaySeparate(t *testing.T) {
	const a1, b1 = "hk-cn2-gia", "tokyo-web-01"
	a, g, tt := navApp(t)
	p := navStart(t, a, a1)
	runA := p.runs[a1]
	g.awaitReached(t, a1, "mid")
	pumpNav(t, a, tt, "A probes", func() bool { return len(runA.pings) == 2 })

	a.openTests([]string{b1})
	pb := a.test
	if pb == nil || pb.ids[0] != b1 || pb.focus != b1 {
		t.Fatalf("panel for the other host: %+v", pb)
	}
	if pb.phase != "setup" || len(pb.runs) != 0 || pb.runs[a1] != nil {
		t.Errorf("the other host shows A's state: phase %q runs %v", pb.phase, pb.runs)
	}
	if g.wasCancelled(a1) {
		t.Fatal("opening another host's panel cancelled A's test")
	}
	tt.Frame()
	if tt.HasText("测试中") && !tt.HasText("开始测试") {
		t.Errorf("host B's panel shows a running view: %q", tt.Texts())
	}

	// A goes on while B's panel is open; nothing of it lands in B.
	g.release(a1, "mid")
	g.awaitReached(t, a1, "end")
	pumpNav(t, a, tt, "A probes while B is open", func() bool { return len(runA.pings) == 4 })
	if len(pb.runs) != 0 || pb.cache[b1].Lat != nil {
		t.Errorf("A's progress leaked into B's panel: runs %v cache %+v", pb.runs, pb.cache[b1])
	}

	a.openTests([]string{a1})
	pa := wantRestored(t, a, a1, runA, "run")
	for _, v := range runA.pings {
		if v < 100 || v > 103 {
			t.Errorf("A's pings carry another host's values: %v", runA.pings)
		}
	}
	if pa.ids[0] != a1 || pa.focus != a1 {
		t.Errorf("panel %v focus %q", pa.ids, pa.focus)
	}
	g.release(a1, "end")
	pumpNav(t, a, tt, "A done", func() bool { return pa.phase == "done" })
	if rs := pa.results(a1); rs.Lat == nil || rs.Lat.Avg != 101.5 {
		t.Errorf("A's result %+v", rs.Lat)
	}

	// B, opened again, still has nothing of A's.
	a.openTests([]string{b1})
	if a.test.phase != "setup" || a.test.results(b1).Lat != nil {
		t.Errorf("B got A's result: phase %q lat %+v", a.test.phase, a.test.results(b1).Lat)
	}
}

// Two hosts running at the same time keep their own progress (one run is parked while the other is shown).
func TestTestNavTwoRunsKeepOwnProgress(t *testing.T) {
	const a1, b1 = "hk-cn2-gia", "tokyo-web-01"
	a, g, tt := navApp(t)
	pa := navStart(t, a, a1)
	runA := pa.runs[a1]
	g.awaitReached(t, a1, "mid")
	pumpNav(t, a, tt, "A probes", func() bool { return len(runA.pings) == 2 })

	pb := navStart(t, a, b1)
	runB := pb.runs[b1]
	g.awaitReached(t, b1, "mid")
	pumpNav(t, a, tt, "B probes", func() bool { return len(runB.pings) == 2 })
	if g.wasCancelled(a1) {
		t.Fatal("starting B cancelled A's test")
	}
	g.release(a1, "mid")
	g.release(b1, "mid")
	g.awaitReached(t, a1, "end")
	g.awaitReached(t, b1, "end")
	pumpNav(t, a, tt, "both advance", func() bool { return len(runA.pings) == 4 && len(runB.pings) == 4 })

	a.openTests([]string{a1})
	wantRestored(t, a, a1, runA, "run")
	for _, v := range runA.pings {
		if v >= 200 {
			t.Errorf("A's progress holds B's probes: %v", runA.pings)
		}
	}
	a.openTests([]string{b1})
	wantRestored(t, a, b1, runB, "run")
	for _, v := range runB.pings {
		if v < 200 || v >= 300 {
			t.Errorf("B's progress holds A's probes: %v", runB.pings)
		}
	}
}

// A batch (several targets, run one after the other) can be left and reopened with the same ids.
func TestTestNavBatchReopenRestores(t *testing.T) {
	ids := []string{"hk-cn2-gia", "tokyo-web-01", "fra-db-01"}
	a, g, tt := navApp(t)
	p := navStart(t, a, ids...)
	runs := map[string]*serverRun{}
	for _, id := range ids {
		runs[id] = p.runs[id]
	}
	g.awaitReached(t, ids[0], "mid")
	pumpNav(t, a, tt, "first host probes", func() bool { return len(runs[ids[0]].pings) == 2 })

	a.openBilling() // away while the first host runs and the others are queued
	if g.wasCancelled(ids[0]) {
		t.Fatal("leaving cancelled the batch")
	}
	g.release(ids[0], "mid")
	g.release(ids[0], "end")
	g.awaitReached(t, ids[1], "mid") // the queue moves on while hidden
	pumpNav(t, a, tt, "second host starts", func() bool { return runs[ids[0]].stage == "done" && len(runs[ids[1]].pings) == 2 })

	a.openTests(ids)
	pp := a.test
	if pp == nil || pp.phase != "run" {
		t.Fatalf("reopened batch: %+v", pp)
	}
	for _, id := range ids {
		if pp.runs[id] != runs[id] {
			t.Errorf("run of %s is not the same progress object", id)
		}
	}
	if runs[ids[2]].stage != "queued" {
		t.Errorf("third host stage %q", runs[ids[2]].stage)
	}

	// Finish everything while hidden again, then reopen to the done summary.
	a.closeTest()
	g.release(ids[1], "mid")
	g.release(ids[1], "end")
	g.release(ids[2], "mid")
	g.release(ids[2], "end")
	pumpNav(t, a, tt, "batch done while hidden", func() bool { return p.phase == "done" })
	a.openTests(ids)
	pd := a.test
	if pd == nil || pd.phase != "done" {
		t.Fatalf("batch not restored as done: %+v", pd)
	}
	for _, id := range ids {
		if pd.runs[id] != runs[id] || pd.results(id).Lat == nil {
			t.Errorf("result of %s lost", id)
		}
	}
	var order []string
	for _, c := range g.Calls() {
		order = append(order, strings.TrimPrefix(c, "latency:"))
	}
	if strings.Join(order, ",") != strings.Join(ids, ",") {
		t.Errorf("each host must run once, in order: %v", order)
	}
}

// A hidden run is still a live session: switching to 查看 mode must count it (the confirm dialog says how many
// things close) and cancel it, though no panel is showing it.
func TestTestNavViewModeCancelsHiddenRun(t *testing.T) {
	const id = "hk-cn2-gia"
	a, g, tt := navApp(t)
	before := a.liveSessions()
	p := navStart(t, a, id)
	run := p.runs[id]
	g.awaitReached(t, id, "mid")
	if got := a.liveSessions(); got != before+1 {
		t.Fatalf("visible running test: liveSessions %d, want %d", got, before+1)
	}

	a.closeTest() // hidden, still running
	if g.wasCancelled(id) {
		t.Fatal("hiding the panel cancelled the test")
	}
	if got := a.liveSessions(); got != before+1 {
		t.Errorf("a hidden running test is not counted: liveSessions %d, want %d", got, before+1)
	}
	a.toggleMode()
	if a.modeAsk == nil || a.modeAsk.kind != "close" || a.viewOnly() {
		t.Errorf("switching to 查看 with a hidden run must ask first: ask %+v view %v", a.modeAsk, a.viewOnly())
	}

	a.enterView() // what the dialog's 关闭并切换 does
	deadline := time.Now().Add(3 * time.Second)
	for !g.wasCancelled(id) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !g.wasCancelled(id) {
		t.Fatal("switching to 查看 mode left the hidden test running")
	}
	pumpNav(t, a, tt, "hidden run stops", func() bool { return run.stage == "cancelled" })
	if got := a.liveSessions(); got != before {
		t.Errorf("after the switch liveSessions %d, want %d", got, before)
	}
	a.enterManage()
	a.openTests([]string{id})
	if a.test != nil && a.test.phase == "run" {
		t.Error("a cancelled hidden run came back as running")
	}
}

func TestTestNavCompletedPanelRefreshesResults(t *testing.T) {
	const id = "hk-cn2-gia"
	a, g, tt := navApp(t)
	p := navStart(t, a, id)
	g.releaseAll()
	pumpNav(t, a, tt, "initial run completed", func() bool { return p.phase == "done" })
	a.closeTest()
	// A card, assistant or another batch subsequently stores a newer result.
	latest := latencyRes{Sent: 4, Recv: 4, Avg: 42, At: time.Now().Add(time.Minute)}
	g.put(id, testRecord{Kind: kindLatency, At: latest.At, Lat: &latest})
	a.openTests([]string{id})
	if got := a.test.results(id).Lat; got == nil || got.Avg != latest.Avg {
		t.Fatalf("reopened panel shows stale results: %+v", got)
	}
}

func TestTestNavOverlappingTargetsRestoreRunningBatch(t *testing.T) {
	const id = "hk-cn2-gia"
	a, g, tt := navApp(t)
	p := navStart(t, a, id, "tokyo-web-01")
	g.awaitReached(t, id, "mid")
	pumpNav(t, a, tt, "initial probes", func() bool { return len(p.runs[id].pings) == 2 })
	a.closeTest()
	a.openTests([]string{id})
	if a.test != p {
		t.Fatal("opening a member of a running batch did not restore that batch")
	}
	// Another selection containing an already-running host cannot open a second competing test.
	a.openTests([]string{id, "fra-db-01"})
	if a.test != p {
		t.Fatal("an overlapping selection opened a competing panel")
	}
	a.startTests(p)
	if len(g.Calls()) != 1 {
		t.Fatalf("an already-running test was restarted: %v", g.Calls())
	}
}
