package sshx

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// tmuxEnv runs a real tmux server of its own (TMUX_TMPDIR) for the tap scripts; skipped without tmux.
type tmuxEnv struct {
	t    *testing.T
	env  []string
	name string
}

func newTmuxEnv(t *testing.T) *tmuxEnv {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	e := &tmuxEnv{t: t, env: append(os.Environ(), "TMUX_TMPDIR="+t.TempDir(), "TMUX=", "PS1=$ ", "ENV="),
		name: fmt.Sprintf("sm-test%d", time.Now().UnixNano()%1e9)}
	e.tmux("new-session", "-d", "-s", e.name, "-x", "80", "-y", "24", "sh")
	t.Cleanup(func() {
		_ = e.cmd("tmux", "kill-server").Run()
		if k, err := KillKeepCommand(e.name); err == nil {
			_ = e.cmd("sh", "-c", k).Run()
		}
	})
	return e
}

func (e *tmuxEnv) cmd(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.Env = e.env
	return c
}

func (e *tmuxEnv) tmux(args ...string) string {
	e.t.Helper()
	out, err := e.cmd("tmux", args...).CombinedOutput()
	if err != nil {
		e.t.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	return string(out)
}

// sh runs a command the way the pool does (through the login shell's -c).
func (e *tmuxEnv) sh(script string) (string, error) {
	out, err := e.cmd("sh", "-c", script).CombinedOutput()
	return string(out), err
}

func (e *tmuxEnv) state() KeepState {
	e.t.Helper()
	c, err := KeepStateCommand(e.name)
	if err != nil {
		e.t.Fatal(err)
	}
	out, err := e.sh(c)
	if err != nil {
		e.t.Fatalf("%v: %s", err, out)
	}
	return ParseKeepState(out)
}

// syncBuf is a buffer a command writes to while the test reads it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The tap copies what the pane prints (not tmux's drawing of it), a follower can start again from an offset, and
// removing the tap ends the follower.
func TestKeepTapFollowsThePane(t *testing.T) {
	e := newTmuxEnv(t)
	st := e.state()
	if !st.Tmux || st.Alt || st.InMode {
		t.Fatalf("state of a fresh session: %+v", st)
	}
	e.tmux("copy-mode", "-t", "="+e.name+":")
	if !e.state().InMode {
		t.Fatal("copy mode is not seen")
	}
	tap := "abc123"
	c, _ := KeepTapCommand(e.name, tap)
	if out, err := e.sh(c); err != nil {
		t.Fatalf("tap: %v: %s", err, out)
	}
	if e.state().InMode {
		t.Fatal("the tap left the pane in copy mode")
	}
	if out, err := e.sh(c); err == nil {
		t.Fatalf("a second tap of the same name was taken: %s", out)
	}
	fc, _ := KeepFollowCommand(e.name, tap, 0)
	var got syncBuf
	f := e.cmd("sh", "-c", fc)
	f.Stdout = &got
	if err := f.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.Wait() }()
	e.tmux("send-keys", "-t", "="+e.name+":", "printf 'one\\ntwo\\n'", "Enter")
	waitFor(t, "the output in the tap", func() bool { return strings.Contains(got.String(), "one\r\ntwo\r\n") })

	// again from an offset: only what came after it
	all := got.String()
	off := int64(strings.Index(all, "two\r\n"))
	fc2, _ := KeepFollowCommand(e.name, tap, off)
	var again syncBuf
	f2 := e.cmd("sh", "-c", fc2)
	f2.Stdout = &again
	_ = f2.Start()
	waitFor(t, "the output from the offset", func() bool { return strings.HasPrefix(again.String(), "two\r\n") })

	uc, _ := KeepUntapCommand(e.name, tap)
	if out, err := e.sh(uc); err != nil {
		t.Fatalf("untap: %v: %s", err, out)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the follower did not end when the tap was removed")
	}
	_ = f2.Wait()
	if out, err := e.sh(fc); err == nil || !strings.Contains(fmt.Sprint(err), "3") {
		t.Fatalf("a follower of a removed tap: %v %q", err, out)
	}
	if _, err := os.Stat(tapFile(e.name, tap)); !os.IsNotExist(err) {
		t.Fatalf("the tap file is still there: %v", err)
	}
}

