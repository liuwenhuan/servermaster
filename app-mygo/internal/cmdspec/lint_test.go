package cmdspec

import (
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/templates"
)

func codes(fs []Finding) map[string]Severity {
	m := map[string]Severity{}
	for _, f := range fs {
		m[f.Code] = f.Severity
	}
	return m
}

func lintYAML(t *testing.T, y string) map[string]Severity {
	t.Helper()
	tp, err := ParseManifest(y)
	if err != nil {
		t.Fatal(err)
	}
	return codes(Lint(tp, nil))
}

// Every builtin command passes the linter without an error.
func TestBuiltinsLintClean(t *testing.T) {
	all, err := templates.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, tp := range all {
		for _, f := range Lint(tp, nil) {
			if f.Severity == Error {
				t.Errorf("%s: %v", tp.ID, f)
			}
		}
	}
}

func TestLintFindsProblems(t *testing.T) {
	cases := map[string]struct {
		yaml string
		want []string
	}{
		"shell syntax":  {"id: a\nname: a\nrisk: medium\nscripts:\n  linux: |\n    if [ -f x ]; then echo hi\n", []string{"shell-syntax"}},
		"unknown ref":   {"id: a\nname: a\nrisk: medium\nscripts:\n  linux: echo {{nope}}\n", []string{"ref-unknown"}},
		"unused":        {"id: a\nname: a\nrisk: medium\nparams: [{name: x, type: string}]\nscripts:\n  linux: echo hi\n", []string{"param-unused"}},
		"risk too low":  {"id: a\nname: a\nrisk: low\nscripts:\n  linux: rm -rf /var/cache/x\n", []string{"risk-too-low"}},
		"risk optional": {"id: a\nname: a\nrisk: low\nparams: [{name: f, type: bool}]\nscripts:\n  linux: |\n    echo hi\n    {{#if f}}rm -rf /var/cache/x{{/if}}\n", []string{"risk-optional"}},
		"bad risk":      {"id: a\nname: a\nrisk: tiny\nscripts:\n  linux: echo hi\n", []string{"risk-invalid"}},
		"bad type":      {"id: a\nname: a\nrisk: low\nparams: [{name: x, type: float}]\nscripts:\n  linux: echo hi\n", []string{"param-type"}},
		"choice":        {"id: a\nname: a\nrisk: low\nparams: [{name: x, type: choice, default: z, options: [a, b]}]\nscripts:\n  linux: echo {{x}}\n", []string{"choice-default"}},
		"when":          {"id: a\nname: a\nrisk: low\nparams: [{name: x, type: string, when: \"y == 1\"}, {name: z, type: string, when: \"x ==\"}]\nscripts:\n  linux: echo {{x}} {{z}}\n", []string{"when-unknown", "when-syntax"}},
		"when cycle":    {"id: a\nname: a\nrisk: low\nparams: [{name: x, type: string, when: y}, {name: y, type: string, when: x}]\nscripts:\n  linux: echo {{x}} {{y}}\n", []string{"when-cycle"}},
		"pattern":       {"id: a\nname: a\nrisk: low\nparams: [{name: x, type: string, pattern: \"[a-\"}]\nscripts:\n  linux: echo {{x}}\n", []string{"pattern-syntax"}},
		"interactive":   {"id: a\nname: a\nrisk: medium\nscripts:\n  linux: |\n    vim /etc/hosts\n", []string{"interactive"}},
		"sudo and -y":   {"id: a\nname: a\nrisk: high\nroot: true\nscripts:\n  linux: |\n    sudo apt-get install htop\n", []string{"sudo", "no-yes"}},
		"needs root":    {"id: a\nname: a\nrisk: medium\nscripts:\n  linux: systemctl restart nginx\n", []string{"needs-root", "needs-missing", "effects-services-missing"}},
		"secret":        {"id: a\nname: a\nrisk: medium\nscripts:\n  linux: |\n    PASSWORD=hunter2hunter2\n    echo $PASSWORD\n", []string{"secret-in-script"}},
		"effects":       {"id: a\nname: a\nrisk: low\neffects: {ports: [abc], files: [rel/x], services: [\"a b\"]}\nscripts:\n  linux: echo hi\n", []string{"effects-port", "effects-file", "effects-service", "effects-risk"}},
		"effects ref":   {"id: a\nname: a\nrisk: medium\neffects: {ports: ['{{p}}']}\nscripts:\n  linux: echo hi\n", []string{"effects-ref"}},
		"result":        {"id: a\nname: a\nrisk: low\nresult: true\nscripts:\n  linux: echo hi\n", []string{"result-missing"}},
		"result mix":    {"id: a\nname: a\nrisk: low\nresult: true\nscripts:\n  apt: |\n    echo '__VPSM_RESULT__{\"ok\":true}'\n  linux: echo hi\n", []string{"result-inconsistent"}},
		"secret opts":   {"id: a\nname: a\nrisk: low\nparams: [{name: x, type: secret, default: abc, options: [a]}]\nscripts:\n  linux: echo {{x}}\n", []string{"secret-default", "secret-options"}},
		"timeout":       {"id: a\nname: a\nrisk: low\ntimeout: 99999\nscripts:\n  linux: echo hi\n", []string{"timeout-range"}},
		"script key":    {"id: a\nname: a\nrisk: low\nscripts:\n  mac: echo hi\n", []string{"script-key"}},
		"if unbalanced": {"id: a\nname: a\nrisk: low\nparams: [{name: f, type: bool}]\nscripts:\n  linux: echo {{#if f}}x\n", []string{"if-unbalanced"}},
	}
	for name, c := range cases {
		got := lintYAML(t, c.yaml)
		for _, w := range c.want {
			if _, ok := got[w]; !ok {
				t.Errorf("%s: missing %s in %v", name, w, got)
			}
		}
	}
}

func TestParseManifestStrict(t *testing.T) {
	for _, y := range []string{"", "id: a\nnmae: x\n", "{\"id\":\"a\",\"bogus\":1}", "id: [", "params: [{name: x, tipe: int}]"} {
		if _, err := ParseManifest(y); err == nil {
			t.Errorf("%q parsed", y)
		}
	}
	tp, err := ParseManifest(`{"id":"j","name":"J","risk":"low","scripts":{"linux":"uptime"}}`)
	if err != nil || tp.ID != "j" || tp.Scripts["linux"] != "uptime" {
		t.Fatalf("%+v %v", tp, err)
	}
}

func TestCheckOutput(t *testing.T) {
	good := "x\n__VPSM_RESULT__{\"ok\":true,\"blocks\":[{\"kind\":\"kv\",\"pairs\":[[\"a\",1]]}]}\n"
	if fs := CheckOutput(good); len(fs) != 0 {
		t.Errorf("%v", fs)
	}
	bad := "__VPSM_RESULT__{\"ok\":false,\"blocks\":[{\"kind\":\"pie\"},{\"kind\":\"link\"},{\"kind\":\"table\",\"columns\":[\"a\"],\"rows\":[[1,2]]}]}\ntrailer\n"
	got := codes(CheckOutput(bad))
	if got["result-block"] != Error || got["result-not-last"] != Warning {
		t.Errorf("%v", got)
	}
	if got := codes(CheckOutput("hello")); got["result-absent"] != Error {
		t.Errorf("%v", got)
	}
	if got := codes(CheckOutput("__VPSM_RESULT__{oops")); got["result-absent"] != Error {
		t.Errorf("%v", got)
	}
	if !strings.Contains(Finding{Severity: Error, Code: "x", Where: "w", Message: "m"}.String(), "error x [w]: m") {
		t.Error("String")
	}
}
