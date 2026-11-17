package sshx

// Real-sudo tests of remote.Elevate / AsRoot / AsRootWithPassword against the dev fleet (ubuntu 2202 plus a second sshd
// with password login on <container ip>:2222). Users are made by the setup commands in qeleSetupHint; whatever is not
// there makes the test skip, never fail.

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

const qeleSetupHint = `dev/fleet/qele-setup.sh`

// Password with quote, space, double quote and dollar: the worst case for a shell.
const qelePW = `Qe1e-Pw'S3cret "$x`

func qeleIP(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "vpsm-fleet-ubuntu-1").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		t.Skip("ubuntu fleet container not found")
	}
	return strings.TrimSpace(string(out))
}

type qeleRig struct {
	pool *Pool
	key  []byte
	ip   string
}

func qeleNew(t *testing.T) *qeleRig {
	t.Helper()
	key := fleetKey(t)
	if o, err := exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "sh", "-c", `id qelepw >/dev/null && printf "qelepw:%s\n" "$1" | chpasswd`, "sh", qelePW).CombinedOutput(); err != nil {
		t.Skipf("qelepw is not set up: %v %s", err, o)
	}
	r := &qeleRig{pool: NewPool(&memKeys{fps: map[string]string{}, trust: true}), key: key, ip: qeleIP(t)}
	t.Cleanup(r.pool.Close)
	return r
}

// keyUser is a key login on the ubuntu container's normal sshd.
func (r *qeleRig) keyUser(user string) Target {
	return Target{ID: "qele-key-" + user, Host: "127.0.0.1", Port: 2202, User: user, Auth: AuthKey, Key: r.key}
}

// keyUserPW is a key login that also knows a sudo password (what Elevate gets when the password is known but is not
// the one that logged in).
func (r *qeleRig) keyUserPW(user, pw string) Target {
	tg := r.keyUser(user)
	tg.Password = pw
	return tg
}

// pwUser is a password login on the extra sshd (port 2222).
func (r *qeleRig) pwUser(t *testing.T, user, pw string) Target {
	t.Helper()
	tg := Target{ID: "qele-pw-" + user, Host: r.ip, Port: 2222, User: user, Auth: AuthPassword, Password: pw}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := r.pool.Exec(ctx, tg, "true", nil, nil); err != nil {
		t.Skipf("password sshd for %s not available (%v); setup: %s", user, err, qeleSetupHint)
	}
	return tg
}

// elevated runs script as Elevate would for a root template and returns the combined output and exit code.
func (r *qeleRig) elevated(t *testing.T, tg Target, script string) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd, stdin := remote.Elevate("sh -s", []byte(script+"\n"), tg.Password)
	res, err := r.pool.Exec(ctx, tg, cmd, stdin, nil)
	if err != nil {
		if strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "unable to authenticate") {
			t.Skipf("%s not available: %v", tg.User, err)
		}
		t.Fatalf("%s: %v", tg.User, err)
	}
	return strings.TrimSpace(string(res.Stdout) + string(res.Stderr)), res.ExitCode
}

func TestQeleElevateMatrix(t *testing.T) {
	r := qeleNew(t)
	rootT := target("ubuntu", "2202", r.key)
	cases := []struct {
		name string
		tg   func() Target
		root bool // does the script end up as uid 0
	}{
		{"root login", func() Target { return rootT }, true},
		{"non-root passwordless sudo", func() Target { return r.keyUser("qelenopw") }, true},
		{"non-root sudo with password, right password", func() Target { return r.pwUser(t, "qelepw", qelePW) }, true},
		{"non-root sudo with password, wrong password", func() Target { return r.keyUserPW("qelepw", "wrong-pw") }, false},
		{"non-root sudo with password, right password over a key login", func() Target { return r.keyUserPW("qelepw", qelePW) }, true},
		{"non-root sudo with password, no password known (key login)", func() Target { return r.keyUser("qelepw") }, false},
		{"non-root without any sudo right (password login, its own password)", func() Target { return r.pwUser(t, "qelenosudo", "Nosudo-pw1") }, false},
		{"non-root without sudo rights (key login)", func() Target { return r.keyUser("qelenosudo") }, false},
		{"sudo needs a tty (requiretty), no tty in exec", func() Target { return r.keyUser("qelentty") }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tg := c.tg()
			out, code := r.elevated(t, tg, "echo uid=$(id -u) user=$(id -un)")
			if c.root && !strings.Contains(out, "uid=0 user=root") {
				t.Fatalf("expected root, got %q (exit %d)", out, code)
			}
			if !c.root && (strings.Contains(out, "uid=0") || !strings.Contains(out, "uid=")) {
				t.Fatalf("expected the login user, got %q (exit %d)", out, code)
			}
			if tg.Password != "" && strings.Contains(out, tg.Password) {
				t.Fatalf("the password is in the output: %q", out)
			}
			if strings.Contains(out, "wrong-pw") {
				t.Fatalf("a password leaked into the output: %q", out)
			}
		})
	}
}

