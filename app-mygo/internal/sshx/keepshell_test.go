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
	cmd, err := KeepCommand("sm-abc123", "no tmux here")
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
	cmd, err := KeepCommand("sm-x", `it's "odd" $HOME`)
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
		if _, err := KeepCommand(bad, ""); err == nil {
			t.Fatalf("%q accepted", bad)
		}
		if _, err := KillKeepCommand(bad); err == nil {
			t.Fatalf("%q accepted by kill", bad)
		}
	}
}
