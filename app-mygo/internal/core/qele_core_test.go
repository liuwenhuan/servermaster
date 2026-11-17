package core

// Core.execOn and the built-in agent templates as a non-root user on the dev fleet's ubuntu container: qelenopw (key,
// passwordless sudo) and qelepw (password login on <container ip>:2222, sudo needs it). Skipped when they are missing
// (setup in sshx/qele_fleet_test.go).

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

const qelePW = `Qe1e-Pw'S3cret "$x`

func qeleCore(t *testing.T, pw string) *Core {
	t.Helper()
	key, _ := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if _, err := os.Stat(key); err != nil {
		t.Skip("dev fleet key not found")
	}
	out, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "vpsm-fleet-ubuntu-1").Output()
	ip := strings.TrimSpace(string(out))
	if err != nil || ip == "" {
		t.Skip("fleet not running")
	}
	if o, err := exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "sh", "-c", `id qelepw >/dev/null && printf "qelepw:%s\n" "$1" | chpasswd`, "sh", qelePW).CombinedOutput(); err != nil {
		t.Skipf("qelepw is not set up: %v %s", err, o)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	sec := &MemSecrets{}
	c := New(Options{Store: st, Secrets: sec, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	ctx := context.Background()
	for _, s := range []store.Server{
		{ID: "q-nopw", Alias: "q-nopw", Host: "127.0.0.1", Port: 2202, Username: "qelenopw", AuthType: "key", KeyPath: key},
		{ID: "q-pw", Alias: "q-pw", Host: ip, Port: 2222, Username: "qelepw", AuthType: "password"},
	} {
		if err := st.SaveServer(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	sec.Set(SecretKey("q-pw", "password"), []byte(pw))
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestQeleExecOnRoot(t *testing.T) {
	c := qeleCore(t, qelePW)
	ctx := context.Background()
	for _, id := range []string{"q-nopw", "q-pw"} {
		for _, root := range []bool{false, true} {
			res, err := c.execOn(ctx, id, "sh -s", []byte("echo $(id -u)\n"), root)
			if err != nil {
				t.Fatalf("%s root=%v: %v", id, root, err)
			}
			got := strings.TrimSpace(string(res.Stdout))
			if (got == "0") != root {
				t.Errorf("%s root=%v: uid %q stderr %q", id, root, got, res.Stderr)
			}
		}
	}
}

// agent-install as a non-root login: the container has no systemd, so the template stops at its own check instead of
// a permission error - which shows the script ran as root (the check and the files it would touch need it).
func TestQeleAgentInstallElevated(t *testing.T) {
	c := qeleCore(t, qelePW)
	ctx := context.Background()
	for _, id := range []string{"q-nopw", "q-pw"} {
		res := c.runAgentTemplate(ctx, id, "agent-install", nil)
		low := strings.ToLower(res.Err + res.Log)
		if strings.Contains(low, "permission denied") || strings.Contains(low, "must be root") || strings.Contains(low, "not root") {
			t.Errorf("%s: the script did not run as root: err=%q log=%q", id, res.Err, res.Log)
		}
		if strings.Contains(res.Err+res.Log, "S3cret") {
			t.Errorf("%s: password in the result", id)
		}
		// whatever the script's own verdict (its self-check depends on the container), it got as far as writing under
		// /usr/local/lib as root
		if !strings.Contains(res.Log, "写入脚本") {
			t.Errorf("%s: never reached the file-writing step: err=%q log=%q", id, res.Err, res.Log)
		}
		if o, err := exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "stat", "-c", "%U", "/usr/local/lib/vpsmaster/agent.sh").CombinedOutput(); err != nil || strings.TrimSpace(string(o)) != "root" {
			t.Errorf("%s: agent.sh owner %q %v", id, o, err)
		}
	}
	exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "sh", "-c", "rm -rf /usr/local/lib/vpsmaster /etc/vpsmaster /var/lib/vpsmaster /etc/cron.d/vpsmaster-agent").Run()
}
