package remote

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// AsRoot's command line runs the script on stdin, as the login user here (not root, and no sudo in the way).
func TestAsRootPassesTheScriptThrough(t *testing.T) {
	cmd := exec.Command("sh", "-c", AsRoot("sh -s"))
	cmd.Stdin = strings.NewReader("echo hello-from-script\n")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "hello-from-script") {
		t.Fatalf("%q %v", out, err)
	}
}

// fakeSudo is a sudo that wants the password "secret" (on stdin with -S) and, when satisfied, runs the command "as
// root" (it says so first). -n always fails: the user has no passwordless sudo.
func fakeSudo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := `#!/bin/sh
case "$1" in -n) exit 1 ;; esac
[ "$1" = -S ] || exit 2
shift; shift; shift # -S -p ''
[ "$1" = -k ] && shift
read -r pw
[ "$pw" = secret ] || exit 1
[ "$1" = true ] && exit 0
echo "ran-via-sudo"
exec "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runAsRoot(t *testing.T, pw string) string {
	t.Helper()
	cmd := exec.Command("sh", "-c", AsRootWithPassword("sh -s"))
	cmd.Env = append(os.Environ(), "PATH="+fakeSudo(t)+":"+os.Getenv("PATH"))
	cmd.Stdin = bytes.NewReader(SudoStdin(pw, []byte("echo the-script-ran\necho second-line\n")))
	out, _ := cmd.CombinedOutput()
	return string(out)
}

// The right password gets the script run through sudo; a wrong one runs it as the login user, and in neither case does
// the password line or a script line get taken for the other.
func TestAsRootWithPassword(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root runs it directly")
	}
	good := runAsRoot(t, "secret")
	if !strings.Contains(good, "ran-via-sudo") || !strings.Contains(good, "the-script-ran") || !strings.Contains(good, "second-line") || strings.Contains(good, "secret") {
		t.Fatalf("right password: %q", good)
	}
	bad := runAsRoot(t, "wrong")
	if strings.Contains(bad, "ran-via-sudo") || !strings.Contains(bad, "the-script-ran") || !strings.Contains(bad, "second-line") || strings.Contains(bad, "wrong") {
		t.Fatalf("wrong password: %q", bad)
	}
}

// Elevate picks the plain sudo -n wrapper without a password and the password-on-stdin one with it.
func TestElevate(t *testing.T) {
	cmd, in := Elevate("sh -s", []byte("echo hi\n"), "")
	if cmd != AsRoot("sh -s") || string(in) != "echo hi\n" {
		t.Errorf("no password: %q %q", cmd, in)
	}
	cmd, in = Elevate("sh -s", []byte("echo hi\n"), "pw")
	if cmd != AsRootWithPassword("sh -s") || string(in) != "pw\necho hi\n" {
		t.Errorf("with password: %q %q", cmd, in)
	}
}
