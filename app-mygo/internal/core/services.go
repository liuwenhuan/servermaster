package core

import (
	"context"
	"errors"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"sort"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/billing"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/share"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

// ---- running scripts on a server

// Family returns the OS family of a configured server (linux when unknown).
func (c *Core) Family(serverID string) remote.Family {
	if s, ok := c.Server(serverID); ok {
		return family(s)
	}
	return remote.Linux
}

// Runner returns a remote.Runner bound to one server: it runs prepared scripts through the pooled SSH connection and
// honours cancellation by killing the remote process group.
func (c *Core) Runner(serverID string) remote.Runner {
	return func(ctx context.Context, sc remote.Script, onOutput func([]byte)) ([]byte, int, error) {
		t, err := c.Resolve(ctx, serverID)
		if err != nil {
			return nil, -1, err
		}
		res, err := c.Pool.Exec(ctx, t, sc.Command, sc.Stdin, onOutput)
		return res.Stdout, res.ExitCode, err
	}
}

// ---- M3: network and performance tests
//
// Every test runs only on the server the caller names (the UI asks the user first), is cancellable through ctx and,
// when it finishes, is stored in test_result. Latency runs from this machine straight to the server's SSH port; with
// a jump host configured the UI should say "未经跳板机" (Server.JumpID != "").

// TestLatency measures connect latency to the server's SSH port (probe count from setting test.latency_count, default 20).
func (c *Core) TestLatency(ctx context.Context, serverID string, onProbe func(nettest.Probe)) (nettest.Latency, error) {
	s, ok := c.Server(serverID)
	if !ok {
		return nettest.Latency{}, fmt.Errorf("server %s is not configured", serverID)
	}
	return c.Tests.Latency(ctx, serverID, s.Host, max(s.Port, 1), nettest.LatencyCount(ctx, c.Store), onProbe)
}

// TestRoute traces the return route from the server to target (name is its display name, e.g. 上海电信).
// allowDownload lets the script fetch nexttrace into a temporary directory when the server has no route tool.
func (c *Core) TestRoute(ctx context.Context, serverID, name, target string, allowDownload bool) (nettest.RouteResult, error) {
	return c.Tests.Route(ctx, serverID, c.Runner(serverID), c.Family(serverID), name, target, allowDownload)
}

// TestSpeed downloads url on the server (at most seconds seconds / maxMB megabytes). onProgress receives the Mbit/s of
// every elapsed second.
func (c *Core) TestSpeed(ctx context.Context, serverID, name, url string, seconds, maxMB int, onProgress func(mbps float64)) (nettest.Speed, error) {
	return c.Tests.Speed(ctx, serverID, c.Runner(serverID), c.Family(serverID), name, url, seconds, maxMB, onProgress)
}

// TestBench runs the benchmark (1-2 minutes, loads every core). onStage receives the step names as they start.
func (c *Core) TestBench(ctx context.Context, serverID string, onStage func(stage string)) (nettest.Bench, error) {
	return c.Tests.Bench(ctx, serverID, c.Runner(serverID), c.Family(serverID), onStage)
}

// TestHistory lists stored results of a server, newest first (all kinds when kind is empty).
func (c *Core) TestHistory(ctx context.Context, serverID, kind string, limit int) ([]store.TestResult, error) {
	return c.Tests.History(ctx, serverID, kind, limit)
}

// TestCompare compares the two newest results of a kind; ok is false when there are fewer than two.
func (c *Core) TestCompare(ctx context.Context, serverID, kind string) ([]nettest.Change, bool, error) {
	return c.Tests.CompareLatest(ctx, serverID, kind)
}

// TestReport builds the share.TestReport of a server from its newest results (render it with share.Test).
func (c *Core) TestReport(ctx context.Context, serverID string) (share.TestReport, error) {
	return c.Tests.BuildReport(ctx, serverID, nil)
}

// RouteTargets / SpeedTargets return the configured test targets (user list, else the built-in defaults).
func (c *Core) RouteTargets(ctx context.Context) []nettest.RouteTarget {
	return nettest.RouteTargets(ctx, c.Store)
}

// SpeedTargets returns the configured speed test files.
func (c *Core) SpeedTargets(ctx context.Context) []nettest.SpeedTarget {
	return nettest.SpeedTargets(ctx, c.Store)
}

// RunTest runs one test with the default targets and returns a compact summary for the assistant:
// latency -> nettest.Latency; route -> one entry per carrier (first configured target of ct/cu/cm); speed -> the first
// speed target; bench -> nettest.Bench. Nothing is downloaded onto the server.
func (c *Core) RunTest(ctx context.Context, serverID, kind string) (any, error) {
	switch kind {
	case nettest.KindLatency:
		return c.TestLatency(ctx, serverID, nil)
	case nettest.KindRoute:
		type entry struct {
			Name    string `json:"name"`
			Tool    string `json:"tool"`
			Verdict string `json:"verdict"`
			Hops    int    `json:"hops"`                   // hops up to the last one that answered
			Omitted int    `json:"hops_omitted,omitempty"` // trailing no-reply hops ("* * *") not counted
		}
		var out []entry
		done := map[string]bool{}
		for _, t := range c.RouteTargets(ctx) {
			if done[t.Carrier] {
				continue
			}
			done[t.Carrier] = true
			r, err := c.TestRoute(ctx, serverID, t.Name, t.Host, false)
			if err != nil {
				return out, err
			}
			cut := r.Trimmed()
			out = append(out, entry{t.Name, r.Tool, r.Verdict, len(cut.Hops), cut.HopsOmitted})
		}
		return out, nil
	case nettest.KindSpeed:
		targets := c.SpeedTargets(ctx)
		if len(targets) == 0 {
			return nil, errors.New(i18n.Tr("没有配置测速点"))
		}
		_, secs := nettest.DefaultSpeedTargets()
		return c.TestSpeed(ctx, serverID, targets[0].Name, targets[0].URL, secs, targets[0].MaxMB, nil)
	case nettest.KindBench:
		return c.TestBench(ctx, serverID, nil)
	}
	return nil, fmt.Errorf("unknown test kind %q", kind)
}

// ---- M4: billing

// BillingGet returns a server's billing row.
func (c *Core) BillingGet(ctx context.Context, serverID string) (store.Billing, bool, error) {
	return c.Store.Billing(ctx, serverID)
}

// BillingSave validates and stores a server's billing and traffic-plan data.
func (c *Core) BillingSave(ctx context.Context, b store.Billing) error {
	b.Currency = strings.ToUpper(strings.TrimSpace(b.Currency))
	switch {
	case b.ServerID == "":
		return errors.New(i18n.Tr("缺少服务器"))
	case b.Price < 0:
		return errors.New(i18n.Tr("价格不能为负数"))
	case b.Currency == "":
		return errors.New(i18n.Tr("请填写币种"))
	case b.CycleMonths < 0:
		return errors.New(i18n.Tr("计费周期无效"))
	case b.BillingDay < 0 || b.BillingDay > 31:
		return errors.New(i18n.Tr("流量计费日应在 1–31 之间"))
	case b.TrafficQuota < 0:
		return errors.New(i18n.Tr("流量额度不能为负数"))
	}
	// The due date is optional: a server may have only a traffic plan. Reminders and the due list skip such rows.
	if b.NextDue != "" {
		if _, err := billing.ParseDate(b.NextDue); err != nil {
			return errors.New(i18n.Tr("下次到期日格式应为 YYYY-MM-DD"))
		}
	}
	switch b.TrafficMode {
	case "", "both", "out", "max":
	default:
		return errors.New(i18n.Tr("流量计费口径应为 both / out / max"))
	}
	days := b.RemindDays
	sort.Sort(sort.Reverse(sort.IntSlice(days)))
	b.RemindDays = days
	return c.Store.SaveBilling(ctx, b)
}

// BillingDelete removes a server's billing data.
func (c *Core) BillingDelete(ctx context.Context, serverID string) error {
	return c.Store.DeleteBilling(ctx, serverID)
}

// BillingReport builds the data of the billing sidebar (rows grouped 7 days / 30 days / later, totals, CSV source).
func (c *Core) BillingReport(ctx context.Context) (billing.Report, error) {
	return c.Billing.Report(ctx)
}

// BillingConfig returns the base currency and the manual exchange rates.
func (c *Core) BillingConfig(ctx context.Context) billing.Config { return c.Billing.Config(ctx) }

// SaveBillingConfig stores the base currency and exchange rates.
func (c *Core) SaveBillingConfig(ctx context.Context, cfg billing.Config) error {
	return c.Billing.SaveConfig(ctx, cfg)
}

// BillingRates returns the base currency, the rate every currency is converted with (manual ones override the fetched
// ones), and where the automatic rates stand (source, time, last error).
func (c *Core) BillingRates(ctx context.Context) (string, []billing.RateInfo, billing.FxStatus) {
	cfg, info, st := c.Billing.RateTable(ctx)
	out := make([]billing.RateInfo, 0, len(info))
	for _, r := range info {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Currency < out[j].Currency })
	return cfg.Base, out, st
}

