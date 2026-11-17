package assistant

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// countingExec counts Test calls on top of the scenario fake.
type countingExec struct {
	*fakeExec
	tests atomic.Int32
}

func (c *countingExec) Test(ctx context.Context, id, kind string) (any, error) {
	c.tests.Add(1)
	return c.fakeExec.Test(ctx, id, kind)
}

// Speed and bench tests generate traffic or load, so run_test treats them like a MEDIUM command: the user confirms
// first. Latency and route are read-only probes and run at once.
func TestRunTestHeavyKindsNeedConfirmation(t *testing.T) {
	for _, tc := range []struct {
		kind     string
		confirm  bool
		approve  bool
		wantRun  bool
		wantText string
	}{
		{"latency", false, false, true, ""},
		{"route", false, false, true, ""},
		{"speed", true, true, true, "带宽测速"},
		{"bench", true, true, true, "性能基准"},
		{"speed", true, false, false, "带宽测速"},
		{"bench", true, false, false, "性能基准"},
	} {
		name := tc.kind
		if tc.confirm && !tc.approve {
			name += "-denied"
		}
		t.Run(name, func(t *testing.T) {
			fx := loadFixture(t)
			ex := &countingExec{fakeExec: newFakeExec(fx, &scenario{})}
			call := llm.ToolCall{ID: "c0", Type: "function"}
			call.Function.Name, call.Function.Arguments = "run_test", `{"kind":"`+tc.kind+`","servers":["fra-db-01"]}`
			model := &fakeModel{t: t, steps: []modelStep{{calls: []llm.ToolCall{call}}, {text: "done"}}}
			s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: model, Executor: ex})
			if err != nil {
				t.Fatal(err)
			}
			var confirms int
			var result Event
			for ev := range s.Turn(context.Background(), "test it") {
				switch ev.Kind {
				case EvConfirm:
					confirms++
					if ev.Risk != risk.Medium || ev.Double || !strings.Contains(ev.Command, tc.wantText) || len(ev.Targets) != 1 {
						t.Errorf("confirm event %+v", ev)
					}
					if !s.Approve(ev.ConfirmID, tc.approve) {
						t.Error("approve was not waiting")
					}
				case EvToolResult:
					result = ev
				case EvError:
					t.Fatalf("error: %v", ev.Err)
				}
			}
			if (confirms == 1) != tc.confirm || confirms > 1 {
				t.Errorf("confirmations: %d", confirms)
			}
			if got := ex.tests.Load() == 1; got != tc.wantRun {
				t.Errorf("test executed = %v, want %v", got, tc.wantRun)
			}
			if tc.confirm && !tc.approve && (!result.IsError || result.ErrCode != CodeDenied) {
				t.Errorf("denied result %+v", result)
			}
			if tc.wantRun && result.IsError {
				t.Errorf("unexpected tool error %+v", result)
			}
		})
	}
}
