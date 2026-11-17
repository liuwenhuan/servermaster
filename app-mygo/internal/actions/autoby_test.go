package actions

import (
	"context"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

// TestAutoByAndAskLow: Caller.AutoBy wins over Auto and lands in the audit trail; Auto alone is recorded as the
// policy; AskLow asks for read-only calls; AlwaysAsk is never auto-approved.
func TestAutoByAndAskLow(t *testing.T) {
	h := &fakeHost{}
	run := func(context.Context, *Env, Args) (Result, error) { return Result{}, nil }
	always := Action{Domain: "t", Op: "always", Risk: risk.Medium, Run: run,
		Prepare: func(context.Context, *Env, Args) (*Prepared, error) {
			return &Prepared{Preview: &Preview{AlwaysAsk: true}}, nil
		}}
	reg := New(&Env{Host: h}, Action{Domain: "t", Op: "low", Risk: risk.Low, Run: run}, Action{Domain: "t", Op: "med", Risk: risk.Medium, Run: run}, always)
	last := func() Event { h.mu.Lock(); defer h.mu.Unlock(); return h.Events[len(h.Events)-1] }
	asked := 0
	ask := func(context.Context, Request) error { asked++; return nil }

	if _, err := reg.Call(context.Background(), Caller{Source: "assistant", Auto: func(Request) bool { return true }}, "t.med", nil); err != nil {
		t.Fatal(err)
	}
	if e := last(); e.Verdict != "auto" || e.AutoBy != AutoPolicy {
		t.Fatalf("Auto: %+v", e)
	}
	c := Caller{Source: "assistant", Auto: func(Request) bool { return true }, AutoBy: func(Request) (string, string) { return AutoSession, "medium" }, Approve: ask}
	if _, err := reg.Call(context.Background(), c, "t.med", nil); err != nil {
		t.Fatal(err)
	}
	if e := last(); e.Verdict != "auto" || e.AutoBy != AutoSession || e.Policy != "medium" || asked != 0 {
		t.Fatalf("AutoBy: %+v asked %d", e, asked)
	}
	c.AutoBy = func(Request) (string, string) { return "", "" } // AutoBy says no: Auto is not asked
	if _, err := reg.Call(context.Background(), c, "t.med", nil); err != nil || asked != 1 {
		t.Fatalf("AutoBy empty: %v asked %d", err, asked)
	}
	c.AutoBy = func(Request) (string, string) { return AutoSession, "medium" }
	if _, err := reg.Call(context.Background(), c, "t.always", nil); err != nil || asked != 2 || last().Verdict != "approved" {
		t.Fatalf("AlwaysAsk: %v asked %d %+v", err, asked, last())
	}
	if _, err := reg.Call(context.Background(), c, "t.low", nil); err != nil || asked != 2 || last().Verdict != "read" {
		t.Fatalf("read-only: %v asked %d", err, asked)
	}
	c.AskLow = true
	if _, err := reg.Call(context.Background(), c, "t.low", nil); err != nil || asked != 3 || last().Verdict != "approved" {
		t.Fatalf("AskLow: %v asked %d %+v", err, asked, last())
	}
	c.Approve = nil
	if _, err := reg.Call(context.Background(), c, "t.low", nil); Code(err) != "denied" {
		t.Fatalf("AskLow without anyone to ask: %v", err)
	}
}