// BillingRefreshRates fetches the exchange rates now (through the app's proxy setting) and tells the window.
func (c *Core) BillingRefreshRates(ctx context.Context) (billing.FxCache, error) {
	fc, err := c.Billing.RefreshRates(ctx)
	c.billingChanged()
	return fc, err
}

// SetBillingAutoRates turns the automatic exchange rates on or off.
func (c *Core) SetBillingAutoRates(ctx context.Context, on bool) error {
	return c.Billing.SetAutoRates(ctx, on)
}

func (c *Core) billingChanged() {
	if c.OnBillingChanged != nil {
		c.OnBillingChanged()
	}
}

// BillingSummary is a server's billing as the assistant sees it (no URLs or credentials).
func (c *Core) BillingSummary(ctx context.Context, serverID string) (any, error) {
	b, ok, err := c.Store.Billing(ctx, serverID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return map[string]any{"configured": false}, nil
	}
	now := time.Now()
	base, rates := c.Billing.EffectiveRates(ctx)
	cfg := billing.Config{Base: base}
	sum := billing.Convert(base, rates, []billing.Item{{ID: serverID, Price: b.Price, Currency: b.Currency, CycleMonths: b.CycleMonths}})
	out := map[string]any{"configured": true, "price": b.Price, "currency": b.Currency, "cycle": billing.CycleName(b.CycleMonths),
		"auto_renew": b.AutoRenew}
	if b.NextDue != "" {
		due, _ := billing.Advance(b.NextDue, b.CycleMonths, b.AutoRenew, now)
		left, _ := billing.DaysLeft(due, now)
		out["next_due"], out["days_left"] = due, left
	}
	if m, ok := sum.Monthly[serverID]; ok {
		out["monthly_"+strings.ToLower(cfg.Base)] = m
	}
	return out, nil
}

