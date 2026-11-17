package remote

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A sudo with a credential cache (the default): once a password was accepted, the next call does not read stdin unless
// -k is given. Without -k the password line would become the first line of the script.
func TestQeleAsRootWithPasswordSurvivesSudoCredentialCache(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root runs it directly")
	}
	dir := t.TempDir()
	stamp := filepath.Join(dir, "stamp")
	src := `#!/bin/sh
case "$1" in -n) exit 1 ;; esac
[ "$1" = -S ] || exit 2
shift; shift; shift # -S -p ''
k=0; [ "$1" = -k ] && { k=1; shift; }
if [ "$k" = 1 ] || [ ! -f ` + stamp + ` ]; then
  read -r pw
  [ "$pw" = "p'w \"x\$1" ] || exit 1
  : > ` + stamp + `
fi
[ "$1" = true ] && exit 0
echo "ran-via-sudo"
exec "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", AsRootWithPassword("sh -s"))
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	cmd.Stdin = bytes.NewReader(SudoStdin("p'w \"x$1", []byte("echo first-line\necho 'second'\n")))
	out, _ := cmd.CombinedOutput()
	got := string(out)
	if !strings.Contains(got, "ran-via-sudo") || !strings.Contains(got, "first-line") || !strings.Contains(got, "second") || strings.Contains(got, "not found") || strings.Contains(got, "rror") {
		t.Fatalf("script did not run cleanly after a cached credential: %q", got)
	}
}
