package actions

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// ops.run_command tells a listener (the assistant's conversation) each server's state and its output as it arrives;
// without a listener the executor gets no output callback.
func TestOpsRunCommandReportsHostProgress(t *testing.T) {
	f := useOpsFake(t)
	r, _ := opsTestReg(t)
	var sawSink, sawNoSink bool
	var mu sync.Mutex
	old := opsRunner.Exec
	opsRunner.Exec = func(ctx context.Context, e *Env, id, command string, stdin []byte) (sshx.ExecResult, error) {
		out := ExecOutputFrom(ctx)
		mu.Lock()
		if out != nil {
			sawSink = true
		} else {
			sawNoSink = true
		}
		mu.Unlock()
		if out != nil {
			buf := []byte("part of " + id + "\n")
			out(buf)
			copy(buf, "XXXXXXX") // the executor reuses its buffer
		}
		return old(ctx, e, id, command, stdin)
	}
	_ = f
	var evs []HostProgress
	ctx := WithHostProgress(context.Background(), func(p HostProgress) {
		p.Output = append([]byte(nil), p.Output...)
		evs = append(evs, p)
	})
	if _, err := r.Call(ctx, approveNone(), "ops.run_command", mustJSON(map[string]any{"command": "df -h", "servers": []string{"web-1", "db-1"}})); err != nil {
		t.Fatal(err)
	}
	states := map[string][]string{}
	streamed := map[string]string{}
	final := map[string]HostProgress{}
	for _, e := range evs {
		if e.State != "" {
			states[e.Server] = append(states[e.Server], e.State)
		}
		if e.Final {
			final[e.Server] = e
		} else if len(e.Output) > 0 {
			streamed[e.Server] += string(e.Output)
		}
	}
	for _, sv := range []string{"web-1", "db-1"} {
		if got := strings.Join(states[sv], ","); got != "queued,running,ok" {
			t.Errorf("%s states %q", sv, got)
		}
		if streamed[sv] != "part of "+sv+"\n" {
			t.Errorf("%s streamed %q", sv, streamed[sv])
		}
		if f := final[sv]; !f.HasExit || f.ExitCode != 0 || !strings.Contains(string(f.Output), "ok "+sv) {
			t.Errorf("%s final %+v", sv, f)
		}
	}
	if !sawSink || sawNoSink {
		t.Errorf("sink with a listener: %v, without: %v", sawSink, sawNoSink)
	}
	sawSink, sawNoSink = false, false
	if _, err := r.Call(context.Background(), approveNone(), "ops.run_command", mustJSON(map[string]any{"command": "df -h", "servers": []string{"web-1"}})); err != nil {
		t.Fatal(err)
	}
	if sawSink || !sawNoSink {
		t.Errorf("no listener: the executor still got an output callback")
	}
}
