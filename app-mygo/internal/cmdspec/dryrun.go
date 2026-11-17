package cmdspec

import (
	"fmt"
	"sort"

	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// MaskedSecret stands for the value of a secret parameter in everything a dry run shows.
const MaskedSecret = "***"

// ParamState is one parameter in a dry run: the value it would have and whether the form shows it.
type ParamState struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Visible bool   `json:"visible"`
	Value   any    `json:"value,omitempty"`
	Default bool   `json:"from_default,omitempty"`
}

// ScriptPlan is one script of the command, rendered.
type ScriptPlan struct {
	Key    string `json:"key"` // apt | dnf | apk | linux | windows
	Script string `json:"script"`
	Risk   string `json:"risk"` // what the risk rules say about this rendered script
	Used   bool   `json:"used,omitempty"`
}

// Plan is what a run would do, without running anything.
type Plan struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Declared  string       `json:"declared_risk"`
	Effective string       `json:"effective_risk"` // the higher of the declared risk and the rendered script(s)
	Root      bool         `json:"root"`
	Timeout   int          `json:"timeout_seconds"`
	Needs     []string     `json:"needs,omitempty"`
	Effects   *Effects     `json:"effects,omitempty"`
	Params    []ParamState `json:"params,omitempty"`
	Scripts   []ScriptPlan `json:"scripts"`
	Selected  string       `json:"selected,omitempty"` // the script a server of the family would run
	Skip      string       `json:"skip,omitempty"`     // why no script applies to that family
}

// Effects is the declared effects, as the manifest states them.
type Effects = templates.Effects

// DryRun renders the command with the values given (as the batch form would) and rates every script, without
// running anything. With a family ("apt", "dnf", "apk", "windows", "linux") it also says which script that family
// runs. Secret values never appear: the rendered scripts carry MaskedSecret in their place. A value that breaks the
// manifest (required, type, range...) is an error, as it would be at run time.
func DryRun(t templates.Template, values map[string]any, family string, rules *risk.Rules) (Plan, error) {
	if rules == nil {
		var err error
		if rules, err = risk.Default(); err != nil {
			return Plan{}, err
		}
	}
	if _, err := t.Resolve(values, true); err != nil {
		return Plan{}, err
	}
	shown := map[string]any{}
	for k, v := range values {
		shown[k] = v
	}
	for _, name := range t.SecretNames() {
		if v, ok := shown[name]; ok && v != nil && fmt.Sprint(v) != "" {
			shown[name] = MaskedSecret
		}
	}
	declared, derr := risk.ParseLevel(t.Risk)
	if derr != nil {
		declared = risk.Medium
	}
	p := Plan{ID: t.ID, Name: t.Name, Declared: declared.String(), Root: t.Root, Timeout: t.Timeout, Needs: t.Needs}
	if !t.Effects.Empty() {
		p.Effects = t.Effects
	}
	eff := t.Effective(values)
	for _, pr := range t.Params {
		st := ParamState{Name: pr.Name, Type: pr.Type, Visible: t.Visible(pr, values)}
		if v, ok := eff[pr.Name]; ok {
			st.Value = v
			if g, given := values[pr.Name]; !given || g == nil || fmt.Sprint(g) == "" {
				st.Default = true
			}
			if pr.Type == templates.TSecret && !st.Default {
				st.Value = MaskedSecret
			}
		}
		p.Params = append(p.Params, st)
	}
	level := declared
	var keys []string
	for k := range t.Scripts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out, err := t.RenderRaw(t.Scripts[k], shown, k == "windows")
		if err != nil {
			return Plan{}, fmt.Errorf("%s: %w", k, err)
		}
		real, _ := t.Render(t.Scripts[k], values, k == "windows") // classify what would really run
		l := rules.Classify(real)
		level = max(level, l)
		p.Scripts = append(p.Scripts, ScriptPlan{Key: k, Script: out, Risk: l.String()})
	}
	p.Effective = level.String()
	if family != "" {
		if key, _, ok := t.ScriptFor(family); ok {
			p.Selected = key
			for i := range p.Scripts {
				p.Scripts[i].Used = p.Scripts[i].Key == key
			}
		} else {
			p.Skip = "this command has no script for " + family
		}
	}
	return p, nil
}
