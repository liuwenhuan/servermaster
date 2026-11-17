package actions

// Live interactive-terminal tests (PTY) on the real Linux host. See linlive_test.go.

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
)

type linTerm struct {
	t   *testing.T
	sh  *sshx.Shell
	mu  sync.Mutex
	buf bytes.Buffer
	eof chan struct{}
}

func linOpenTerm(t *testing.T, env *Env, cols, rows int) *linTerm {
	t.Helper()
	sh, err := env.Core.OpenShell(context.Background(), "lin", cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	lt := &linTerm{t: t, sh: sh, eof: make(chan struct{})}
	go func() {
		b := make([]byte, 32<<10)
		for {
			n, err := sh.Read(b)
			if n > 0 {
				lt.mu.Lock()
				lt.buf.Write(b[:n])
				lt.mu.Unlock()
			}
			if err != nil {
				close(lt.eof)
				return
			}
		}
	}()
	t.Cleanup(func() { sh.Close() })
	return lt
}

func (l *linTerm) text() string { l.mu.Lock(); defer l.mu.Unlock(); return l.buf.String() }
func (l *linTerm) clear()       { l.mu.Lock(); l.buf.Reset(); l.mu.Unlock() }
func (l *linTerm) send(s string) {
	if _, err := l.sh.Write([]byte(s)); err != nil {
		l.t.Errorf("write %q: %v", s, err)
	}
}
func (l *linTerm) expect(sub string, d time.Duration) bool {
	until := time.Now().Add(d)
	for time.Now().Before(until) {
		if strings.Contains(l.text(), sub) {
			return true
		}
		select {
		case <-l.eof:
			return strings.Contains(l.text(), sub)
		case <-time.After(50 * time.Millisecond):
		}
	}
	return false
}

func TestLinLiveTerminal(t *testing.T) {
	env := linEnv(t)
	lt := linOpenTerm(t, env, 100, 30)
	if !lt.expect("# ", 10*time.Second) && !lt.expect("$ ", 2*time.Second) {
		t.Fatalf("no prompt: %q", lt.text())
	}
	t.Logf("login banner/prompt: %q", lt.text())
	// size, TERM, locale
	lt.clear()
	lt.send("echo SZ=$(stty size) T=$TERM L=$LANG\n")
	if !lt.expect("SZ=30 100", 5*time.Second) {
		t.Errorf("size: %q", lt.text())
	}
	t.Logf("env: %q", lt.text())
	// resize
	lt.clear()
	if err := lt.sh.Resize(132, 43); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	lt.send("echo SZ2=$(stty size)\n")
	if !lt.expect("SZ2=43 132", 5*time.Second) {
		t.Errorf("resize: %q", lt.text())
	}
	// Chinese in and out
	lt.clear()
	lt.send("echo 你好世界 ✓; echo '测试' | wc -c\n")
	if !lt.expect("你好世界 ✓", 5*time.Second) || !lt.expect("7", 2*time.Second) {
		t.Errorf("chinese: %q", lt.text())
	}
	// Ctrl+C interrupts a running command
	lt.clear()
	lt.send("sleep 300\n")
	time.Sleep(500 * time.Millisecond)
	lt.send("\x03")
	lt.send("echo AFTER_INT=$?\n")
	if !lt.expect("AFTER_INT=130", 5*time.Second) {
		t.Errorf("ctrl-c: %q", lt.text())
	}
	t.Logf("sleep left: %s", strings.TrimSpace(linSh(t, env, `pgrep -x sleep -a | grep ' 300' | wc -l`)))
	// full-screen programs: start, check alternate screen, quit
	for _, p := range []struct{ name, start, quit, wantSeq string }{
		{"vim", "vim -u NONE -n /tmp/vpsm-qa-ops/term.txt\n", "\x1b:q!\r", "\x1b[?1049h"},
		{"nano", "nano /tmp/vpsm-qa-ops/term2.txt\n", "\x18", "\x1b[?1049h"},
		{"top", "top\n", "q", "\x1b[?1049h"},
	} {
		lt.clear()
		lt.send(p.start)
		time.Sleep(2500 * time.Millisecond)
		out := lt.text()
		alt := strings.Contains(out, p.wantSeq) || strings.Contains(out, "\x1b[?47h")
		t.Logf("%s: %d bytes, alt-screen=%v", p.name, len(out), alt)
		if len(out) < 50 {
			t.Errorf("%s printed almost nothing: %q", p.name, out)
		}
		lt.send(p.quit)
		time.Sleep(700 * time.Millisecond)
		lt.clear()
		lt.send("echo BACK_" + p.name + "\n")
		if !lt.expect("BACK_"+p.name, 4*time.Second) {
			t.Errorf("%s: shell did not come back: %q", p.name, lt.text())
		}
	}
	// htop is not installed: a clear error
	lt.clear()
	lt.send("htop\n")
	lt.expect("not found", 3*time.Second)
	t.Logf("htop: %q", strings.TrimSpace(lt.text()))
	// exit ends the session and releases everything
	lt.send("exit\n")
	select {
	case <-lt.eof:
		t.Logf("shell closed after exit")
	case <-time.After(5 * time.Second):
		t.Errorf("shell still open after exit")
	}
	time.Sleep(time.Second)
	t.Logf("remaining interactive procs: %s", linSh(t, env, `ps -eo pid,tty,cmd | grep -E 'pts/' | grep -v grep | grep -E 'vim|nano|top|sleep 300' | wc -l`))
	// a closed terminal does not leave the connection held: the pool can still run commands
	if got := linSh(t, env, "echo still-works"); got != "still-works" {
		t.Errorf("pool after terminal close: %q", got)
	}
	// closing the connection while a command runs in the terminal kills its process group (SIGHUP)
	lt2 := linOpenTerm(t, env, 80, 24)
	lt2.expect("# ", 8*time.Second)
	lt2.send("sleep 291\n")
	time.Sleep(time.Second)
	lt2.sh.Close()
	time.Sleep(2 * time.Second)
	t.Logf("sleep 291 after closing the terminal: %s", linSh(t, env, `pgrep -x sleep -a | grep -c ' 291'; true`))
}
