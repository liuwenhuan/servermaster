package core

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The tests behind the three-carrier strips of the host cards: at every monitor sample a burst of pings from the server
// to the first route target of each carrier (the same beat as the CPU and the memory), and a return-route trace every
// day (nettest.CarrierRouteEvery).

// samplePings is how many echo requests one sample sends to each carrier, 0.25 s apart (so ten take about 2.5 s). A
// Windows host cannot space them: its ping sends one a second, so it sends windowsSamplePings.
const (
	samplePings        = 10
	windowsSamplePings = 3
)

// sampleMinGap is the least time between two samples of a host: the monitor reports more often than it polls.
const sampleMinGap = 3 * time.Second

// samplePruneEvery is how often the old samples are deleted.
const samplePruneEvery = time.Hour

// carrierParallel is how many hosts get their daily route trace at the same time.
const carrierParallel = 2

// A target that did not answer even once in this many samples within silentWindow is taken to drop pings, not to lose
// them: the next target of its carrier is used instead, and the first is tried again after the window.
const (
	silentSamples = 5
	silentWindow  = time.Hour
)

// CarrierRun is what one CarrierTest did.
type CarrierRun struct {
	Pings  int      // carriers whose ping sample was stored
	Local  int      // 1 when the sample from this machine to the host was stored
	Routes int      // route traces that were stored
	Errors []string // one line per test that failed
}

// ErrNoDirectLatency is what a latency sample says of a host reached through a jump host or a proxy: connecting from
// this machine to its port would not measure the way there.
var ErrNoDirectLatency = errors.New("the host is reached through a jump host or proxy, so its latency from here is not measured")

// takeLatencySample sends the connects of one sample from this machine to the host's SSH port and stores what came back
// (a host nothing answers is a sample too: all lost, no reply time, which is what the strip shows).
func (c *Core) takeLatencySample(ctx context.Context, serverID string) error {
	s, ok := c.Server(serverID)
	if !ok {
		return fmt.Errorf("server %s is not configured", serverID)
	}
	if s.JumpID != "" || s.ProxyID != "" {
		return ErrNoDirectLatency
	}
	at := time.Now()
	var l nettest.Latency
	if c.LatencySampler != nil {
		l = c.LatencySampler(ctx, s.Host, max(s.Port, 1))
	} else {
		l = nettest.SampleLatency(ctx, s.Host, max(s.Port, 1), nettest.SampleProbes)
	}
	if ctx.Err() != nil {
		return nettest.ErrCancelled
	}
	return c.Store.AddLatencySample(ctx, store.LatencySample{ServerID: serverID, TS: at.Unix(), Sent: l.Sent, Recv: l.Recv, AvgMS: l.Avg})
}

// pingTargets picks the target of each carrier for this sample: the first of its targets that is not silent.
func (c *Core) pingTargets(ctx context.Context, serverID string, all []nettest.RouteTarget) []nettest.RouteTarget {
	silent := c.silentTargets(ctx, serverID, time.Now())
	var out []nettest.RouteTarget
	for _, car := range []string{"ct", "cu", "cm"} {
		var first, pick *nettest.RouteTarget
		for i := range all {
			t := &all[i]
			if t.Carrier != car {
				continue
			}
			if first == nil {
				first = t
			}
			if !silent[t.Name] {
				pick = t
				break
			}
		}
		if pick == nil {
			pick = first // all of them are silent: keep trying the first
		}
		if pick != nil {
			out = append(out, *pick)
		}
	}
	return out
}

// silentTargets are the targets that did not answer once in their last silentSamples samples, all within silentWindow.
func (c *Core) silentTargets(ctx context.Context, serverID string, now time.Time) map[string]bool {
	rows, err := c.Store.CarrierSamples(ctx, serverID, 3*silentSamples)
	if err != nil {
		return nil
	}
	count, lost := map[string]int{}, map[string]int{}
	for _, r := range rows { // newest first within a carrier
		if now.Sub(time.Unix(r.TS, 0)) > silentWindow || count[r.Target] >= silentSamples {
			continue
		}
		count[r.Target]++
		if r.Recv == 0 {
			lost[r.Target]++
		}
	}
	out := map[string]bool{}
	for name, n := range count {
		if n >= silentSamples && lost[name] == n {
			out[name] = true
		}
	}
	return out
}

func (c *Core) testRunner(serverID string) remote.Runner {
	if c.TestRunner != nil {
		return c.TestRunner(serverID)
	}
	return c.Runner(serverID)
}

