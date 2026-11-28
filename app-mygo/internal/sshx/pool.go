package sshx

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Pool keeps one connection per server, reconnects with backoff, and closes idle connections.
type Pool struct {
	HostKeys HostKeys
	Idle     time.Duration // close connections unused this long (default 5 min); a held connection is never idle
	Sweep    time.Duration // how often the reaper looks (default 1 min)

	mu    sync.Mutex
	conns map[string]*entry
	stop  chan struct{}
}

// entry is the connection to one server. Two locks, so that no one waits for the network:
//   - mu guards the fields below and is only ever held for a moment: never while dialing, probing or waiting for a
//     connection to answer. Drop, Retry, Hold, Failures and the idle reaper take it, and some of them run on the
//     interface's thread (the 重连 button), so they must not stand behind a dial that takes seconds to give up.
//   - dial makes the callers of Client for the same server go one at a time (one dial, not several); it is held for
//     as long as the dial or the liveness check takes.
type entry struct {
	dial sync.Mutex

	mu       sync.Mutex
	client   *ssh.Client
	lastUse  time.Time
	failures int
	nextTry  time.Time
	lastErr  error
	holds    int                // open terminals on this connection
	cancel   context.CancelFunc // ends the dial in progress, if any (Drop)
	dropped  bool               // Drop was called: this entry is out of the pool and is not dialed or kept any more
}

// ErrDropped is what a dial gets when the connection was reset by Drop while it was being made.
var ErrDropped = errors.New("the connection was reset")

// NewPool creates a pool and starts its idle reaper.
func NewPool(hk HostKeys) *Pool { return newPool(hk, 5*time.Minute, time.Minute) }

// newPool is NewPool with its timings set before the reaper starts (the fields are read by that goroutine,
// so they must not be changed afterwards).
func newPool(hk HostKeys, idle, sweep time.Duration) *Pool {
	p := &Pool{HostKeys: hk, Idle: idle, Sweep: sweep, conns: map[string]*entry{}, stop: make(chan struct{})}
	go p.reap()
	return p
}

// ErrBackoff is returned while a server is in its reconnect backoff window.
type ErrBackoff struct {
	Until time.Time
	Last  error
}

func (e *ErrBackoff) Error() string { return "waiting to reconnect: " + e.Last.Error() }
func (e *ErrBackoff) Unwrap() error { return e.Last }

// Failures returns how many consecutive connection attempts to a server failed.
func (p *Pool) Failures(id string) int {
	p.mu.Lock()
	e := p.conns[id]
	p.mu.Unlock()
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.failures
}

// Client returns a live connection to t, dialing if needed. It does not hold the entry's state lock while it waits
// for the network (see entry), so Drop ends a dial in progress at once.
func (p *Pool) Client(ctx context.Context, t Target) (*ssh.Client, error) {
	p.mu.Lock()
	e := p.conns[t.ID]
	if e == nil {
		e = &entry{}
		p.conns[t.ID] = e
	}
	p.mu.Unlock()

	e.dial.Lock()
	defer e.dial.Unlock()
	e.mu.Lock()
	e.lastUse = time.Now()
	cl, dropped := e.client, e.dropped
	e.mu.Unlock()
	if dropped {
		return nil, ErrDropped
	}
	if cl != nil {
		// A connection that is missing its probes is left to its keepalive, which closes it or finds it answering
		// again; until then nothing new waits on it.
		if Suspect(cl) {
			return nil, ErrNotAnswering
		}
		// Cheap liveness check: a dead transport fails at once, and one that does not answer in time (the network
		// changed under it) is not waited on for as long as the system's TCP timeout.
		wait := KeepAliveWait
		if dl, ok := ctx.Deadline(); ok {
			wait = min(wait, max(time.Until(dl), 0))
		}
		alive, closed := answers(cl, wait)
		if alive {
			return cl, nil
		}
		if !closed {
			Probe(cl)
			return nil, ErrNotAnswering
		}
		cl.Close()
		e.mu.Lock()
		if e.client == cl {
			e.client = nil
		}
		e.mu.Unlock()
	}
	e.mu.Lock()
	next, last := e.nextTry, e.lastErr
	e.mu.Unlock()
	if time.Now().Before(next) {
		return nil, &ErrBackoff{Until: next, Last: last}
	}
	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.mu.Lock()
	if e.dropped {
		e.mu.Unlock()
		return nil, ErrDropped
	}
	e.cancel = cancel
	e.mu.Unlock()

	c, err := Dial(dctx, t, p.HostKeys)

	e.mu.Lock()
	defer e.mu.Unlock()
	e.cancel = nil
	if e.dropped { // reset while dialing: not a failure of the server, and nothing is kept
		if err == nil {
			go c.Close()
		}
		return nil, ErrDropped
	}
	if err != nil {
		e.failures++
		e.lastErr = err
		// Host key problems need the user, not retries.
		var changed *ErrHostKeyChanged
		if !errors.As(err, &changed) && !errors.Is(err, ErrHostKeyRejected) {
			backoff := time.Second << min(e.failures-1, 6) // 1s .. 64s
			e.nextTry = time.Now().Add(min(backoff, 60*time.Second))
		}
		return nil, err
	}
	e.client, e.failures, e.lastErr, e.nextTry = c, 0, nil, time.Time{}
	return c, nil
}

