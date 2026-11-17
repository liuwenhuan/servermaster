// Package templates loads command templates (shared/templates/builtin.yaml plus user templates)
// and renders the right script for a target: family selection, {{param}} substitution with
// quoting, and {{#if p}}…{{else}}…{{/if}} blocks.
package templates

import (
	"fmt"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/shared"
	"gopkg.in/yaml.v3"
)

// Param describes one template parameter.
type Param struct {
	Name     string `yaml:"name" json:"name"`
	Type     string `yaml:"type" json:"type"` // string | int | bool | choice | secret
	Default  any    `yaml:"default" json:"default"`
	Required bool   `yaml:"required" json:"required"`
	Help     string `yaml:"help" json:"help"`
	// Options are the values of a choice parameter, or the suggested values of a string parameter.
	Options []string `yaml:"options,omitempty" json:"options,omitempty"`
	// Pattern is a regular expression the whole value of a string or secret must match.
	Pattern string `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	// Min and Max bound an int parameter, or the length of a string or secret.
	Min *float64 `yaml:"min,omitempty" json:"min,omitempty"`
	Max *float64 `yaml:"max,omitempty" json:"max,omitempty"`
	// When shows the parameter only when the expression is true (see ParseWhen); a hidden parameter takes its
	// default and is not checked.
	When string `yaml:"when,omitempty" json:"when,omitempty"`
}

// Effects declares what a command changes on the server, so the user (and a reviewer) can see it before it runs.
type Effects struct {
	Ports    []string `yaml:"ports,omitempty" json:"ports,omitempty"`       // "443", "443/tcp", "{{端口}}"
	Files    []string `yaml:"files,omitempty" json:"files,omitempty"`       // absolute paths written or removed
	Services []string `yaml:"services,omitempty" json:"services,omitempty"` // services started, stopped or enabled
}

// Empty says nothing is declared.
func (e *Effects) Empty() bool {
	return e == nil || len(e.Ports)+len(e.Files)+len(e.Services) == 0
}

// Template is a named command with one script per OS family. The manifest format is described in
// docs/commands-spec.md.
type Template struct {
	ID          string            `yaml:"id" json:"id"`
	Spec        int               `yaml:"spec,omitempty" json:"spec,omitempty"` // manifest version; 2 is the current one
	Name        string            `yaml:"name" json:"name"`
	Group       string            `yaml:"group" json:"group"`
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	Risk        string            `yaml:"risk" json:"risk"`
	Root        bool              `yaml:"root,omitempty" json:"root,omitempty"`       // needs root: a login user that may sudo runs it as root
	Timeout     int               `yaml:"timeout,omitempty" json:"timeout,omitempty"` // seconds; 0 is the default (30 minutes)
	Needs       []string          `yaml:"needs,omitempty" json:"needs,omitempty"`     // programs the script uses: "curl", "curl|wget", "systemd"
	Effects     *Effects          `yaml:"effects,omitempty" json:"effects,omitempty"`
	Result      bool              `yaml:"result,omitempty" json:"result,omitempty"` // the script ends with a result line (__VPSM_RESULT__)
	Params      []Param           `yaml:"params" json:"params"`
	Scripts     map[string]string `yaml:"scripts" json:"scripts"` // apt | dnf | apk | linux | windows
	Builtin     bool              `yaml:"-" json:"builtin"`
	Modified    bool              `yaml:"-" json:"modified,omitempty"` // a built-in the user has edited
}

// Parameter types.
const (
	TString = "string"
	TInt    = "int"
	TBool   = "bool"
	TChoice = "choice"
	TSecret = "secret"
)

// ParamTypes are the types a manifest may use.
var ParamTypes = []string{TString, TInt, TBool, TChoice, TSecret}

// ScriptKeys are the keys of Template.Scripts.
var ScriptKeys = []string{"apt", "dnf", "apk", "linux", "windows"}

// SecretNames lists the parameters of type secret.
func (t Template) SecretNames() []string {
	var out []string
	for _, p := range t.Params {
		if p.Type == TSecret {
			out = append(out, p.Name)
		}
	}
	return out
}

// Param returns the parameter of a name.
func (t Template) Param(name string) (Param, bool) {
	for _, p := range t.Params {
		if p.Name == name {
			return p, true
		}
	}
	return Param{}, false
}

// Builtin returns the shared built-in templates in file order.
func Builtin() ([]Template, error) {
	var f struct {
		Templates []Template `yaml:"templates"`
	}
	if err := yaml.Unmarshal(shared.Read("templates/builtin.yaml"), &f); err != nil {
		return nil, fmt.Errorf("builtin templates: %w", err)
	}
	for i := range f.Templates {
		t := &f.Templates[i]
		t.Builtin = true
		if err := expandBuiltin(t); err != nil {
			return nil, err
		}
		// The texts shown to the user follow the interface language; the parameter names stay as they are: they
		// are what the scripts refer to ({{包名}}), and the screens translate them for display.
		t.Name, t.Group, t.Description = i18n.Tr(t.Name), i18n.Tr(t.Group), i18n.Tr(t.Description)
		for j := range t.Params {
			t.Params[j].Help = i18n.Tr(t.Params[j].Help)
		}
	}
	return f.Templates, nil
}

// ScriptFor picks the script for a target's package family ("apt", "dnf", "apk", "windows", or "" when
// unknown). It returns ok=false when the template does not support that OS.
func (t Template) ScriptFor(pkgFamily string) (key, script string, ok bool) {
	if pkgFamily == "windows" {
		s, ok := t.Scripts["windows"]
		return "windows", s, ok
	}
	if s, ok := t.Scripts[pkgFamily]; ok && pkgFamily != "" {
		return pkgFamily, s, true
	}
	s, ok := t.Scripts["linux"]
	return "linux", s, ok
}

// HasParam says whether a parameter of that name is declared.
func (t Template) HasParam(name string) bool {
	_, ok := t.Param(name)
	return ok
}
