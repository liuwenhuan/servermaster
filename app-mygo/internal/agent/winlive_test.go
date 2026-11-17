package agent

// Live runner for the Windows host agent scripts against a real Windows OpenSSH server. Skipped unless WIN_HOST and
// WIN_PASS are set (the password is only read from the environment, never stored). One run = one SSH connection:
//
//	WIN_HOST=127.0.0.1 WIN_PORT=2222 WIN_USER=deepin WIN_PASS=... WIN_SCRIPT=agent-install.ps1 \
//	  [WIN_FP=SHA256:...] [WIN_PREFIX='$AGENT_CONF = ...'] [WIN_TIMEOUT=120] go test ./internal/agent -run TestWinLiveScript -v
//
// WIN_SCRIPT is a file name under shared/scripts/windows (or an absolute path). The two {{@gzb64 …}} directives of the
// installer are expanded like the template loader does. The script runs exactly as the app sends it
// (remote.PowerShellAuto).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// winTrustAll trusts the first key it sees, or only the pinned one when WIN_FP (an ssh.FingerprintSHA256 string,
// "SHA256:…") is set.
type winTrustAll struct{}

func (winTrustAll) Known(string) string       { return os.Getenv("WIN_FP") }
func (winTrustAll) Trust(_, _, _ string) bool { return true }

func TestWinLiveScript(t *testing.T) {
	host, pass, name := os.Getenv("WIN_HOST"), os.Getenv("WIN_PASS"), os.Getenv("WIN_SCRIPT")
	if host == "" || pass == "" || name == "" {
		t.Skip("WIN_HOST / WIN_PASS / WIN_SCRIPT not set")
	}
	user, port := os.Getenv("WIN_USER"), 22
	if user == "" {
		user = "test"
	}
	if v := os.Getenv("WIN_PORT"); v != "" {
		port, _ = strconv.Atoi(v)
	}
	secs := 120
	if v := os.Getenv("WIN_TIMEOUT"); v != "" {
		secs, _ = strconv.Atoi(v)
	}
	var src string
	if filepath.IsAbs(name) {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		src = string(b)
	} else {
		src = winText(t, name)
		if name == "agent-install.ps1" {
			src = winEmbedInstaller(t)
		}
	}
	src = os.Getenv("WIN_PREFIX") + "\n" + src
	cmd, stdin := remote.PowerShellAuto(src)
	pool := sshx.NewPool(winTrustAll{})
	t.Cleanup(pool.Close)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs)*time.Second)
	defer cancel()
	tg := sshx.Target{ID: "winlive", Host: host, Port: port, User: user, Auth: sshx.AuthPassword, Password: pass, Windows: true}
	res, err := pool.Exec(ctx, tg, cmd, stdin, nil)
	fmt.Printf("=== %s: exit %d, command line %d chars, stdin %d bytes, err %v\n--- stdout\n%s\n--- stderr\n%s\n", name, res.ExitCode, len(cmd), len(stdin), err, strings.TrimRight(string(res.Stdout), "\n"), strings.TrimRight(string(res.Stderr), "\n"))
	if err != nil {
		t.Fatal(err)
	}
}
