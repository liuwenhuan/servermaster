package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func newCore(t *testing.T) (*Core, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	c := New(Options{Store: st, Secrets: &MemSecrets{}, Background: time.Hour, Focus: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	return c, st
}

func TestBillingSaveValidation(t *testing.T) {
	ctx := context.Background()
	c, st := newCore(t)
	if err := st.SaveServer(ctx, store.Server{ID: "a", Alias: "a", Host: "h", Username: "u", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	ok := store.Billing{ServerID: "a", Price: 5, Currency: " usd ", CycleMonths: 1, NextDue: "2026-12-01", RemindDays: []int{1, 7, 3}}
	if err := c.BillingSave(ctx, ok); err != nil {
		t.Fatal(err)
	}
	got, found, err := c.BillingGet(ctx, "a")
	if err != nil || !found || got.Currency != "USD" || got.RemindDays[0] != 7 || got.RemindDays[2] != 1 || got.TrafficMode != "both" || got.BillingDay != 1 {
		t.Fatalf("saved %+v %v %v", got, found, err)
	}
	for name, mut := range map[string]func(*store.Billing){
		"negative price":  func(b *store.Billing) { b.Price = -1 },
		"no currency":     func(b *store.Billing) { b.Currency = " " },
		"bad cycle":       func(b *store.Billing) { b.CycleMonths = -3 },
		"bad date":        func(b *store.Billing) { b.NextDue = "12/01/2026" },
		"bad billing day": func(b *store.Billing) { b.BillingDay = 32 },
		"bad mode":        func(b *store.Billing) { b.TrafficMode = "sum" },
		"negative quota":  func(b *store.Billing) { b.TrafficQuota = -5 },
		"no server":       func(b *store.Billing) { b.ServerID = "" },
	} {
		b := ok
		mut(&b)
		if err := c.BillingSave(ctx, b); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// A traffic-only plan has no due date: it saves, and the summary then carries no due fields.
	noDue := ok
	noDue.NextDue = ""
	noDue.TrafficQuota = 500 << 30
	if err := c.BillingSave(ctx, noDue); err != nil {
		t.Fatalf("no due date refused: %v", err)
	}
	s0, err := c.BillingSummary(ctx, "a")
	if m0 := s0.(map[string]any); err != nil || m0["configured"] != true || m0["next_due"] != nil || m0["days_left"] != nil {
		t.Fatalf("no-due summary %v %v", s0, err)
	}
	if _, err := c.Billing.Report(ctx); err != nil {
		t.Fatalf("report with a no-due row: %v", err)
	}
	if err := c.BillingSave(ctx, ok); err != nil {
		t.Fatal(err)
	}
	sum, err := c.BillingSummary(ctx, "a")
	m := sum.(map[string]any)
	if err != nil || m["configured"] != true || m["cycle"] != "月付" || m["currency"] != "USD" {
		t.Fatalf("summary %v %v", sum, err)
	}
	if _, has := m["renew_url"]; has {
		t.Fatal("summary must not carry URLs")
	}
	if none, _ := c.BillingSummary(ctx, "zzz"); none.(map[string]any)["configured"] != false {
		t.Fatalf("unconfigured: %v", none)
	}
	if err := c.BillingDelete(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := c.BillingGet(ctx, "a"); found {
		t.Fatal("not deleted")
	}
}

func TestSchedulerNotifiesOnceAndSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	c, st := newCore(t)
	today := time.Now()
	due := today.AddDate(0, 0, 2).Format("2006-01-02")
	if err := st.SaveServer(ctx, store.Server{ID: "a", Alias: "hk-1", Host: "h", Username: "u", AuthType: "agent", RenewURL: "https://example.com/renew"}); err != nil {
		t.Fatal(err)
	}
	const GB = int64(1e9)
	if err := c.BillingSave(ctx, store.Billing{ServerID: "a", Price: 5, Currency: "USD", CycleMonths: 1, NextDue: due, TrafficQuota: 100 * GB, BillingDay: 1}); err != nil {
		t.Fatal(err)
	}
	// 90 GB used in the current period
	start := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location()).Format("2006-01-02")
	if err := st.SetTrafficMonth(ctx, store.TrafficMonth{ServerID: "a", PeriodStart: start, RX: 20 * GB, TX: 70 * GB, Source: "manual", CalibratedAt: 1}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []Notice
	notify := func(n Notice) { mu.Lock(); got = append(got, n); mu.Unlock() }
	cfg := SchedulerConfig{BillingEvery: 30 * time.Millisecond, TrafficEvery: 30 * time.Millisecond, VnstatEvery: time.Hour, VnstatDelay: time.Hour}
	c.StartSchedulerWith(cfg, notify)
	time.Sleep(300 * time.Millisecond) // many passes
	c.StopScheduler()
	mu.Lock()
	if len(got) != 2 {
		t.Fatalf("notices: %+v", got)
	}
	var b, tr Notice
	for _, n := range got {
		if n.Kind == "billing" {
			b = n
		} else {
			tr = n
		}
	}
	mu.Unlock()
	if b.ServerID != "a" || b.URL != "https://example.com/renew" || !strings.Contains(b.Text, "hk-1 还有 2 天到期") {
		t.Fatalf("billing notice %+v", b)
	}
	if tr.ServerID != "a" || !strings.Contains(tr.Text, "已用 90%") {
		t.Fatalf("traffic notice %+v", tr)
	}
	// "restart the app": a fresh Core on the same store does not repeat either notice
	c2 := New(Options{Store: st, Secrets: &MemSecrets{}, Background: time.Hour})
	defer c2.Close()
	mu.Lock()
	got = nil
	mu.Unlock()
	c2.StartSchedulerWith(cfg, notify)
	time.Sleep(150 * time.Millisecond)
	c2.StopScheduler()
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 0 {
		t.Fatalf("repeated after restart: %+v", got)
	}
}

func TestRunTestRejectsUnknownKind(t *testing.T) {
	c, _ := newCore(t)
	if _, err := c.RunTest(context.Background(), "x", "nope"); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

// fleetCore returns a Core with the alpine and rocky containers of the dev fleet configured.
func fleetCore(t *testing.T) (*Core, *store.Store) {
	t.Helper()
	key, err := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(key); err != nil {
		t.Skip("dev fleet key not found")
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	c := New(Options{Store: st, Secrets: &MemSecrets{}, Background: 250 * time.Millisecond, Focus: 250 * time.Millisecond})
	t.Cleanup(func() { c.Close(); st.Close() })
	for id, port := range map[string]int{"alpine": 2204, "rocky": 2203} {
		if err := st.SaveServer(context.Background(), store.Server{ID: id, Alias: id, Host: "127.0.0.1", Port: port, Username: "root", AuthType: "key", KeyPath: key}); err != nil {
			t.Fatal(err)
		}
	}
	return c, st
}

func TestFleetMonitorFeedsTraffic(t *testing.T) {
	ctx := context.Background()
	c, st := fleetCore(t)
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		cs, _ := st.TrafficCounters(ctx, "alpine")
		ms, _ := st.TrafficMonths(ctx, "alpine", 5)
		if len(cs) > 0 && len(ms) == 1 {
			s, err := c.TrafficStatus(ctx, "alpine")
			if err != nil || !s.HasData || s.Source != "counters" || s.Quota != 0 {
				t.Fatalf("status %+v %v", s, err)
			}
			all, _ := c.TrafficStatuses(ctx)
			if _, ok := all["alpine"]; !ok {
				t.Fatalf("TrafficStatuses lacks alpine: %v", all)
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Skip("fleet did not answer in time (is it running?)")
}

func TestFleetTestsThroughCore(t *testing.T) {
	ctx := context.Background()
	c, st := fleetCore(t)
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	c.Monitor.Stop() // keep the containers quiet; only the tests below talk to them
	// route targets: the docker gateway only, never a public address
	gw := shellOn(t, c, "alpine", `ip route | awk '/^default/{print $3; exit}'`)
	if gw == "" {
		t.Skip("fleet not reachable")
	}
	if err := nettest.SaveRouteTargets(ctx, st, []nettest.RouteTarget{{ID: "gw", Carrier: "ct", Name: "网关", Host: gw}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, nettest.KeyLatencyCount, "3"); err != nil {
		t.Fatal(err)
	}
	l, err := c.TestLatency(ctx, "alpine", nil)
	if err != nil || l.Sent != 3 || l.Recv != 3 {
		t.Fatalf("latency %+v %v", l, err)
	}
	out, err := c.RunTest(ctx, "alpine", "route")
	if err != nil {
		t.Fatal(err)
	}
	if js, _ := json.Marshal(out); !strings.Contains(string(js), `"name":"网关"`) || strings.Contains(string(js), `"hops":0`) {
		t.Fatalf("route summary %s", js)
	}
	rt, err := c.TestRoute(ctx, "rocky", "网关", gw, false)
	if err != nil || rt.Tool != "tracepath" || len(rt.Hops) == 0 {
		t.Fatalf("rocky route %+v %v", rt, err)
	}
	hist, err := c.TestHistory(ctx, "alpine", "", 10)
	if err != nil || len(hist) != 2 {
		t.Fatalf("history %d %v", len(hist), err)
	}
	rep, err := c.TestReport(ctx, "alpine")
	if err != nil || rep.Latency == nil || len(rep.Routes) != 1 || rep.Routes[0].Target != "网关" {
		t.Fatalf("report %+v %v", rep, err)
	}
	// vnstat is not installed on the fleet: the refresh says so and stores nothing
	if has, err := c.TrafficRefresh(ctx, "alpine"); err != nil || has {
		t.Fatalf("vnstat refresh: %v %v", has, err)
	}
}

func shellOn(t *testing.T, c *Core, id, cmd string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tg, err := c.Resolve(ctx, id)
	if err != nil {
		t.Skip(err)
	}
	res, err := c.Pool.Exec(ctx, tg, cmd, nil, nil)
	if err != nil {
		t.Skipf("fleet %s: %v", id, err)
	}
	return strings.TrimSpace(string(res.Stdout))
}
