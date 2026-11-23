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

// installAsk is the confirmation the tests use.
var installAsk = &KeepInstall{Ask: []string{"ASK-LINE-ONE", "ASK-LINE-TWO"}, Question: "install now?", Installing: "INSTALLING", Declined: "DECLINED"}

// runKeepIn is runKeep with what the user types at the terminal.
func runKeepIn(t *testing.T, dir, cmd, input string) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	if _, err := os.Lstat(filepath.Join(dir, "sh")); err != nil {
		if err := os.Symlink(sh, filepath.Join(dir, "sh")); err != nil {
			t.Fatal(err)
		}
	}
	shellDir := t.TempDir()
	writeExe(t, filepath.Join(shellDir, "loginsh"), `echo "login-shell $*"`)
	c := exec.Command("/bin/sh", "-c", cmd)
	c.Env = []string{"PATH=" + dir, "SHELL=" + filepath.Join(shellDir, "loginsh")}
	c.Stdin = strings.NewReader(input)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return string(out)
}

// stubInstall makes a PATH of a root user whose apt-get installs a tmux stub.
func stubInstall(t *testing.T) string {
	dir := t.TempDir()
	writeExe(t, filepath.Join(dir, "id"), `echo 0`)
	writeExe(t, filepath.Join(dir, "env"), `while [ "${1#*=}" != "$1" ]; do shift; done; exec "$@"`)
	writeExe(t, filepath.Join(dir, "apt-get"), `echo "apt-get $*"; [ "$1" = install ] && printf '#!/bin/sh\nprintf "%%s|" "$@"\n' > "`+dir+`/tmux" && /bin/chmod +x "`+dir+`/tmux"; true`)
	return dir
}

// With Install, a server without tmux shows what is about to happen, waits for the answer, and only on y (or yes)
// installs tmux with its package manager (as root here: no sudo), then attaches.
func TestKeepCommandAsksThenInstallsTmux(t *testing.T) {
	cmd, err := KeepCommand("sm-new", KeepOptions{NoTmux: "no tmux", Install: installAsk})
	if err != nil {
		t.Fatal(err)
	}
	for _, yes := range []string{"y\n", "Y\n", "yes\n"} {
		got := runKeepIn(t, stubInstall(t), cmd, yes)
		for _, want := range []string{"ASK-LINE-ONE", "ASK-LINE-TWO", "install now? [y/N] ", "INSTALLING", "apt-get install -y tmux", "new-session|-A|-s|sm-new|"} {
			if !strings.Contains(got, want) {
				t.Fatalf("%q: %q lacks %q", yes, got, want)
			}
		}
		if strings.Contains(got, "DECLINED") || strings.Contains(got, "login-shell") {
			t.Fatalf("%q: the plain shell was started: %q", yes, got)
		}
		if i, j := strings.Index(got, "install now?"), strings.Index(got, "apt-get"); i > j {
			t.Fatalf("%q: installed before the question: %q", yes, got)
		}
	}
}

// Anything but yes (no, an empty answer, y with more after it, an end of input as when Ctrl+C interrupts the read)
// installs nothing: the plain shell opens with the declined notice.
func TestKeepCommandDeclinedInstallsNothing(t *testing.T) {
	cmd, _ := KeepCommand("sm-new", KeepOptions{NoTmux: "no tmux", Install: installAsk})
	for _, no := range []string{"n\n", "\n", "", "yep\n", "N\n", "no\n"} {
		dir := stubInstall(t)
		got := runKeepIn(t, dir, cmd, no)
		if strings.Contains(got, "apt-get") || strings.Contains(got, "INSTALLING") {
			t.Fatalf("%q: installed: %q", no, got)
		}
		if !strings.Contains(got, "ASK-LINE-ONE") || !strings.Contains(got, "DECLINED") || !strings.Contains(got, "no tmux") || !strings.Contains(got, "login-shell -l") {
			t.Fatalf("%q: %q", no, got)
		}
		if _, err := os.Stat(filepath.Join(dir, "tmux")); err == nil {
			t.Fatalf("%q: tmux was installed", no)
		}
	}
}

// An install that cannot happen (no package manager) leaves the plain shell, with the notice; with tmux already
// there nothing is asked or installed.
func TestKeepCommandInstallFallsBackOrSkips(t *testing.T) {
	dir := t.TempDir()
	writeExe(t, filepath.Join(dir, "id"), `echo 1000`)
	cmd, _ := KeepCommand("sm-x", KeepOptions{NoTmux: "no tmux", Install: installAsk})
	got := runKeepIn(t, dir, cmd, "y\n")
	if !strings.Contains(got, "INSTALLING") || !strings.Contains(got, "no tmux") || !strings.Contains(got, "login-shell -l") {
		t.Fatalf("failed install printed %q", got)
	}
	dir2 := t.TempDir()
	writeExe(t, filepath.Join(dir2, "tmux"), `printf '%s|' "$@"`)
	got = runKeepIn(t, dir2, cmd, "y\n")
	if strings.Contains(got, "ASK-LINE") || strings.Contains(got, "install now") || !strings.HasPrefix(got, "new-session|") {
		t.Fatalf("with tmux there: %q", got)
	}
}

// Text with characters that would break the script's quoting is cleaned, not run.
func TestKeepCommandInstallTextIsCleaned(t *testing.T) {
	in := &KeepInstall{Ask: []string{"a'b $(touch X) `id` \"q\" 100%"}, Question: "ok?", Installing: "i", Declined: "d"}
	cmd, err := KeepCommand("sm-x", KeepOptions{NoTmux: "n", Install: in})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	got := runKeepIn(t, dir, cmd, "n\n")
	if !strings.Contains(got, "ab (touch X) id q 100") {
		t.Fatalf("got %q", got)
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