// ---- M4: traffic

// TrafficStatus returns a server's usage in its current billing period.
func (c *Core) TrafficStatus(ctx context.Context, serverID string) (traffic.Status, error) {
	return c.Traffic.Status(ctx, serverID)
}

// TrafficStatuses returns the current-period status of every server that has traffic data or a quota (card bars).
func (c *Core) TrafficStatuses(ctx context.Context) (map[string]traffic.Status, error) {
	servers, err := c.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]traffic.Status{}
	for _, sv := range servers {
		st, err := c.Traffic.Status(ctx, sv.ID)
		if err != nil {
			return nil, err
		}
		if st.HasData || st.Quota > 0 {
			out[sv.ID] = st
		}
	}
	return out, nil
}

// TrafficCalibrate sets the current period's usage to what the provider's panel shows (bytes, in the billing mode's metric).
func (c *Core) TrafficCalibrate(ctx context.Context, serverID string, used int64) error {
	return c.Traffic.Calibrate(ctx, serverID, used)
}

// TrafficRefresh reads vnstat on the server now (the scheduler does this hourly). It reports whether vnstat is installed.
func (c *Core) TrafficRefresh(ctx context.Context, serverID string) (bool, error) {
	return c.Traffic.Refresh(ctx, serverID, c.Runner(serverID), c.Family(serverID))
}

// TrafficTiers returns the notification percentages (default 80 and 95); SetTrafficTiers changes them.
func (c *Core) TrafficTiers(ctx context.Context) []int { return c.Traffic.Tiers(ctx) }

// SetTrafficTiers stores the notification percentages.
func (c *Core) SetTrafficTiers(ctx context.Context, tiers []int) error {
	return c.Traffic.SaveTiers(ctx, tiers)
}
