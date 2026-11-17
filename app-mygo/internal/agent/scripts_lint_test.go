package agent

import (
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/cmdspec"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

var lshAgentTemplateIDs = []string{"agent-install", "agent-configure", "agent-uninstall"}

func lshAgentTemplate(t *testing.T, id string) templates.Template {
	t.Helper()
	all, err := templates.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		if tpl.ID == id {
			return tpl
		}
	}
	t.Fatalf("builtin template %s missing", id)
	return templates.Template{}
}

// The three templates pass the command linter (with their embedded scripts), declare root/result/effects, and are
// rendered as dry runs for a Linux family.
func TestAgentTemplatesLintAndDryRun(t *testing.T) {
	for _, id := range lshAgentTemplateIDs {
		tpl := lshAgentTemplate(t, id)
		if !tpl.Root || !tpl.Result || tpl.Spec != 2 || tpl.Effects.Empty() {
			t.Errorf("%s: root=%v result=%v spec=%d effects=%v", id, tpl.Root, tpl.Result, tpl.Spec, tpl.Effects)
		}
		for _, f := range cmdspec.Lint(tpl, nil) {
			if f.Severity == cmdspec.Error || f.Severity == cmdspec.Warning {
				t.Errorf("%s: %s", id, f)
			}
		}
		for _, fam := range []string{"apt", "dnf", "apk", "windows"} {
			plan, err := cmdspec.DryRun(tpl, nil, fam, nil)
			if err != nil {
				t.Fatalf("%s/%s: %v", id, fam, err)
			}
			if plan.Skip != "" || plan.Selected == "" {
				t.Errorf("%s/%s: skipped: %q", id, fam, plan.Skip)
			}
			if !plan.Root {
				t.Errorf("%s: dry run says not root", id)
			}
			for _, s := range plan.Scripts {
				if strings.Contains(s.Script, "{{@") {
					t.Errorf("%s/%s: directive left in the script", id, s.Key)
				}
			}
		}
	}
}
