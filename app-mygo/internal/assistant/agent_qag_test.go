package assistant

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The assistant drives the host monitoring actions on a real core and the alpine container of dev/fleet (opt in with
// VPSM_FLEET_E2E=1): install (approval asked), status with a refresh, an event search, then uninstall with delete_data.
func TestQagAssistantAgentFleet(t *testing.T) {
	if os.Getenv("VPSM_FLEET_E2E") == "" {
		t.Skip("set VPSM_FLEET_E2E=1 to run against dev/fleet")
	}
	key, _ := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if c, err := net.DialTimeout("tcp", "127.0.0.1:2204", time.Second); err != nil {
		t.Skip("dev fleet not running")
	} else {
		c.Close()
	}
	ssh := func(cmd string) string {
		out, _ := exec.Command("ssh", "-i", key, "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR", "-p", "2204", "root@127.0.0.1", cmd).CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	ssh(`pidof crond >/dev/null || crond -b`)
	st, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	if err := st.SaveServer(context.Background(), store.Server{ID: "alpine", Alias: "alpine", Host: "127.0.0.1", Port: 2204, Username: "root", AuthType: "key", KeyPath: key}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ssh(`rm -rf /usr/local/lib/vpsmaster /etc/vpsmaster /var/lib/vpsmaster /run/vpsmaster; sed -i '/ServerMaster agent/,/END ServerMaster agent/d' /etc/crontabs/root`)
	})
	c.AgentUninstall(context.Background(), []string{"alpine"}, true)
	reg := actions.Default(&actions.Env{Core: c})

	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "agent", `{"op":"install","servers":["alpine"]}`)}},
		{calls: []llm.ToolCall{toolCall("2", "agent", `{"op":"status","servers":["alpine"],"refresh":true}`)}},
		{calls: []llm.ToolCall{toolCall("3", "agent", `{"op":"events","server":"alpine","days":1}`)}},
		{calls: []llm.ToolCall{toolCall("4", "agent", `{"op":"uninstall","servers":["alpine"],"delete_data":true}`)}},
		{text: "done"},
	}
	s := newActionSession(t, steps, reg, nil, Scope{Kind: ScopeAll})
	l := drive(t, s, "install the host monitoring service on alpine, show me what it recorded, then remove it with its data", true, "")
	if l.confirm != 2 {
		t.Errorf("confirmations: %d, want 2 (install, uninstall)", l.confirm)
	}
	if es := toolErrors(l); len(es) != 0 {
		t.Errorf("tool errors: %v", es)
	}
	var sums []string
	for _, e := range l.events {
		if e.Kind == EvToolResult {
			sums = append(sums, e.Summary)
		}
	}
	t.Logf("summaries: %v", sums)
	var joined string
	for _, m := range s.Sent() {
		joined += m.Content + "\n"
	}
	for _, want := range []string{`"installed":true`, "agent_start", "新安装"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the model never saw %q", want)
		}
	}
	if strings.Contains(joined, "127.0.0.1") && !strings.Contains(joined, "‹") {
		t.Logf("note: the real address reached the model's messages (it appears in the targets of the default configuration only if redaction missed it)")
	}
	if out := ssh(`ls -d /var/lib/vpsmaster /usr/local/lib/vpsmaster 2>&1 | grep -vc "No such"`); out != "0" {
		t.Errorf("leftovers on the host: %s", fmt.Sprint(out))
	}
}
