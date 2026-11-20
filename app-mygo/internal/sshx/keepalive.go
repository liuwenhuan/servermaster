package sshx

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

// How every connection is probed (OpenSSH keepalive requests). While the server answers, a probe goes out every
// KeepAliveEvery. One that is not answered within KeepAliveWait is a miss: the next probes follow KeepAliveRetry
// apart, and after KeepAliveMisses misses in a row the connection is closed, which is what ends the terminals on it
// and lets them reconnect. A probe answered in between puts the connection back on KeepAliveEvery.
//
// Without probes a NAT or firewall that forgets an idle connection, or a change of network (another Wi-Fi), leaves
// the connection looking alive until the next keystroke, and an open terminal hangs.
var (
	KeepAliveEvery  = 30 * time.Second
	KeepAliveRetry  = 10 * time.Second
	KeepAliveWait   = 10 * time.Second
	KeepAliveMisses = 3
)

// ErrNotAnswering is returned by Pool.Client while the pooled connection to a server misses its probes: it is not
// closed yet (it may still answer), but nothing new should wait on it.
var ErrNotAnswering = errors.New("the connection to the server is not answering")

// pinger is what the keepalive needs of a connection (an *ssh.Client; tests use a fake).
type pinger interface {
	SendRequest(name string, wantReply bool, payload []byte) (bool, []byte, error)
	Wait() error
	Close() error
}

// keeper is the state of one connection's keepalive that others may poke at.
type keeper struct {
	kick    chan struct{}
	suspect atomic.Bool // the last probe was missed
}

var keepers sync.Map // pinger → *keeper, for as long as the connection's keepalive runs

func keeperOf(c pinger) *keeper {
	if v, ok := keepers.Load(c); ok {
		return v.(*keeper)
	}
	return nil
}

// Probe makes the keepalive of c send a probe now, unless it is already counting misses. Use it when there is a
// reason to doubt the connection: the network changed, the machine woke up, or typing gets no echo.
func Probe(c *ssh.Client) {
	if c == nil {
		return
	}
	if k := keeperOf(c); k != nil {
		k.poke()
	}
}

// ProbeAll is Probe for every open connection.
func ProbeAll() {
	keepers.Range(func(_, v any) bool {
		v.(*keeper).poke()
		return true
	})
}

// Suspect reports whether the last probe of c went unanswered (its keepalive is counting misses).
func Suspect(c *ssh.Client) bool {
	if c == nil {
		return false
	}
	k := keeperOf(c)
	return k != nil && k.suspect.Load()
}

func (k *keeper) poke() {
	select {
	case k.kick <- struct{}{}:
	default:
	}
}

// keepAlive runs the probes of c until the connection ends (see KeepAliveEvery), and closes it after misses
// unanswered probes in a row.
func keepAlive(c pinger, every, retry, wait time.Duration, misses int) {
	k := &keeper{kick: make(chan struct{}, 1)}
	keepers.Store(c, k)
	watchRoutes()
	defer keepers.Delete(c)
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()

	timer := time.NewTimer(every)
	defer timer.Stop()
	failed := 0
	for {
		select {
		case <-done:
			return
		case <-k.kick:
			if failed > 0 {
				continue // already probing every retry; the timer is still set
			}
			timer.Stop()
		case <-timer.C:
		}
		sent := time.Now()
		ok := probeOnce(c, wait, done)
		select {
		case <-done:
			return
		default:
		}
		if ok {
			failed = 0
			k.suspect.Store(false)
			timer.Reset(every)
			continue
		}
		failed++
		k.suspect.Store(true)
		if failed >= misses {
			c.Close()
			return
		}
		timer.Reset(max(0, retry-time.Since(sent)))
	}
}

// probeOnce sends one keepalive and reports whether it was answered within wait. A probe left unanswered keeps its
// goroutine until the reply comes or the connection closes; the next probe queues behind it, so a late reply still
// counts for the next one.
func probeOnce(c pinger, wait time.Duration, done <-chan struct{}) bool {
	res := make(chan error, 1)
	go func() {
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
		res <- err
	}()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case err := <-res:
		return err == nil
	case <-t.C:
		return false
	case <-done:
		return false
	}
}

// answers sends one keepalive on c and waits at most wait: alive when it was answered, closed when the request
// failed at once (the transport is gone), and neither when it timed out.
func answers(c pinger, wait time.Duration) (alive, closed bool) {
	res := make(chan error, 1)
	go func() {
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
		res <- err
	}()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case err := <-res:
		return err == nil, err != nil
	case <-t.C:
		return false, false
	}
}