// pingCount is how many echo requests a sample sends from a host of the family.
func pingCount(fam remote.Family) int {
	if fam == remote.Windows {
		return windowsSamplePings
	}
	return samplePings
}

// pingCarriers sends the pings of one sample, to all carriers at once, and stores what came back. A carrier that did
// not answer at all is stored too (no reply time, all lost): that is what the strip shows.
func (c *Core) pingCarriers(ctx context.Context, serverID string, run remote.Runner, fam remote.Family, targets []nettest.RouteTarget) (stored int, errs []string) {
	now := time.Now().Unix()
	type result struct {
		s   store.CarrierSample
		err error
	}
	out := make([]result, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := nettest.RunPing(ctx, run, fam, t.Host, pingCount(fam))
			out[i] = result{store.CarrierSample{ServerID: serverID, Carrier: t.Carrier, TS: now, Target: t.Name, Sent: p.Sent, Recv: p.Recv, AvgMS: p.Avg}, err}
		}()
	}
	wg.Wait()
	for i, r := range out {
		if r.err != nil {
			errs = append(errs, fmt.Sprintf("%s ping: %v", targets[i].Name, r.err))
			continue
		}
		if err := c.Store.AddCarrierSample(ctx, r.s); err != nil {
			errs = append(errs, fmt.Sprintf("%s ping: %v", targets[i].Name, err))
			continue
		}
		stored++
	}
	return stored, errs
}

// CarrierTest runs one ping sample and/or the route traces from a server to the target of each carrier now. While the
// three-carrier switch is on (the user agreed to it) a server without nexttrace gets it installed for its user; when it
// is off (a call of the assistant) nothing is installed. A failing test does not stop the others; the run says what failed.
func (c *Core) CarrierTest(ctx context.Context, serverID string, route, ping bool) (CarrierRun, error) {
	if _, ok := c.Server(serverID); !ok {
		return CarrierRun{}, fmt.Errorf("server %s is not configured", serverID)
	}
	all := nettest.RouteTargets(ctx, c.Store)
	targets := c.pingTargets(ctx, serverID, all)
	if len(targets) == 0 {
		return CarrierRun{}, errors.New("no route target is configured")
	}
	run, fam := c.testRunner(serverID), c.Family(serverID)
	var out CarrierRun
	if ping {
		var errs []string
		out.Pings, errs = c.pingAndLocal(ctx, serverID, run, fam, targets, &out)
		out.Errors = append(out.Errors, errs...)
		if ctx.Err() != nil {
			return out, nettest.ErrCancelled
		}
	}
	if !route {
		return out, nil
	}
	targets = nettest.CarrierTargets(all)
	install := nettest.CarrierEnabled(ctx, c.Store)
	for _, t := range targets {
		var r nettest.RouteResult
		var err error
		if install {
			r, err = c.Tests.RouteInstalling(ctx, serverID, run, fam, t.Name, t.Host)
		} else {
			r, err = c.Tests.Route(ctx, serverID, run, fam, t.Name, t.Host, false)
		}
		if err != nil {
			if errors.Is(err, nettest.ErrCancelled) {
				return out, err
			}
			out.Errors = append(out.Errors, fmt.Sprintf("%s route: %v", t.Name, err))
		} else if r.Tool != "none" {
			out.Routes++
		}
	}
	return out, nil
}

// pingAndLocal takes both samples at once: the pings from the host to the carriers and the connects from this machine to
// the host. A host reached through a jump host or proxy has no local sample, which is not a failure.
func (c *Core) pingAndLocal(ctx context.Context, serverID string, run remote.Runner, fam remote.Family, targets []nettest.RouteTarget, out *CarrierRun) (int, []string) {
	var local error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		local = c.takeLatencySample(ctx, serverID)
	}()
	stored, errs := c.pingCarriers(ctx, serverID, run, fam, targets)
	wg.Wait()
	switch {
	case local == nil:
		out.Local = 1
	case !errors.Is(local, ErrNoDirectLatency) && !errors.Is(local, nettest.ErrCancelled):
		errs = append(errs, "local latency: "+local.Error())
	}
	return stored, errs
}

// carrierState keeps track of what is running, so a slow host is not tested twice at once, and of when a host's route
// was last tried, so one whose trace fails is not retried every minute.
type carrierState struct {
	mu       sync.Mutex
	tried    map[string]time.Time
	sampling map[string]bool
	last     map[string]time.Time
	running  bool
	pruned   time.Time
}