// A full-screen program is seen; a session that does not exist reads as no tmux.
func TestKeepStateFullscreenAndMissing(t *testing.T) {
	e := newTmuxEnv(t)
	e.tmux("send-keys", "-t", "="+e.name+":", `printf '\033[?1049h'; sleep 30`, "Enter")
	waitFor(t, "the alternate screen", func() bool { return e.state().Alt })
	e.tmux("kill-session", "-t", "="+e.name)
	if st := e.state(); st.Tmux {
		t.Fatalf("a missing session reads as %+v", st)
	}
}

func TestKeepTapRejectsBadNames(t *testing.T) {
	for _, bad := range [][2]string{{"a b", "x"}, {"sm", "x;rm"}, {"sm", ""}, {"sm", "x'y"}} {
		if _, err := KeepTapCommand(bad[0], bad[1]); err == nil {
			t.Errorf("tap %q took", bad)
		}
		if _, err := KeepFollowCommand(bad[0], bad[1], 0); err == nil {
			t.Errorf("follow %q took", bad)
		}
		if _, err := KeepUntapCommand(bad[0], bad[1]); err == nil {
			t.Errorf("untap %q took", bad)
		}
	}
	if _, err := KeepFollowCommand("sm", "x", -1); err == nil {
		t.Error("a negative offset was taken")
	}
}

// A real tmux lists the app's detached sessions in the form ParseDetachedKept reads; a user's own is left out.
func TestKeepListOnRealTmux(t *testing.T) {
	e := newTmuxEnv(t) // a session of the user's own (sm-test…)
	name := KeepPrefix + "abc123"
	e.tmux("new-session", "-d", "-s", name, "sh")
	out, err := e.sh(KeepListCommand)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := ParseDetachedKept(out)
	if len(got) != 1 || got[0].Name != name || got[0].Command == "" || got[0].Path == "" || got[0].Activity.IsZero() {
		t.Fatalf("got %+v from %q", got, out)
	}
}

// A late untap of an older tap (a closed tab's) leaves the newer tap of the same session running.
func TestKeepUntapLeavesANewerTap(t *testing.T) {
	e := newTmuxEnv(t)
	for _, tap := range []string{"old1", "new2"} {
		c, _ := KeepTapCommand(e.name, tap)
		if out, err := e.sh(c); err != nil {
			t.Fatalf("tap %s: %v: %s", tap, err, out)
		}
	}
	uc, _ := KeepUntapCommand(e.name, "old1")
	if out, err := e.sh(uc); err != nil {
		t.Fatalf("untap: %v: %s", err, out)
	}
	if got := strings.TrimSpace(e.tmux("display-message", "-p", "-t", "="+e.name+":", "#{pane_pipe}")); got != "1" {
		t.Fatalf("the newer tap was stopped (pane_pipe %s)", got)
	}
	e.tmux("send-keys", "-t", "="+e.name+":", "echo still-tapped", "Enter")
	waitFor(t, "output in the newer tap", func() bool {
		b, _ := os.ReadFile(tapFile(e.name, "new2"))
		return strings.Contains(string(b), "still-tapped")
	})
	uc2, _ := KeepUntapCommand(e.name, "new2")
	_, _ = e.sh(uc2)
	if got := strings.TrimSpace(e.tmux("display-message", "-p", "-t", "="+e.name+":", "#{pane_pipe}")); got != "0" {
		t.Fatalf("its own untap did not stop it (pane_pipe %s)", got)
	}
}

func TestParseKeepStateOnlyNoneIsPlain(t *testing.T) {
	for out, want := range map[string]KeepState{
		"none\n":         {},
		"starting\n":     {Starting: true},
		"\n":             {Starting: true},
		"":               {Starting: true},
		"0 1\nscreen\n":  {Tmux: true, InMode: true, Screen: "screen\n"},
		"garbage here\n": {Starting: true},
	} {
		if got := ParseKeepState(out); got != want {
			t.Errorf("%q: got %+v, want %+v", out, got, want)
		}
	}
}
