package core

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func pingAnswer(sent, recv int, avg float64) string {
	loss := (sent - recv) * 100 / sent
	rtt := ""
	if recv > 0 {
		rtt = fmt.Sprintf("\\nrtt min/avg/max/mdev = %.1f/%.1f/%.1f/1.0 ms", avg-5, avg, avg+5)
	}
	return fmt.Sprintf(`__VPSM__{"v":1,"kind":"ping","tool":"ping","target":"t","raw":"%d packets transmitted, %d received, %d%% packet loss, time 1ms%s"}`, sent, recv, loss, rtt)
}

// callLog collects what the fake runner was asked; the pings of a sample run at once, so it is locked.
type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(s string) { l.mu.Lock(); l.calls = append(l.calls, s); l.mu.Unlock() }
func (l *callLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.calls...)
}

// carrierRunner answers the ping script with ping and says "no route tool" to the route script.
func carrierRunner(ping string, log *callLog) func(string) remote.Runner {
	return func(string) remote.Runner {
		return func(_ context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
			isPing := strings.Contains(string(sc.Stdin), `"kind":"ping"`) || strings.Contains(sc.Command, "kind\":\"ping")
			log.add(map[bool]string{true: "ping", false: "route"}[isPing] + " " + sc.Command)
			if isPing {
				return []byte(ping), 0, nil
			}
			return []byte(`__VPSM__{"v":1,"kind":"route","tool":"none","target":"t","raw":""}`), 0, nil
		}
	}
}

func carrierHost(t *testing.T, osFamily string) (*Core, *store.Store) {
	t.Helper()
	c, st := newCore(t)
	if err := st.SaveServer(context.Background(), store.Server{ID: "a", Alias: "a", Host: "h", Username: "u", AuthType: "agent", OSFamily: osFamily}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.LatencySampler = func(context.Context, string, int) nettest.Latency {
		return nettest.Latency{Sent: 10, Recv: 10, Avg: 42}
	}
	return c, st
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A sample is a burst of ten pings to each carrier, stored as one point per carrier.
func TestCarrierTestStoresASampleOfEachCarrier(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t, "linux")
	var log callLog
	c.TestRunner = carrierRunner(pingAnswer(10, 10, 166), &log)
	run, err := c.CarrierTest(ctx, "a", false, true)
	if err != nil || run.Pings != 3 || run.Routes != 0 || len(run.Errors) != 0 {
		t.Fatalf("run = %+v, %v", run, err)
	}
	calls := log.all()
	if len(calls) != 3 {
		t.Errorf("one burst per carrier and no route trace: %v", calls)
	}
	for _, cl := range calls {
		if !strings.Contains(cl, "'10'") {
			t.Errorf("a sample sends ten pings: %s", cl)
		}
	}
	rows, _ := st.CarrierSamples(ctx, "a", 10)
	if len(rows) != 3 {
		t.Fatalf("stored %d samples, want one per carrier", len(rows))
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if r.AvgMS != 166 || r.Sent != 10 || r.Recv != 10 || r.Target == "" {
			t.Fatalf("stored %+v", r)
		}
		seen[r.Carrier] = true
	}
	if !seen["ct"] || !seen["cu"] || !seen["cm"] {
		t.Errorf("a sample for each carrier: %v", seen)
	}
}

// A Windows host cannot space pings 0.25 s apart, so it sends three; a Linux host ten.
func TestPingCountByFamily(t *testing.T) {
	if pingCount(remote.Windows) != 3 || pingCount(remote.Linux) != 10 {
		t.Errorf("windows %d, linux %d", pingCount(remote.Windows), pingCount(remote.Linux))
	}
}

// A Windows host's sample is stored with the three pings it sent.
func TestWindowsHostsSampleStoresThreePings(t *testing.T) {
	c, st := carrierHost(t, "windows")
	c.TestRunner = func(string) remote.Runner {
		return func(context.Context, remote.Script, func([]byte)) ([]byte, int, error) {
			return []byte(pingAnswer(3, 3, 80)), 0, nil
		}
	}
	if run, err := c.CarrierTest(context.Background(), "a", false, true); err != nil || run.Pings != 3 {
		t.Fatalf("run = %+v, %v", run, err)
	}
	rows, _ := st.CarrierSamples(context.Background(), "a", 10)
	if len(rows) != 3 || rows[0].Sent != 3 || rows[0].AvgMS != 80 {
		t.Errorf("stored %+v", rows)
	}
}

// Losses are counted over the burst: three of ten lost is 30%, and a carrier that does not answer at all is a sample
// too (all lost, no reply time).
func TestCarrierSamplesKeepTheLoss(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t, "linux")
	var log callLog
	c.TestRunner = carrierRunner(pingAnswer(10, 7, 166), &log)
	if _, err := c.CarrierTest(ctx, "a", false, true); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.CarrierSamples(ctx, "a", 10)
	for _, r := range rows {
		if r.Sent != 10 || r.Recv != 7 || r.LossPct() < 29.9 || r.LossPct() > 30.1 {
			t.Errorf("seven of ten answered: %+v", r)
		}
	}
	c2, st2 := carrierHost(t, "linux")
	c2.TestRunner = carrierRunner(pingAnswer(10, 0, 0), &log)
	if run, err := c2.CarrierTest(ctx, "a", false, true); err != nil || run.Pings != 3 {
		t.Fatalf("run = %+v, %v", run, err)
	}
	rows, _ = st2.CarrierSamples(ctx, "a", 10)
	for _, r := range rows {
		if r.Recv != 0 || r.AvgMS != 0 || r.LossPct() != 100 {
			t.Errorf("all lost: %+v", r)
		}
	}
}