func (s *carrierState) lastTry(id string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tried[id]
}

func (s *carrierState) markTried(id string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tried == nil {
		s.tried = map[string]time.Time{}
	}
	s.tried[id] = at
}

// begin and end keep two route passes from overlapping: a pass over many hosts can take longer than the minute
// between them.
func (s *carrierState) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return false
	}
	s.running = true
	return true
}

func (s *carrierState) end() {
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
}

// beginSample and endSample keep one ping sample of a host at a time, and at least sampleMinGap apart: when the pings of
// the last sample have not come back (a carrier that does not answer takes a few seconds), or it just ended, the next
// is skipped, not queued.
func (s *carrierState) beginSample(id string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sampling[id] || now.Sub(s.last[id]) < sampleMinGap {
		return false
	}
	if s.sampling == nil {
		s.sampling, s.last = map[string]bool{}, map[string]time.Time{}
	}
	s.sampling[id], s.last[id] = true, now
	return true
}

func (s *carrierState) endSample(id string) {
	s.mu.Lock()
	delete(s.sampling, id)
	s.mu.Unlock()
}

// pruneDue says whether the old samples are due to be deleted, and counts it as done.
func (s *carrierState) pruneDue(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Sub(s.pruned) < samplePruneEvery {
		return false
	}
	s.pruned = now
	return true
}

// carrierSample is called at every monitor update of a host: while the three-carrier switch is on it pings the carriers
// in the background and stores the result. It never blocks the monitor.
func (c *Core) carrierSample(id string) {
	if c.Store == nil {
		return
	}
	ctx := context.Background()
	if !nettest.CarrierEnabled(ctx, c.Store) || !c.carrier.beginSample(id, time.Now()) {
		return
	}
	go func() {
		defer c.carrier.endSample(id)
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var out CarrierRun
		var errs []string
		if targets := c.pingTargets(ctx, id, nettest.RouteTargets(ctx, c.Store)); len(targets) > 0 {
			_, errs = c.pingAndLocal(ctx, id, c.testRunner(id), c.Family(id), targets, &out)
		} else if err := c.takeLatencySample(ctx, id); err != nil && !errors.Is(err, ErrNoDirectLatency) {
			errs = append(errs, err.Error())
		}
		if len(errs) > 0 && ctx.Err() == nil {
			log.Printf("carrier samples of %s: %s", id, errs[0])
		}
		if c.carrier.pruneDue(time.Now()) {
			now := time.Now()
			if err := c.Store.PruneCarrierSamples(ctx, now); err != nil {
				log.Printf("prune carrier samples: %v", err)
			}
			if err := c.Store.PruneLatencySamples(ctx, now); err != nil {
				log.Printf("prune latency samples: %v", err)
			}
		}
	}()
}

// routeDue says whether a host's return route is due: its last stored trace, or its last attempt, is older than every.
func (c *Core) routeDue(ctx context.Context, id string, now time.Time, every time.Duration) bool {
	last := c.carrier.lastTry(id)
	if rs, err := c.Store.TestResults(ctx, id, nettest.KindRoute, 1); err == nil && len(rs) > 0 {
		if t := time.Unix(rs[0].TS, 0); t.After(last) {
			last = t
		}
	}
	return last.IsZero() || now.Sub(last) >= every
}

// carrierPass starts the route traces that are due, for the hosts the monitor sees up; it is called every minute.
func (c *Core) carrierPass(ctx context.Context) {
	if !nettest.CarrierEnabled(ctx, c.Store) || !c.carrier.begin() {
		return
	}
	defer c.carrier.end()
	every := nettest.CarrierRouteEvery(ctx, c.Store)
	c.mu.RLock()
	ids := make([]string, 0, len(c.servers))
	for id := range c.servers {
		ids = append(ids, id)
	}
	c.mu.RUnlock()
	sort.Strings(ids)
	sem := make(chan struct{}, carrierParallel)
	var wg sync.WaitGroup
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		if sn, ok := c.Monitor.Snapshot(id); !ok || (sn.Status != monitor.OK && sn.Status != monitor.Warn) {
			continue
		}
		now := time.Now()
		if !c.routeDue(ctx, id, now, every) {
			continue
		}
		c.carrier.markTried(id, now)
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if _, err := c.CarrierTest(ctx, id, true, false); err != nil && ctx.Err() == nil {
				log.Printf("carrier route of %s: %v", id, err)
			}
		}()
	}
	wg.Wait()
}
