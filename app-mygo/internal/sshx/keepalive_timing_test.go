package sshx

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeConn answers keepalives while up; while down a request waits until the connection is up again or closed.
type fakeConn struct {
	mu     sync.Mutex
	up     bool
	sent   []time.Time
	wake   chan struct{}
	closed chan struct{}
	once   sync.Once
}

func newFakeConn() *fakeConn {
	return &fakeConn{up: true, wake: make(chan struct{}), closed: make(chan struct{})}
}

func (f *fakeConn) setUp(up bool) {
	f.mu.Lock()
	f.up = up
	if up {
		close(f.wake)
		f.wake = make(chan struct{})
	}
	f.mu.Unlock()
}

func (f *fakeConn) SendRequest(string, bool, []byte) (bool, []byte, error) {
	f.mu.Lock()
	f.sent = append(f.sent, time.Now())
	f.mu.Unlock()
	for {
		f.mu.Lock()
		up, wake := f.up, f.wake
		f.mu.Unlock()
		if up {
			return true, nil, nil
		}
		select {
		case <-wake:
		case <-f.closed:
			return false, nil, errors.New("closed")
		}
	}
}

func (f *fakeConn) Wait() error { <-f.closed; return nil }
func (f *fakeConn) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}
func (f *fakeConn) isClosed() bool {
	select {
	case <-f.closed:
		return true
	default:
		return false
	}
}
func (f *fakeConn) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.sent) }

const (
	tEvery = 300 * time.Millisecond
	tRetry = 60 * time.Millisecond
	tWait  = 60 * time.Millisecond
)

// Three probes in a row unanswered close the connection; after the first miss they come retry apart, not every.
func TestKeepAliveClosesAfterThreeMissesRetryApart(t *testing.T) {
	f := newFakeConn()
	f.setUp(false)
	start := time.Now()
	go keepAlive(f, tEvery, tRetry, tWait, 3)
	select {
	case <-f.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("a connection that never answers was not closed")
	}
	took := time.Since(start)
	// first probe after every, then two more retry apart, each waiting wait: about every + 3*wait
	if want := tEvery + 3*tWait; took < want-20*time.Millisecond || took > want+250*time.Millisecond {
		t.Fatalf("closed after %v, want about %v", took, want)
	}
	if n := f.count(); n != 3 {
		t.Fatalf("%d probes sent, want 3", n)
	}
}

// A probe answered after one or two misses puts the connection back on the long interval, and it stays open.
func TestKeepAliveRecoversAfterAMiss(t *testing.T) {
	f := newFakeConn()
	defer f.Close()
	f.setUp(false)
	go keepAlive(f, tEvery, tRetry, tWait, 3)
	time.Sleep(tEvery + tWait + tRetry/2) // the first probe was missed, the second is waiting
	if f.count() < 2 {
		t.Fatalf("after a miss the next probe should follow within retry; %d sent", f.count())
	}
	f.setUp(true)
	time.Sleep(20 * time.Millisecond)
	n := f.count()
	time.Sleep(tEvery / 2)
	if f.isClosed() {
		t.Fatal("the connection was closed although a probe was answered")
	}
	if f.count() != n {
		t.Fatalf("probes kept coming retry apart after an answer (%d → %d)", n, f.count())
	}
	time.Sleep(tEvery)
	if f.count() <= n {
		t.Fatal("no probe on the long interval after recovering")
	}
}

// A kick probes at once instead of waiting for the interval.
func TestProbeKicksTheKeepalive(t *testing.T) {
	f := newFakeConn()
	defer f.Close()
	go keepAlive(f, time.Hour, tRetry, tWait, 3)
	deadline := time.Now().Add(time.Second)
	for keeperOf(f) == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	k := keeperOf(f)
	if k == nil {
		t.Fatal("keepalive did not register")
	}
	k.poke()
	time.Sleep(50 * time.Millisecond)
	if f.count() != 1 {
		t.Fatalf("%d probes after a kick, want 1", f.count())
	}
	f.setUp(false)
	k.poke()
	time.Sleep(tWait + 20*time.Millisecond)
	if !k.suspect.Load() {
		t.Fatal("a missed probe did not mark the connection suspect")
	}
}

func TestAnswersTimesOut(t *testing.T) {
	f := newFakeConn()
	defer f.Close()
	if alive, closed := answers(f, tWait); !alive || closed {
		t.Fatalf("up: alive=%v closed=%v", alive, closed)
	}
	f.setUp(false)
	start := time.Now()
	if alive, closed := answers(f, tWait); alive || closed {
		t.Fatalf("down: alive=%v closed=%v", alive, closed)
	}
	if time.Since(start) > tWait+100*time.Millisecond {
		t.Fatal("answers waited past its limit")
	}
}
