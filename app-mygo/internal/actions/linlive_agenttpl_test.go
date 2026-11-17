package actions

// Live test of the three host-monitoring command templates (agent-install, agent-configure, agent-uninstall) run as
// templates, compared with the agent.* actions. Needs LIN_HOST and LIN_KEY.

import (
	"strings"
	"testing"
	"time"
)

func linPairs(t *testing.T, out string) string {
	t.Helper()
	i := strings.LastIndex(out, "__VPSM_RESULT__")
	if i < 0 {
		return "(no result line) " + out
	}
	l := out[i:]
	if j := strings.IndexByte(l, '\n'); j >= 0 {
		l = l[:j]
	}
	return l
}

const linAgentFiles = `cd /; for f in /usr/local/lib/vpsmaster/agent.sh /usr/local/lib/vpsmaster/agent-route.sh /etc/vpsmaster/agent.conf /etc/systemd/system/vpsmaster-agent.service /etc/systemd/system/vpsmaster-agent.timer /etc/systemd/system/vpsmaster-agent-route.service /etc/systemd/system/vpsmaster-agent-route.timer; do printf '%s ' "$(stat -c '%a %U' $f 2>&1)"; sha256sum < $f 2>&1 | cut -c1-12; done; systemctl is-active vpsmaster-agent.timer vpsmaster-agent-route.timer | tr '\n' ' '; systemctl is-enabled vpsmaster-agent.timer vpsmaster-agent-route.timer | tr '\n' ' '`

