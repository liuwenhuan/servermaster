package core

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

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

// End-to-end checks of the host monitoring service against the real core and the containers of dev/fleet
// (debian 2201, ubuntu 2202, rocky 2203, alpine 2204). Every test skips when the fleet is not there.

type qagHost struct {
	name string
	port int
}

var qagHosts = []qagHost{{"debian", 2201}, {"ubuntu", 2202}, {"rocky", 2203}, {"alpine", 2204}}

func qagKey(t *testing.T) string {
	t.Helper()
	key, err := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func qagReachable(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// qagSSH runs a shell command on a container as the given user and returns the output and the exit code.
func qagSSH(t *testing.T, port int, user, cmd string) (string, int) {
	t.Helper()
	args := []string{"-i", qagKey(t), "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
		"-o", "ConnectTimeout=5", "-p", fmt.Sprint(port), user + "@127.0.0.1", cmd}
	out, err := exec.Command("ssh", args...).CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("ssh %d: %v", port, err)
	}
	return strings.TrimSpace(string(out)), code
}

// qagCore is a real Core with the given container saved as a key-auth server. user "" means root.
func qagCore(t *testing.T, h qagHost, user string) (*Core, context.Context) {
	t.Helper()
	if os.Getenv("VPSM_FLEET_E2E") == "" {
		t.Skip("set VPSM_FLEET_E2E=1 to run the host monitoring end-to-end tests (they install and remove the service on the dev/fleet containers, and take minutes)")
	}
	if !qagReachable(h.port) {
		t.Skipf("fleet %s not reachable", h.name)
	}
	if _, code := qagSSH(t, h.port, "root", "true"); code != 0 {
		t.Skipf("fleet %s: ssh failed", h.name)
	}
	if user == "" {
		user = "root"
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	c := New(Options{Store: st, Secrets: &MemSecrets{}, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	ctx := context.Background()
	if err := st.SaveServer(ctx, store.Server{ID: h.name, Alias: h.name, Host: "127.0.0.1", Port: h.port, Username: user, AuthType: "key", KeyPath: qagKey(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	return c, ctx
}

func qagInstall(t *testing.T, c *Core, ctx context.Context, id string) agent.OpResult {
	t.Helper()
	res, err := c.AgentInstall(ctx, []string{id})
	if err != nil || len(res) != 1 {
		t.Fatalf("install: %v %v", res, err)
	}
	return res[0]
}

func qagMonth(c *Core, id string, rx, tx int64, source string) store.TrafficMonth {
	return store.TrafficMonth{ServerID: id, PeriodStart: traffic.PeriodStart(time.Now(), 1).Format("2006-01-02"), RX: rx, TX: tx, Source: source, CalibratedAt: time.Now().Unix()}
}
