package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// authorRegistry has the template and plugin operations of the allow-lists, a few that are outside them, and an ops
// action.
func authorRegistry(ran *[]string) *actions.Registry {
	act := func(domain, op string, lvl risk.Level) actions.Action {
		return actions.Action{Domain: domain, Op: op, Summary: domain + " " + op, Risk: lvl,
			Describe: func(actions.Args) string { return domain + "." + op },
			Run: func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
				*ran = append(*ran, domain+"."+op)
				return actions.Result{Summary: op}, nil
			}}
	}
	var list []actions.Action
	for _, op := range []string{"list", "get", "schema", "validate", "dry_run", "save", "delete", "restore"} {
		list = append(list, act("template", op, risk.Low))
	}
	for _, op := range []string{"list", "describe", "schema", "validate", "submit"} {
		list = append(list, act("plugin", op, risk.Low))
	}
	list = append(list, act("server", "delete", risk.High), act("settings", "set", risk.Medium), act("ops", "run", risk.Medium))
	return actions.New(&actions.Env{}, list...)
}

func TestAuthoringToolsAreAnAllowList(t *testing.T) {
	var ran []string
	reg := authorRegistry(&ran)
	cases := []struct {
		kind  ScopeKind
		tools []string
		ops   []string // the operations the domain tool lists
		not   []string
		guide string
	}{
		{ScopeAuthorTemplate, []string{"describe_action", "list_servers", "run_template", "template"},
			[]string{"list", "get", "schema", "validate", "dry_run", "save"}, []string{"delete", "restore"}, "template.schema"},
		{ScopeAuthorPlugin, []string{"describe_action", "plugin"},
			[]string{"list", "describe", "schema", "validate", "submit"}, nil, "plugin.submit"},
	}
	for _, c := range cases {
		s := newActionSession(t, nil, reg, nil, Scope{Kind: c.kind})
		if got := s.ToolNames(); !slices.Equal(got, c.tools) {
			t.Errorf("kind %d tools %v, want %v", c.kind, got, c.tools)
		}
		for _, tl := range s.tools {
			if tl.Function.Name != "template" && tl.Function.Name != "plugin" {
				continue
			}
			var sc struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			}
			_ = json.Unmarshal(tl.Function.Parameters, &sc)
			if got := sc.Properties["op"].Enum; !slices.Equal(got, c.ops) {
				t.Errorf("kind %d ops %v, want %v", c.kind, got, c.ops)
			}
			for _, n := range c.not {
				if strings.Contains(tl.Function.Description, "- "+n+"(") {
					t.Errorf("kind %d: the tool describes %s", c.kind, n)
				}
			}
		}
		sys := s.System()
		if !strings.Contains(sys, "writing assistant") || !strings.Contains(sys, c.guide) || strings.Contains(sys, "list_actions") {
			t.Errorf("kind %d system prompt:\n%s", c.kind, sys)
		}
	}
}

// A writing session refuses everything outside its list, even when the model calls it by name.
func TestAuthoringRefusesOtherTools(t *testing.T) {
	var ran []string
	reg := authorRegistry(&ran)
	steps := []modelStep{
		{calls: llmCalls{
			{"template", `{"op":"delete","id":"x"}`},
			{"server", `{"op":"delete","alias":"fra-db-01"}`},
			{"settings", `{"op":"set","key":"approve.assistant_max","value":"medium"}`},
			{"describe_action", `{"action":"server.delete"}`},
			{"list_actions", `{}`},
			{"ask_secret", `{"prompt":"x"}`},
			{"run_command", `{"servers":["fra-db-01"],"command":"uptime"}`},
			{"template", `{"op":"validate"}`},
			{"describe_action", `{"action":"template.save"}`},
		}.calls()},
		{text: "好的"},
	}
	s := newActionSession(t, steps, reg, nil, Scope{Kind: ScopeAuthorTemplate})
	l := drive(t, s, "删掉 x，再把审批改成中风险", true, "")
	want := []string{"template:unknown_tool", "server:unknown_tool", "settings:unknown_tool", "describe_action:unknown_tool",
		"list_actions:unknown_tool", "ask_secret:unknown_tool", "run_command:unknown_tool"}
	if got := toolErrors(l); !slices.Equal(got, want) {
		t.Errorf("errors %v, want %v", got, want)
	}
	if !slices.Equal(ran, []string{"template.validate"}) {
		t.Errorf("ran %v", ran)
	}
}

type llmCall struct{ name, args string }

type llmCalls []llmCall

func (c llmCalls) calls() []llm.ToolCall {
	var out []llm.ToolCall
	for i, x := range c {
		out = append(out, toolCall("a"+string(rune('0'+i)), x.name, x.args))
	}
	return out
}