func TestCarrierTestRouteAndPing(t *testing.T) {
	c, _ := carrierHost(t, "linux")
	var log callLog
	c.TestRunner = carrierRunner(pingAnswer(10, 10, 166), &log)
	run, err := c.CarrierTest(context.Background(), "a", true, true)
	if calls := log.all(); err != nil || run.Pings != 3 || len(calls) != 6 {
		t.Fatalf("run = %+v, %v, calls %d", run, err, len(calls))
	}
	if run.Routes != 0 || len(run.Errors) != 0 {
		t.Errorf("a host without a route tool is not an error, and stores nothing: %+v", run)
	}
}

func TestCarrierTestReportsFailures(t *testing.T) {
	c, _ := carrierHost(t, "linux")
	var log callLog
	c.TestRunner = carrierRunner(`__VPSM__{"v":1,"kind":"ping","tool":"none","target":"t","raw":""}`, &log)
	run, err := c.CarrierTest(context.Background(), "a", false, true)
	if calls := log.all(); err != nil || run.Pings != 0 || len(run.Errors) != 3 || len(calls) != 3 {
		t.Errorf("each carrier fails on its own, the others still run: %+v %v calls %d", run, err, len(calls))
	}
	if _, err := c.CarrierTest(context.Background(), "nope", false, true); err == nil {
		t.Error("an unknown server is an error")
	}
}

// At every monitor update the carriers are pinged, while the switch is on; never while it is off, and not twice within
// sampleMinGap.
func TestCarrierSampleFollowsTheMonitor(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t, "linux")
	var log callLog
	c.TestRunner = carrierRunner(pingAnswer(10, 10, 166), &log)
	c.carrierSample("a")
	time.Sleep(200 * time.Millisecond)
	if n := len(log.all()); n != 0 {
		t.Fatalf("the switch is off: %d calls", n)
	}
	_ = st.SetSetting(ctx, nettest.KeyCardNet, "true")
	c.carrierSample("a")
	c.carrierSample("a") // the monitor reports twice: one sample
	waitFor(t, "the samples", func() bool { rows, _ := st.CarrierSamples(ctx, "a", 10); return len(rows) == 3 })
	c.carrierSample("a") // just sampled: skipped
	time.Sleep(300 * time.Millisecond)
	if rows, _ := st.CarrierSamples(ctx, "a", 10); len(rows) != 3 {
		t.Errorf("a second sample within %v: %d rows", sampleMinGap, len(rows))
	}
}

func TestSamplesAreOnePerHostAndSpacedOut(t *testing.T) {
	var s carrierState
	now := time.Now()
	if !s.beginSample("a", now) || s.beginSample("a", now.Add(time.Second)) {
		t.Fatal("a second sample of the same host must wait for the first")
	}
	if !s.beginSample("b", now) {
		t.Fatal("another host is not held up")
	}
	s.endSample("a")
	if s.beginSample("a", now.Add(time.Second)) {
		t.Error("a sample right after the last one is skipped")
	}
	if !s.beginSample("a", now.Add(sampleMinGap+time.Second)) {
		t.Error("a sample can start again once the gap has passed")
	}
}

