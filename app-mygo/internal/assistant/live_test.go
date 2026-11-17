package assistant

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// streamExec writes its output in chunks through the context's output callback, as the SSH executor does, and ends
// a command only when the test says so.
type streamExec struct {
	*fakeExec
	chunks []string
	gate   chan struct{} // closed: the commands end
	code   int
	mu     sync.Mutex
	ctxErr []error
}

func (e *streamExec) Command(ctx context.Context, id, command string) (CmdResult, error) {
	out := actions.ExecOutputFrom(ctx)
	var all strings.Builder
	for _, c := range e.chunks {
		buf := []byte(c)
		if out != nil {
			out(buf)
		}
		for i := range buf { // the executor reuses its buffer: the callback must have copied the chunk
			buf[i] = 'X'
		}
		all.WriteString(c)
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-e.gate:
	case <-ctx.Done():
		e.mu.Lock()
		e.ctxErr = append(e.ctxErr, ctx.Err())
		e.mu.Unlock()
		return CmdResult{ExitCode: -1, Output: all.String()}, ctx.Err()
	}
	return CmdResult{ExitCode: e.code, Output: all.String() + "stderr-tail\n"}, nil
}

func liveSession(t *testing.T, ex Executor, calls ...llm.ToolCall) (*Session, *fakeModel) {
	t.Helper()
	model := &fakeModel{t: t, steps: []modelStep{{calls: calls}, {text: "好了"}}}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: model, Executor: ex})
	if err != nil {
		t.Fatal(err)
	}
	return s, model
}

func runCall(id, args string) llm.ToolCall {
	c := llm.ToolCall{ID: id, Type: "function"}
	c.Function.Name, c.Function.Arguments = "run_command", args
	return c
}

// The output of a running command reaches the interface in gathered chunks, each server's state as it changes, all
// before the tool's result; the raw output (a real IP) never reaches the model.
func TestLiveProgressOfARunningCommand(t *testing.T) {
	fx := loadFixture(t)
	ex := &streamExec{fakeExec: newFakeExec(fx, &scenario{}), gate: make(chan struct{}),
		chunks: []string{"line 1\n", "line 2 from 203.0.113.41\n", "line 3\n"}}
	s, _ := liveSession(t, ex, runCall("k1", `{"servers":["fra-db-01","tokyo-web-01"],"command":"uptime"}`))
	var evs []Event
	resultAt := -1
	go func() { time.Sleep(300 * time.Millisecond); close(ex.gate) }()
	for ev := range s.Turn(context.Background(), "go") {
		switch ev.Kind {
		case EvToolProgress:
			if resultAt >= 0 {
				t.Errorf("progress after the result: %+v", ev)
			}
			if ev.Call != "k1" || ev.Name != "run_command" {
				t.Errorf("progress of %q/%q", ev.Call, ev.Name)
			}
			evs = append(evs, ev)
		case EvToolResult:
			resultAt = len(evs)
			if ev.Call != "k1" {
				t.Errorf("result call %q", ev.Call)
			}
		case EvToolStart:
			if ev.Call != "k1" {
				t.Errorf("start call %q", ev.Call)
			}
		}
	}
	if resultAt < 0 || len(evs) == 0 {
		t.Fatalf("no progress (%d) or result (%d)", len(evs), resultAt)
	}
	streamed := map[string]string{}
	final := map[string]HostLive{}
	queued := map[string]bool{}
	var chunks int
	for _, ev := range evs {
		for _, h := range ev.Hosts {
			if h.State == "queued" {
				queued[h.Server] = true
			}
			if h.Replace {
				final[h.Server] = h
				continue
			}
			if h.Output != "" {
				chunks++
				streamed[h.Server] += h.Output
			}
		}
	}
	for _, sv := range []string{"fra-db-01", "tokyo-web-01"} {
		if !queued[sv] {
			t.Errorf("%s was not reported queued first", sv)
		}
		if streamed[sv] != "line 1\nline 2 from 203.0.113.41\nline 3\n" {
			t.Errorf("%s streamed %q", sv, streamed[sv])
		}
		f, ok := final[sv]
		if !ok || f.State != "ok" || !f.HasExit || f.ExitCode != 0 || !strings.Contains(f.Output, "stderr-tail") {
			t.Errorf("%s final %+v", sv, f)
		}
	}
	// gathered: six chunks of two servers in fewer events than chunks would be with one event each is not guaranteed
	// on a slow machine, but there must never be more output events than chunks
	if chunks > 6 {
		t.Errorf("%d output pieces for 6 chunks", chunks)
	}
	for _, m := range s.Sent() {
		if strings.Contains(m.Content, "203.0.113.41") {
			t.Fatalf("raw output reached the model: %q", m.Content)
		}
	}
}

