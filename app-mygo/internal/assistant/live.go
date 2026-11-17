package assistant

import (
	"context"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

// The live view of a running tool (spec/design/ai-running.md): each tool call gets a reporter that hears the servers'
// states and output (actions.HostProgress) and the steps of an action (actions.StepProgress), and turns them into
// EvToolProgress events for the interface. State changes go out at once; output is gathered and sent every
// liveFlushEvery, at most liveChunkMax per server and event (the tail). What the reporter sends is raw output for the
// screen on this computer: it never enters the model's messages or the audit trail.

const (
	liveFlushEvery = 150 * time.Millisecond
	liveChunkMax   = 32 << 10
)

type callKey struct{}

// liveReporter gathers the progress of one tool call.
type liveReporter struct {
	call, name string
	emit       func(Event)

	mu      sync.Mutex
	pending map[string]*HostLive
	order   []string
	step    *StepLive
	ticking bool
	closed  bool
	stop    chan struct{}
	stopped chan struct{}
}

func newLiveReporter(call, name string, emit func(Event)) *liveReporter {
	return &liveReporter{call: call, name: name, emit: emit, pending: map[string]*HostLive{}}
}

// with puts the reporter into ctx: the actions' step and host progress, and the call id for confirmations.
func (r *liveReporter) with(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, callKey{}, r.call)
	ctx = actions.WithHostProgress(ctx, r.host)
	return actions.WithStepProgress(ctx, r.stepProgress)
}

// callFrom is the id of the tool call ctx belongs to ("" outside one).
func callFrom(ctx context.Context) string {
	id, _ := ctx.Value(callKey{}).(string)
	return id
}

func (r *liveReporter) entry(server string) *HostLive {
	h := r.pending[server]
	if h == nil {
		h = &HostLive{Server: server}
		r.pending[server] = h
		r.order = append(r.order, server)
	}
	return h
}

// host takes one server event. A state change is sent at once (with the output gathered before it); output alone
// waits for the next tick.
func (r *liveReporter) host(p actions.HostProgress) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	h := r.entry(p.Server)
	if p.Final {
		h.Output, h.Replace = tail(string(p.Output), liveChunkMax), true
	} else if len(p.Output) > 0 && !h.Replace {
		h.Output = tail(h.Output+string(p.Output), liveChunkMax)
	}
	if p.State == "" {
		r.tickLocked()
		return
	}
	h.State, h.ExitCode, h.HasExit, h.Err = p.State, p.ExitCode, p.HasExit, p.Err
	r.flushLocked()
}

func (r *liveReporter) stepProgress(p actions.StepProgress) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	item := p.Item
	if item == "" {
		item = p.Detail
	}
	r.step = &StepLive{Done: p.Done, Total: p.Total, Item: item}
	r.flushLocked()
}

// tickLocked starts the timer that sends gathered output, once per reporter.
func (r *liveReporter) tickLocked() {
	if r.ticking {
		return
	}
	r.ticking = true
	r.stop, r.stopped = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(r.stopped)
		t := time.NewTicker(liveFlushEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				r.mu.Lock()
				r.flushLocked()
				r.mu.Unlock()
			case <-r.stop:
				return
			}
		}
	}()
}

// flushLocked sends what changed since the last event, if anything.
func (r *liveReporter) flushLocked() {
	if len(r.order) == 0 && r.step == nil {
		return
	}
	ev := Event{Kind: EvToolProgress, Call: r.call, Name: r.name, Step: r.step}
	for _, s := range r.order {
		ev.Hosts = append(ev.Hosts, *r.pending[s])
	}
	r.pending, r.order, r.step = map[string]*HostLive{}, nil, nil
	r.emit(ev)
}

// close sends what is left and stops: nothing of this call is sent after it (the tool's result comes next).
func (r *liveReporter) close() {
	r.mu.Lock()
	r.closed = true
	stop, stopped := r.stop, r.stopped
	r.mu.Unlock()
	if stop != nil {
		close(stop)
		<-stopped
	}
	r.mu.Lock()
	r.flushLocked()
	r.mu.Unlock()
}

// tail keeps the last n bytes of s, starting at a whole character.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for i := 0; i < len(s) && i < 4; i++ {
		if s[i]&0xC0 != 0x80 {
			return s[i:]
		}
	}
	return s
}