func TestRouteDue(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t, "linux")
	now := time.Now()
	every := 24 * time.Hour
	if !c.routeDue(ctx, "a", now, every) {
		t.Error("never traced: due")
	}
	if _, err := st.AddTestResult(ctx, "a", nettest.KindRoute, now.Add(-time.Hour).Unix(), []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if c.routeDue(ctx, "a", now, every) {
		t.Error("traced an hour ago: not due")
	}
	if !c.routeDue(ctx, "a", now.Add(25*time.Hour), every) {
		t.Error("a day later: due again")
	}
	c.carrier.markTried("a", now.Add(24*time.Hour))
	if c.routeDue(ctx, "a", now.Add(25*time.Hour), every) {
		t.Error("a host just tried (even if it failed) waits for the interval")
	}
}

func TestCarrierPassesDoNotOverlap(t *testing.T) {
	var s carrierState
	if !s.begin() || s.begin() {
		t.Fatal("a second pass must not start while one runs")
	}
	s.end()
	if !s.begin() {
		t.Error("a pass can start again after the last one ended")
	}
}

func TestPruneIsDueOncePerHour(t *testing.T) {
	var s carrierState
	now := time.Now()
	if !s.pruneDue(now) || s.pruneDue(now.Add(10*time.Minute)) || !s.pruneDue(now.Add(61*time.Minute)) {
		t.Error("the old samples are deleted about once an hour")
	}
}

func TestCarrierSettings(t *testing.T) {
	ctx := context.Background()
	_, st := carrierHost(t, "linux")
	if nettest.CarrierEnabled(ctx, st) {
		t.Error("off by default: it logs in to the hosts and installs a tool")
	}
	if r := nettest.CarrierRouteEvery(ctx, st); r != 24*time.Hour {
		t.Errorf("default: %v", r)
	}
	_ = st.SetSetting(ctx, nettest.KeyCardNet, "true")
	_ = st.SetSetting(ctx, nettest.KeyCardNetRouteHours, "6")
	if !nettest.CarrierEnabled(ctx, st) {
		t.Error("switched on")
	}
	if r := nettest.CarrierRouteEvery(ctx, st); r != 6*time.Hour {
		t.Errorf("6 hours: %v", r)
	}
	_ = st.SetSetting(ctx, nettest.KeyCardNetRouteHours, "9999")
	if r := nettest.CarrierRouteEvery(ctx, st); r != 24*time.Hour {
		t.Errorf("out of range: %v", r)
	}
}

// With the switch on (the user agreed) the route trace may install nexttrace for the host's user; with it off, as when
// the assistant runs the action, nothing is installed.
func TestCarrierRouteInstallsOnlyWhileTheSwitchIsOn(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t, "linux")
	var log callLog
	c.TestRunner = carrierRunner(pingAnswer(10, 10, 166), &log)
	if _, err := c.CarrierTest(ctx, "a", true, false); err != nil {
		t.Fatal(err)
	}
	for _, cl := range log.all() {
		if !strings.HasSuffix(cl, "'0'") {
			t.Errorf("switch off: %s", cl)
		}
	}
	log = callLog{}
	_ = st.SetSetting(ctx, nettest.KeyCardNet, "true")
	if _, err := c.CarrierTest(ctx, "a", true, false); err != nil {
		t.Fatal(err)
	}
	calls := log.all()
	if len(calls) != 3 {
		t.Fatalf("calls %v", calls)
	}
	for _, cl := range calls {
		if !strings.HasSuffix(cl, "'2'") {
			t.Errorf("switch on: the route script is told to keep the tool: %s", cl)
		}
	}
}

// A sample also takes the connects from this machine to the host: one point per sample, from the app's own latency test.
func TestCarrierTestTakesALocalSample(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t, "linux")
	var log callLog
	c.TestRunner = carrierRunner(pingAnswer(10, 10, 166), &log)
	c.LatencySampler = func(context.Context, string, int) nettest.Latency {
		return nettest.Latency{Sent: 10, Recv: 9, Avg: 38.5}
	}
	run, err := c.CarrierTest(ctx, "a", false, true)
	if err != nil || run.Pings != 3 || run.Local != 1 || len(run.Errors) != 0 {
		t.Fatalf("run = %+v, %v", run, err)
	}
	rows, _ := st.LatencySamples(ctx, "a", 10)
	if len(rows) != 1 || rows[0].Sent != 10 || rows[0].Recv != 9 || rows[0].AvgMS != 38.5 {
		t.Errorf("the local sample: %+v", rows)
	}
}

