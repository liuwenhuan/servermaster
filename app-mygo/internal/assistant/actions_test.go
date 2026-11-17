package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// fakeActions is a registry with two actions: server.add (medium, with a secret) and group.list (read-only).
func fakeActions(added *[]actions.Args) *actions.Registry {
	return actions.New(&actions.Env{},
		actions.Action{Domain: "server", Op: "add", Summary: "Add a server", Risk: risk.Medium,
			Params: []actions.Param{{Name: "alias", Type: actions.String, Required: true}, {Name: "host", Type: actions.String},
				{Name: "password", Type: actions.Secret}, {Name: "note", Type: actions.String}},
			Describe: func(a actions.Args) string { return "add " + a.Str("alias") },
			Run: func(_ context.Context, _ *actions.Env, a actions.Args) (actions.Result, error) {
				*added = append(*added, a)
				return actions.Result{Summary: "added " + a.Str("alias"), Data: map[string]any{"alias": a.Str("alias")}}, nil
			}},
		actions.Action{Domain: "group", Op: "list", Summary: "List groups",
			Run: func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
				return actions.Result{Data: []string{"生产"}}, nil
			}},
	)
}

func toolCall(id, name, args string) llm.ToolCall {
	var tc llm.ToolCall
	tc.ID = id
	tc.Function.Name, tc.Function.Arguments = name, args
	return tc
}

type turnLog struct {
	events  []Event
	confirm int
}

// drive runs a turn, answering confirmations (approve) and secret requests (secret, "" = cancel).
func drive(t *testing.T, s *Session, text string, approve bool, secret string) turnLog {
	t.Helper()
	var l turnLog
	for ev := range s.Turn(context.Background(), text) {
		l.events = append(l.events, ev)
		switch ev.Kind {
		case EvConfirm:
			l.confirm++
			s.Approve(ev.ConfirmID, approve)
		case EvSecret:
			s.ProvideSecret(ev.ConfirmID, secret, secret != "")
		case EvError:
			t.Fatalf("turn failed: %v", ev.Err)
		}
	}
	return l
}

func newActionSession(t *testing.T, steps []modelStep, reg *actions.Registry, auto func(actions.Request) bool, scope Scope) *Session {
	t.Helper()
	fx := loadFixture(t)
	s, err := New(context.Background(), Config{Scope: scope, Model: &fakeModel{t: t, steps: steps}, Executor: newFakeExec(fx, &scenario{}),
		Actions: reg, ActionAuto: auto})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func toolErrors(l turnLog) []string {
	var out []string
	for _, e := range l.events {
		if e.Kind == EvToolResult && e.IsError {
			out = append(out, e.Name+":"+e.ErrCode)
		}
	}
	return out
}

// The model asks for a password with ask_secret, never sees it, and passes the placeholder to a secret parameter: the
// action gets the real value after the user approved the change.
func TestAssistantAddsAServerWithASecret(t *testing.T) {
	var added []actions.Args
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "ask_secret", `{"prompt":"SSH password of web-9"}`)}},
		{calls: []llm.ToolCall{toolCall("2", "server", `{"op":"add","alias":"web-9","host":"203.0.113.9","password":"‹SECRET_1›"}`)}},
		{text: "done"},
	}
	s := newActionSession(t, steps, fakeActions(&added), nil, Scope{Kind: ScopeAll})
	l := drive(t, s, "add web-9 at 203.0.113.9", true, "hunter2-real")
	if l.confirm != 1 {
		t.Fatalf("confirmations: %d", l.confirm)
	}
	if len(added) != 1 || added[0].Str("password") != "hunter2-real" || added[0].Str("host") != "203.0.113.9" {
		t.Fatalf("the action got %v", added)
	}
	for _, m := range s.Sent() {
		if strings.Contains(m.Content, "hunter2-real") || strings.Contains(m.Tools, "hunter2-real") {
			t.Fatalf("the model was sent the secret: %+v", m)
		}
	}
	if es := toolErrors(l); len(es) != 0 {
		t.Fatalf("tool errors %v", es)
	}
}

// A secret placeholder anywhere but a secret parameter is refused; so is an unknown operation; a denied change does not run.
func TestAssistantActionRefusals(t *testing.T) {
	var added []actions.Args
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "ask_secret", `{"prompt":"x"}`)}},
		{calls: []llm.ToolCall{toolCall("2", "server", `{"op":"add","alias":"a","note":"‹SECRET_1›"}`)}},
		{calls: []llm.ToolCall{toolCall("3", "server", `{"op":"explode"}`)}},
		{calls: []llm.ToolCall{toolCall("4", "server", `{"op":"add","alias":"b"}`)}},
		{text: "ok"},
	}
	s := newActionSession(t, steps, fakeActions(&added), nil, Scope{Kind: ScopeAll})
	l := drive(t, s, "go", false, "pw")
	got := strings.Join(toolErrors(l), ",")
	for _, want := range []string{"server:" + CodeSecretPlaceholder, "server:" + CodeUnknownTool, "server:" + CodeDenied} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if len(added) != 0 {
		t.Fatalf("something ran: %v", added)
	}
}

// Read-only operations need no approval; the policy can approve a change by itself; a one-server session has no action tools.
func TestAssistantActionPolicyAndScope(t *testing.T) {
	var added []actions.Args
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "group", `{"op":"list"}`), toolCall("2", "server", `{"op":"add","alias":"auto-1"}`)}},
		{text: "ok"},
	}
	s := newActionSession(t, steps, fakeActions(&added), func(actions.Request) bool { return true }, Scope{Kind: ScopeAll})
	l := drive(t, s, "go", false, "")
	if l.confirm != 0 || len(added) != 1 {
		t.Fatalf("confirm %d added %v", l.confirm, added)
	}
	one := newActionSession(t, nil, fakeActions(&added), nil, Scope{Kind: ScopeServer, IDs: []string{loadFixture(t).Servers[0].ID}})
	for _, tl := range one.tools {
		if tl.Function.Name == "server" || tl.Function.Name == "ask_secret" {
			t.Fatalf("a one-server session has the action tool %s", tl.Function.Name)
		}
	}
}

// list_actions and describe_action answer from the registry.
func TestAssistantListsAndDescribesActions(t *testing.T) {
	var added []actions.Args
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "list_actions", `{}`), toolCall("2", "describe_action", `{"action":"server.add"}`)}},
		{text: "ok"},
	}
	s := newActionSession(t, steps, fakeActions(&added), nil, Scope{Kind: ScopeAll})
	var mu sync.Mutex
	var res []string
	for ev := range s.Turn(context.Background(), "what can you do") {
		if ev.Kind == EvToolResult {
			mu.Lock()
			res = append(res, ev.Name+"|"+ev.Summary)
			mu.Unlock()
		}
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), "list_actions|2") || !strings.Contains(string(b), "describe_action|server.add") {
		t.Fatalf("%s", b)
	}
}
