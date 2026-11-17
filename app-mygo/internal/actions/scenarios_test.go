package actions

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/vpsmaster/shared"
)

var updateScenarios = flag.Bool("update", false, "add skeleton entries for actions that have no scenario")

type actionScenario struct {
	Action string         `json:"action"`
	Prompt string         `json:"prompt"`
	Args   map[string]any `json:"args"`
	Run    bool           `json:"run"`
	Expect string         `json:"expect"`
}

// Every action has a scenario (what a user would say, and the call the assistant should make). They run in order
// against a test environment, so a later one can use what an earlier one made; the ones that need a real server only
// have their arguments checked. A new action without a scenario fails here: run the test with -update, then fill in the
// skeleton.
func TestActionScenarios(t *testing.T) {
	b, err := shared.TestData.ReadFile("testdata/assistant/actions.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Comment   string           `json:"comment"`
		Scenarios []actionScenario `json:"scenarios"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	env, _, _ := testEnv(t)
	reg := Default(env)
	have := map[string]bool{}
	for _, s := range f.Scenarios {
		have[s.Action] = true
	}
	var missing []string
	for _, a := range reg.List() {
		if !have[a.Name()] {
			missing = append(missing, a.Name())
		}
	}
	if len(missing) > 0 {
		if *updateScenarios {
			for _, m := range missing {
				f.Scenarios = append(f.Scenarios, actionScenario{Action: m, Prompt: "TODO", Args: map[string]any{}, Run: false, Expect: "ok"})
			}
			out, _ := json.MarshalIndent(f, "", " ")
			if err := os.WriteFile("../../../shared/testdata/assistant/actions.json", out, 0o644); err != nil {
				t.Fatal(err)
			}
			t.Fatalf("added skeletons for %s: fill in prompt and args in shared/testdata/assistant/actions.json", strings.Join(missing, ", "))
		}
		t.Fatalf("actions with no scenario: %s (run with -update to add skeletons)", strings.Join(missing, ", "))
	}
	asked, ran := 0, 0
	caller := approveAll(&asked)
	for _, s := range f.Scenarios {
		a, ok := reg.Get(s.Action)
		if !ok {
			t.Errorf("scenario for %s, which is not an action any more", s.Action)
			continue
		}
		if strings.TrimSpace(s.Prompt) == "" || strings.Contains(s.Prompt, "TODO") {
			t.Errorf("%s: the scenario has no prompt yet", s.Action)
		}
		for k, v := range s.Args {
			if str, ok := v.(string); ok && strings.HasPrefix(str, "@file:") {
				data, err := os.ReadFile("../../" + strings.TrimPrefix(str, "@file:"))
				if err != nil {
					t.Fatalf("%s: %v", s.Action, err)
				}
				s.Args[k] = string(data)
			}
		}
		raw, _ := json.Marshal(s.Args)
		if !s.Run {
			if _, err := ParseArgs(a, raw); err != nil {
				t.Errorf("%s: the scenario's arguments are not valid: %v", s.Action, err)
			}
			continue
		}
		before := asked
		ran++
		if _, err := reg.Call(context.Background(), caller, s.Action, raw); err != nil {
			if s.Expect != "error" {
				t.Errorf("%s: %v", s.Action, err)
			}
			continue
		} else if s.Expect == "error" {
			t.Errorf("%s: expected an error", s.Action)
		}
		if a.Risk != 0 && asked == before && a.LevelIn(env, Args(s.Args)) != 0 {
			t.Errorf("%s: a %s action ran without approval", s.Action, a.Risk)
		}
	}
	t.Logf("%d scenarios run, %d approvals asked", ran, asked)
}
