package core

import (
	"context"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"log"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// Notice is a system notification the UI should show. Kind is "billing" or "traffic". Clicking it opens URL in the
// system browser when URL is set (a renewal page), otherwise the detail of ServerID.
type Notice struct {
	Kind     string
	ServerID string
	Title    string
	Text     string
	URL      string
}

// SchedulerConfig holds the intervals of the background jobs; zero values use the defaults.
type SchedulerConfig struct {
	BillingEvery time.Duration // renewal reminders (default 1 h; also checked once at start)
	TrafficEvery time.Duration // traffic threshold check (default 5 min)
	VnstatEvery  time.Duration // vnstat reading per server (default 1 h)
	VnstatDelay  time.Duration // wait before the first vnstat pass so connections are up (default 30 s)
	CarrierEvery time.Duration // how often the hosts are checked for due three-carrier tests (default 1 min)
}

func (s SchedulerConfig) withDefaults() SchedulerConfig {
	if s.BillingEvery <= 0 {
		s.BillingEvery = time.Hour
	}
	if s.TrafficEvery <= 0 {
		s.TrafficEvery = 5 * time.Minute
	}
	if s.VnstatEvery <= 0 {
		s.VnstatEvery = time.Hour
	}
	if s.VnstatDelay <= 0 {
		s.VnstatDelay = 30 * time.Second
	}
	if s.CarrierEvery <= 0 {
		s.CarrierEvery = time.Minute
	}
	return s
}

// StartScheduler starts the background jobs of billing and traffic and returns immediately; notify is called from the
// scheduler's goroutine for every due notice (it must be quick or hand off). Jobs: renewal reminders (at start, then
// hourly: auto-renew servers are advanced, each reminder fires once per due date and tier, surviving restarts),
// traffic threshold alerts (80 % / 95 %, once per server, period and tier) and an hourly vnstat reading per Linux
// server. Calling it again restarts the scheduler. Close stops it.
func (c *Core) StartScheduler(notify func(Notice)) { c.StartSchedulerWith(SchedulerConfig{}, notify) }

// StartSchedulerWith is StartScheduler with custom intervals.
func (c *Core) StartSchedulerWith(cfg SchedulerConfig, notify func(Notice)) {
	c.StopScheduler()
	cfg = cfg.withDefaults()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.mu.Lock()
	c.schedStop = func() { cancel(); <-done }
	c.mu.Unlock()
	if notify == nil {
		notify = func(Notice) {}
	}
	go func() {
		defer close(done)
		c.billingPass(ctx, notify)
		c.trafficPass(ctx, notify)
		billingT, trafficT, vnstatT := time.NewTicker(cfg.BillingEvery), time.NewTicker(cfg.TrafficEvery), time.NewTicker(cfg.VnstatEvery)
		defer billingT.Stop()
		defer trafficT.Stop()
		defer vnstatT.Stop()
		carrierT := time.NewTicker(cfg.CarrierEvery)
		defer carrierT.Stop()
		first := time.NewTimer(cfg.VnstatDelay)
		defer first.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-billingT.C:
				c.billingPass(ctx, notify)
			case <-trafficT.C:
				c.trafficPass(ctx, notify)
			case <-carrierT.C:
				go c.carrierPass(ctx) // a pass can outlast the tick; carrierPass lets only one run
			case <-first.C:
				c.agentPass(ctx)
				c.vnstatPass(ctx)
				c.trafficPass(ctx, notify)
			case <-vnstatT.C:
				c.agentPass(ctx)
				c.vnstatPass(ctx)
				c.trafficPass(ctx, notify)
			}
		}
	}()
}

// StopScheduler stops the background jobs and waits for the current pass to end.
func (c *Core) StopScheduler() {
	c.mu.Lock()
	stop := c.schedStop
	c.schedStop = nil
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (c *Core) billingPass(ctx context.Context, notify func(Notice)) {
	defer c.fxPass(ctx) // after the reminders, so a slow rate service never delays them
	rs, err := c.Billing.Check(ctx)
	if err != nil {
		log.Printf("billing reminders: %v", err)
		return
	}
	for _, r := range rs {
		notify(Notice{Kind: "billing", ServerID: r.ServerID, Title: i18n.Tr("续费提醒"), Text: r.Text(), URL: r.RenewURL})
	}
}

func (c *Core) trafficPass(ctx context.Context, notify func(Notice)) {
	as, err := c.Traffic.CheckAlerts(ctx)
	if err != nil {
		log.Printf("traffic alerts: %v", err)
		return
	}
	for _, a := range as {
		notify(Notice{Kind: "traffic", ServerID: a.ServerID, Title: i18n.Tr("流量提醒"), Text: a.Text()})
	}
}

// vnstatPass reads vnstat on every Linux server, one at a time; servers that are unreachable are skipped quietly.
func (c *Core) vnstatPass(ctx context.Context) {
	servers, err := c.Store.Servers(ctx)
	if err != nil {
		return
	}
	for _, sv := range servers {
		if ctx.Err() != nil {
			return
		}
		if family(sv) != remote.Linux {
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if _, err := c.TrafficRefresh(pctx, sv.ID); err != nil && ctx.Err() == nil {
			log.Printf("vnstat %s: %v", sv.Alias, err)
		}
		cancel()
	}
}

// fxPass fetches the exchange rates when they are on and due (FxStale: older than 12 h, or a currency is new); a
// failure keeps the cached rates and is shown in the billing settings.
func (c *Core) fxPass(ctx context.Context) {
	fetched, err := c.Billing.RefreshIfStale(ctx)
	if err != nil {
		log.Printf("exchange rates: %v", err)
	}
	if fetched {
		c.billingChanged()
	}
}
