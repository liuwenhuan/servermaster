package termexec

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTmux is a tmux session: a pane state and taps the test writes the pane's output to.
type fakeTmux struct {
	mu      sync.Mutex
	st      TmuxState
	stErr   error
	taps    map[string][]byte
	tapped  []string
	untaps  []string
	drop    bool // the next Follow breaks as a dropped connection would
	follows []int64
}

func newFakeTmux() *fakeTmux {
	return &fakeTmux{st: TmuxState{InTmux: true, Screen: "\nuser@host:~$ \n\n"}, taps: map[string][]byte{}}
}

func (f *fakeTmux) State(context.Context) (TmuxState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st, f.stErr
}

func (f *fakeTmux) Tap(_ context.Context, tap string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.taps[tap] = []byte{}
	f.tapped = append(f.tapped, tap)
	return nil
}

func (f *fakeTmux) Follow(ctx context.Context, tap string, from int64, feed func([]byte)) error {
	f.mu.Lock()
	f.follows = append(f.follows, from)
	f.mu.Unlock()
	for {
		f.mu.Lock()
		buf, ok := f.taps[tap]
		if !ok {
			f.mu.Unlock()
			return nil
		}
		if f.drop {
			f.drop = false
			f.mu.Unlock()
			return errors.New("connection lost")
		}
		var p []byte
		if int64(len(buf)) > from {
			p = append([]byte(nil), buf[from:]...)
			from = int64(len(buf))
		}
		f.mu.Unlock()
		if len(p) > 0 {
			feed(p)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
}

func (f *fakeTmux) Untap(_ context.Context, tap string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.taps, tap)
	f.untaps = append(f.untaps, tap)
	return nil
}

// out writes to the pane: into every tap that is on.
func (f *fakeTmux) out(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, v := range f.taps {
		f.taps[k] = append(v, s...)
	}
}

func (f *fakeTmux) set(fn func(f *fakeTmux)) { f.mu.Lock(); fn(f); f.mu.Unlock() }

func (f *fakeTmux) untapCount() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.untaps) }

func newTmuxMgr(t *testing.T) (*Manager, *fakePane, *fakeTmux) {
	t.Helper()
	p := &fakePane{screen: "tmux draws here"}
	x := newFakeTmux()
	return NewManager(p, Options{Timing: fastTiming, Tmux: x}), p, x
}