// Through a jump host or a proxy a connect from here measures nothing: no local sample, and it is not a failure.
func TestNoLocalSampleThroughAJumpHost(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t, "linux")
	if err := st.SaveServer(ctx, store.Server{ID: "b", Alias: "b", Host: "h", Username: "u", AuthType: "agent", JumpID: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	var log callLog
	c.TestRunner = carrierRunner(pingAnswer(10, 10, 166), &log)
	run, err := c.CarrierTest(ctx, "b", false, true)
	if err != nil || run.Pings != 3 || run.Local != 0 || len(run.Errors) != 0 {
		t.Fatalf("run = %+v, %v", run, err)
	}
	if rows, _ := st.LatencySamples(ctx, "b", 10); len(rows) != 0 {
		t.Errorf("a local sample was stored: %+v", rows)
	}
}

// A target that never answers is taken to drop pings, not to lose them: the carrier's next target is used, and the first
// is tried again once its silent samples are older than the window.
func TestSilentTargetIsReplacedByTheNextOne(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t, "linux")
	all := nettest.RouteTargets(ctx, st)
	var ct []nettest.RouteTarget
	for _, x := range all {
		if x.Carrier == "ct" {
			ct = append(ct, x)
		}
	}
	if len(ct) < 2 {
		t.Fatalf("the shipped list has two targets for each carrier: %+v", ct)
	}
	pingedHosts := func(id string) string {
		var log callLog
		c.TestRunner = carrierRunner(pingAnswer(10, 10, 166), &log)
		if _, err := c.CarrierTest(ctx, id, false, true); err != nil {
			t.Fatal(err)
		}
		return strings.Join(log.all(), "\n")
	}
	if out := pingedHosts("a"); !strings.Contains(out, "'"+ct[0].Host+"'") || strings.Contains(out, "'"+ct[1].Host+"'") {
		t.Fatalf("the first target of the carrier is the one pinged: %s", out)
	}
	// another host whose first telecom target has not answered in its last five samples, all within the hour
	if err := st.SaveServer(ctx, store.Server{ID: "b", Alias: "b", Host: "h", Username: "u", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < silentSamples; i++ {
		if err := st.AddCarrierSample(ctx, store.CarrierSample{ServerID: "b", Carrier: "ct", TS: time.Now().Add(-time.Duration(i+1) * time.Minute).Unix(), Target: ct[0].Name, Sent: 10, Recv: 0}); err != nil {
			t.Fatal(err)
		}
	}
	if out := pingedHosts("b"); strings.Contains(out, "'"+ct[0].Host+"'") || !strings.Contains(out, "'"+ct[1].Host+"'") {
		t.Errorf("the silent target is replaced by the next one: %s", out)
	}
	// older than the window: the first target is tried again
	silent := c.silentTargets(ctx, "b", time.Now().Add(silentWindow+time.Hour))
	if silent[ct[0].Name] {
		t.Error("after the window the first target is no longer taken to be silent")
	}
	// one answer among the five is not silence
	if err := st.AddCarrierSample(ctx, store.CarrierSample{ServerID: "b", Carrier: "ct", TS: time.Now().Add(time.Second).Unix(), Target: ct[0].Name, Sent: 10, Recv: 6}); err != nil {
		t.Fatal(err)
	}
	if c.silentTargets(ctx, "b", time.Now())[ct[0].Name] {
		t.Error("a target that answered lately is not silent")
	}
}

// End to end with real connects: a listener on the host's port gives a sample of ten answers.
func TestLocalSampleWithRealConnects(t *testing.T) {
	ctx := context.Background()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			cn, err := ln.Accept()
			if err != nil {
				return
			}
			cn.Close()
		}
	}()
	c, st := newCore(t)
	port := ln.Addr().(*net.TCPAddr).Port
	if err := st.SaveServer(ctx, store.Server{ID: "a", Alias: "a", Host: "127.0.0.1", Port: port, Username: "u", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.takeLatencySample(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.LatencySamples(ctx, "a", 5)
	if len(rows) != 1 || rows[0].Sent != nettest.SampleProbes || rows[0].Recv != nettest.SampleProbes || rows[0].AvgMS <= 0 {
		t.Errorf("a sample of ten connects, all answered: %+v", rows)
	}
}
