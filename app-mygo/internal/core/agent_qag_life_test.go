package core

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

// qagCronUp makes sure a cron daemon runs in the container (the stock images have none).
func qagCronUp(t *testing.T, h qagHost) {
	t.Helper()
	qagSSH(t, h.port, "root", `pidof crond cron >/dev/null 2>&1 || { crond -b 2>/dev/null || crond 2>/dev/null || cron 2>/dev/null; }; sleep 1; pidof crond cron`)
}

func qagCronDown(t *testing.T, h qagHost) {
	t.Helper()
	qagSSH(t, h.port, "root", `kill $(pidof crond cron) 2>/dev/null; sleep 1; true`)
}

func qagPush(t *testing.T, c *Core, ctx context.Context, id string, mut func(*agent.Config)) {
	t.Helper()
	cfg, _, err := c.AgentConfig(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	mut(&cfg)
	if err := c.SetAgentConfig(ctx, id, &cfg); err != nil {
		t.Fatalf("SetAgentConfig: %v", err)
	}
	if st := c.AgentState(ctx, id); st.Installed && !st.ConfPending {
		t.Errorf("a changed configuration must be pending: %+v", st)
	}
	res, err := c.AgentPushConfig(ctx, []string{id})
	if err != nil || len(res) != 1 || !res[0].OK {
		t.Fatalf("push: %v %+v", err, res)
	}
}

func qagEvents(t *testing.T, c *Core, ctx context.Context, id string) map[string][]agent.Event {
	t.Helper()
	evs, _, err := c.AgentEvents(ctx, id, agent.Query{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	m := map[string][]agent.Event{}
	for _, e := range evs {
		m[e.Kind] = append(m[e.Kind], e)
	}
	return m
}

func qagCount(t *testing.T, h qagHost, file string) int {
	t.Helper()
	out, _ := qagSSH(t, h.port, "root", `grep -vc '^#' /var/lib/vpsmaster/`+file+` 2>/dev/null || true`)
	n, _ := strconv.Atoi(strings.TrimSpace(strings.Split(out, "\n")[0]))
	return n
}

// TestQagLifecycle: install, read back, configure, real cron runs, upgrade, uninstall (keep / delete data), reinstall.
func TestQagLifecycle(t *testing.T) {
	for _, h := range qagHosts {
		h := h
		t.Run(h.name, func(t *testing.T) {
			t.Parallel()
			c, ctx := qagCore(t, h, "")
			qagCronUp(t, h)
			if res, err := c.AgentUninstall(ctx, []string{h.name}, true); err != nil || !res[0].OK {
				t.Fatalf("clean start: %v %+v", err, res)
			}
			if _, err := c.AgentSync(ctx, h.name); err != nil {
				t.Fatal(err)
			}
			if st := c.AgentState(ctx, h.name); st.Installed {
				t.Fatalf("after a clean uninstall: %+v", st)
			}

			// ---- install
			r := qagInstall(t, c, ctx, h.name)
			if !r.OK {
				t.Fatalf("install: %q\n%s", r.Err, r.Log)
			}
			st, err := c.AgentSync(ctx, h.name)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("scheduler=%s version=%d fmt=%d id=%s", st.Scheduler, st.Version, st.Fmt, st.InstallID)
			if !st.Installed || st.Version != agent.ScriptVersion || st.Fmt != agent.FormatVersion || len(st.InstallID) != 16 || st.Scheduler != "cron" {
				t.Fatalf("state after install: %+v", st)
			}
			if st.ConfPending || st.Outdated || st.InstalledAt.IsZero() {
				t.Errorf("state after install: %+v", st)
			}
			id1 := st.InstallID
			out, _ := qagSSH(t, h.port, "root", `ls -l /usr/local/lib/vpsmaster /var/lib/vpsmaster | tr -s ' ' | cut -d' ' -f1,9-; head -3 /usr/local/lib/vpsmaster/agent.sh | tail -1; grep -n 'cron' /usr/local/lib/vpsmaster/agent.sh | head -3`)
			t.Logf("host files:\n%s", out)
			if cron, _ := qagSSH(t, h.port, "root", `cat /etc/cron.d/vpsmaster-agent /etc/crontabs/root 2>/dev/null | grep -c vpsmaster`); cron == "0" {
				t.Errorf("no cron entry written")
			}
			if hd, _ := qagSSH(t, h.port, "root", `grep -c 'cron' /usr/local/lib/vpsmaster/agent.sh | head -1; grep -c '@RUNBY' /usr/local/lib/vpsmaster/agent.sh`); !strings.HasSuffix(hd, "\n0") && !strings.HasSuffix(hd, "0") {
				t.Errorf("the run-by placeholder was not replaced: %q", hd)
			}

			// ---- configuration: changed, pending, pushed
			qagPush(t, c, ctx, h.name, func(cfg *agent.Config) {
				cfg.InternetTargets = []string{"127.0.0.1"}
				cfg.RouteTargets = []string{"127.0.0.1"}
				cfg.SysIntervalS = 60
				cfg.NetIntervalS = 120
			})
			conf, _ := qagSSH(t, h.port, "root", `grep -v '^#' /etc/vpsmaster/agent.conf`)
			for _, want := range []string{"internet_targets=127.0.0.1", "route_targets=127.0.0.1", "sys_interval_s=60", "net_interval_s=120"} {
				if !strings.Contains(conf, want) {
					t.Errorf("agent.conf lacks %q:\n%s", want, conf)
				}
			}
			if st := c.AgentState(ctx, h.name); st.ConfPending {
				t.Errorf("still pending after the push: %+v", st)
			}
			if a, _, _ := c.AgentConfig(ctx, h.name); a.NetIntervalS != 120 {
				t.Errorf("config not kept: %+v", a)
			}
			// a hand edit on the host is not noticed by the pending flag (it compares what the app sent) - just log it
			// ---- real cron: wait for the samples
			deadline := time.Now().Add(200 * time.Second)
			for qagCount(t, h, "sys.tsv") < 3 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Second)
			}
			n := qagCount(t, h, "sys.tsv")
			t.Logf("sys.tsv rows after waiting for cron: %d", n)
			if n < 3 {
				t.Errorf("cron did not run the collector (rows=%d)", n)
			}
			st, err = c.AgentSync(ctx, h.name)
			if err != nil {
				t.Fatal(err)
			}
			if age := time.Since(st.LastSample); age > 3*time.Minute || age < -time.Minute {
				t.Errorf("last sample %v ago: %+v", age, st)
			}
			pts, err := c.AgentSamples(ctx, h.name, time.Now().Add(-time.Hour))
			if err != nil || len(pts) < 3 {
				t.Errorf("samples: %d %v", len(pts), err)
			}
			evs := qagEvents(t, c, ctx, h.name)
			if len(evs[agent.EvAgentStart]) != 1 {
				t.Errorf("agent_start events: %v", evs)
			}
			for k, v := range evs {
				for _, e := range v {
					t.Logf("event %s %s %s %s %s", e.TS.UTC().Format("15:04:05"), k, e.Target, e.Level, e.Summary)
				}
			}
			tr, _ := c.TrafficStatus(ctx, h.name)
			t.Logf("traffic: source=%q rx=%d tx=%d has=%v", tr.Source, tr.RX, tr.TX, tr.HasData)
			if tr.Source != traffic.SourceAgent {
				t.Errorf("the traffic source after a sync should be agent: %+v", tr)
			}

			// ---- upgrade in place: same install id, data kept, a new agent_start
			rowsBefore := qagCount(t, h, "sys.tsv")
			r = qagInstall(t, c, ctx, h.name)
			if !r.OK || !strings.Contains(string(r.Result), "升级") {
				t.Errorf("upgrade: %v %q %s", r.OK, r.Err, r.Result)
			}
			qagSSH(t, h.port, "root", `/usr/local/lib/vpsmaster/agent.sh`)
			st, _ = c.AgentSync(ctx, h.name)
			if st.InstallID != id1 {
				t.Errorf("the install id changed on upgrade: %s -> %s", id1, st.InstallID)
			}
			if qagCount(t, h, "sys.tsv") < rowsBefore {
				t.Errorf("sys.tsv lost rows on upgrade")
			}
			if conf2, _ := qagSSH(t, h.port, "root", `grep -v '^#' /etc/vpsmaster/agent.conf`); !strings.Contains(conf2, "sys_interval_s=60") {
				t.Errorf("the configuration was reset by the upgrade:\n%s", conf2)
			}
			evs = qagEvents(t, c, ctx, h.name)
			if len(evs[agent.EvAgentStart]) != 2 {
				t.Errorf("after an upgrade there should be 2 agent_start events, got %d", len(evs[agent.EvAgentStart]))
			}
			evCount := 0
			for _, v := range evs {
				evCount += len(v)
			}

			// ---- uninstall, keep the data
			trBefore, _ := c.TrafficStatus(ctx, h.name)
			res, err := c.AgentUninstall(ctx, []string{h.name}, false)
			if err != nil || !res[0].OK {
				t.Fatalf("uninstall: %v %+v", err, res)
			}
			chk, _ := qagSSH(t, h.port, "root", `ls /usr/local/lib/vpsmaster 2>&1 | head -1; cat /etc/cron.d/vpsmaster-agent 2>&1 | head -1; grep -c vpsmaster /etc/crontabs/root 2>&1; ls /var/lib/vpsmaster`)
			t.Logf("after uninstall (keep):\n%s", chk)
			if !strings.Contains(chk, "events.tsv") || strings.Contains(chk, "meta") {
				t.Errorf("data should stay and meta go: %s", chk)
			}
			if st := c.AgentState(ctx, h.name); st.Installed {
				t.Errorf("still installed in the cache: %+v", st)
			}
			if st, _ := c.AgentSync(ctx, h.name); st.Installed {
				t.Errorf("sync after uninstall says installed: %+v", st)
			}
			// ---- reinstall: a new install id, the cache is read again and holds the host's history once
			r = qagInstall(t, c, ctx, h.name)
			if !r.OK {
				t.Fatalf("reinstall: %q %s", r.Err, r.Log)
			}
			st, _ = c.AgentSync(ctx, h.name)
			if st.InstallID == "" || st.InstallID == id1 {
				t.Errorf("a reinstall must get a new install id: %s vs %s", st.InstallID, id1)
			}
			trAfter, _ := c.TrafficStatus(ctx, h.name)
			t.Logf("traffic before uninstall %d/%d (%s), after reinstall %d/%d (%s)", trBefore.RX, trBefore.TX, trBefore.Source, trAfter.RX, trAfter.TX, trAfter.Source)
			// the host's own counters keep moving (cron is running), so allow a little growth; a double count of the hour would be far more
			if trAfter.RX < trBefore.RX || trAfter.RX > trBefore.RX+trBefore.RX/2+200_000 {
				t.Errorf("traffic across a keep-data reinstall: %d -> %d (rx)", trBefore.RX, trAfter.RX)
			}
			evs = qagEvents(t, c, ctx, h.name)
			n2 := 0
			for _, v := range evs {
				n2 += len(v)
			}
			hostEv := qagCount(t, h, "events.tsv")
			t.Logf("events: before uninstall %d, after reinstall cache %d, host file %d", evCount, n2, hostEv)
			if n2 != hostEv {
				t.Errorf("cache has %d events, the host file %d", n2, hostEv)
			}
			if n2 < evCount {
				t.Errorf("history lost across uninstall/reinstall: %d -> %d", evCount, n2)
			}
			sys2, _ := c.AgentSamples(ctx, h.name, time.Now().Add(-time.Hour))
			if len(sys2) < 3 {
				t.Errorf("the old samples did not come back: %d", len(sys2))
			}

			// ---- uninstall and delete everything
			res, err = c.AgentUninstall(ctx, []string{h.name}, true)
			if err != nil || !res[0].OK {
				t.Fatalf("uninstall+delete: %v %+v", err, res)
			}
			if chk, _ := qagSSH(t, h.port, "root", `ls -d /var/lib/vpsmaster /etc/vpsmaster /usr/local/lib/vpsmaster /run/vpsmaster 2>&1 | grep -vc 'No such'`); chk != "0" {
				t.Errorf("leftovers after delete: %s", chk)
			}
			// a second uninstall of nothing is not an error
			if res, err := c.AgentUninstall(ctx, []string{h.name}, true); err != nil || !res[0].OK {
				t.Errorf("uninstall twice: %v %+v", err, res)
			}
			// pushing a configuration to a host without the service says so
			if res, _ := c.AgentPushConfig(ctx, []string{h.name}); res[0].OK || res[0].Err == "" {
				t.Errorf("push to a host without the service: %+v", res[0])
			}
		})
	}
}

// ---- simulated time on the real hosts

type qagSim struct {
	t       *testing.T
	h       qagHost
	now     int64
	busy    int64
	idle    int64
	rx, tx  int64
	boot    string
	load    float64
	memAvl  int64
	tz      string
	fakeTrc string // lines of a fake traceroute ("" = the real one)
}

func (s *qagSim) script(extra string) string {
	var b strings.Builder
	b.WriteString("P=/tmp/qagproc; mkdir -p $P/net $P/sys/kernel/random /tmp/qagbin\n")
	fmt.Fprintf(&b, "printf 'Inter-|   Receive\\n face |bytes\\n    lo: 9 1 0 0 0 0 0 0 9 1 0 0 0 0 0 0\\n  eth0: %d 100 0 0 0 0 0 0 %d 50 0 0 0 0 0 0\\n' > $P/net/dev\n", s.rx, s.tx)
	fmt.Fprintf(&b, "printf 'cpu  %d 0 0 %d 0 0 0 0 0 0\\ncpu0 1 0 0 1 0 0 0 0 0 0\\ncpu1 1 0 0 1 0 0 0 0 0 0\\n' > $P/stat\n", s.busy, s.idle)
	fmt.Fprintf(&b, "printf '%.2f 0.40 0.30 1/100 123\\n' > $P/loadavg\n", s.load)
	fmt.Fprintf(&b, "printf 'MemTotal: 1000000 kB\\nMemFree: 1000 kB\\nMemAvailable: %d kB\\n' > $P/meminfo\n", s.memAvl)
	fmt.Fprintf(&b, "echo '1000.50 100.00' > $P/uptime; echo %s > $P/sys/kernel/random/boot_id\n", s.boot)
	if s.fakeTrc != "" {
		fmt.Fprintf(&b, "printf '#!/bin/sh\\nfor a; do T=$a; done\\necho \"traceroute to $T\"\\nprintf \"%s\"\\n' > /tmp/qagbin/traceroute; chmod +x /tmp/qagbin/traceroute\n", s.fakeTrc)
	} else {
		b.WriteString("rm -f /tmp/qagbin/traceroute\n")
	}
	tz := ""
	if s.tz != "" {
		tz = "TZ=" + s.tz + " "
	}
	fmt.Fprintf(&b, "export PATH=/tmp/qagbin:$PATH VPSM_PROC=$P VPSM_NOW=%d; %s%s\n", s.now, tz, extra)
	return b.String()
}

func (s *qagSim) run(extra string) string {
	s.t.Helper()
	out, code := qagSSH(s.t, s.h.port, "root", s.script(extra))
	if code != 0 {
		s.t.Fatalf("sim run %q: exit %d\n%s", extra, code, out)
	}
	return out
}

// tick runs the collector dt seconds later with the host busy (cpu share, load, memory) as given.
func (s *qagSim) tick(dt int64, cpu float64, load float64, memUsedPct int, rxAdd, txAdd int64) {
	s.t.Helper()
	s.now += dt
	total := int64(6000)
	s.busy += int64(float64(total) * cpu)
	s.idle += total - int64(float64(total)*cpu)
	s.load = load
	s.memAvl = int64(1000000 * (100 - memUsedPct) / 100)
	s.rx += rxAdd
	s.tx += txAdd
	s.run("/usr/local/lib/vpsmaster/agent.sh")
}

func (s *qagSim) route() string { return s.run("/usr/local/lib/vpsmaster/agent-route.sh now") }

// TestQagSimulated: the scripts run for real on the hosts at a simulated clock, the real core reads the results.
func TestQagSimulated(t *testing.T) {
	for _, h := range qagHosts {
		h := h
		t.Run(h.name, func(t *testing.T) {
			t.Parallel()
			qagSimulated(t, h)
		})
	}
}

func qagSimulated(t *testing.T, h qagHost) {
	c, ctx := qagCore(t, h, "")
	qagCronUp(t, h)
	if res, err := c.AgentUninstall(ctx, []string{h.name}, true); err != nil || !res[0].OK {
		t.Fatalf("clean: %v %+v", err, res)
	}
	qagCronDown(t, h) // nothing but this test runs the collector from now on
	t.Cleanup(func() {
		c.AgentUninstall(context.Background(), []string{h.name}, true)
		qagSSH(t, h.port, "root", `rm -rf /tmp/qagproc /tmp/qagbin`)
		qagCronUp(t, h)
	})

	// the traffic the app counted by itself before the service came (the base of the install period)
	if err := c.Store.SetTrafficMonth(ctx, qagMonth(c, h.name, 1000, 2000, traffic.SourceCounters)); err != nil {
		t.Fatal(err)
	}
	// the configuration before the install: it goes in with it
	cfg := agent.Default(false)
	cfg.InternetTargets = []string{"127.0.0.1"}
	cfg.CustomTargets = []string{"192.0.2.1"} // TEST-NET-1: never answers
	cfg.RouteTargets = []string{"127.0.0.1"}
	cfg.NetIntervalS, cfg.SysIntervalS, cfg.RouteIntervalMin = 60, 60, 10
	cfg.ThCPU, cfg.ThMem, cfg.ThDisk, cfg.ThLoad, cfg.ThMinutes = 50, 50, 99, 1, 2
	if err := c.SetAgentConfig(ctx, h.name, &cfg); err != nil {
		t.Fatal(err)
	}
	if r := qagInstall(t, c, ctx, h.name); !r.OK {
		t.Fatalf("install: %q\n%s", r.Err, r.Log)
	}
	st, _ := c.AgentSync(ctx, h.name)
	if !st.Installed || st.ConfPending {
		t.Fatalf("state: %+v", st)
	}
	if tr, _ := c.TrafficStatus(ctx, h.name); tr.Source != traffic.SourceAgent || tr.RX != 1000 || tr.TX != 2000 {
		t.Logf("traffic right after the install (nothing recorded yet beyond the base): %+v", tr)
	}

	base := (time.Now().Unix()/3600+1)*3600 + 600 // 10 minutes into the next hour
	s := &qagSim{t: t, h: h, now: base, busy: 1000, idle: 99000, rx: 100000, tx: 50000, boot: "qag-boot-A", load: 0.2, memAvl: 800000, tz: "IST-5:30"}
	// first run under another boot id: a "boot" event, the counters count from zero (current value as the delta)
	s.run("/usr/local/lib/vpsmaster/agent.sh")
	wantRX, wantTX := int64(100000), int64(50000)
	for i := 0; i < 3; i++ { // quiet minutes
		s.tick(60, 0.1, 0.2, 20, 1_000_000, 500_000)
		wantRX, wantTX = wantRX+1_000_000, wantTX+500_000
	}
	for i := 0; i < 4; i++ { // cpu, memory and load over their thresholds for 4 minutes
		s.tick(60, 0.9, 3.0, 96, 1_000_000, 500_000)
		wantRX, wantTX = wantRX+1_000_000, wantTX+500_000
	}
	for i := 0; i < 3; i++ { // back to normal
		s.tick(60, 0.1, 0.2, 20, 1_000_000, 500_000)
		wantRX, wantTX = wantRX+1_000_000, wantTX+500_000
	}
	// cross an hour boundary in big steps
	for i := 0; i < 5; i++ {
		s.tick(600, 0.1, 0.2, 20, 10_000_000, 5_000_000)
		wantRX, wantTX = wantRX+10_000_000, wantTX+5_000_000
	}
	// the internet goes away: both internet targets unreachable (pushed through the app)
	qagPush(t, c, ctx, h.name, func(cfg *agent.Config) { cfg.InternetTargets = []string{"192.0.2.1", "192.0.2.2"} })
	outageStart := s.now + 60
	for i := 0; i < 4; i++ {
		s.tick(60, 0.1, 0.2, 20, 0, 0)
	}
	qagPush(t, c, ctx, h.name, func(cfg *agent.Config) { cfg.InternetTargets = []string{"127.0.0.1"} })
	for i := 0; i < 3; i++ {
		s.tick(60, 0.1, 0.2, 20, 1_000_000, 500_000)
		wantRX, wantTX = wantRX+1_000_000, wantTX+500_000
	}
	// routes: the real traceroute to the loopback first, then a fake one with three other hops
	s.route()
	s.fakeTrc = " 1  10.1.1.1  0.4 ms\\n 2  10.1.1.2  0.8 ms\\n 3  127.0.0.1  1.0 ms\\n"
	s.now += 600
	s.route()
	// a reboot: another boot id, counters back to small values
	s.boot, s.rx, s.tx = "qag-boot-B", 5000, 2500
	s.tick(60, 0.1, 0.2, 20, 0, 0)
	wantRX, wantTX = wantRX+5000, wantTX+2500
	s.tick(60, 0.1, 0.2, 20, 1_000_000, 500_000)
	wantRX, wantTX = wantRX+1_000_000, wantTX+500_000
	// the hour in which the last rows were written is closed by one more run in the next hour
	s.tick(3600, 0.1, 0.2, 20, 0, 0)

	// ---- the host's files
	files, _ := qagSSH(t, h.port, "root", `for f in events traffic sys sys-hour; do echo "== $f"; grep -v '^#' /var/lib/vpsmaster/$f.tsv | cut -c1-200 | tail -n 40; done`)
	t.Logf("host files:\n%s", files)

	// ---- the real core reads it
	st, err := c.AgentSync(ctx, h.name)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	t.Logf("state: %+v", st)
	evs := qagEvents(t, c, ctx, h.name)
	for _, k := range []string{agent.EvAgentStart, agent.EvBoot, agent.EvThresholdStart, agent.EvThresholdEnd, agent.EvNetDown, agent.EvNetUp, agent.EvTargetDown, agent.EvRouteBaseline, agent.EvRouteChange} {
		if len(evs[k]) == 0 {
			t.Errorf("no %s event", k)
		}
	}
	if len(evs[agent.EvBoot]) != 2 {
		t.Errorf("boot events: %d, want 2 (A at the start, B after the reboot)", len(evs[agent.EvBoot]))
	}
	objs := map[string]bool{}
	for _, e := range evs[agent.EvThresholdStart] {
		objs[e.Target] = true
	}
	for _, o := range []string{"cpu", "mem", "load"} {
		if !objs[o] {
			t.Errorf("no threshold_start for %s: %v", o, objs)
		}
	}
	if len(evs[agent.EvNetDown]) == 1 && len(evs[agent.EvNetUp]) == 1 {
		d, u := evs[agent.EvNetDown][0], evs[agent.EvNetUp][0]
		t.Logf("net_down at %d (%s), net_up at %d: %s", d.TS.Unix(), d.Detail, u.TS.Unix(), u.Detail)
		if diff := d.TS.Unix() - outageStart; diff < -120 || diff > 120 {
			t.Errorf("the outage should start near %d, got %d", outageStart, d.TS.Unix())
		}
	} else {
		t.Errorf("net_down %d, net_up %d", len(evs[agent.EvNetDown]), len(evs[agent.EvNetUp]))
	}
	ov, err := c.AgentOverview(ctx, h.name, time.Unix(base-86400, 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("overview: %+v", ov)
	if ov.Outages != 1 || ov.OutageSec < 120 || ov.RouteChanges != 1 || ov.Alerts < 3 || ov.Boots != 2 || ov.Availability >= 1 {
		t.Errorf("overview: %+v", ov)
	}
	pts, _ := c.AgentSamples(ctx, h.name, time.Unix(base-3600, 0))
	if len(pts) < 10 {
		t.Errorf("samples: %d", len(pts))
	}
	var hi int
	for _, p := range pts {
		if p.CPU > 80 && p.Mem > 90 && p.Load > 2 {
			hi++
		}
	}
	if hi < 3 {
		t.Errorf("the busy samples are not in the cache (%d of %d)", hi, len(pts))
	}

	// ---- traffic accounting
	tr, _ := c.TrafficStatus(ctx, h.name)
	t.Logf("traffic: %+v want rx=%d(+1000 base) tx=%d(+2000 base)", tr, wantRX, wantTX)
	if tr.Source != traffic.SourceAgent {
		t.Errorf("source %q, want agent", tr.Source)
	}
	if tr.RX != 1000+wantRX || tr.TX != 2000+wantTX {
		t.Errorf("traffic rx/tx %d/%d, want %d/%d", tr.RX, tr.TX, 1000+wantRX, 2000+wantTX)
	}
	rows, _ := c.Store.AgentTraffic(ctx, h.name, 0, 1<<40)
	for _, r := range rows {
		if r.Hour%3600 != 0 {
			t.Errorf("a traffic hour not on the hour: %+v", r)
		}
	}
	// a read again changes nothing (idempotent)
	if _, err := c.AgentSync(ctx, h.name); err != nil {
		t.Fatal(err)
	}
	if tr2, _ := c.TrafficStatus(ctx, h.name); tr2.RX != tr.RX || tr2.TX != tr.TX {
		t.Errorf("a second sync changed the figures: %+v -> %+v", tr, tr2)
	}
	// vnstat ranks below the service: a vnstat figure is overwritten by the next apply
	if err := c.Store.SetTrafficMonth(ctx, qagMonth(c, h.name, 7, 8, traffic.SourceVnstat)); err != nil {
		t.Fatal(err)
	}
	if err := c.Traffic.ApplyAgent(ctx, h.name); err != nil {
		t.Fatal(err)
	}
	if tr3, _ := c.TrafficStatus(ctx, h.name); tr3.Source != traffic.SourceAgent || tr3.RX != tr.RX {
		t.Errorf("vnstat should not beat the service: %+v", tr3)
	}
	// a manual calibration ranks above it and stays
	if err := c.TrafficCalibrate(ctx, h.name, 123_456_789); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AgentSync(ctx, h.name); err != nil {
		t.Fatal(err)
	}
	tr4, _ := c.TrafficStatus(ctx, h.name)
	if tr4.Source != traffic.SourceManual {
		t.Errorf("manual calibration lost to the service: %+v", tr4)
	}
}
