package sshx

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// silentServer accepts connections and never says a word: a dial to it hangs in the SSH handshake, as to a host
// behind a network that swallows packets.
func silentServer(t *testing.T) (port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// Drop is called on the interface's thread (the 重连 button of a card): it must return at once, however long a dial
// of that server that is in progress takes to give up, and that dial must end rather than outlive it.
func TestDropDoesNotWaitForADialInProgress(t *testing.T) {
	port := silentServer(t)
	pool := NewPool(&memKeys{fps: map[string]string{}, trust: true})
	defer pool.Close()
	tg := Target{ID: "hang", Host: "127.0.0.1", Port: port, User: "x", Auth: AuthPassword, Password: "x"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	start := time.Now()
	go func() { _, err := pool.Client(ctx, tg); done <- err }()
	time.Sleep(300 * time.Millisecond) // the dial is in its handshake now

	t0 := time.Now()
	pool.Drop(tg.ID)
	if d := time.Since(t0); d > 500*time.Millisecond {
		t.Fatalf("Drop took %v: the interface would have stood still for that long", d)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the dial of a dropped server succeeded")
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("the dial went on for %v after Drop", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the dial is still running 5 s after Drop")
	}
}

// While a dial of one server hangs, nothing that the interface or the other servers need waits for it: the pool's
// other calls for that server (Retry, Hold, Failures), Drop and Client of another server, and the idle reaper.
func TestNothingWaitsForADialInProgress(t *testing.T) {
	port := silentServer(t)
	pool := newPool(&memKeys{fps: map[string]string{}, trust: true}, time.Millisecond, 20*time.Millisecond) // the reaper runs all the time
	defer pool.Close()
	hung := Target{ID: "hang", Host: "127.0.0.1", Port: port, User: "x", Auth: AuthPassword, Password: "x"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go pool.Client(ctx, hung)
	time.Sleep(300 * time.Millisecond)

	within := func(what string, f func()) {
		t.Helper()
		done := make(chan struct{})
		go func() { f(); close(done) }()
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("%s waited for the dial that hangs", what)
		}
	}
	within("Retry", func() { pool.Retry("hang") })
	within("Failures", func() { pool.Failures("hang") })
	within("Hold and its release", func() { pool.Hold("hang")() })
	time.Sleep(100 * time.Millisecond) // several runs of the reaper, with the dial still hanging
	within("Drop of another server", func() { pool.Drop("other") })
	closed := Target{ID: "closed", Host: "127.0.0.1", Port: 1, User: "x", Auth: AuthPassword, Password: "x"}
	within("Client of another server", func() { pool.Client(ctx, closed) })
	within("Retry of every server", func() { pool.Retry("") })
}

// A dial that is not reset goes on to its own end, with its own error, and the connection of one that completes is
// kept as before.
func TestDroppedPoolStillDials(t *testing.T) {
	port := silentServer(t)
	pool := NewPool(&memKeys{fps: map[string]string{}, trust: true})
	defer pool.Close()
	tg := Target{ID: "slow", Host: "127.0.0.1", Port: port, User: "x", Auth: AuthPassword, Password: "x"}
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	_, err := pool.Client(ctx, tg)
	if err == nil || err == ErrDropped {
		t.Fatalf("a dial that timed out: %v", err)
	}
	if n := pool.Failures("slow"); n != 1 {
		t.Fatalf("failures %d, want 1: a timeout is a failure of the server", n)
	}
	// reset, then dial again: a fresh entry, no failure carried over, no backoff
	pool.Drop("slow")
	if n := pool.Failures("slow"); n != 0 {
		t.Fatalf("failures %d after Drop", n)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel2()
	_, err = pool.Client(ctx2, tg)
	if err == nil {
		t.Fatal("dialed a silent server")
	}
	var bo *ErrBackoff
	if errors.As(err, &bo) {
		t.Fatalf("a dial after Drop is held back by the old backoff: %v", err)
	}
}
