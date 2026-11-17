// Package jobs runs one command on many servers: limited concurrency, an optional canary that must
// succeed and be confirmed before the rest start, pause-on-failure, live output and cancellation.
package jobs

import (
	"context"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// Item is one server's share of a job, already rendered for its OS.
type Item struct {
	ServerID string
	Target   sshx.Target
	Command  string
	Stdin    []byte
	Root     bool   // Command is a plain `sh -s`: run it as root (sudo, with the login password if the target has one)
	Skip     string // non-empty: do not run, report this reason (e.g. "Windows 不支持")
}

// Options control a run.
type Options struct {
	Concurrency   int  // default 3
	Canary        bool // run Items[0] alone first and wait for Continue
	PauseOnFail   bool // stop starting new items after a failure (running ones finish)
	OutputLimit   int  // bytes of output kept per item (head+tail), default 64 KiB
	Timeout       time.Duration
	CancelOnClose bool
}

// Status of one item.
type Status string

const (
	Queued    Status = "queued"
	Running   Status = "running"
	OK        Status = "ok"
	Failed    Status = "failed"
	Skipped   Status = "skipped"
	Cancelled Status = "cancelled"
)

// EventKind tells what an Event reports.
type EventKind int

const (
	EvStatus     EventKind = iota // an item changed status
	EvOutput                      // output chunk for an item
	EvCanaryDone                  // the canary finished; the run waits for Continue(true/false)
	EvPaused                      // a failure stopped new items (PauseOnFail)
	EvDone                        // the run ended; no more events
)

// Event is sent on Run.Events.
type Event struct {
	Kind     EventKind
	ServerID string
	Status   Status
	ExitCode int
	Duration time.Duration
	Output   []byte // EvOutput: the chunk; EvStatus with a final status: the kept output
	Err      string
	Canary   bool // EvStatus for the canary item
}

// Run is a started job.
type Run struct {
	events   chan Event
	cont     chan bool
	cancel   context.CancelFunc
	mu       sync.Mutex
	statuses map[string]Status
}

// Events delivers progress; it is closed after EvDone.
func (r *Run) Events() <-chan Event { return r.events }

// Continue answers EvCanaryDone (true: run the rest; false: stop) or resumes after EvPaused.
func (r *Run) Continue(ok bool) {
	select {
	case r.cont <- ok:
	default:
	}
}

// Cancel stops the run; running commands are killed on the server.
func (r *Run) Cancel() { r.cancel() }

// Status returns an item's current status.
func (r *Run) Status(id string) Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.statuses[id]
}

// Exec is how a run executes one item (sshx.Pool.Exec in the app; replaceable in tests).
type Exec func(ctx context.Context, t sshx.Target, command string, stdin []byte, onOutput func([]byte)) (sshx.ExecResult, error)

// Start begins a run.
func Start(exec Exec, items []Item, opt Options) *Run {
	if opt.Concurrency <= 0 {
		opt.Concurrency = 3
	}
	if opt.OutputLimit <= 0 {
		opt.OutputLimit = 64 << 10
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Run{events: make(chan Event, 256), cont: make(chan bool, 1), cancel: cancel, statuses: map[string]Status{}}
	for _, it := range items {
		r.statuses[it.ServerID] = Queued
	}
	go r.loop(ctx, exec, items, opt)
	return r
}

func (r *Run) emit(e Event) {
	if e.Kind == EvStatus {
		r.mu.Lock()
		r.statuses[e.ServerID] = e.Status
		r.mu.Unlock()
	}
	r.events <- e
}

func (r *Run) loop(ctx context.Context, exec Exec, items []Item, opt Options) {
	defer func() {
		r.emit(Event{Kind: EvDone})
		close(r.events)
		r.cancel()
	}()
	rest := items
	if opt.Canary && len(items) > 1 {
		canary := items[0]
		rest = items[1:]
		st := r.runOne(ctx, exec, canary, opt, true)
		if ctx.Err() != nil {
			r.cancelAll(rest)
			return
		}
		if st == Failed && opt.PauseOnFail {
			r.emit(Event{Kind: EvPaused, ServerID: canary.ServerID})
		} else {
			r.emit(Event{Kind: EvCanaryDone, ServerID: canary.ServerID, Status: st})
		}
		select {
		case ok := <-r.cont:
			if !ok {
				r.cancelAll(rest)
				return
			}
		case <-ctx.Done():
			r.cancelAll(rest)
			return
		}
	}
	sem := make(chan struct{}, opt.Concurrency)
	var wg sync.WaitGroup
	var failMu sync.Mutex
	failed := false
	for i, it := range rest {
		failMu.Lock()
		stop := failed && opt.PauseOnFail
		failMu.Unlock()
		if stop {
			r.emit(Event{Kind: EvPaused})
			select {
			case ok := <-r.cont:
				if ok {
					failMu.Lock()
					failed = false
					failMu.Unlock()
					break
				}
				wg.Wait()
				r.cancelAll(rest[i:])
				return
			case <-ctx.Done():
				wg.Wait()
				r.cancelAll(rest[i:])
				return
			}
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			r.cancelAll(rest[i:])
			return
		}
		wg.Add(1)
		go func(it Item) {
			defer func() { <-sem; wg.Done() }()
			if r.runOne(ctx, exec, it, opt, false) == Failed {
				failMu.Lock()
				failed = true
				failMu.Unlock()
			}
		}(it)
		// Give a just-failed item the chance to stop the next start when concurrency is 1.
		if opt.Concurrency == 1 {
			sem <- struct{}{}
			<-sem
		}
	}
	wg.Wait()
}

func (r *Run) cancelAll(items []Item) {
	for _, it := range items {
		if r.Status(it.ServerID) == Queued {
			r.emit(Event{Kind: EvStatus, ServerID: it.ServerID, Status: Cancelled})
		}
	}
}

func (r *Run) runOne(ctx context.Context, exec Exec, it Item, opt Options, canary bool) Status {
	if it.Skip != "" {
		r.emit(Event{Kind: EvStatus, ServerID: it.ServerID, Status: Skipped, Err: it.Skip, Canary: canary})
		return Skipped
	}
	r.emit(Event{Kind: EvStatus, ServerID: it.ServerID, Status: Running, Canary: canary})
	cctx := ctx
	if opt.Timeout > 0 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, opt.Timeout)
		defer cancel()
	}
	command, stdin := it.Command, it.Stdin
	if it.Root {
		command, stdin = remote.Elevate(command, stdin, it.Target.Password)
	}
	res, err := exec(cctx, it.Target, command, stdin, func(b []byte) {
		r.emit(Event{Kind: EvOutput, ServerID: it.ServerID, Output: b})
	})
	out := keep(append(res.Stdout, res.Stderr...), opt.OutputLimit)
	st := OK
	ev := Event{Kind: EvStatus, ServerID: it.ServerID, ExitCode: res.ExitCode, Duration: res.Duration, Output: out, Canary: canary}
	switch {
	case ctx.Err() != nil:
		st = Cancelled
	case err != nil:
		st, ev.Err = Failed, err.Error()
	case res.ExitCode != 0:
		st = Failed
	}
	ev.Status = st
	r.emit(ev)
	return st
}

// keep returns at most limit bytes: the head and the tail, joined by a marker.
func keep(b []byte, limit int) []byte {
	if len(b) <= limit {
		return b
	}
	h := limit * 2 / 3
	t := limit - h
	out := append([]byte(nil), b[:h]...)
	out = append(out, []byte(i18n.Tr("\n… 中间省略 …\n"))...)
	return append(out, b[len(b)-t:]...)
}
