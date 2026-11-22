package termexec_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

// localTmux is a tmux session on this machine, reached the way the app reaches one on a server (the sshx scripts
// run under sh), with the terminal typed into by send-keys.
type localTmux struct {
	t    *testing.T
	env  []string
	name string
}

func (l *localTmux) cmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	c.Env = l.env
	return c
}

func (l *localTmux) run(ctx context.Context, script string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	out, err := l.cmd(ctx, "sh", "-c", script).Output()
	return string(out), err
}

func (l *localTmux) State(ctx context.Context) (termexec.TmuxState, error) {
	c, err := sshx.KeepStateCommand(l.name)
	out, err := l.run(ctx, c, err)
	st := sshx.ParseKeepState(out)
	return termexec.TmuxState{InTmux: st.Tmux, Starting: st.Starting, Fullscreen: st.Alt, Screen: st.Screen}, err
}

func (l *localTmux) Tap(ctx context.Context, tap string) error {
	c, err := sshx.KeepTapCommand(l.name, tap)
	_, err = l.run(ctx, c, err)
	return err
}

type feedW func([]byte)

func (f feedW) Write(p []byte) (int, error) { f(append([]byte(nil), p...)); return len(p), nil }

func (l *localTmux) Follow(ctx context.Context, tap string, from int64, feed func([]byte)) error {
	c, err := sshx.KeepFollowCommand(l.name, tap, from)
	if err != nil {
		return err
	}
	cmd := l.cmd(ctx, "sh", "-c", c)
	cmd.Stdout = feedW(feed)
	err = cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, ok := err.(*exec.ExitError); ok {
		return nil
	}
	return err
}

func (l *localTmux) Untap(ctx context.Context, tap string) error {
	c, err := sshx.KeepUntapCommand(l.name, tap)
	_, err = l.run(ctx, c, err)
	return err
}

// Write types into the pane as the terminal would (a carriage return is Enter, 0x03 Ctrl+C).
func (l *localTmux) Write(p []byte) error {
	target := "=" + l.name + ":"
	for i, part := range strings.Split(string(p), "\r") {
		if i > 0 {
			if err := l.cmd(context.Background(), "tmux", "send-keys", "-t", target, "Enter").Run(); err != nil {
				return err
			}
		}
		for j, s := range strings.Split(part, "\x03") {
			if j > 0 {
				if err := l.cmd(context.Background(), "tmux", "send-keys", "-t", target, "C-c").Run(); err != nil {
					return err
				}
			}
			if s != "" {
				if err := l.cmd(context.Background(), "tmux", "send-keys", "-t", target, "-l", "--", s).Run(); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (l *localTmux) Screen(n int) (string, error) { return "", nil } // tmux's drawing: not read in tmux

func newLocalTmux(t *testing.T) *localTmux {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	l := &localTmux{t: t, name: fmt.Sprintf("sm-live%d", time.Now().UnixNano()%1e9),
		env: append(os.Environ(), "TMUX_TMPDIR="+t.TempDir(), "TMUX=", "PS1=$ ", "ENV=")}
	if out, err := l.cmd(context.Background(), "tmux", "new-session", "-d", "-s", l.name, "-x", "100", "-y", "30", "sh").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Cleanup(func() {
		_ = l.cmd(context.Background(), "tmux", "kill-server").Run()
		if k, err := sshx.KillKeepCommand(l.name); err == nil {
			_ = l.cmd(context.Background(), "sh", "-c", k).Run()
		}
	})
	return l
}

// The assistant's commands run in a real tmux pane: exit codes, output longer than the screen, a full-screen
// program refused, and no tap left behind.
func TestRealTmuxRuns(t *testing.T) {
	l := newLocalTmux(t)
	m := termexec.NewManager(l, termexec.Options{Tmux: l})
	run := func(cmd string) termexec.Snapshot {
		t.Helper()
		var r *termexec.Run
		var err error
		for i := 0; i < 40; i++ { // the shell may not have drawn its first prompt yet
			if r, err = m.Start(termexec.Request{Command: cmd, OS: "linux"}); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		return r.Wait(context.Background(), 10*time.Second)
	}
	if s := run("echo hello; false"); s.Status != termexec.Done || s.ExitCode != 1 || s.Output != "hello\n" {
		t.Fatalf("%+v", s)
	}
	s := run("seq 1 3000")
	if s.Status != termexec.Done || s.ExitCode != 0 {
		t.Fatalf("%+v", s)
	}
	if lines := strings.Split(strings.TrimSuffix(s.Output, "\n"), "\n"); len(lines) < 2 || lines[len(lines)-1] != "3000" || !s.Truncated && len(lines) != 3000 {
		t.Fatalf("long output: %d lines, last %q", len(lines), lines[len(lines)-1])
	}
	if s := run("cd /tmp && pwd"); s.Output != "/tmp\n" {
		t.Fatalf("%+v", s)
	}
	// the user scrolled back (tmux's copy mode): the pane leaves it, and the command reaches the shell
	if err := l.cmd(context.Background(), "tmux", "copy-mode", "-t", "="+l.name+":").Run(); err != nil {
		t.Fatal(err)
	}
	if s := run("pwd"); s.Output != "/tmp\n" { // the session's state carries over
		t.Fatalf("%+v", s)
	}
	if err := l.Write([]byte("printf '\\033[?1049h'; sleep 30\r")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := m.Check(termexec.Request{Command: "ls"})
		if be, ok := err.(*termexec.BusyError); ok && be.Reason == termexec.BusyFullscreen {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a full-screen program was not seen: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // the last tap's removal
	if left, _ := filepathGlob("/tmp/sm-tap-" + l.name + "-*"); len(left) != 0 {
		t.Fatalf("taps left behind: %v", left)
	}
}

func filepathGlob(p string) ([]string, error) {
	out, err := exec.Command("sh", "-c", "ls "+p+" 2>/dev/null").Output()
	if err != nil {
		return nil, nil
	}
	return strings.Fields(string(out)), nil
}
