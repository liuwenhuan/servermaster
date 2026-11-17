package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// End-to-end run of the agent.* actions against the real core and the dev/fleet containers (they need cron running in
// the containers; the test starts it). Skips when the fleet is not there.

var qagaPorts = map[string]int{"debian": 2201, "ubuntu": 2202, "rocky": 2203, "alpine": 2204}

func qagaSSH(t *testing.T, port int, cmd string) string {
	t.Helper()
	key, _ := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	out, _ := exec.Command("ssh", "-i", key, "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
		"-o", "ConnectTimeout=5", "-p", fmt.Sprint(port), "root@127.0.0.1", cmd).CombinedOutput()
	return strings.TrimSpace(string(out))
}

func qagaEnv(t *testing.T) *Env {
	t.Helper()
	if os.Getenv("VPSM_FLEET_E2E") == "" {
		t.Skip("set VPSM_FLEET_E2E=1 to run the host monitoring end-to-end tests against dev/fleet")
	}
	key, err := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range qagaPorts {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", p), time.Second)
		if err != nil {
			t.Skip("dev fleet not running")
		}
		c.Close()
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	i := 0
	for name, port := range qagaPorts {
		i++
		if err := st.SaveServer(context.Background(), store.Server{ID: name, Alias: name, Host: "127.0.0.1", Port: port, Username: "root", AuthType: "key", KeyPath: key, Sort: i}); err != nil {
			t.Fatal(err)
		}
		qagaSSH(t, port, `pidof crond cron >/dev/null 2>&1 || { crond -b 2>/dev/null || crond 2>/dev/null || cron 2>/dev/null; }`)
	}
	if _, err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &Env{Core: c, Host: &fakeHost{}}
}

func TestQagActionsFleet(t *testing.T) {
	env := qagaEnv(t)
	t.Cleanup(func() {
		for _, p := range qagaPorts {
			qagaSSH(t, p, `rm -rf /usr/local/lib/vpsmaster /etc/vpsmaster /var/lib/vpsmaster /run/vpsmaster /etc/cron.d/vpsmaster-agent`)
		}
		qagaSSH(t, qagaPorts["alpine"], `sed -i '/ServerMaster agent/,/END ServerMaster agent/d' /etc/crontabs/root`)
	})
	// start from nothing
	if _, _, _, err := agentCall(t, env, "agent.uninstall", `{"servers":["debian","ubuntu","rocky","alpine"],"delete_data":true}`); err != nil {
		t.Fatal(err)
	}
	data, sum, _, err := agentCall(t, env, "agent.status", `{"refresh":true}`)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("status (none installed): %s", sum)
	for name, v := range data {
		if v.(map[string]any)["installed"] == true {
			t.Errorf("%s says installed", name)
		}
	}

	// install on all four at once
	data, sum, asked, err := agentCall(t, env, "agent.install", `{"servers":["debian","ubuntu","rocky","alpine"]}`)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("install: %s (approvals: %d) %v", sum, asked, data)
	if asked != 1 || !strings.HasPrefix(sum, "4") {
		t.Errorf("install summary %q, approvals %d", sum, asked)
	}
	data, sum, _, err = agentCall(t, env, "agent.status", `{"refresh":true}`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(data)
	t.Logf("status: %s\n%s", sum, b)
	for name := range qagaPorts {
		m, _ := data[name].(map[string]any)
		if m["installed"] != true || m["scheduler"] != "cron" {
			t.Errorf("%s after the install: %v", name, m)
		}
	}

	// configure one host on its own, then the global default
	data, sum, asked, err = agentCall(t, env, "agent.configure", `{"servers":["alpine"],"custom_targets":["192.0.2.1"],"net_interval_s":60,"th_cpu":70}`)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("configure alpine: %s %v (approvals %d)", sum, data, asked)
	conf := qagaSSH(t, qagaPorts["alpine"], `grep -v '^#' /etc/vpsmaster/agent.conf`)
	if !strings.Contains(conf, "custom_targets=192.0.2.1") || !strings.Contains(conf, "th_cpu=70") {
		t.Errorf("alpine agent.conf:\n%s", conf)
	}
	if conf := qagaSSH(t, qagaPorts["debian"], `grep -v '^#' /etc/vpsmaster/agent.conf`); strings.Contains(conf, "192.0.2.1") {
		t.Errorf("debian got alpine's own configuration:\n%s", conf)
	}
	if _, _, _, err := agentCall(t, env, "agent.configure", `{"th_mem":88}`); err != nil {
		t.Fatal(err)
	}
	for name, port := range qagaPorts {
		conf := qagaSSH(t, port, `grep -v '^#' /etc/vpsmaster/agent.conf`)
		if name == "alpine" { // it has its own setting: a global change must not touch it
			if !strings.Contains(conf, "th_mem=90") || !strings.Contains(conf, "th_cpu=70") {
				t.Errorf("alpine (own setting) was changed by the global one:\n%s", conf)
			}
		} else if !strings.Contains(conf, "th_mem=88") {
			t.Errorf("%s did not get the global change:\n%s", name, conf)
		}
	}
	// bad arguments are refused before anything runs
	for _, bad := range []string{`{"net_interval_s":45}`, `{"internet_targets":["a b;rm -rf /"]}`, `{"route_targets":["1.1.1.1","2.2.2.2","3.3.3.3","4.4.4.4","5.5.5.5","6.6.6.6"]}`, `{"th_cpu":0}`} {
		if _, _, _, err := agentCall(t, env, "agent.configure", bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}

	// a custom target that never answers: two checks at a later (simulated) time give a target_down event
	now := time.Now().Unix()
	qagaSSH(t, qagaPorts["alpine"], fmt.Sprintf(`for d in 120 180 240; do VPSM_NOW=$(( %d + d )) /usr/local/lib/vpsmaster/agent.sh; done`, now))
	data, _, _, err = agentCall(t, env, "agent.status", `{"servers":["alpine"],"refresh":true}`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(data)
	t.Logf("alpine status: %s", b)
	data, sum, _, err = agentCall(t, env, "agent.events", `{"server":"alpine","days":1,"kinds":["target_down","agent_start"],"samples":true}`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(data)
	t.Logf("events: %s\n%s", sum, b)
	if !strings.Contains(string(b), "target_down") || !strings.Contains(string(b), "192.0.2.1") {
		t.Errorf("no target_down for the dead target")
	}
	// min_level warn leaves the info events out
	data, _, _, err = agentCall(t, env, "agent.events", `{"server":"alpine","days":1,"min_level":"warn"}`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(data)
	if strings.Contains(string(b), "agent_start") {
		t.Errorf("min_level warn returned info events: %s", b)
	}

	// uninstall, keeping the data on two hosts and deleting it on the others
	if _, sum, asked, err = agentCall(t, env, "agent.uninstall", `{"servers":["debian","ubuntu"]}`); err != nil {
		t.Fatal(err)
	}
	t.Logf("uninstall (keep): %s asked %d", sum, asked)
	if out := qagaSSH(t, qagaPorts["debian"], `ls /var/lib/vpsmaster | tr '\n' ' '`); !strings.Contains(out, "events.tsv") {
		t.Errorf("data should stay: %q", out)
	}
	if _, _, _, err = agentCall(t, env, "agent.uninstall", `{"servers":["rocky","alpine"],"delete_data":true}`); err != nil {
		t.Fatal(err)
	}
	if out := qagaSSH(t, qagaPorts["alpine"], `ls -d /var/lib/vpsmaster /usr/local/lib/vpsmaster 2>&1 | grep -vc "No such"`); out != "0" {
		t.Errorf("alpine leftovers: %q", out)
	}
	data, _, _, _ = agentCall(t, env, "agent.status", `{"refresh":true}`)
	for name, v := range data {
		if v.(map[string]any)["installed"] == true {
			t.Errorf("%s still installed", name)
		}
	}
}
