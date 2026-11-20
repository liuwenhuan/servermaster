// Package termlink keeps a terminal connected across a dropped connection: it sits between the terminal widget and
// the SSH shell, and when the connection goes away (not when the shell exits) it dials a new shell and carries on in
// the same terminal, so the screen and its history stay. What ran in the old shell is gone unless the shell is kept
// on the server (tmux, see core.OpenKeptShell).
package termlink

import (
	"context"
	"io"
	"sync"
	"time"
)

// Conn is one shell: an *sshx.Shell.
type Conn interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	// Dropped reports, once Read failed, whether the connection went away (rather than the shell exiting).
	Dropped() bool
	// Probe asks the connection's keepalive to check now that the server still answers.
	Probe()
}

// Dial opens a new shell of the given size.
type Dial func(ctx context.Context, cols, rows int) (Conn, error)

// State of a link.
type State int

const (
	Live         State = iota // connected
	Reconnecting              // the connection dropped; dialing again
	Stopped                   // reconnecting gave up (GiveUp passed); RetryNow starts again
	Ended                     // the shell exited, or the link was closed
)

// Status is what the terminal shows about its link.
type Status struct {
	State   State
	Attempt int       // dial attempts since the drop (or since RetryNow after Stopped)
	Since   time.Time // when the connection dropped
	Err     error     // what the last attempt failed with
}

// Options of a link. Zero durations take the defaults.
type Options struct {
	Dial        Dial
	GiveUp      time.Duration                   // stop reconnecting this long after the drop (5 min)
	Backoff     func(attempt int) time.Duration // wait after a failed attempt (1, 2, 4 s, then 5 s)
	DialTimeout time.Duration                   // one attempt (20 s)
	EchoWait    time.Duration                   // typing that gets no output for this long probes the connection (3 s)
	Cols, Rows  int                             // the size the first shell was opened with

	OnChange func()        // the status changed (any goroutine)
	OnDrop   func()        // the connection dropped, before reconnecting starts
	OnBack   func()        // connected again after a drop
	DropText func() []byte // shown in the terminal when the connection drops
	BackText func() []byte // shown in the terminal when it is connected again
}

// Link is an io.ReadWriteCloser with Resize for the terminal widget.
type Link struct {
	o Options

	mu      sync.Mutex
	cur     Conn // nil while not connected
	st      Status
	window  time.Time // start of the current reconnect window (GiveUp counts from it)
	gen     int       // bumped for each reconnect loop; an older loop stops
	inject  []byte    // text to hand to the terminal before the next output
	wake    chan struct{}
	retry   chan struct{}
	done    chan struct{}
	closed  bool
	cols    int
	rows    int
	lastOut time.Time
	echo    *time.Timer
}

// New starts a link on first, an open shell.
func New(first Conn, o Options) *Link {
	if o.GiveUp <= 0 {
		o.GiveUp = 5 * time.Minute
	}
	if o.Backoff == nil {
		o.Backoff = DefaultBackoff
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = 20 * time.Second
	}
	if o.EchoWait <= 0 {
		o.EchoWait = 3 * time.Second
	}
	return &Link{o: o, cur: first, cols: o.Cols, rows: o.Rows,
		wake: make(chan struct{}), retry: make(chan struct{}, 1), done: make(chan struct{})}
}

// DefaultBackoff waits 1, 2 and 4 seconds after the first failed attempts, then 5: once the network is back the tab
// is connected again within seconds.
func DefaultBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 3 {
		return 5 * time.Second
	}
	return time.Second << (attempt - 1)
}

// Status returns the current status.
func (l *Link) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st
}

// broadcast wakes the readers waiting for a change (l.mu held).
func (l *Link) broadcast() {
	close(l.wake)
	l.wake = make(chan struct{})
}

func (l *Link) changed() {
	if l.o.OnChange != nil {
		l.o.OnChange()
	}
}

// Read returns the shell's output. When the connection drops it does not end: it waits for the next shell. It ends
// (io.EOF) when the shell exits or the link is closed.
func (l *Link) Read(p []byte) (int, error) {
	for {
		l.mu.Lock()
		if len(l.inject) > 0 {
			n := copy(p, l.inject)
			l.inject = l.inject[n:]
			l.mu.Unlock()
			return n, nil
		}
		if l.closed || l.st.State == Ended {
			l.mu.Unlock()
			return 0, io.EOF
		}
		cur, wake := l.cur, l.wake
		l.mu.Unlock()
		if cur == nil {
			<-wake
			continue
		}
		n, err := cur.Read(p)
		if n > 0 {
			l.mu.Lock()
			l.lastOut = time.Now()
			l.mu.Unlock()
			return n, nil
		}
		if err != nil {
			l.lost(cur)
		}
	}
}

