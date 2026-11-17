package actions

import (
	"bytes"
	"context"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/jobs"
)

// StepProgress is the progress of a long action that works through a list of items (the sources of the IP
// reputation test, the services of the streaming test): "Done of Total finished, now Item". It is separate from
// Progress (file transfers, file_progress.go), whose name the lead's brief would have collided with.
//
// Events: an item that starts has Detail "querying" style text and Data nil; an item that finished carries its
// result in Data (the action says what: for nettest.reputation a nettest.RepSource) and, when it failed, Err.
type StepProgress struct {
	Done, Total int
	Item        string // what is being worked on, e.g. "web-1 · ip-api.com"
	Detail      string // one line, Chinese
	Err         string
	Data        any // the finished item's own result, nil for a "started" event
}

type stepProgressKey struct{}

// WithStepProgress returns a context whose actions report StepProgress to fn. The callback is serialised: actions run
// their items in several goroutines, but fn is never called concurrently (a mutex in the wrapper guarantees it), so the
// interface may update its state without its own lock. fn must return quickly. A nil fn gives a plain ctx.
func WithStepProgress(ctx context.Context, fn func(StepProgress)) context.Context {
	if fn == nil {
		return ctx
	}
	var mu sync.Mutex
	return context.WithValue(ctx, stepProgressKey{}, func(p StepProgress) {
		mu.Lock()
		defer mu.Unlock()
		fn(p)
	})
}

// StepProgressFrom returns the callback of ctx, or a no-op: it is never nil.
func StepProgressFrom(ctx context.Context) func(StepProgress) {
	if fn, ok := ctx.Value(stepProgressKey{}).(func(StepProgress)); ok {
		return fn
	}
	return func(StepProgress) {}
}

// HostProgress is the live state of one server while a command runs on several (ops.run_command, ops.run_template, the
// assistant's run_command): its state and the output as it arrives. It is for the interface on this computer only: the
// output is the server's raw text, never what goes to a model (that is the action's result, redacted by the caller).
type HostProgress struct {
	Server   string // alias
	State    string // queued running ok failed cancelled skipped; "" for an output chunk only
	ExitCode int
	HasExit  bool
	Output   []byte // a chunk of stdout as it arrives; with Final, all the output that was kept (stdout and stderr)
	Final    bool   // the server finished: Output replaces what was streamed
	Err      string
}

type hostProgressKey struct{}

// WithHostProgress returns a context whose command runs report HostProgress to fn, serialised like WithStepProgress.
// fn must return quickly. A nil fn gives a plain ctx.
func WithHostProgress(ctx context.Context, fn func(HostProgress)) context.Context {
	if fn == nil {
		return ctx
	}
	var mu sync.Mutex
	return context.WithValue(ctx, hostProgressKey{}, func(p HostProgress) {
		mu.Lock()
		defer mu.Unlock()
		fn(p)
	})
}

// HostProgressFrom returns the callback of ctx, or nil when nobody listens (then nothing needs to be streamed).
func HostProgressFrom(ctx context.Context) func(HostProgress) {
	fn, _ := ctx.Value(hostProgressKey{}).(func(HostProgress))
	return fn
}

type execOutputKey struct{}

// WithExecOutput returns a context whose executor passes the command's output chunks to fn as they arrive (an
// executor that cannot stream ignores it). The chunk is the executor's buffer: fn copies what it keeps.
func WithExecOutput(ctx context.Context, fn func([]byte)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, execOutputKey{}, fn)
}

// ExecOutputFrom returns the output callback of ctx, or nil.
func ExecOutputFrom(ctx context.Context) func([]byte) {
	fn, _ := ctx.Value(execOutputKey{}).(func([]byte))
	return fn
}

// JobOutputSink is what a jobs.Exec gives its executor so that the output reaches the run as EvOutput events: the
// chunks are copied (the executor reuses its buffer). It returns ctx unchanged when onOutput is nil.
func JobOutputSink(ctx context.Context, onOutput func([]byte)) context.Context {
	if onOutput == nil {
		return ctx
	}
	return WithExecOutput(ctx, func(b []byte) {
		if len(b) > 0 {
			onOutput(bytes.Clone(b))
		}
	})
}

// ReportJob turns an event of a jobs run into HostProgress for fn (nil: nothing). alias names the server.
func ReportJob(fn func(HostProgress), alias string, ev jobs.Event) {
	if fn == nil {
		return
	}
	switch ev.Kind {
	case jobs.EvOutput:
		if len(ev.Output) > 0 {
			fn(HostProgress{Server: alias, Output: ev.Output})
		}
	case jobs.EvStatus:
		hp := HostProgress{Server: alias, State: string(ev.Status), Err: ev.Err}
		switch ev.Status {
		case jobs.Queued, jobs.Running:
		default:
			hp.Final, hp.Output = true, ev.Output
			if ev.Status == jobs.OK || ev.Status == jobs.Failed {
				hp.ExitCode, hp.HasExit = ev.ExitCode, ev.Err == ""
			}
		}
		fn(hp)
	}
}
