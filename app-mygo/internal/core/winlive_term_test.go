package core

import (
	"bytes"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

// liveTerm collects what a PTY shell prints.
type liveTerm struct {
	sh  *sshx.Shell
	mu  sync.Mutex
	buf bytes.Buffer
}

func newLiveTerm(t *testing.T, sh *sshx.Shell) *liveTerm {
	lt := &liveTerm{sh: sh}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := sh.Read(b)
			lt.mu.Lock()
			lt.buf.Write(b[:n])
			lt.mu.Unlock()
			if err != nil {
				if err != io.EOF {
					_ = err
				}
				return
			}
		}
	}()
	return lt
}

func (l *liveTerm) text() string { l.mu.Lock(); defer l.mu.Unlock(); return l.buf.String() }
func (l *liveTerm) reset()       { l.mu.Lock(); l.buf.Reset(); l.mu.Unlock() }

func (l *liveTerm) waitFor(rx *regexp.Regexp, d time.Duration) (string, bool) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if s := l.text(); rx.MatchString(s) {
			return s, true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return l.text(), false
}

// runWrapped types the termexec wrapper of cmd and returns the exit code it reported and the cleaned output.
func (l *liveTerm) runWrapped(t *testing.T, shell termexec.Shell, cmd string) (int, string, bool) {
	t.Helper()
	nonce := termexec.NewNonce()
	prep, err := termexec.Prepare(shell, cmd)
	if err != nil {
		t.Fatal(err)
	}
	line, err := termexec.Wrap(shell, nonce, prep)
	if err != nil {
		t.Fatal(err)
	}
	l.reset()
	if _, err := l.sh.Write([]byte(line + "\r")); err != nil {
		t.Fatal(err)
	}
	rx := regexp.MustCompile(`__VPSM_END_` + nonce + `_(-?\d+)__`)
	raw, ok := l.waitFor(rx, 40*time.Second)
	m := rx.FindStringSubmatch(raw)
	code := -999
	if m != nil {
		code = atoi(m[1])
	}
	clean, _ := termexec.Clean([]byte(raw), true)
	return code, clean, ok
}

func atoi(s string) int {
	n, neg := 0, false
	for i, c := range s {
		if i == 0 && c == '-' {
			neg = true
			continue
		}
		n = n*10 + int(c-'0')
	}
	if neg {
		return -n
	}
	return n
}

