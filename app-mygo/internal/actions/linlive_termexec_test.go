package actions

// Live test of the assistant's "run in the terminal and tell when it ended" (internal/termexec) on a real interactive
// SSH shell of the Linux host. The screen is a text model built from the bytes received (cleaned of escape
// sequences), not a terminal emulator. Needs LIN_HOST and LIN_KEY.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

type liveTerm struct {
	t      *testing.T
	sh     *sshx.Shell
	mgr    *termexec.Manager
	mu     sync.Mutex
	raw    []byte
	writes int // bytes written by the manager through the pane
	eof    chan struct{}
}

type livePane struct{ lt *liveTerm }

func (p livePane) Write(b []byte) error {
	p.lt.mu.Lock()
	p.lt.writes += len(b)
	p.lt.mu.Unlock()
	_, err := p.lt.userWrite(b)
	return err
}
func (p livePane) Screen(n int) (string, error) {
	p.lt.mu.Lock()
	raw := append([]byte(nil), p.lt.raw...)
	p.lt.mu.Unlock()
	if len(raw) > 64<<10 {
		raw = raw[len(raw)-64<<10:]
	}
	txt, _ := termexec.Clean(raw, true)
	return termexec.LastLines(txt, n), nil
}

// userWrite is what the terminal widget's Conn does: the manager sees the bytes, then the shell gets them.
func (l *liveTerm) userWrite(b []byte) (int, error) {
	l.mgr.FeedInput(b)
	return l.sh.Write(b)
}

