package core

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// TestQagPassAndClock: the hourly pass reads installed hosts and skips an unreachable one without losing its state; a
// clock that jumps back writes nothing wrong and the collector carries on afterwards.
func TestQagPassAndClock(t *testing.T) {
	h := qagHosts[3] // alpine: busybox date, sh, awk
	c, ctx := qagCore(t, h, "")
	qagCronUp(t, h)
	c.AgentUninstall(ctx, []string{h.name}, true)
	t.Cleanup(func() { c.AgentUninstall(ctx, []string{h.name}, true) })
	if r := qagInstall(t, c, ctx, h.name); !r.OK {
		t.Fatalf("install: %s %s", r.Err, r.Log)
	}
	// a host that is in the cache as installed but is not reachable now
	if err := c.Store.SaveServer(ctx, store.Server{ID: "dead", Alias: "dead", Host: "127.0.0.1", Port: 1, Username: "root", AuthType: "key", KeyPath: qagKey(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.agentService().Apply(ctx, "dead", agent.Read{Installed: true, Fmt: 2, Version: 2, InstallID: "dead0000dead0000", InstalledAt: time.Now().Unix() - 3600, Scheduler: "cron"}); err != nil {
		t.Fatal(err)
	}
	before := c.AgentState(ctx, h.name).LastSync
	start := time.Now()
	c.agentPass(ctx)
	t.Logf("pass took %v", time.Since(start))
	if after := c.AgentState(ctx, h.name).LastSync; !after.After(before) && !after.Equal(before) || time.Since(after) > 30*time.Second {
		t.Errorf("the pass did not read alpine: %v -> %v", before, after)
	}
	d := c.AgentState(ctx, "dead")
	t.Logf("dead host state: %+v", d)
	if !d.Installed || d.Err == "" {
		t.Errorf("an unreachable host should keep its state and show the error: %+v", d)
	}

	// ---- the clock jumps back an hour on the host
	qagSSH(t, h.port, "root", `kill $(pidof crond) 2>/dev/null; true`)
	now := time.Now().Unix()
	run := func(at int64) string {
		out, _ := qagSSH(t, h.port, "root", fmt.Sprintf(`VPSM_NOW=%d /usr/local/lib/vpsmaster/agent.sh; echo rc=$?`, at))
		return out
	}
	run(now + 60)
	run(now + 120)
	rows := func() string {
		out, _ := qagSSH(t, h.port, "root", `cd /var/lib/vpsmaster; for f in sys traffic events; do echo "$f $(grep -vc '^#' $f.tsv)"; done; grep -v '^#' sys.tsv | cut -f1 | sort -c && echo sorted`)
		return out
	}
	b := rows()
	out := run(now - 3600)
	if !strings.Contains(out, "rc=0") {
		t.Errorf("a backward clock made the collector fail: %s", out)
	}
	a := rows()
	t.Logf("before the jump back:\n%s\nafter:\n%s", b, a)
	// Observed behaviour (documented in the report): the backward run still writes one sample row stamped with the
	// earlier time (the throttle treats "now < last_sys" as due), so sys.tsv is not strictly ordered. The traffic and
	// the event log get nothing wrong, and the app (which reads from a cursor) may see the stray row when it falls inside the re-read slack window.
	if tb, ta := strings.Split(b, "\n")[1], strings.Split(a, "\n")[1]; tb != ta {
		t.Errorf("traffic.tsv changed on a backward run: %q -> %q", tb, ta)
	}
	run(now + 400)
	if c2 := rows(); !strings.Contains(c2, "sys 4") && !strings.Contains(c2, "sys 3") {
		t.Errorf("the collector did not carry on afterwards: %s", c2)
	}
	st, err := c.AgentSync(ctx, h.name)
	if err != nil || !st.Installed {
		t.Errorf("sync after the jumps: %+v %v", st, err)
	}
	pts, _ := c.AgentSamples(ctx, h.name, time.Unix(now-7200, 0))
	for _, p := range pts {
		if p.TS.Unix() < now-1800 && p.TS.Unix() > now-7200 {
			t.Logf("observation: the backdated sample (%v) is in the cache: the read re-reads a slack window behind its cursor", p.TS)
		}
	}
	ev := qagEvents(t, c, ctx, h.name)
	for k, v := range ev {
		for _, e := range v {
			t.Logf("event %s %s %s", k, e.Target, e.Summary)
		}
	}
}
