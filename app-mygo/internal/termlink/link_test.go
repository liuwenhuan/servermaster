package termlink

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeConn is a shell: out feeds Read; end(dropped) makes Read fail.
type fakeConn struct {
	out     chan []byte
	ended   chan struct{}
	once    sync.Once
	dropped bool
	mu      sync.Mutex
	written []byte
	sizes   [][2]int
	probes  atomic.Int32
	closed  atomic.Bool
}

func newFake() *fakeConn { return &fakeConn{out: make(chan []byte, 16), ended: make(chan struct{})} }

func (f *fakeConn) Read(p []byte) (int, error) {
	select {
	case b := <-f.out:
		return copy(p, b), nil
	case <-f.ended:
		return 0, io.EOF
	}
}
func (f *fakeConn) Write(p []byte) (int, error) {
	f.mu.Lock()
	f.written = append(f.written, p...)
	f.mu.Unlock()
	return len(p), nil
}
func (f *fakeConn) Close() error { f.closed.Store(true); f.end(f.dropped); return nil }
func (f *fakeConn) Resize(c, r int) error {
	f.mu.Lock()
	f.sizes = append(f.sizes, [2]int{c, r})
	f.mu.Unlock()
	return nil
}
func (f *fakeConn) Dropped() bool { return f.dropped }
func (f *fakeConn) Probe()        { f.probes.Add(1) }
func (f *fakeConn) end(dropped bool) {
	f.once.Do(func() { f.dropped = dropped; close(f.ended) })
}
func (f *fakeConn) typed() string { f.mu.Lock(); defer f.mu.Unlock(); return string(f.written) }

// reader collects what the terminal would show.
type reader struct {
	mu   sync.Mutex
	got  strings.Builder
	done chan error
}

func readAll(l *Link) *reader {
	r := &reader{done: make(chan error, 1)}
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := l.Read(buf)
			r.mu.Lock()
			r.got.Write(buf[:n])
			r.mu.Unlock()
			if err != nil {
				r.done <- err
				return
			}
		}
	}()
	return r
}

func (r *reader) text() string { r.mu.Lock(); defer r.mu.Unlock(); return r.got.String() }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func fastOpts(dial Dial) Options {
	return Options{Dial: dial, Backoff: func(int) time.Duration { return 20 * time.Millisecond },
		GiveUp: time.Second, EchoWait: 50 * time.Millisecond, Cols: 80, Rows: 24,
		DropText: func() []byte { return []byte("[drop]") }, BackText: func() []byte { return []byte("[back]") }}
}

// A dropped connection reconnects in the same link: the output carries on after the notices, the new shell gets the
// current size, and the read never ends.
func TestDropReconnectsInPlace(t *testing.T) {
	first, second := newFake(), newFake()
	var dials atomic.Int32
	o := fastOpts(func(ctx context.Context, c, r int) (Conn, error) {
		if dials.Add(1) < 3 {
			return nil, errors.New("network unreachable")
		}
		return second, nil
	})
	var drops atomic.Int32
	o.OnDrop = func() { drops.Add(1) }
	l := New(first, o)
	defer l.Close()
	r := readAll(l)
	first.out <- []byte("before ")
	waitFor(t, "first output", func() bool { return r.text() == "before " })
	l.Resize(100, 30)
	first.end(true)
	waitFor(t, "reconnected", func() bool { return l.Status().State == Live })
	second.out <- []byte(" after")
	waitFor(t, "second output", func() bool { return strings.HasSuffix(r.text(), " after") })
	if got := r.text(); got != "before [drop][back] after" {
		t.Fatalf("terminal shows %q", got)
	}
	if dials.Load() != 3 || drops.Load() != 1 {
		t.Fatalf("dials %d drops %d", dials.Load(), drops.Load())
	}
	if !first.closed.Load() {
		t.Fatal("the old shell was not closed")
	}
	select {
	case err := <-r.done:
		t.Fatalf("the read ended: %v", err)
	default:
	}
}

