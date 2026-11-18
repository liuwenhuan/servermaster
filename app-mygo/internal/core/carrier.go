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
)

// The tests behind the three-carrier table of the host cards: from the server to the first route target of each
// carrier, a ping (reply time and loss) every hour and a return-route trace every day (nettest.CarrierIntervals).

// carrierParallel is how many hosts are tested at the same time.
const carrierParallel = 2

// CarrierRun is what one CarrierTest did.
type CarrierRun struct {
	Pings  int      // pings that were stored
	Routes int      // route traces that were stored
	Errors []string // one line per test that failed
}

func (c *Core) testRunner(serverID string) remote.Runner {
	if c.TestRunner != nil {
		return c.TestRunner(serverID)
	}
	return c.Runner(serverID)
}

// CarrierTest runs the pings and/or the route traces from a server to the target of each carrier now. While the
// three-carrier switch is on (the user agreed to it) a server without nexttrace gets it installed for its user; when it
// is off (a call of the assistant) nothing is installed. A failing test does not stop the others; the run says what failed.
func (c *Core) CarrierTest(ctx context.Context, serverID string, route, ping bool) (CarrierRun, error) {
	if _, ok := c.Server(serverID); !ok {
		return CarrierRun{}, fmt.Errorf("server %s is not configured", serverID)
	}
	targets := nettest.CarrierTargets(nettest.RouteTargets(ctx, c.Store))
	if len(targets) == 0 {
		return CarrierRun{}, errors.New("no route target is configured")
	}
	run, fam := c.testRunner(serverID), c.Family(serverID)
	install := nettest.CarrierEnabled(ctx, c.Store)
	var out CarrierRun
	for _, t := range targets {
		if ping {
			if _, err := c.Tests.Ping(ctx, serverID, run, fam, t.Carrier, t.Name, t.Host, nettest.DefaultPingCount); err != nil {
				if errors.Is(err, nettest.ErrCancelled) {
					return out, err
				}
				out.Errors = append(out.Errors, fmt.Sprintf("%s ping: %v", t.Name, err))
			} else {
				out.Pings++
			}
		}
		if route {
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
	}
	return out, nil
}

// carrierState remembers when a host was last tried, so a host whose tests fail is not retried every minute.
type carrierState struct {
	mu      sync.Mutex
	tried   map[string]time.Time
	running bool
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

// begin and end keep two passes from overlapping: a pass over many hosts can take longer than the minute between them.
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

// carrierDue says which tests a host is due for: each runs when its last stored result, or its last attempt, is older
// than the interval.
func (c *Core) carrierDue(ctx context.Context, id string, now time.Time, routeEvery, pingEvery time.Duration) (route, ping bool) {
	tried := c.carrier.lastTry(id)
	age := func(kind string) time.Duration {
		last := tried
		if rs, err := c.Store.TestResults(ctx, id, kind, 1); err == nil && len(rs) > 0 {
			if t := time.Unix(rs[0].TS, 0); t.After(last) {
				last = t
			}
		}
		if last.IsZero() {
			return routeEvery + pingEvery // never tested
		}
		return now.Sub(last)
	}
	return age(nettest.KindRoute) >= routeEvery, age(nettest.KindCarrierPing) >= pingEvery
}

// carrierPass starts the tests that are due, for the hosts the monitor sees up; it is called every minute.
func (c *Core) carrierPass(ctx context.Context) {
	if !nettest.CarrierEnabled(ctx, c.Store) || !c.carrier.begin() {
		return
	}
	defer c.carrier.end()
	routeEvery, pingEvery := nettest.CarrierIntervals(ctx, c.Store)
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
		route, ping := c.carrierDue(ctx, id, now, routeEvery, pingEvery)
		if !route && !ping {
			continue
		}
		c.carrier.markTried(id, now)
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if _, err := c.CarrierTest(ctx, id, route, ping); err != nil && ctx.Err() == nil {
				log.Printf("carrier tests of %s: %v", id, err)
			}
		}()
	}
	wg.Wait()
}
