package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

const pingOK = `__VPSM__{"v":1,"kind":"ping","tool":"ping","target":"t","raw":"10 packets transmitted, 10 received, 0% packet loss, time 1ms\nrtt min/avg/max/mdev = 160.0/166.0/170.0/1.0 ms"}`

// carrierRunner answers the ping script and says "no route tool" to the route script.
func carrierRunner(ping string, calls *[]string) func(string) remote.Runner {
	return func(string) remote.Runner {
		return func(_ context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
			isPing := strings.Contains(string(sc.Stdin), `"kind":"ping"`)
			*calls = append(*calls, map[bool]string{true: "ping", false: "route"}[isPing]+" "+sc.Command)
			if isPing {
				return []byte(ping), 0, nil
			}
			return []byte(`__VPSM__{"v":1,"kind":"route","tool":"none","target":"t","raw":""}`), 0, nil
		}
	}
}

func carrierHost(t *testing.T) (*Core, *store.Store) {
	t.Helper()
	c, st := newCore(t)
	if err := st.SaveServer(context.Background(), store.Server{ID: "a", Alias: "a", Host: "h", Username: "u", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	return c, st
}

func TestCarrierTestStoresAPingPerCarrier(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t)
	var calls []string
	c.TestRunner = carrierRunner(pingOK, &calls)
	run, err := c.CarrierTest(ctx, "a", false, true)
	if err != nil || run.Pings != 3 || run.Routes != 0 || len(run.Errors) != 0 {
		t.Fatalf("run = %+v, %v", run, err)
	}
	if len(calls) != 3 {
		t.Errorf("one ping per carrier and no route trace: %v", calls)
	}
	rs, _ := st.TestResults(ctx, "a", nettest.KindCarrierPing, 10)
	if len(rs) != 3 {
		t.Fatalf("stored %d pings", len(rs))
	}
	seen := map[string]bool{}
	for _, r := range rs {
		var p nettest.CarrierPing
		if err := json.Unmarshal([]byte(r.JSON), &p); err != nil || p.Avg != 166 || p.Name == "" || p.Target == "" {
			t.Fatalf("stored %s: %+v %v", r.JSON, p, err)
		}
		seen[p.Carrier] = true
	}
	if !seen["ct"] || !seen["cu"] || !seen["cm"] {
		t.Errorf("a result for each carrier: %v", seen)
	}
}

func TestCarrierTestRouteAndPing(t *testing.T) {
	c, _ := carrierHost(t)
	var calls []string
	c.TestRunner = carrierRunner(pingOK, &calls)
	run, err := c.CarrierTest(context.Background(), "a", true, true)
	if err != nil || run.Pings != 3 || len(calls) != 6 {
		t.Fatalf("run = %+v, %v, calls %d", run, err, len(calls))
	}
	if run.Routes != 0 || len(run.Errors) != 0 {
		t.Errorf("a host without a route tool is not an error, and stores nothing: %+v", run)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "route") && !strings.HasSuffix(c, "'0'") {
			t.Errorf("a scheduled route trace never downloads a tool: %s", c)
		}
	}
}

func TestCarrierTestReportsFailures(t *testing.T) {
	c, _ := carrierHost(t)
	var calls []string
	c.TestRunner = carrierRunner(`__VPSM__{"v":1,"kind":"ping","tool":"none","target":"t","raw":""}`, &calls)
	run, err := c.CarrierTest(context.Background(), "a", false, true)
	if err != nil || run.Pings != 0 || len(run.Errors) != 3 || len(calls) != 3 {
		t.Errorf("each carrier fails on its own, the others still run: %+v %v calls %d", run, err, len(calls))
	}
	if _, err := c.CarrierTest(context.Background(), "nope", false, true); err == nil {
		t.Error("an unknown server is an error")
	}
}

func TestCarrierDue(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t)
	now := time.Now()
	routeEvery, pingEvery := 24*time.Hour, time.Hour
	if r, p := c.carrierDue(ctx, "a", now, routeEvery, pingEvery); !r || !p {
		t.Errorf("never tested: both are due (%v %v)", r, p)
	}
	if _, err := st.AddTestResult(ctx, "a", nettest.KindCarrierPing, now.Add(-30*time.Minute).Unix(), []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if r, p := c.carrierDue(ctx, "a", now, routeEvery, pingEvery); !r || p {
		t.Errorf("a ping 30 minutes ago: only the route is due (%v %v)", r, p)
	}
	if r, p := c.carrierDue(ctx, "a", now.Add(40*time.Minute), routeEvery, pingEvery); !r || !p {
		t.Errorf("an hour after that ping: due again (%v %v)", r, p)
	}
	c.carrier.markTried("a", now)
	if r, p := c.carrierDue(ctx, "a", now.Add(10*time.Minute), routeEvery, pingEvery); r || p {
		t.Errorf("a host just tried (even if it failed) waits for the interval (%v %v)", r, p)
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

func TestCarrierSettings(t *testing.T) {
	ctx := context.Background()
	_, st := carrierHost(t)
	if nettest.CarrierEnabled(ctx, st) {
		t.Error("off by default: it logs in to the hosts and installs a tool")
	}
	if r, p := nettest.CarrierIntervals(ctx, st); r != 24*time.Hour || p != time.Hour {
		t.Errorf("defaults: %v %v", r, p)
	}
	_ = st.SetSetting(ctx, nettest.KeyCardNet, "true")
	_ = st.SetSetting(ctx, nettest.KeyCardNetRouteHours, "6")
	_ = st.SetSetting(ctx, nettest.KeyCardNetPingMinutes, "1")
	if !nettest.CarrierEnabled(ctx, st) {
		t.Error("switched on")
	}
	if r, p := nettest.CarrierIntervals(ctx, st); r != 6*time.Hour || p != time.Hour {
		t.Errorf("a route of 6 hours, and a ping interval under the minimum falls back to the default: %v %v", r, p)
	}
	_ = st.SetSetting(ctx, nettest.KeyCardNetRouteHours, "9999")
	if r, _ := nettest.CarrierIntervals(ctx, st); r != 24*time.Hour {
		t.Errorf("out of range: %v", r)
	}
}

// With the switch on (the user agreed) the route trace may install nexttrace for the host's user; with it off, as when
// the assistant runs the action, nothing is installed.
func TestCarrierRouteInstallsOnlyWhileTheSwitchIsOn(t *testing.T) {
	ctx := context.Background()
	c, st := carrierHost(t)
	var calls []string
	c.TestRunner = carrierRunner(pingOK, &calls)
	if _, err := c.CarrierTest(ctx, "a", true, false); err != nil {
		t.Fatal(err)
	}
	for _, cl := range calls {
		if !strings.HasSuffix(cl, "'0'") {
			t.Errorf("switch off: %s", cl)
		}
	}
	calls = nil
	_ = st.SetSetting(ctx, nettest.KeyCardNet, "true")
	if _, err := c.CarrierTest(ctx, "a", true, false); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 {
		t.Fatalf("calls %v", calls)
	}
	for _, cl := range calls {
		if !strings.HasSuffix(cl, "'2'") {
			t.Errorf("switch on: the route script is told to keep the tool: %s", cl)
		}
	}
}