// lost handles the end of cur's output.
func (l *Link) lost(cur Conn) {
	dropped := cur.Dropped()
	cur.Close()
	l.mu.Lock()
	if l.cur != cur || l.closed {
		l.mu.Unlock()
		return
	}
	l.cur = nil
	if !dropped {
		l.st = Status{State: Ended}
		l.broadcast()
		l.mu.Unlock()
		l.changed()
		return
	}
	now := time.Now()
	l.st = Status{State: Reconnecting, Since: now}
	l.window = now
	if l.o.DropText != nil {
		l.inject = append(l.inject, l.o.DropText()...)
	}
	l.gen++
	gen := l.gen
	l.broadcast()
	l.mu.Unlock()
	if l.o.OnDrop != nil {
		l.o.OnDrop()
	}
	l.changed()
	go l.reconnect(gen)
}

// reconnect dials until it gets a shell, the window passes, or the link is closed or restarted.
func (l *Link) reconnect(gen int) {
	for {
		l.mu.Lock()
		if l.closed || l.gen != gen {
			l.mu.Unlock()
			return
		}
		if time.Since(l.window) >= l.o.GiveUp {
			l.st.State = Stopped
			l.mu.Unlock()
			l.changed()
			return
		}
		l.st.Attempt++
		cols, rows := l.cols, l.rows
		l.mu.Unlock()
		l.changed()

		ctx, cancel := context.WithTimeout(context.Background(), l.o.DialTimeout)
		c, err := l.o.Dial(ctx, cols, rows)
		cancel()

		l.mu.Lock()
		if l.closed || l.gen != gen {
			l.mu.Unlock()
			if c != nil {
				c.Close()
			}
			return
		}
		if err == nil {
			l.cur = c
			l.st = Status{State: Live}
			if l.o.BackText != nil {
				l.inject = append(l.inject, l.o.BackText()...)
			}
			resize := l.cols != cols || l.rows != rows
			cols, rows = l.cols, l.rows
			l.broadcast()
			l.mu.Unlock()
			if resize {
				_ = c.Resize(cols, rows)
			}
			if l.o.OnBack != nil {
				l.o.OnBack()
			}
			l.changed()
			return
		}
		l.st.Err = err
		attempt := l.st.Attempt
		left := l.o.GiveUp - time.Since(l.window)
		l.mu.Unlock()
		l.changed()
		wait := max(min(l.o.Backoff(attempt), left), 0)
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-l.retry:
		case <-l.done:
			t.Stop()
			return
		}
		t.Stop()
	}
}

// RetryNow dials at once: while reconnecting it cuts the wait short, and after Stopped it starts a new window.
func (l *Link) RetryNow() {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.closed:
	case l.st.State == Reconnecting:
		select {
		case l.retry <- struct{}{}:
		default:
		}
	case l.st.State == Stopped:
		l.st.State, l.st.Attempt = Reconnecting, 0
		l.window = time.Now()
		l.gen++
		select { // a stale signal must not skip the first wait of the new loop
		case <-l.retry:
		default:
		}
		go l.reconnect(l.gen)
		go l.changed()
	}
}

// Probe asks the current connection to check that the server still answers (the network changed, the machine woke).
func (l *Link) Probe() {
	l.mu.Lock()
	cur := l.cur
	l.mu.Unlock()
	if cur != nil {
		cur.Probe()
	}
}

// Write sends typing to the shell. While not connected it is dropped: replaying it into the next shell could run a
// half-typed command.
func (l *Link) Write(p []byte) (int, error) {
	l.mu.Lock()
	cur := l.cur
	l.mu.Unlock()
	if cur == nil {
		return len(p), nil
	}
	if _, err := cur.Write(p); err != nil {
		return len(p), nil // the read side sees the end and reconnects
	}
	l.watchEcho(cur)
	return len(p), nil
}

// watchEcho probes the connection when typing gets no output within EchoWait: a connection the network dropped
// under it shows nothing at all, and the probes find out sooner than the keepalive's interval.
func (l *Link) watchEcho(cur Conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.echo != nil {
		return
	}
	from := time.Now()
	l.echo = time.AfterFunc(l.o.EchoWait, func() {
		l.mu.Lock()
		quiet := l.lastOut.Before(from) && l.cur == cur
		l.echo = nil
		l.mu.Unlock()
		if quiet {
			cur.Probe()
		}
	})
}

// Resize sets the size of the shell, and of the next one.
func (l *Link) Resize(cols, rows int) error {
	l.mu.Lock()
	l.cols, l.rows = cols, rows
	cur := l.cur
	l.mu.Unlock()
	if cur != nil {
		return cur.Resize(cols, rows)
	}
	return nil
}

// Close ends the link and its shell.
func (l *Link) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	close(l.done)
	cur := l.cur
	l.cur = nil
	if l.echo != nil {
		l.echo.Stop()
		l.echo = nil
	}
	if l.st.State != Ended {
		l.st = Status{State: Ended}
	}
	l.broadcast()
	l.mu.Unlock()
	if cur != nil {
		return cur.Close()
	}
	return nil
}