func linOpenExec(t *testing.T, env *Env, cols, rows int) *liveTerm {
	t.Helper()
	sh, err := env.Core.OpenShell(context.Background(), "lin", cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	lt := &liveTerm{t: t, sh: sh, eof: make(chan struct{})}
	lt.mgr = termexec.NewManager(livePane{lt}, termexec.Options{})
	go func() {
		b := make([]byte, 32<<10)
		for {
			n, err := sh.Read(b)
			if n > 0 {
				lt.mu.Lock()
				lt.raw = append(lt.raw, b[:n]...)
				lt.mu.Unlock()
				lt.mgr.FeedOutput(b[:n])
			}
			if err != nil {
				lt.mgr.Close()
				close(lt.eof)
				return
			}
		}
	}()
	t.Cleanup(func() { sh.Close() })
	lt.waitScreen("# ", 15*time.Second)
	return lt
}

func (l *liveTerm) screen(n int) string { s, _ := livePane{l}.Screen(n); return s }
func (l *liveTerm) waitScreen(sub string, d time.Duration) bool {
	until := time.Now().Add(d)
	for time.Now().Before(until) {
		if strings.Contains(l.screen(3), sub) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	l.t.Logf("screen never showed %q: %q", sub, l.screen(3))
	return false
}
func (l *liveTerm) wrote() int { l.mu.Lock(); defer l.mu.Unlock(); return l.writes }

// run starts a command and waits up to d.
func (l *liveTerm) run(cmd string, d time.Duration) (termexec.Snapshot, error) {
	r, err := l.mgr.Start(termexec.Request{Command: cmd, OS: "linux"})
	if err != nil {
		return termexec.Snapshot{}, err
	}
	return r.Wait(context.Background(), d), nil
}

func TestLinLiveTermExec(t *testing.T) {
	env := linKeyEnv(t)
	lt := linOpenExec(t, env, 120, 30)
	show := func(label string, s termexec.Snapshot, err error) {
		out := s.Output
		if len(out) > 140 {
			out = out[:70] + "…" + out[len(out)-60:]
		}
		t.Logf("%-26s err=%v status=%s started=%v exit=%d/%v signal=%q trunc=%v omitted=%d elapsed=%v out=%q", label, err, s.Status, s.Started, s.ExitCode, s.HasExit, s.Signal, s.Truncated, s.Omitted, s.Elapsed.Round(time.Millisecond), out)
	}
	// 1. exit codes (the shell's .bashrc complains on stderr before the prompt: the end must not be disturbed by it)
	s, err := lt.run("echo hello", 20*time.Second)
	show("exit 0", s, err)
	if err != nil || s.Status != termexec.Done || s.ExitCode != 0 || strings.TrimSpace(s.Output) != "hello" {
		t.Errorf("echo: %+v %v", s, err)
	}
	s, err = lt.run("sh -c 'echo to-stderr >&2; exit 7'", 20*time.Second)
	show("exit 7", s, err)
	if s.ExitCode != 7 || !strings.Contains(s.Output, "to-stderr") {
		t.Errorf("exit 7: %+v", s)
	}
	s, err = lt.run("sh -c 'kill -9 $$'", 20*time.Second)
	show("killed by SIGKILL", s, err)
	if s.ExitCode != 137 || s.Signal != "SIGKILL" {
		t.Errorf("signal: %+v", s)
	}
	s, err = lt.run("false", 20*time.Second)
	show("false", s, err)
	// 2. output with text like a marker, Chinese, quoting that must not be interpreted twice
	s, err = lt.run(`printf '%s%s%s\n' '__VPS' 'M_' 'END_0123456789abcdef_0__'; echo 中文输出 ✓`, 20*time.Second)
	show("marker-like output", s, err)
	if s.Status != termexec.Done || !strings.Contains(s.Output, "__VPSM_END_0123456789abcdef_0__") || !strings.Contains(s.Output, "中文输出 ✓") {
		t.Errorf("marker-like output: %+v", s)
	}
	s, err = lt.run("echo \"$(echo A)\" '\"q\"' `echo B` 'it'\\''s' \"a\\$b\" $((1+2))", 20*time.Second)
	show("quoting", s, err)
	if strings.TrimSpace(s.Output) != `A "q" B it's a$b 3` {
		t.Errorf("quoting changed the command: %q", s.Output)
	}
	s, err = lt.run("cd /tmp && FOO=bar; pwd; echo $FOO", 20*time.Second)
	s2, _ := lt.run("pwd; echo $FOO", 20*time.Second)
	t.Logf("state carries over: %q then %q", strings.TrimSpace(s.Output), strings.TrimSpace(s2.Output))
	if !strings.Contains(s2.Output, "/tmp") || !strings.Contains(s2.Output, "bar") {
		t.Errorf("the session state did not carry over: %q", s2.Output)
	}
	// 3. refused commands: nothing may be written
	w0 := lt.wrote()
	for name, c := range map[string]string{
		"newline":       "echo a\necho b",
		"control char":  "echo a\x01b",
		"marker text":   "echo __VPSM_END_x",
		"odd quote":     "echo 'abc",
		"backslash end": `echo abc\`,
		"too long":      "echo " + strings.Repeat("a", 3100),
	} {
		_, err := lt.mgr.Start(termexec.Request{Command: c, OS: "linux"})
		t.Logf("bad %-14s -> %v", name, err)
		if !errors.Is(err, termexec.ErrBadCommand) {
			t.Errorf("%s was not refused as a bad command: %v", name, err)
		}
	}
	if lt.wrote() != w0 {
		t.Errorf("a refused command wrote %d bytes", lt.wrote()-w0)
	}
	// 4. big output: head 4 KiB and tail 8 KiB of the 12 KiB, the rest counted
	st := time.Now()
	s, err = lt.run("head -c 4000000 /dev/zero | tr '\\0' 'x' | fold -w 100; echo END-OF-BIG", 120*time.Second)
	show("4 MB of output", s, err)
	t.Logf("took %v, output length %d, ends with %q", time.Since(st), len(s.Output), s.Output[max(0, len(s.Output)-30):])
	if s.Status != termexec.Done || !s.Truncated || len(s.Output) > 13<<10 || !strings.Contains(s.Output, "END-OF-BIG") || s.Omitted < 3_000_000 {
		t.Errorf("big output: status=%s trunc=%v len=%d omitted=%d", s.Status, s.Truncated, len(s.Output), s.Omitted)
	}
	// 5. a slow command: the wait ends first, wait again gets the rest incrementally
	r, err := lt.mgr.Start(termexec.Request{Command: "echo one; sleep 5; echo two", OS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	a := r.Wait(context.Background(), 2*time.Second)
	show("timeout wait", a, nil)
	b := r.Wait(context.Background(), 20*time.Second)
	show("wait on", b, nil)
	if a.Status != termexec.Running || !strings.Contains(a.Output, "one") || strings.Contains(a.Output, "two") || b.Status != termexec.Done || !strings.Contains(b.Output, "two") || strings.Contains(b.Output, "one") {
		t.Errorf("incremental output: %q / %q", a.Output, b.Output)
	}
	// 6. busy while a command runs; nothing is written
	r, _ = lt.mgr.Start(termexec.Request{Command: "sleep 8", OS: "linux"})
	w0 = lt.wrote()
	_, err = lt.mgr.Start(termexec.Request{Command: "echo second", OS: "linux"})
	t.Logf("second command while one runs: %v", err)
	var be *termexec.BusyError
	if !errors.As(err, &be) || be.Reason != termexec.BusyRunning || lt.wrote() != w0 {
		t.Errorf("not refused as running: %v (wrote %d)", err, lt.wrote()-w0)
	}
	// terminal.interrupt (Ctrl+C)
	time.Sleep(time.Second)
	if _, err := lt.mgr.Interrupt(); err != nil {
		t.Errorf("interrupt: %v", err)
	}
	s = r.Wait(context.Background(), 15*time.Second)
	show("interrupt", s, nil)
	if s.Status != termexec.Interrupted && !(s.Status == termexec.Done && s.ExitCode == 130) {
		t.Errorf("interrupt result: %+v", s)
	}
	// the user presses Ctrl+C on a running command
	r, _ = lt.mgr.Start(termexec.Request{Command: "sleep 30", OS: "linux"})
	time.Sleep(time.Second)
	lt.userWrite([]byte{3})
	s = r.Wait(context.Background(), 15*time.Second)
	show("user Ctrl+C", s, nil)
	if s.Status != termexec.Interrupted && !(s.Status == termexec.Done && s.ExitCode == 130) {
		t.Errorf("user Ctrl+C: %+v", s)
	}
	lt.waitScreen("# ", 5*time.Second)
	// 7. the user has typed something: refused, nothing sent, the user's text is not touched
	lt.userWrite([]byte("echo half-typed"))
	time.Sleep(300 * time.Millisecond)
	w0 = lt.wrote()
	_, err = lt.mgr.Start(termexec.Request{Command: "echo x", OS: "linux", Force: true})
	t.Logf("with typed text: %v", err)
	if !errors.As(err, &be) || be.Reason != termexec.BusyUserInput || lt.wrote() != w0 {
		t.Errorf("user_input: %v", err)
	}
	lt.userWrite([]byte{0x15}) // Ctrl+U by the "user"
	time.Sleep(300 * time.Millisecond)
	// 8. a full-screen program
	lt.userWrite([]byte("vim -u NONE -n /tmp/vpsm-qa-ops/x.txt\r"))
	time.Sleep(2500 * time.Millisecond)
	w0 = lt.wrote()
	_, err = lt.mgr.Start(termexec.Request{Command: "echo x", OS: "linux", Force: true})
	t.Logf("inside vim: %v", err)
	if !errors.As(err, &be) || be.Reason != termexec.BusyFullscreen || lt.wrote() != w0 {
		t.Errorf("fullscreen: %v", err)
	}
	lt.userWrite([]byte("\x1b:q!\r"))
	lt.waitScreen("# ", 8*time.Second)
	time.Sleep(500 * time.Millisecond)
	lt.userWrite([]byte("top\r"))
	time.Sleep(2500 * time.Millisecond)
	_, err = lt.mgr.Start(termexec.Request{Command: "echo x", OS: "linux"})
	t.Logf("inside top: %v", err)
	// this host's top does not use the alternate screen, so it is the "not a prompt" rule that refuses
	if !errors.As(err, &be) || (be.Reason != termexec.BusyFullscreen && be.Reason != termexec.BusyNotPrompt) {
		t.Errorf("top: %v", err)
	}
	lt.userWrite([]byte("q"))
	lt.waitScreen("# ", 8*time.Second)
	time.Sleep(500 * time.Millisecond)
	// 9. a program waiting for input: not_prompt, force sends, the shell cannot take it -> not started
	lt.userWrite([]byte("read -p 'name? ' NAME\r"))
	time.Sleep(time.Second)
	_, err = lt.mgr.Start(termexec.Request{Command: "echo x", OS: "linux"})
	t.Logf("while read waits: %v", err)
	if !errors.As(err, &be) || be.Reason != termexec.BusyNotPrompt {
		t.Errorf("not_prompt: %v", err)
	}
	r, err = lt.mgr.Start(termexec.Request{Command: "echo forced", OS: "linux", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	s = r.Wait(context.Background(), 8*time.Second)
	show("forced into read", s, nil)
	t.Logf("hint: %q", s.Hint)
	if s.Started {
		t.Logf("(note) the forced line ran as the answer of read, the begin marker did not come: started=%v", s.Started)
	}
	lt.userWrite([]byte("\r"))
	lt.userWrite([]byte{3})
	time.Sleep(time.Second)
	lt.mgr.Interrupt()
	time.Sleep(2 * time.Second)
	t.Logf("screen after the forced run: %q", lt.screen(3))
	// 10. a long command in a narrow terminal: the line wraps and the editor redraws it
	lt.userWrite([]byte{3})
	time.Sleep(500 * time.Millisecond)
	if err := lt.sh.Resize(40, 24); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	long := "echo " + strings.Repeat("0123456789 ", 20) + "; echo done-narrow"
	s, err = lt.run(long, 30*time.Second)
	show("40 columns, long command", s, err)
	if s.Status != termexec.Done || !strings.Contains(s.Output, "done-narrow") {
		t.Errorf("narrow terminal: %+v", s)
	}
	// resize back, run again
	lt.sh.Resize(160, 40)
	time.Sleep(500 * time.Millisecond)
	s, err = lt.run("echo cols=$(tput cols 2>/dev/null || stty size)", 20*time.Second)
	show("after resize", s, err)
	// 11. dash and sh: the wrapper line in other POSIX shells
	for _, sh := range []string{"dash", "sh", "bash --norc"} {
		lt.userWrite([]byte(sh + "\r"))
		time.Sleep(1500 * time.Millisecond)
		s, err = lt.run("echo in-"+strings.Fields(sh)[0]+" $0; (exit 3)", 20*time.Second)
		show("shell "+sh, s, err)
		if err != nil || s.Status != termexec.Done || s.ExitCode != 3 {
			t.Errorf("%s: %+v %v", sh, s, err)
		}
		lt.userWrite([]byte("exit\r"))
		time.Sleep(time.Second)
	}
	lt.waitScreen("# ", 5*time.Second)
	// 12. the terminal closes in the middle of a run
	r, _ = lt.mgr.Start(termexec.Request{Command: "sleep 30", OS: "linux"})
	time.Sleep(time.Second)
	lt.sh.Close()
	s = r.Wait(context.Background(), 10*time.Second)
	show("terminal closed", s, nil)
	if s.Status != termexec.Closed {
		t.Errorf("closing: %+v", s)
	}
	_, err = lt.mgr.Start(termexec.Request{Command: "echo x", OS: "linux"})
	if !errors.As(err, &be) || be.Reason != termexec.BusyClosed {
		t.Errorf("after close: %v", err)
	}
	time.Sleep(2 * time.Second)
	t.Logf("sleep processes left on the host: %s", linSh(t, env, `pgrep -x sleep -a | grep -E ' (8|30)$' | wc -l`))
}