// Retry forgets the reconnect backoff of a server (or of every server when id is ""), so the next Client dials at
// once. Use it when the reason for the failures may be gone: the network changed, or the user asked to retry.
func (p *Pool) Retry(id string) {
	p.mu.Lock()
	var es []*entry
	for k, e := range p.conns {
		if id == "" || k == id {
			es = append(es, e)
		}
	}
	p.mu.Unlock()
	for _, e := range es {
		e.mu.Lock()
		e.nextTry = time.Time{}
		e.mu.Unlock()
	}
}

// Hold keeps the connection to a server from being closed as idle for as long as something (an open terminal)
// is using it; call the returned function, once, when that is over. The connection itself is kept warm by the
// keepalive that every connection runs (see KeepAliveEvery).
func (p *Pool) Hold(id string) (release func()) {
	p.mu.Lock()
	e := p.conns[id]
	if e == nil {
		e = &entry{}
		p.conns[id] = e
	}
	p.mu.Unlock()
	e.mu.Lock()
	e.holds++
	e.lastUse = time.Now()
	e.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			e.mu.Lock()
			e.holds--
			e.lastUse = time.Now()
			e.mu.Unlock()
		})
	}
}

// Exec runs a command on t through the pooled connection.
func (p *Pool) Exec(ctx context.Context, t Target, command string, stdin []byte, onOutput func([]byte)) (ExecResult, error) {
	c, err := p.Client(ctx, t)
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	defer p.Hold(t.ID)() // a long command must not see its connection closed as idle
	return Exec(ctx, c, command, stdin, onOutput, !t.Windows)
}

// Drop closes and forgets the connection to a server (after its settings change, or the user asked to reconnect). It
// ends a dial in progress and returns at once: it is called on the interface's thread, and closing a connection
// that does not answer is left to the background.
func (p *Pool) Drop(id string) {
	p.mu.Lock()
	e := p.conns[id]
	delete(p.conns, id)
	p.mu.Unlock()
	if e == nil {
		return
	}
	e.mu.Lock()
	e.dropped = true
	if e.cancel != nil {
		e.cancel()
	}
	cl := e.client
	e.client = nil
	e.mu.Unlock()
	if cl != nil {
		go cl.Close()
	}
}

// Close closes every connection and stops the reaper.
func (p *Pool) Close() {
	close(p.stop)
	p.mu.Lock()
	ids := make([]string, 0, len(p.conns))
	for id := range p.conns {
		ids = append(ids, id)
	}
	p.mu.Unlock()
	for _, id := range ids {
		p.Drop(id)
	}
}

func (p *Pool) reap() {
	t := time.NewTicker(p.Sweep)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
		}
		p.mu.Lock()
		es := make([]*entry, 0, len(p.conns))
		for _, e := range p.conns {
			es = append(es, e)
		}
		p.mu.Unlock() // the pool's lock is not held while the entries are looked at
		for _, e := range es {
			var idle *ssh.Client
			e.mu.Lock()
			if e.client != nil && e.holds == 0 && time.Since(e.lastUse) > p.Idle {
				idle, e.client = e.client, nil
			}
			e.mu.Unlock()
			if idle != nil {
				idle.Close()
			}
		}
	}
}
