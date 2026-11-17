package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// plmgModel answers every request with a short text and remembers the system prompt and the tool names it was given.
type plmgModel struct {
	systems []string
	tools   [][]string
}

func (m *plmgModel) Stream(_ context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	m.systems = append(m.systems, msgs[0].Content)
	var names []string
	for _, t := range tools {
		names = append(names, t.Function.Name)
	}
	m.tools = append(m.tools, names)
	onDelta(llm.Delta{Content: "ok"})
	return llm.Message{Role: "assistant", Content: "ok"}, nil
}

// Turning a plugin on or off shows in an open conversation: the prompt section and the tools follow at the next turn.
func TestPlmgPluginPromptAndToolsFollowTheRegistry(t *testing.T) {
	var added []actions.Args
	reg := fakeActions(&added)
	section := ""
	model := &plmgModel{}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: model, Executor: newFakeExec(loadFixture(t), &scenario{}),
		Actions: reg, PluginPrompt: func() string { return section }})
	if err != nil {
		t.Fatal(err)
	}
	drive(t, s, "hello", false, "")
	if strings.Contains(model.systems[0], "Enabled plugins") {
		t.Fatal("no plugin is on, yet the prompt talks about plugins")
	}
	hasTool := func(i int, name string) bool {
		for _, n := range model.tools[i] {
			if n == name {
				return true
			}
		}
		return false
	}
	if hasTool(0, "plmgx") {
		t.Fatal("tool of a plugin that is not there")
	}
	reg.Register(actions.Action{Domain: "plmgx", Op: "ping", Summary: "ping", Risk: risk.Low, Plugin: "plmgx",
		Run: func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
			return actions.Result{}, nil
		}})
	section = "Enabled plugins:\n- plmgx: pings"
	drive(t, s, "again", false, "")
	if !strings.Contains(model.systems[1], "- plmgx: pings") || !hasTool(1, "plmgx") {
		t.Fatalf("the plugin did not appear: %q %v", model.systems[1], model.tools[1])
	}
	reg.UnregisterPlugin("plmgx")
	section = ""
	drive(t, s, "and again", false, "")
	if strings.Contains(model.systems[2], "plmgx") || hasTool(2, "plmgx") {
		t.Fatal("the plugin did not go")
	}
}
