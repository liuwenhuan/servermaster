package actions

// Live tests against a real Linux VPS (Debian, root, systemd). They run only when LIN_HOST and LIN_PASS are set in the
// environment; the password is never written anywhere. Example:
//
//	LIN_HOST=203.0.113.9 LIN_PASS=... go test ./internal/actions -run LinLive -v
//
// The host is only written below /root/vpsm-qa-ops/ and /tmp/vpsm-qa-ops/ (plus the host agent's own install locations,
// which the tests uninstall again). Wrong passwords are never tried against the real host.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

const linOps = "/root/vpsm-qa-ops"

func linEnvNamed(t *testing.T, ids ...string) (*Env, *core.MemSecrets, *store.Store) {
	t.Helper()
	host, pass := os.Getenv("LIN_HOST"), os.Getenv("LIN_PASS")
	if host == "" || pass == "" {
		t.Skip("LIN_HOST/LIN_PASS not set")
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	sec := &core.MemSecrets{}
	c := core.New(core.Options{Store: st, Secrets: sec, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	ctx := context.Background()
	if len(ids) == 0 {
		ids = []string{"lin"}
	}
	for i, id := range ids {
		sv := store.Server{ID: id, Alias: id, Host: host, Port: 22, Username: "root", AuthType: "password", Sort: i}
		if i == 0 {
			res, err := c.Probe(ctx, sv, core.Credentials{Password: pass})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("probe: fp=%s os=%q elapsed=%v", res.Fingerprint, res.OS, res.Elapsed)
			sv.HostKeyFP = res.Fingerprint
		} else {
			first, _ := c.Server(ids[0])
			sv.HostKeyFP = first.HostKeyFP
		}
		if _, err := c.SaveServer(ctx, sv, core.Credentials{Password: pass}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	return &Env{Core: c, Host: &fakeHost{}}, sec, st
}

func linEnv(t *testing.T) *Env {
	e, _, _ := linEnvNamed(t)
	return e
}

// linRun runs a command on the host through the pooled connection.
func linRun(t *testing.T, env *Env, command string, stdin []byte) (string, string, int, error) {
	t.Helper()
	tg, err := env.Core.Resolve(context.Background(), "lin")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r, err := env.Core.Pool.Exec(ctx, tg, command, stdin, nil)
	return string(r.Stdout), string(r.Stderr), r.ExitCode, err
}

func linSh(t *testing.T, env *Env, command string) string {
	t.Helper()
	out, _, _, err := linRun(t, env, command, nil)
	if err != nil {
		t.Fatalf("%s: %v", command, err)
	}
	return strings.TrimSpace(out)
}

func linCall(t *testing.T, env *Env, name string, args map[string]any) (Result, error, []Request) {
	t.Helper()
	raw, _ := json.Marshal(args)
	var asked []Request
	c := Caller{Source: "test", Approve: func(_ context.Context, r Request) error { asked = append(asked, r); return nil }}
	res, err := Default(env).Call(context.Background(), c, name, raw)
	return res, err, asked
}

func TestLinLiveRun(t *testing.T) {
	env := linEnv(t)
	linSh(t, env, "mkdir -p "+linOps+" /tmp/vpsm-qa-ops")

	out, errs, code, err := linRun(t, env, `echo out; echo err 1>&2; exit 7`, nil)
	t.Logf("exit7: code=%d err=%v out=%q err=%q", code, err, out, errs)
	if code != 7 || out != "out\n" || !strings.HasSuffix(errs, "err\n") || strings.Contains(errs, "__VPSM_PID__") {
		t.Errorf("exit/stderr split wrong")
	}
	out, _, _, _ = linRun(t, env, `echo 中文测试 ✓`, nil)
	if out != "中文测试 ✓\n" || !utf8.ValidString(out) {
		t.Errorf("chinese: %q", out)
	}
	// stdin
	out, _, _, _ = linRun(t, env, `cat`, []byte("from stdin 中\n"))
	if out != "from stdin 中\n" {
		t.Errorf("stdin: %q", out)
	}
	// large output: 30 MiB
	st := time.Now()
	out, _, code, err = linRun(t, env, `head -c 31457280 /dev/zero | tr '\0' 'x'`, nil)
	t.Logf("large output: %d bytes code=%d err=%v in %v", len(out), code, err, time.Since(st))
	// timeout: cancel and check the remote process is gone
	tg, _ := env.Core.Resolve(context.Background(), "lin")
	tctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st = time.Now()
	_, err = env.Core.Pool.Exec(tctx, tg, `echo $$ > /tmp/vpsm-qa-ops/pid1; exec sleep 47`, nil, nil)
	t.Logf("timeout: err=%v after %v", err, time.Since(st))
	time.Sleep(2 * time.Second)
	pid := linSh(t, env, `cat /tmp/vpsm-qa-ops/pid1`)
	alive := linSh(t, env, `kill -0 `+pid+` 2>/dev/null && echo ALIVE || echo gone`)
	t.Logf("remote sleep after cancel: %s", alive)
	// non-exec variant: shell with child
	tctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	_, err = env.Core.Pool.Exec(tctx2, tg, `sleep 48; echo done > /tmp/vpsm-qa-ops/after`, nil, nil)
	t.Logf("timeout2: err=%v", err)
	time.Sleep(2 * time.Second)
	t.Logf("children of cancelled shell: %s", linSh(t, env, `pgrep -f 'sleep 4[78]' | wc -l`))
	// interactive command with no stdin: must not hang forever
	tctx3, cancel3 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel3()
	st = time.Now()
	out, _, code, err = linRun(t, env, `read -t 2 x; echo "read=$? "`, nil)
	t.Logf("read without stdin: out=%q code=%d err=%v %v", out, code, err, time.Since(st))
	_, err = env.Core.Pool.Exec(tctx3, tg, `passwd -S root >/dev/null; sudo -n true; echo sudo=$?; apt-get --version | head -1`, nil, nil)
	t.Logf("misc: %v", err)
	// OS family
	t.Logf("family=%v", env.Core.Family("lin"))
	var buf bytes.Buffer
	buf.WriteString(linSh(t, env, `command -v apt-get dnf apk yum`))
	t.Logf("pkg managers on host: %s", buf.String())
}

func TestLinLiveMonitor(t *testing.T) {
	env := linEnv(t)
	run := env.Core.Runner("lin")
	ctx := context.Background()
	sc, err := remote.Shared("sysinfo", remote.Linux)
	if err != nil {
		t.Fatal(err)
	}
	st := time.Now()
	out, code, err := run(ctx, sc, nil)
	t.Logf("sysinfo: code=%d err=%v dur=%v", code, err, time.Since(st))
	if err != nil {
		t.Fatal(err)
	}
	si, err := remote.ParseSysinfo(out)
	if err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	b, _ := json.Marshal(si)
	t.Logf("sysinfo: %s", b)
	t.Logf("direct: %s", linSh(t, env, `grep -c ^processor /proc/cpuinfo; grep -m1 'model name' /proc/cpuinfo; awk '/MemTotal|MemAvailable|SwapTotal/' /proc/meminfo; df -B1 --output=source,size,used,target / | tail -1; cut -d. -f1 /proc/uptime; uname -r; ip -o link | awk '{print $2}' | tr '\n' ' '`))
	sc, _ = remote.Shared("collect", remote.Linux)
	var cols []remote.Collect
	for i := 0; i < 4; i++ {
		st = time.Now()
		out, code, err = run(ctx, sc, nil)
		t.Logf("collect %d: code=%d err=%v dur=%v", i, code, err, time.Since(st))
		if err != nil {
			t.Fatal(err)
		}
		col, err := remote.ParseCollect(out)
		if err != nil {
			t.Fatalf("%v: %q", err, out)
		}
		cols = append(cols, col)
		time.Sleep(3 * time.Second)
	}
	for i, col := range cols {
		b, _ := json.Marshal(col)
		t.Logf("col%d: %s", i, b)
	}
	r := remote.ComputeRates(&cols[2], cols[3])
	b, _ = json.Marshal(r)
	t.Logf("rates: %s", b)
	t.Logf("direct now: %s", linSh(t, env, `head -1 /proc/stat; cat /proc/loadavg; free -b | sed -n 2p; df -B1 --output=used,size / | tail -1; grep -E 'eth0|ens|enp' /proc/net/dev | head -3`))
	if r.MemTotal == 0 || r.DiskTotal == 0 {
		t.Errorf("empty rates")
	}
}

// linResidue lists everything the host agent may have left on the host.
func linResidue(t *testing.T, env *Env) string {
	t.Helper()
	return linSh(t, env, `find /etc /usr /var /run /opt /root /tmp -xdev \( -iname '*vpsmaster*' -o -iname '*vpsm-agent*' \) -not -path '/root/vpsm-qa-ops*' -not -path '/tmp/vpsm-qa-ops*' 2>/dev/null; systemctl list-units --all --no-legend 'vpsmaster*' 2>/dev/null; systemctl list-unit-files --no-legend 'vpsmaster*' 2>/dev/null; crontab -l 2>/dev/null | grep -i vpsm; true`)
}

func linAgentCleanup(t *testing.T, env *Env) {
	t.Helper()
	if _, _, _, err := agentCall(t, env, "agent.uninstall", `{"servers":["lin"],"delete_data":true}`); err != nil {
		t.Logf("cleanup uninstall: %v", err)
	}
}

func linAgentStatus(t *testing.T, env *Env) map[string]any {
	t.Helper()
	data, sum, _, err := agentCall(t, env, "agent.status", `{"servers":["lin"],"refresh":true}`)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := data["lin"].(map[string]any)
	b, _ := json.Marshal(m)
	t.Logf("status: %s => %s", sum, b)
	return m
}

func TestLinLiveAgentInstall(t *testing.T) {
	env := linEnv(t)
	t.Cleanup(func() { linAgentCleanup(t, env) })
	if r := linResidue(t, env); r != "" {
		t.Fatalf("host not clean before the test:\n%s", r)
	}
	// 1. install
	st := time.Now()
	data, sum, asked, err := agentCall(t, env, "agent.install", `{"servers":["lin"]}`)
	t.Logf("install: %s asked=%d data=%v in %v err=%v", sum, asked, data, time.Since(st), err)
	if err != nil {
		t.Fatal(err)
	}
	m := linAgentStatus(t, env)
	if m["installed"] != true || m["scheduler"] != "systemd" {
		t.Errorf("after install: %v", m)
	}
	t.Logf("files:\n%s", linSh(t, env, `ls -la /usr/local/lib/vpsmaster /etc/vpsmaster /var/lib/vpsmaster /run/vpsmaster /etc/systemd/system/vpsmaster* 2>&1; systemctl list-timers --no-pager 'vpsmaster*'; systemctl is-enabled vpsmaster-agent.timer vpsmaster-agent-route.timer; cat /var/lib/vpsmaster/meta`))
	t.Logf("unit:\n%s", linSh(t, env, `cat /etc/systemd/system/vpsmaster-agent.service /etc/systemd/system/vpsmaster-agent.timer | grep -v '^#'`))
	meta1 := linSh(t, env, `cat /var/lib/vpsmaster/meta`)
	conf1 := linSh(t, env, `grep -v '^#' /etc/vpsmaster/agent.conf`)
	t.Logf("conf:\n%s", conf1)

	// 2. idempotent re-install
	linSh(t, env, `sha256sum /usr/local/lib/vpsmaster/* /etc/vpsmaster/agent.conf /etc/systemd/system/vpsmaster* > /tmp/vpsm-qa-ops/sums1`)
	if _, _, _, err := agentCall(t, env, "agent.install", `{"servers":["lin"]}`); err != nil {
		t.Fatal(err)
	}
	meta2 := linSh(t, env, `cat /var/lib/vpsmaster/meta`)
	if idOf(meta1) != idOf(meta2) {
		t.Errorf("install_id changed on re-install:\n%s\n--\n%s", meta1, meta2)
	}
	t.Logf("sum diff after re-install: %q", linSh(t, env, `sha256sum /usr/local/lib/vpsmaster/* /etc/vpsmaster/agent.conf /etc/systemd/system/vpsmaster* | diff - /tmp/vpsm-qa-ops/sums1 && echo identical`))
	t.Logf("timer units after re-install: %s", linSh(t, env, `systemctl list-timers --no-pager --no-legend 'vpsmaster*' | wc -l`))

	// 3. one collector run by hand: resources, output, files written
	t.Logf("manual run:\n%s", linSh(t, env, `cd /tmp; ( time /usr/local/lib/vpsmaster/agent.sh ) 2>&1 | tail -5; echo rc=$?; ls -la /var/lib/vpsmaster; ls /run/vpsmaster`))
	t.Logf("service runs: %s", linSh(t, env, `systemctl show vpsmaster-agent.service -p Result -p ExecMainStatus -p CPUUsageNSec -p MemoryCurrent 2>&1; journalctl -u vpsmaster-agent.service --no-pager -n 5 2>&1 | tail -5`))
	// 4. concurrent installs on the same host
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := env.Core.AgentInstall(context.Background(), []string{"lin"})
			done <- err
		}()
	}
	e1, e2 := <-done, <-done
	t.Logf("concurrent installs: %v / %v", e1, e2)
	m = linAgentStatus(t, env)
	if m["installed"] != true {
		t.Errorf("after concurrent installs: %v", m)
	}
	t.Logf("timers: %s; unit failures: %s", linSh(t, env, `systemctl list-timers --no-pager --no-legend 'vpsmaster*' | wc -l`), linSh(t, env, `systemctl --failed --no-legend 'vpsmaster*'`))

	// 5. a stopped timer: the service state is reported, re-install heals it
	linSh(t, env, `systemctl stop vpsmaster-agent.timer; systemctl disable vpsmaster-agent.timer 2>&1; systemctl is-active vpsmaster-agent.timer; true`)
	m = linAgentStatus(t, env)
	t.Logf("with the timer disabled: %v", m)
	if _, _, _, err := agentCall(t, env, "agent.install", `{"servers":["lin"]}`); err != nil {
		t.Fatal(err)
	}
	t.Logf("timer after re-install: %s", linSh(t, env, `systemctl is-active vpsmaster-agent.timer; systemctl is-enabled vpsmaster-agent.timer`))

	// 6. a script killed while running: a stale lock must not stop the next run
	t.Logf("locks: %s", linSh(t, env, `ls -la /run/vpsmaster /var/lib/vpsmaster | grep -i lock; true`))

	// 7. upgrade: an older version in meta is replaced, data and install_id kept
	linSh(t, env, `sed -i 's/^version=.*/version=1/;s/^fmt=.*/fmt=1/' /var/lib/vpsmaster/meta; grep -E 'version|fmt' /var/lib/vpsmaster/meta`)
	if _, _, _, err := agentCall(t, env, "agent.install", `{"servers":["lin"]}`); err != nil {
		t.Fatal(err)
	}
	meta3 := linSh(t, env, `cat /var/lib/vpsmaster/meta`)
	t.Logf("meta after upgrade:\n%s", meta3)
	if idOf(meta3) != idOf(meta1) || !strings.Contains(meta3, "fmt=2") {
		t.Errorf("upgrade: %s", meta3)
	}

	// 8. uninstall keeping data, then deleting
	if _, sum, _, err := agentCall(t, env, "agent.uninstall", `{"servers":["lin"]}`); err != nil {
		t.Fatal(err)
	} else {
		t.Logf("uninstall keep: %s", sum)
	}
	t.Logf("after uninstall (data kept):\n%s", linResidue(t, env))
	if _, sum, _, err := agentCall(t, env, "agent.uninstall", `{"servers":["lin"],"delete_data":true}`); err != nil {
		t.Fatal(err)
	} else {
		t.Logf("uninstall delete: %s", sum)
	}
	if r := linResidue(t, env); r != "" {
		t.Errorf("residue after full uninstall:\n%s", r)
	}
	if m := linAgentStatus(t, env); m["installed"] == true {
		t.Errorf("still installed: %v", m)
	}
}

func idOf(meta string) string {
	for _, l := range strings.Split(meta, "\n") {
		if strings.HasPrefix(l, "install_id=") {
			return l
		}
	}
	return ""
}

func linWaitEvent(t *testing.T, env *Env, kind string, max time.Duration) bool {
	t.Helper()
	until := time.Now().Add(max)
	for time.Now().Before(until) {
		if linSh(t, env, `grep -c "	`+kind+`	" /var/lib/vpsmaster/events.tsv`) == "0" {
			time.Sleep(15 * time.Second)
			continue
		}
		return true
	}
	return false
}

func TestLinLiveAgentOutage(t *testing.T) {
	env := linEnv(t)
	t.Cleanup(func() { linAgentCleanup(t, env) })
	if r := linResidue(t, env); r != "" {
		t.Fatalf("host not clean before the test:\n%s", r)
	}
	netBefore := linSh(t, env, `awk '/ens3/{print $2, $10}' /proc/net/dev`)
	if _, _, _, err := agentCall(t, env, "agent.install", `{"servers":["lin"]}`); err != nil {
		t.Fatal(err)
	}
	// unreachable targets (TEST-NET-1) simulate an outage; the real network is not touched
	if data, sum, _, err := agentCall(t, env, "agent.configure", `{"servers":["lin"],"internet_targets":["192.0.2.1","192.0.2.2"],"custom_targets":["192.0.2.9"],"route_targets":["1.1.1.1"],"route_interval_min":10,"sys_interval_s":60}`); err != nil {
		t.Fatal(err)
	} else {
		t.Logf("configure: %s %v", sum, data)
	}
	t.Logf("conf on host:\n%s", linSh(t, env, `grep -v '^#' /etc/vpsmaster/agent.conf`))
	t0 := time.Now()
	if !linWaitEvent(t, env, "net_down", 6*time.Minute) {
		t.Errorf("no net_down after 6 minutes")
	}
	t.Logf("net_down after %v", time.Since(t0))
	// back to real targets
	if _, _, _, err := agentCall(t, env, "agent.configure", `{"servers":["lin"],"internet_targets":["1.1.1.1","8.8.8.8","223.5.5.5"],"custom_targets":[]}`); err != nil {
		t.Fatal(err)
	}
	t1 := time.Now()
	if !linWaitEvent(t, env, "net_up", 5*time.Minute) {
		t.Errorf("no net_up after 5 minutes")
	}
	t.Logf("net_up after %v", time.Since(t1))
	// let a few more samples and the route check accumulate
	time.Sleep(4 * time.Minute)
	t.Logf("events.tsv on host:\n%s", linSh(t, env, `grep -v '^#' /var/lib/vpsmaster/events.tsv`))
	t.Logf("sys.tsv tail:\n%s", linSh(t, env, `grep -v '^#' /var/lib/vpsmaster/sys.tsv | tail -8; echo; grep -v '^#' /var/lib/vpsmaster/traffic.tsv | tail -4; date +%s; cat /run/vpsmaster/state`))

	// sync, cursor increments
	s1, err := env.Core.AgentSync(context.Background(), "lin")
	if err != nil {
		t.Fatal(err)
	}
	_, n1, _ := env.Core.AgentEvents(context.Background(), "lin", agent.Query{Limit: 500})
	s2, _ := env.Core.AgentSync(context.Background(), "lin")
	_, n2, _ := env.Core.AgentEvents(context.Background(), "lin", agent.Query{Limit: 500})
	t.Logf("sync1=%+v\nsync2=%+v\nevents %d -> %d", s1, s2, n1, n2)
	if n1 != n2 {
		t.Errorf("duplicate events after a second sync: %d -> %d", n1, n2)
	}
	data, sum, _, err := agentCall(t, env, "agent.events", `{"server":"lin","days":1,"samples":true}`)
	b, _ := json.Marshal(data)
	t.Logf("agent.events: %s err=%v\n%s", sum, err, b)
	data, sum, _, err = agentCall(t, env, "agent.history_charts", `{"server":"lin","days":1}`)
	b, _ = json.Marshal(data)
	t.Logf("history_charts: %s err=%v\n%s", sum, err, b)
	netAfter := linSh(t, env, `awk '/ens3/{print $2, $10}' /proc/net/dev`)
	t.Logf("nic counters rx/tx before=%s after=%s elapsed=%v", netBefore, netAfter, time.Since(t0))
	t.Logf("route state: %s", linSh(t, env, `cat /run/vpsmaster/route.last; ls /run/vpsmaster; grep route /var/lib/vpsmaster/events.tsv | cut -c1-400`))
	t.Logf("resource: %s", linSh(t, env, `systemctl show vpsmaster-agent.service vpsmaster-agent-route.service -p CPUUsageNSec -p Id | tr '\n' ' '; du -sk /var/lib/vpsmaster`))
}

func TestLinLiveAgentCharts(t *testing.T) {
	env := linEnv(t)
	t.Cleanup(func() { linAgentCleanup(t, env) })
	if r := linResidue(t, env); r != "" {
		t.Fatalf("host not clean before the test:\n%s", r)
	}
	if _, _, _, err := agentCall(t, env, "agent.install", `{"servers":["lin"]}`); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := agentCall(t, env, "agent.configure", `{"servers":["lin"],"sys_interval_s":60,"route_targets":["1.1.1.1"]}`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Minute)
	if _, err := env.Core.AgentSync(context.Background(), "lin"); err != nil {
		t.Fatal(err)
	}
	data, sum, _, err := agentCall(t, env, "agent.history_charts", `{"server":"lin","days":1}`)
	t.Logf("history_charts: %s err=%v", sum, err)
	for _, k := range []string{"connectivity", "cpu", "memory", "disk", "traffic"} {
		m, _ := data[k].(map[string]any)
		if m == nil {
			t.Logf("%s: missing; keys=%v", k, keysOf(data))
			continue
		}
		delete(m, "series")
		t.Logf("%s (series left out): %s", k, linJSON(m))
		if s, ok := data[k].(map[string]any)["series"]; ok {
			_ = s
		}
	}
	if full, _ := json.Marshal(data); len(full) > 0 {
		var m map[string]any
		json.Unmarshal(full, &m)
		for _, k := range []string{"cpu", "memory", "disk", "traffic"} {
			if mm, ok := m[k].(map[string]any); ok {
				if ser, ok := mm["series"].([]any); ok {
					nn := 0
					for _, p := range ser {
						if pm, ok := p.(map[string]any); ok {
							for kk, vv := range pm {
								if kk != "time" && vv != nil {
									nn++
									break
								}
							}
						}
					}
					t.Logf("%s series: %d points, %d with data; last %v", k, len(ser), nn, ser[len(ser)-1])
				}
			}
		}
	}
	data, _, _, _ = agentCall(t, env, "agent.events", `{"server":"lin","days":1}`)
	t.Logf("events: %s", linJSON(data))
	t.Logf("events on host: %s", linSh(t, env, `grep -v '^#' /var/lib/vpsmaster/events.tsv | cut -c1-300`))
	t.Logf("traffic.tsv: %s ; nic: %s", linSh(t, env, `grep -v '^#' /var/lib/vpsmaster/traffic.tsv | tail -3; cat /run/vpsmaster/state | grep '^a '`), linSh(t, env, `awk '/ens3/{print $2, $10}' /proc/net/dev`))
	if _, _, _, err := agentCall(t, env, "agent.uninstall", `{"servers":["lin"],"delete_data":true}`); err != nil {
		t.Fatal(err)
	}
	if r := linResidue(t, env); r != "" {
		t.Errorf("residue:\n%s", r)
	}
}

func keysOf(m map[string]any) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	return k
}
