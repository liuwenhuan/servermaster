package actions

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// Progress is what a running file operation tells its caller (Caller.Progress): the moving line of one transfer to one
// server, or a plain note for the conversation. The interface shows the transfer as a line with a cancel button.
type Progress struct {
	ID     string // names one transfer to one server
	Op     string // "upload", "run", "pipe", "deploy"
	Name   string // the file
	Target string // the server's alias
	Done   int64
	Total  int64
	Speed  float64 // bytes per second
	State  string  // "running", "done", "failed", "cancelled"
	Err    string
	// Cancel stops this transfer (set on every event of a transfer).
	Cancel context.CancelFunc
	// Note, when non-empty, is a line for the conversation and the other fields are unused.
	Note string
	// Gen, when non-nil, says the assistant wrote a file (file.create): the interface shows a card for it.
	Gen *GenFile
}

// GenFile is a file the assistant wrote and that now lives in the conversation as a generated attachment.
type GenFile struct {
	ID, Name string
	Size     int64
	Preview  string // the first lines of its text
}

var progressSeq atomic.Int64

// notify tells the caller a line for the conversation (nil-safe).
func (ci *callInfo) notify(note string) {
	if ci.caller.Progress != nil {
		ci.caller.Progress(Progress{Note: note})
	}
}

// factTracked wraps the work of one server so that its progress and end reach Caller.Progress, and so that the
// transfer can be cancelled on its own. Without a Progress hook the work runs as it is.
func factTracked(op, name string, fn func(ctx context.Context, t opsTarget, prog func(transfer.Progress)) factEntry) func(ctx context.Context, t opsTarget) factEntry {
	return func(ctx context.Context, t opsTarget) factEntry {
		report := callFrom(ctx).caller.Progress
		if report == nil {
			return fn(ctx, t, nil)
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		ev := Progress{ID: fmt.Sprintf("t%d", progressSeq.Add(1)), Op: op, Name: name, Target: t.Alias, State: "running", Cancel: cancel}
		report(ev)
		en := fn(ctx, t, func(p transfer.Progress) {
			ev.Done, ev.Total, ev.Speed = p.Sent, p.Total, p.BytesPerSec
			report(ev)
		})
		switch en.Status {
		case "ok":
			ev.State = "done"
			if ev.Total > 0 {
				ev.Done = ev.Total
			}
		case "cancelled":
			ev.State = "cancelled"
		default:
			ev.State, ev.Err = "failed", en.Error
		}
		report(ev)
		return en
	}
}
