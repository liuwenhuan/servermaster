package sshx

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeExe(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// runKeep runs the command the way sshd would (through a shell's -c) with PATH holding only dir and sh.
func runKeep(t *testing.T, dir, cmd string) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	if err := os.Symlink(sh, filepath.Join(dir, "sh")); err != nil {
		t.Fatal(err)
	}
	shellDir := t.TempDir()
	writeExe(t, filepath.Join(shellDir, "loginsh"), `echo "login-shell $*"`)
	c := exec.Command("/bin/sh", "-c", cmd)
	c.Env = []string{"PATH=" + dir, "SHELL=" + filepath.Join(shellDir, "loginsh")}
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return string(out)
}

func TestKeepCommandAttachesTmux(t *testing.T) {
	dir := t.TempDir()
	writeExe(t, filepath.Join(dir, "tmux"), `printf '%s|' "$@"`)
	cmd, err := KeepCommand("sm-abc123", KeepOptions{NoTmux: "no tmux here"})
	if err != nil {
		t.Fatal(err)
	}
	got := runKeep(t, dir, cmd)
	if want := "new-session|-A|-s|sm-abc123|;|set-option|status|off|;|set-option|mouse|on|"; got != want {
		t.Fatalf("tmux got %q, want %q", got, want)
	}
}

func TestKeepCommandFallsBackWithoutTmux(t *testing.T) {
	dir := t.TempDir() // PATH is only this directory: no tmux
	cmd, err := KeepCommand("sm-x", KeepOptions{NoTmux: `it's "odd" $HOME`})
	if err != nil {
		t.Fatal(err)
	}
	got := runKeep(t, dir, cmd)
	if !strings.Contains(got, "its odd HOME") || !strings.Contains(got, "login-shell -l") {
		t.Fatalf("fallback printed %q", got)
	}
}

func TestKeepNamesAreChecked(t *testing.T) {
	for _, bad := range []string{"", "a b", "x;rm", "a'b", strings.Repeat("a", 65)} {
		if _, err := KeepCommand(bad, KeepOptions{}); err == nil {
			t.Fatalf("%q accepted", bad)
		}
		if _, err := KillKeepCommand(bad); err == nil {
			t.Fatalf("%q accepted by kill", bad)
		}
	}
}

// With Install, a server without tmux installs it with its package manager (as root here: no sudo), then attaches.
func TestKeepCommandInstallsTmux(t *testing.T) {
	dir := t.TempDir()
	writeExe(t, filepath.Join(dir, "id"), `echo 0`)
	writeExe(t, filepath.Join(dir, "env"), `while [ "${1#*=}" != "$1" ]; do shift; done; exec "$@"`)
	writeExe(t, filepath.Join(dir, "apt-get"), `echo "apt-get $*"; [ "$1" = install ] && printf '#!/bin/sh\nprintf "%%s|" "$@"\n' > "`+dir+`/tmux" && /bin/chmod +x "`+dir+`/tmux"; true`)
	cmd, err := KeepCommand("sm-new", KeepOptions{NoTmux: "no tmux", Install: "installing tmux"})
	if err != nil {
		t.Fatal(err)
	}
	got := runKeep(t, dir, cmd)
	for _, want := range []string{"installing tmux", "apt-get install -y tmux", "new-session|-A|-s|sm-new|"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "login-shell") {
		t.Fatalf("the plain shell was started after the install: %q", got)
	}
}

// An install that cannot happen (no package manager) leaves the plain shell, with the notice; with tmux already
// there nothing is installed.
func TestKeepCommandInstallFallsBackOrSkips(t *testing.T) {
	dir := t.TempDir()
	writeExe(t, filepath.Join(dir, "id"), `echo 1000`)
	cmd, _ := KeepCommand("sm-x", KeepOptions{NoTmux: "no tmux", Install: "installing tmux"})
	got := runKeep(t, dir, cmd)
	if !strings.Contains(got, "installing tmux") || !strings.Contains(got, "no tmux") || !strings.Contains(got, "login-shell -l") {
		t.Fatalf("failed install printed %q", got)
	}
	dir2 := t.TempDir()
	writeExe(t, filepath.Join(dir2, "tmux"), `printf '%s|' "$@"`)
	got = runKeep(t, dir2, cmd)
	if strings.Contains(got, "installing") || !strings.HasPrefix(got, "new-session|") {
		t.Fatalf("with tmux there: %q", got)
	}
}

// The sessions a closed tab left behind are found: the app's own, detached, the latest first, with what runs in them
// and where (a path may hold the separator).
func TestParseDetachedKept(t *testing.T) {
	out := "0|100|servermaster-aaa|bash|/root\n1|300|servermaster-bbb|bash|/\n0|200|servermaster-ccc|top|/srv/a|b\n" +
		"0|400|work|bash|/\n0|500|servermaster-bad;name|bash|/\nnot a line\n"
	got := ParseDetachedKept(out)
	if len(got) != 2 || got[0].Name != "servermaster-ccc" || got[1].Name != "servermaster-aaa" {
		t.Fatalf("got %+v", got)
	}
	if c := got[0]; c.Command != "top" || c.Path != "/srv/a|b" || c.Activity.Unix() != 200 {
		t.Fatalf("got %+v", c)
	}
	if len(ParseDetachedKept("")) != 0 {
		t.Fatal("sessions out of nothing")
	}
}