func TestLinLiveAgentTemplates(t *testing.T) {
	env := linKeyEnv(t)
	linSh(t, env, "mkdir -p "+linOps)
	t.Cleanup(func() {
		linTplRun(t, env, "agent-uninstall", map[string]any{"删除历史数据": true}, 2*time.Minute)
		linSh(t, env, "rm -rf "+linOps+"/INJ")
	})
	if r := linResidue(t, env); r != "" {
		t.Fatalf("host not clean:\n%s", r)
	}
	run := func(id string, p map[string]any) (string, bool) {
		out, r, ok, err := linTplRun(t, env, id, p, 3*time.Minute)
		t.Logf("%s %v: err=%v parsed=%v ok=%v error=%q\n   %s", id, p, err, ok, r.OK, r.Error, linPairs(t, out))
		return out, ok && r.OK
	}
	// configure / uninstall before anything is installed
	if _, ok := run("agent-configure", map[string]any{"配置": "th_cpu=70"}); ok {
		t.Errorf("configure worked on a host without the service")
	}
	if out, ok := run("agent-uninstall", nil); !ok {
		t.Logf("uninstall of nothing: ok=false (%s)", linPairs(t, out))
	}
	// install through the template
	if _, ok := run("agent-install", nil); !ok {
		t.Fatal("install failed")
	}
	tplFiles := linSh(t, env, linAgentFiles)
	t.Logf("files after the template install:\n%s", tplFiles)
	id1 := linSh(t, env, "grep ^install_id= /var/lib/vpsmaster/meta")
	// idempotent
	run("agent-install", nil)
	if id2 := linSh(t, env, "grep ^install_id= /var/lib/vpsmaster/meta"); id1 != id2 {
		t.Errorf("install_id changed on a repeated install: %s -> %s", id1, id2)
	}
	if got := linSh(t, env, linAgentFiles); got != tplFiles {
		t.Errorf("files changed on a repeated install:\n%s", got)
	}
	// install with a configuration, an upgrade without one keeps it
	run("agent-install", map[string]any{"配置": "th_cpu=71\ncustom_targets=192.0.2.9 192.0.2.10"})
	t.Logf("conf after install with a configuration:\n%s", linSh(t, env, "grep -v '^#' /etc/vpsmaster/agent.conf"))
	run("agent-install", nil)
	if c := linSh(t, env, "grep -E '^(th_cpu|custom_targets)=' /etc/vpsmaster/agent.conf"); !strings.Contains(c, "th_cpu=71") || !strings.Contains(c, "192.0.2.10") {
		t.Errorf("an upgrade without a configuration lost it: %q", c)
	}
	// configure: hostile and unknown lines are dropped, good ones written
	run("agent-configure", map[string]any{"配置": "internet_targets=192.0.2.1 192.0.2.2\nsys_interval_s=60\nth_cpu=70\nth_minutes=3\nroute_targets=1.1.1.1\ncustom_targets=x; touch " + linOps + "/INJ\nevil_key=1\nth_mem=9$(id)"})
	conf := linSh(t, env, "grep -v '^#' /etc/vpsmaster/agent.conf")
	t.Logf("conf after configure:\n%s", conf)
	if strings.Contains(conf, "evil_key") || strings.Contains(conf, "$(") || strings.Contains(conf, "touch") || !strings.Contains(conf, "th_cpu=70") || !strings.Contains(conf, "internet_targets=192.0.2.1 192.0.2.2") {
		t.Errorf("configure result wrong")
	}
	if linSh(t, env, "test -e "+linOps+"/INJ && echo INJECTED || echo clean") != "clean" {
		t.Errorf("configure executed a value")
	}
	// the new values take effect on the next runs: the unreachable internet targets give net_down
	t.Logf("waiting for the configuration to act (net_down expected)...")
	until := time.Now().Add(4 * time.Minute)
	for time.Now().Before(until) && linSh(t, env, `grep -c "	net_down	" /var/lib/vpsmaster/events.tsv`) == "0" {
		time.Sleep(15 * time.Second)
	}
	t.Logf("events: %s", linSh(t, env, "grep -v '^#' /var/lib/vpsmaster/events.tsv | cut -c1-200"))
	if linSh(t, env, `grep -c "	net_down	" /var/lib/vpsmaster/events.tsv`) == "0" {
		t.Errorf("the configuration did not take effect")
	}
	// empty configuration = defaults
	run("agent-configure", map[string]any{"配置": ""})
	t.Logf("conf after an empty configure:\n%s", linSh(t, env, "grep -v '^#' /etc/vpsmaster/agent.conf; echo '(end)'"))
	// parameter validation: a configuration longer than 2000 characters
	if _, _, ok, err := linTplRun(t, env, "agent-configure", map[string]any{"配置": strings.Repeat("a", 2001)}, time.Minute); ok || err == nil {
		t.Errorf("a 2001 character configuration was accepted (err=%v)", err)
	} else {
		t.Logf("2001 characters: %v", err)
	}
	// uninstall keeping the data, then reinstall picks the data up (same install_id)
	run("agent-uninstall", nil)
	t.Logf("after uninstall (data kept):\n%s", linResidue(t, env))
	run("agent-install", nil)
	if id3 := linSh(t, env, "grep ^install_id= /var/lib/vpsmaster/meta"); id3 != id1 {
		t.Logf("install_id after uninstall(keep)+install: %s (was %s)", id3, id1)
	}
	// uninstall deleting everything
	run("agent-uninstall", map[string]any{"删除历史数据": true})
	if r := linResidue(t, env); r != "" {
		t.Errorf("residue after the full uninstall:\n%s", r)
	}
	// the same through the actions: install, compare the files with the template run
	if _, _, _, err := agentCall(t, env, "agent.install", `{"servers":["lin"]}`); err != nil {
		t.Fatal(err)
	}
	if got := linSh(t, env, linAgentFiles); got != tplFiles {
		t.Errorf("template and action installs differ:\n%s\n--- vs ---\n%s", got, tplFiles)
	}
	agentCall(t, env, "agent.uninstall", `{"servers":["lin"],"delete_data":true}`)
	if r := linResidue(t, env); r != "" {
		t.Errorf("residue after the action uninstall:\n%s", r)
	}
}