// Stopping the turn while a command runs stops the command (its context is cancelled) and the turn ends.
func TestStopCancelsTheRunningCommand(t *testing.T) {
	fx := loadFixture(t)
	ex := &streamExec{fakeExec: newFakeExec(fx, &scenario{}), gate: make(chan struct{}), chunks: []string{"working\n"}}
	defer close(ex.gate)
	s, _ := liveSession(t, ex, runCall("k1", `{"servers":["fra-db-01"],"command":"uptime"}`))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	var last Event
	go func() {
		defer close(done)
		for ev := range s.Turn(ctx, "go") {
			last = ev
			if ev.Kind == EvToolProgress {
				for _, h := range ev.Hosts {
					if h.Output != "" {
						cancel()
					}
				}
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn did not end after stop")
	}
	if last.Kind != EvError || !errors.Is(last.Err, context.Canceled) {
		t.Errorf("last event %v %v", last.Kind, last.Err)
	}
	ex.mu.Lock()
	defer ex.mu.Unlock()
	if len(ex.ctxErr) != 1 {
		t.Errorf("the command was not cancelled: %v", ex.ctxErr)
	}
}

// A confirmation carries the call it belongs to.
func TestConfirmCarriesItsCall(t *testing.T) {
	fx := loadFixture(t)
	ex := &streamExec{fakeExec: newFakeExec(fx, &scenario{}), gate: make(chan struct{})}
	close(ex.gate)
	s, _ := liveSession(t, ex, runCall("k9", `{"servers":["fra-db-01"],"command":"systemctl restart nginx"}`))
	got := ""
	for ev := range s.Turn(context.Background(), "go") {
		if ev.Kind == EvConfirm {
			got = ev.Call
			s.Approve(ev.ConfirmID, true)
		}
	}
	if got != "k9" {
		t.Errorf("confirm call %q", got)
	}
}

// The reporter keeps the tail of a long output, starting at a whole character, and sends nothing after close.
func TestLiveReporterLimitsAndCloses(t *testing.T) {
	var mu sync.Mutex
	var evs []Event
	r := newLiveReporter("c", "run_command", func(ev Event) { mu.Lock(); evs = append(evs, ev); mu.Unlock() })
	big := strings.Repeat("中", liveChunkMax) // 3 bytes each
	r.host(actions.HostProgress{Server: "a", Output: []byte(big)})
	r.host(actions.HostProgress{Server: "a", Output: []byte("end")})
	r.close()
	r.host(actions.HostProgress{Server: "a", State: "ok", Final: true})
	mu.Lock()
	defer mu.Unlock()
	if len(evs) != 1 {
		t.Fatalf("%d events, want 1 (one flush at close, nothing after)", len(evs))
	}
	out := evs[0].Hosts[0].Output
	if len(out) > liveChunkMax || !strings.HasSuffix(out, "end") || !strings.HasPrefix(out, "中") {
		t.Errorf("kept %d bytes, head %q", len(out), out[:6])
	}
}

// A step of an action (StepProgress) is passed on at once.
func TestLiveReporterSteps(t *testing.T) {
	var evs []Event
	r := newLiveReporter("c", "nettest", func(ev Event) { evs = append(evs, ev) })
	ctx := r.with(context.Background())
	actions.StepProgressFrom(ctx)(actions.StepProgress{Done: 2, Total: 5, Item: "web-1 · ip-api.com"})
	r.close()
	if len(evs) != 1 || evs[0].Step == nil || evs[0].Step.Done != 2 || evs[0].Step.Total != 5 || evs[0].Step.Item != "web-1 · ip-api.com" {
		t.Fatalf("events %+v", evs)
	}
	if callFrom(ctx) != "c" {
		t.Errorf("call %q", callFrom(ctx))
	}
}