// tmuxReply plays the shell's answer to the typed line in the pane's tap.
func tmuxReply(x *fakeTmux, line, output, code string) {
	n := nonceOf2(line)
	x.out(strings.TrimSuffix(line, "\r") + "\r\n__VPSM_BEG_" + n + "\r\n" + output +
		"\r\n__VPSM_END_" + n + "_" + code + "__\r\nuser@host:~$ ")
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// In tmux the command is typed into the terminal, its output and exit code come from the tap (what the terminal
// itself receives is tmux's drawing and is not read), and the tap is removed when it ended.
func TestTmuxRunFollowsTheTap(t *testing.T) {
	m, p, x := newTmuxMgr(t)
	m.FeedOutput([]byte("\x1b[?1049h")) // tmux draws on the alternate screen: that is not a full-screen program
	if err := m.Check(Request{Command: "ls"}); err != nil {
		t.Fatalf("check: %v", err)
	}
	r, err := m.Start(Request{Command: "ls"})
	if err != nil {
		t.Fatal(err)
	}
	line := p.lastWrite()
	if len(x.tapped) != 1 || x.tapped[0] != nonceOf2(line) {
		t.Fatalf("tapped %v for %q", x.tapped, line)
	}
	n := nonceOf2(line)
	m.FeedOutput([]byte("__VPSM_END_" + n + "_9__\r\n")) // drawn by tmux: not the end
	tmuxReply(x, line, "a.txt  b.txt", "0")
	s := r.Wait(context.Background(), 2*time.Second)
	if s.Status != Done || s.ExitCode != 0 || s.Output != "a.txt  b.txt" {
		t.Fatalf("%+v", s)
	}
	waitUntil(t, "the tap removed", func() bool { return x.untapCount() == 1 })

	// the next command gets a tap of its own
	r2, err := m.Start(Request{Command: "false"})
	if err != nil {
		t.Fatal(err)
	}
	tmuxReply(x, p.lastWrite(), "", "1")
	if s := r2.Wait(context.Background(), 2*time.Second); s.Status != Done || s.ExitCode != 1 {
		t.Fatalf("%+v", s)
	}
}

// The pane's own state decides: a full-screen program or a line that is no prompt refuses, and nothing is tapped.
func TestTmuxBusy(t *testing.T) {
	m, p, x := newTmuxMgr(t)
	x.set(func(f *fakeTmux) { f.st.Fullscreen = true })
	var be *BusyError
	if _, err := m.Start(Request{Command: "ls"}); !errors.As(err, &be) || be.Reason != BusyFullscreen {
		t.Fatalf("got %v", err)
	}
	if !m.State().Fullscreen {
		t.Fatal("the state does not show the full-screen program")
	}
	x.set(func(f *fakeTmux) { f.st = TmuxState{InTmux: true, Screen: "Password: "} })
	if _, err := m.Start(Request{Command: "ls"}); !errors.As(err, &be) || be.Reason != BusyNotPrompt {
		t.Fatalf("got %v", err)
	}
	x.set(func(f *fakeTmux) { f.stErr = errors.New("ssh: unreachable") })
	if _, err := m.Start(Request{Command: "ls"}); !errors.As(err, &be) || be.Reason != BusyClosed {
		t.Fatalf("got %v", err)
	}
	if len(p.writes) != 0 || len(x.tapped) != 0 {
		t.Fatalf("typed %d, tapped %v", len(p.writes), x.tapped)
	}
}

// A dropped connection does not end a command in tmux (it goes on there): the tap is read on from where it stopped.
func TestTmuxRunSurvivesADrop(t *testing.T) {
	tmuxRetry = 10 * time.Millisecond
	defer func() { tmuxRetry = time.Second }()
	m, p, x := newTmuxMgr(t)
	r, err := m.Start(Request{Command: "make"})
	if err != nil {
		t.Fatal(err)
	}
	line := p.lastWrite()
	n := nonceOf2(line)
	x.out(line + "\r\n__VPSM_BEG_" + n + "\r\nstep 1\r\n")
	waitUntil(t, "the first step", func() bool { return strings.Contains(r.Peek().Output, "step 1") })
	m.SetConnected(false)
	x.set(func(f *fakeTmux) { f.drop = true })
	x.out("step 2")
	time.Sleep(30 * time.Millisecond)
	if s := r.Peek(); s.Status != Running {
		t.Fatalf("the drop ended the command: %+v", s)
	}
	m.SetConnected(true)
	x.out("\r\n__VPSM_END_" + n + "_0__\r\n$ ")
	s := r.Wait(context.Background(), 2*time.Second)
	if s.Status != Done || s.Output != "step 1\nstep 2" {
		t.Fatalf("%+v", s)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.follows) < 2 || x.follows[len(x.follows)-1] == 0 {
		t.Fatalf("not read on from where it stopped: %v", x.follows)
	}
}

// A tap that ends under a running command (the session was ended) ends it as Closed.
func TestTmuxTapGone(t *testing.T) {
	m, _, x := newTmuxMgr(t)
	r, err := m.Start(Request{Command: "sleep 9"})
	if err != nil {
		t.Fatal(err)
	}
	x.set(func(f *fakeTmux) { f.taps = map[string][]byte{} })
	if s := r.Wait(context.Background(), 2*time.Second); s.Status != Closed {
		t.Fatalf("%+v", s)
	}
}

// A kept tab on a server without tmux runs a plain shell: it is followed through what the terminal receives.
func TestTmuxMissingFallsBackToTheTerminal(t *testing.T) {
	m, p, x := newTmuxMgr(t)
	x.set(func(f *fakeTmux) { f.st = TmuxState{} })
	p.setScreen("user@host:~$ ")
	r, err := m.Start(Request{Command: "ls"})
	if err != nil {
		t.Fatal(err)
	}
	if len(x.tapped) != 0 {
		t.Fatal("tapped without tmux")
	}
	reply(m, p.lastWrite(), "x", "0")
	if s := r.Wait(context.Background(), time.Second); s.Status != Done || s.Output != "x" {
		t.Fatalf("%+v", s)
	}
}

// While the connection is down Ctrl+C cannot arrive: the interrupt is refused and the command is not counted as
// stopped (in tmux it goes on).
func TestTmuxInterruptWhileDown(t *testing.T) {
	m, p, _ := newTmuxMgr(t)
	r, err := m.Start(Request{Command: "sleep 9"})
	if err != nil {
		t.Fatal(err)
	}
	m.SetConnected(false)
	var be *BusyError
	if _, err := m.Interrupt(); !errors.As(err, &be) || be.Reason != BusyClosed {
		t.Fatalf("got %v", err)
	}
	time.Sleep(fastTiming.InterruptGrace + 3*fastTiming.Quiet)
	if s := r.Peek(); s.Status != Running {
		t.Fatalf("%+v", s)
	}
	if strings.Contains(p.lastWrite(), "\x03") {
		t.Fatal("Ctrl+C was typed")
	}
	m.Close()
}