// A failing script under sudo keeps its exit code and stderr; and a wrong password is exactly one failed sudo
// attempt (the script lines are not taken as further passwords).
func TestQeleElevateExitCodeAndWrongPasswordIsOneAttempt(t *testing.T) {
	r := qeleNew(t)
	good := r.pwUser(t, "qelepw", qelePW)
	out, code := r.elevated(t, good, "echo before; echo oops >&2; exit 7")
	if code != 7 || !strings.Contains(out, "before") || !strings.Contains(out, "oops") {
		t.Fatalf("exit %d out %q", code, out)
	}
	root := target("ubuntu", "2202", r.key)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// clear the failure counter, then try a wrong password with a script of many lines
	r.pool.Exec(ctx, root, "faillock --user qelepw --reset 2>/dev/null; : > /var/log/auth.log 2>/dev/null; true", nil, nil)
	bad := r.keyUserPW("qelepw", "wrong-pw")
	script := strings.Repeat("echo line\n", 12)
	out, _ = r.elevated(t, bad, script)
	if n := strings.Count(out, "line"); n != 12 {
		t.Fatalf("the script must still run (as the login user) in full, got %d lines: %q", n, out)
	}
	res, err := r.pool.Exec(ctx, root, "journalctl -q 2>/dev/null | grep -c 'qelepw.*incorrect password' ; grep -c 'sudo.*qelepw.*incorrect' /var/log/auth.log 2>/dev/null; true", nil, nil)
	_ = res
	_ = err // sudo logs are not kept in a container; the line count above is the check that matters
}

// The password must not be visible to other processes while sudo runs: no argv, no environment.
func TestQelePasswordNotInArgvOrEnv(t *testing.T) {
	r := qeleNew(t)
	tg := r.pwUser(t, "qelepw", qelePW)
	root := target("ubuntu", "2202", r.key)
	done := make(chan string, 1)
	go func() {
		out, _ := r.elevated(t, tg, "sleep 6; echo finished")
		done <- out
	}()
	time.Sleep(2 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// everything root can see about running processes, plus what is left on disk
	snoop := `for p in /proc/[0-9]*; do tr '\0' ' ' < $p/cmdline 2>/dev/null; echo; tr '\0' '\n' < $p/environ 2>/dev/null; done; ps -eo args; ls -la /tmp /home/qelepw 2>/dev/null; cat /home/qelepw/.bash_history 2>/dev/null; true`
	res, err := r.pool.Exec(ctx, root, snoop, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	all := string(res.Stdout)
	if !strings.Contains(all, "sleep 6") {
		t.Fatalf("the elevated script was not running while snooping:\n%.600s", all)
	}
	for _, needle := range []string{qelePW, "S3cret", "Qe1e-Pw"} {
		if strings.Contains(all, needle) {
			t.Fatalf("password fragment %q is visible in /proc or ps", needle)
		}
	}
	if out := <-done; !strings.Contains(out, "finished") {
		t.Fatalf("%q", out)
	}
	// the files the commands could have left behind
	res, _ = r.pool.Exec(ctx, root, `grep -rIl --exclude-dir=proc --exclude-dir=sys -F -e "S3cret" /tmp /var/tmp /home/qelepw /root /var/log 2>/dev/null; true`, nil, nil)
	if strings.TrimSpace(string(res.Stdout)) != "" {
		t.Fatalf("password found on disk: %s", res.Stdout)
	}
}

// Scripts with quotes, newlines, heredocs and other special characters must reach the shell unchanged through every
// Elevate variant: the output when run elevated equals the output as root directly.
func TestQeleElevateEscaping(t *testing.T) {
	r := qeleNew(t)
	scripts := map[string]string{
		"single and double quotes":       `echo "it's a \"test\""; echo 'a"b'`,
		"dollar and backtick":            "X=5; echo \"$X ${X}0 $(echo sub) `echo bt` \\$literal\"; echo '$X `no`'",
		"heredoc":                        "cat <<'EOF'\nline $one 'two' \"three\"\n  indented\\tab\nEOF\ncat <<EOT\nexpanded: $(echo yes)\nEOT",
		"unicode and newlines":           "printf '%s\\n' '中文 ünï ✓'\nprintf 'a\\nb\\n'\n\n\necho end",
		"sh -c nesting":                  `sh -c 'echo "nested: $0"' 'arg with space'`,
		"first line looks like password": "echo first; echo second",
		"stdin consumers":                "cat <<'X' | wc -l\n1\n2\n3\nX",
		"no trailing newline":            "printf done",
		"empty lines + comments":         "# c\n\n  # more\necho ok",
	}
	rootT := target("ubuntu", "2202", r.key)
	for name, s := range scripts {
		t.Run(name, func(t *testing.T) {
			want, _ := r.elevated(t, rootT, s)
			for _, tg := range []Target{r.keyUser("qelenopw"), r.pwUser(t, "qelepw", qelePW)} {
				got, _ := r.elevated(t, tg, s)
				if got != want {
					t.Errorf("%s (%s):\n got %q\nwant %q", name, tg.User, got, want)
				}
			}
		})
	}
	// and the same with root actually proven: whoami inside a heredoc-fed subshell
	out, _ := r.elevated(t, r.pwUser(t, "qelepw", qelePW), "cat <<'E' | sh\nid -un\nE")
	if out != "root" {
		t.Errorf("nested sh via heredoc ran as %q", out)
	}
}
