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

type entry struct {
	mu       sync.Mutex
	client   *ssh.Client
	lastUse  time.Time
	failures int
	nextTry  time.Time
	lastErr  error
	holds    int // open terminals on this connection
}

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

// Client returns a live connection to t, dialing if needed.
func (p *Pool) Client(ctx context.Context, t Target) (*ssh.Client, error) {
	p.mu.Lock()
	e := p.conns[t.ID]
	if e == nil {
		e = &entry{}
		p.conns[t.ID] = e
	}
	p.mu.Unlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastUse = time.Now()
	if e.client != nil {
		// A connection that is missing its probes is left to its keepalive, which closes it or finds it answering
		// again; until then nothing new waits on it.
		if Suspect(e.client) {
			return nil, ErrNotAnswering
		}
		// Cheap liveness check: a dead transport fails at once, and one that does not answer in time (the network
		// changed under it) is not waited on for as long as the system's TCP timeout.
		wait := KeepAliveWait
		if dl, ok := ctx.Deadline(); ok {
			wait = min(wait, max(time.Until(dl), 0))
		}
		alive, closed := answers(e.client, wait)
		if alive {
			return e.client, nil
		}
		if !closed {
			Probe(e.client)
			return nil, ErrNotAnswering
		}
		e.client.Close()
		e.client = nil
	}
	if time.Now().Before(e.nextTry) {
		return nil, &ErrBackoff{Until: e.nextTry, Last: e.lastErr}
	}
	c, err := Dial(ctx, t, p.HostKeys)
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

// Drop closes and forgets the connection to a server (after its settings change).
func (p *Pool) Drop(id string) {
	p.mu.Lock()
	e := p.conns[id]
	delete(p.conns, id)
	p.mu.Unlock()
	if e != nil {
		e.mu.Lock()
		if e.client != nil {
			e.client.Close()
		}
		e.mu.Unlock()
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
		for _, e := range p.conns {
			e.mu.Lock()
			if e.client != nil && e.holds == 0 && time.Since(e.lastUse) > p.Idle {
				e.client.Close()
				e.client = nil
			}
			e.mu.Unlock()
		}
		p.mu.Unlock()
	}
}