func TestWinLiveTerminal(t *testing.T) {
	c, _, ctx := winLive(t)
	sh, err := c.OpenShell(ctx, "win", 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	lt := newLiveTerm(t, sh)
	// 1. cmd prompt appears.
	if raw, ok := lt.waitFor(regexp.MustCompile(`[A-Za-z]:\\[^>\r\n]*>`), 15*time.Second); !ok {
		t.Fatalf("no cmd prompt: %q", raw)
	} else {
		clean, _ := termexec.Clean([]byte(raw), true)
		t.Logf("initial screen: %q  -> shell=%s", clean, termexec.DetectShell("windows", termexec.LastLines(clean, 1)))
	}
	// 2. cmd wrapper: exit codes, Chinese, an error exit.
	for _, tc := range []struct {
		cmd  string
		want int
	}{
		{`echo hello`, 0},
		{`cmd /c exit 5`, 5},
		{`echo 中文输出`, 0},
		{`dir C:\no-such-dir-vpsm`, 1},
		{`echo a & echo b`, 0},
	} {
		code, out, ok := lt.runWrapped(t, termexec.Cmd, tc.cmd)
		t.Logf("cmd %-28q -> code=%d ok=%v out=%q", tc.cmd, code, ok, out)
		if code != tc.want {
			t.Errorf("cmd %q: code %d want %d", tc.cmd, code, tc.want)
		}
	}
	// 3. window size.
	lt.reset()
	if err := sh.Resize(133, 41); err != nil {
		t.Errorf("resize: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	code, out, _ := lt.runWrapped(t, termexec.Cmd, `mode con`)
	t.Logf("mode con after resize: code=%d %q", code, out)
	// 4. Ctrl+C interrupts a long command and the prompt returns.
	lt.reset()
	sh.Write([]byte("ping -n 30 127.0.0.1\r"))
	time.Sleep(3 * time.Second)
	sh.Write([]byte{3})
	if raw, ok := lt.waitFor(regexp.MustCompile(`[A-Za-z]:\\[^>\r\n]*>\s*$`), 10*time.Second); !ok {
		t.Errorf("no prompt after Ctrl+C: %q", raw)
	} else {
		t.Logf("after ctrl+c: ok")
	}
	// 5. PowerShell inside the session.
	lt.reset()
	sh.Write([]byte("powershell -NoLogo\r"))
	if raw, ok := lt.waitFor(regexp.MustCompile(`PS [^>\r\n]*>`), 20*time.Second); !ok {
		t.Fatalf("no PS prompt: %q", raw)
	}
	for _, tc := range []struct {
		cmd  string
		want int
	}{
		{`Write-Output hello`, 0},
		{`cmd /c exit 4`, 4},
		{`Get-Item C:\no-such-file-vpsm`, 1},
		{`Write-Output '中文输出'`, 0},
		{`$true`, 0},
		{`Get-ChildItem C:\ | Select-Object -First 2`, 0},
		{`vim --version`, 1},
	} {
		code, out, ok := lt.runWrapped(t, termexec.PowerShell, tc.cmd)
		t.Logf("ps %-44q -> code=%d ok=%v out=%q", tc.cmd, code, ok, strings.TrimSpace(out))
		if code != tc.want {
			t.Errorf("ps %q: code %d want %d", tc.cmd, code, tc.want)
		}
	}
	// 6. exit from PowerShell then from cmd closes the session.
	sh.Write([]byte("exit\r"))
	time.Sleep(time.Second)
	sh.Write([]byte("exit\r"))
	done := make(chan error, 1)
	go func() { done <- sh.Wait() }()
	select {
	case err := <-done:
		t.Logf("session ended: %v", err)
	case <-time.After(15 * time.Second):
		t.Logf("Wait() blocked after exit; Read EOF is what the terminal view uses (see TestWinLiveTermExit)")
	}
	sh.Close()
}

func TestWinLiveTermExit(t *testing.T) {
	c, _, ctx := winLive(t)
	for _, mode := range []string{"cmd", "ps"} {
		sh, err := c.OpenShell(ctx, "win", 100, 30)
		if err != nil {
			t.Fatal(err)
		}
		lt := newLiveTerm(t, sh)
		lt.waitFor(regexp.MustCompile(`>\s*$`), 15*time.Second)
		if mode == "ps" {
			lt.reset()
			sh.Write([]byte("powershell -NoLogo\r"))
			lt.waitFor(regexp.MustCompile(`PS [^>]*>`), 20*time.Second)
			time.Sleep(time.Second)
			sh.Write([]byte("exit\r"))
			time.Sleep(2 * time.Second)
		}
		st := time.Now()
		sh.Write([]byte("exit\r"))
		done := make(chan error, 1)
		go func() { done <- sh.Wait() }()
		rd := make(chan error, 1)
		go func() { _, err := io.Copy(io.Discard, sh); rd <- err }()
		select {
		case err := <-rd:
			t.Logf("%s: reader hit EOF after %v: %v", mode, time.Since(st), err)
		case <-time.After(60 * time.Second):
			t.Logf("%s: reader did not end in 60s", mode)
		}
		select {
		case err := <-done:
			t.Logf("%s: session ended after %v: %v", mode, time.Since(st), err)
		case <-time.After(5 * time.Second):
			t.Logf("%s: Wait() still blocked 5s after EOF (the app relies on Read EOF)", mode)
		}
		sh.Close()
	}
}