// The shell exiting ends the link: no reconnect.
func TestExitEnds(t *testing.T) {
	first := newFake()
	o := fastOpts(func(context.Context, int, int) (Conn, error) {
		t.Error("dialed after a normal exit")
		return nil, errors.New("no")
	})
	l := New(first, o)
	r := readAll(l)
	first.end(false)
	select {
	case err := <-r.done:
		if err != io.EOF {
			t.Fatalf("read ended with %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read did not end after the shell exited")
	}
	if l.Status().State != Ended {
		t.Fatalf("state %v", l.Status().State)
	}
}

// Reconnecting stops after GiveUp; RetryNow starts a new window, which can succeed.
func TestGiveUpThenRetry(t *testing.T) {
	first, second := newFake(), newFake()
	var up atomic.Bool
	o := fastOpts(func(context.Context, int, int) (Conn, error) {
		if up.Load() {
			return second, nil
		}
		return nil, errors.New("down")
	})
	o.GiveUp = 150 * time.Millisecond
	l := New(first, o)
	defer l.Close()
	readAll(l)
	first.end(true)
	waitFor(t, "stopped", func() bool { return l.Status().State == Stopped })
	st := l.Status()
	if st.Attempt < 2 || st.Err == nil || st.Since.IsZero() {
		t.Fatalf("stopped status %+v", st)
	}
	time.Sleep(100 * time.Millisecond)
	if l.Status().Attempt != st.Attempt {
		t.Fatal("kept dialing after giving up")
	}
	up.Store(true)
	l.RetryNow()
	waitFor(t, "live after retry", func() bool { return l.Status().State == Live })
}

// Typing while disconnected goes nowhere; typing that gets no echo probes the connection.
func TestTypingWhileDownAndEchoProbe(t *testing.T) {
	first, second := newFake(), newFake()
	release := make(chan struct{})
	o := fastOpts(func(context.Context, int, int) (Conn, error) {
		<-release
		return second, nil
	})
	l := New(first, o)
	defer l.Close()
	r := readAll(l)

	l.Write([]byte("ls\r"))
	waitFor(t, "probe after no echo", func() bool { return first.probes.Load() == 1 })

	l.Write([]byte("x"))
	first.out <- []byte("x") // echoed: no probe
	waitFor(t, "echo read", func() bool { return strings.HasSuffix(r.text(), "x") })
	time.Sleep(100 * time.Millisecond)
	if first.probes.Load() != 1 {
		t.Fatalf("probed although the typing was echoed (%d)", first.probes.Load())
	}

	first.end(true)
	waitFor(t, "reconnecting", func() bool { return l.Status().State == Reconnecting })
	l.Write([]byte("rm -rf build\r"))
	close(release)
	waitFor(t, "live", func() bool { return l.Status().State == Live })
	if s := second.typed(); s != "" {
		t.Fatalf("typing from while disconnected reached the new shell: %q", s)
	}
}

// Closing the link ends a reconnect loop and the read.
func TestCloseWhileReconnecting(t *testing.T) {
	first := newFake()
	o := fastOpts(func(context.Context, int, int) (Conn, error) { return nil, errors.New("down") })
	o.GiveUp = time.Hour
	l := New(first, o)
	r := readAll(l)
	first.end(true)
	waitFor(t, "reconnecting", func() bool { return l.Status().Attempt >= 1 })
	l.Close()
	select {
	case <-r.done:
	case <-time.After(2 * time.Second):
		t.Fatal("read did not end on close")
	}
	n := l.Status().Attempt
	time.Sleep(80 * time.Millisecond)
	if l.Status().Attempt != n {
		t.Fatal("kept dialing after close")
	}
}

func TestDefaultBackoff(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
	for i, w := range want {
		if got := DefaultBackoff(i + 1); got != w {
			t.Fatalf("attempt %d: %v want %v", i+1, got, w)
		}
	}
}
