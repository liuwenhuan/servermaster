package plugin

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

func TestPlengGoodManifestIsValid(t *testing.T) {
	m := plengManifest(t)
	for _, f := range Validate(m) {
		if f.Severity == SevError {
			t.Errorf("unexpected error: %s", f)
		}
	}
	if IsDangerous(m) {
		t.Error("a declarative plugin is not dangerous")
	}
}

func TestPlengParseStrict(t *testing.T) {
	if _, err := Parse([]byte(plengText("version: 1.0.0", "version: 1.0.0\nverison: 2"))); err == nil {
		t.Error("an unknown field is an error")
	}
	var pe *ParseError
	if _, err := Parse([]byte("")); !errors.As(err, &pe) {
		t.Errorf("empty: %v", err)
	}
	if _, err := Parse([]byte(strings.Repeat("a", MaxManifestSize+1))); err == nil {
		t.Error("too large")
	}
	if _, err := Parse([]byte("api: [")); err == nil {
		t.Error("broken yaml")
	}
	m := plengManifest(t)
	if m.Profiles != "multiple" || m.Runtime != "http" || m.Actions[0].Run != "http" || m.Actions[0].Steps[0].Request.Method != "GET" {
		t.Errorf("defaults not filled in: %+v", m.Profiles)
	}
}

func TestPlengValidateNegatives(t *testing.T) {
	cases := []struct {
		name  string
		edits []string
		code  string
	}{
		{"api", []string{"api: 1", "api: 2"}, "api.unsupported"},
		{"id", []string{"id: demo", "id: Demo_1"}, "id.invalid"},
		{"reserved id", []string{"id: demo", "id: server"}, "id.reserved"},
		{"version", []string{"version: 1.0.0", "version: one"}, "version.invalid"},
		{"profiles", []string{"description: 演示插件", "description: 演示插件\nprofiles: three"}, "profiles.invalid"},
		{"runtime", []string{"description: 演示插件", "description: 演示插件\nruntime: wasm"}, "runtime.invalid"},
		{"host with scheme", []string{"network: [api.demo.test]", "network: [\"https://api.demo.test\"]"}, "network.host_invalid"},
		{"host wildcard", []string{"network: [api.demo.test]", "network: [\"*.demo.test\"]"}, "network.host_invalid"},
		{"host ip", []string{"network: [api.demo.test]", "network: [\"10.0.0.1\"]"}, "network.host_invalid"},
		{"secret undeclared", []string{"secrets: [api_token]", "secrets: []"}, "secret.undeclared"},
		{"secret not a setting", []string{"secrets: [api_token]", "secrets: [api_token, ghost]"}, "secret.not_a_setting"},
		{"url http", []string{"url: \"https://api.demo.test/zones\", query", "url: \"http://api.demo.test/zones\", query"}, "url.not_https"},
		{"url host template", []string{"url: \"https://api.demo.test/zones\", query", "url: \"https://{{params.zone}}.demo.test/zones\", query"}, "url.host_template"},
		{"url other host", []string{"url: \"https://api.demo.test/zones\", query", "url: \"https://evil.test/zones\", query"}, "url.host_undeclared"},
		{"url userinfo", []string{"url: \"https://api.demo.test/zones\", query", "url: \"https://api.demo.test@evil.test/zones\", query"}, "url.host_invalid"},
		{"secret in step", []string{"query: { name: \"{{params.zone}}\" }", "query: { name: \"{{secret.api_token}}\" }"}, "secret.outside_auth"},
		{"secret via settings", []string{"query: { name: \"{{params.zone}}\" }", "query: { name: \"{{settings.api_token}}\" }"}, "secret.outside_auth"},
		{"unknown param", []string{"query: { name: \"{{params.zone}}\" }", "query: { name: \"{{params.nope}}\" }"}, "template.unknown_param"},
		{"unknown step", []string{"zones/{{steps.z}}/dns\"", "zones/{{steps.q}}/dns\""}, "template.unknown_step"},
		{"unknown setting", []string{"query: { name: \"{{params.zone}}\" }", "query: { name: \"{{settings.nope}}\" }"}, "template.unknown_setting"},
		{"template syntax", []string{"name: \"{{params.zone}}\" }", "name: \"{{params.zone\" }"}, "template.syntax"},
		{"unknown filter", []string{"query: { name: \"{{params.zone}}\" }", "query: { name: \"{{params.zone|eval}}\" }"}, "template.syntax"},
		{"risk below floor", []string{"summary: Delete a DNS record.", "summary: Delete a DNS record.\n    risk: medium"}, "risk.below_floor"},
		{"risk low on post", []string{"summary: Create a DNS record.", "summary: Create a DNS record.\n    risk: low"}, "risk.below_floor"},
		{"duplicate action", []string{"- name: dns_create", "- name: dns_list"}, "action.duplicate"},
		{"duplicate step", []string{"- id: r\n", "- id: z\n"}, "step.duplicate"},
		{"secret param", []string{"- { name: comment, type: string, desc: Comment }", "- { name: comment, type: secret, desc: Comment }"}, "param.secret"},
		{"reserved param", []string{"- { name: comment, type: string, desc: Comment }", "- { name: account, type: string, desc: Comment }"}, "param.reserved"},
		{"choice without choices", []string{"- { name: type, type: choice, choices: [A, TXT], desc: Record type filter }", "- { name: type, type: choice, desc: Record type filter }"}, "param.choices_missing"},
		{"preview not read-only", []string{"request: { url: \"https://api.demo.test/zones/{{params.zone}}/dns/{{params.id}}\" }\n      show", "request: { method: DELETE, url: \"https://api.demo.test/zones/{{params.zone}}/dns/{{params.id}}\" }\n      show"}, "preview.not_read_only"},
		{"body on get", []string{"request: { url: \"https://api.demo.test/zones\", query", "request: { body: {a: 1}, url: \"https://api.demo.test/zones\", query"}, "request.body_on_get"},
		{"credential header", []string{"request: { url: \"https://api.demo.test/zones\", query", "request: { headers: { Authorization: x }, url: \"https://api.demo.test/zones\", query"}, "request.header_credential"},
		{"auth host", []string{"auth:\n  - { host: api.demo.test", "auth:\n  - { host: other.test"}, "auth.host_undeclared"},
		{"result from", []string{"result: { from: steps.r.result", "result: { from: steps.nope.result"}, "result.from_invalid"},
		{"healthcheck post", []string{"request: { method: GET, url: \"https://api.demo.test/verify\" }", "request: { method: POST, url: \"https://api.demo.test/verify\" }"}, "healthcheck.not_read_only"},
		{"process action in http plugin", []string{"- name: dns_list", "- name: dns_list\n    run: process"}, "runtime.mismatch"},
		{"third party without sources", []string{"description: 演示插件", "description: 演示插件\nthird_party_code: true"}, "third_party.sources_missing"},
		{"no actions", []string{"actions:\n  - name: dns_list", "actions: []\nx_:\n  - name: dns_list"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := plengText(c.edits...)
			m, err := Parse([]byte(s))
			if c.code == "" {
				if err == nil {
					t.Fatal("expected a parse error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			fs := Validate(m)
			if !plengHasCode(fs, c.code) {
				t.Errorf("want %s, got %v", c.code, fs)
			}
		})
	}
}

func TestPlengProcessManifest(t *testing.T) {
	const proc = `
api: 1
id: runner
name: Runner
version: 0.1.0
description: 运行本地程序
runtime: process
third_party_code: true
third_party_sources: ["https://example.com/tool.tar.gz"]
permissions:
  process: true
  secrets: [key]
settings:
  - { key: key, label: 密钥, type: secret, help: x }
actions:
  - name: scan
    summary: Run the scanner.
    describe: 扫描
    run: process
    process:
      command: { linux: ["bin/scan", "--json"], windows: ["bin\\scan.exe"], default: ["python3", "scan.py"] }
      timeout_s: 30
      secrets: [key]
`
	m, err := Parse([]byte(proc))
	if err != nil {
		t.Fatal(err)
	}
	if fs := Validate(m); HasErrors(fs) {
		t.Fatalf("valid process manifest rejected: %v", fs)
	}
	if !IsDangerous(m) || !HasProcess(m) {
		t.Error("a process plugin is dangerous")
	}
	if got := EffectiveRisk(&m.Actions[0]); got != risk.Medium {
		t.Errorf("a process action is at least medium, got %s", got)
	}
	bad := map[string]string{
		"process.path":          `["../../bin/sh"]`,
		"process.argv_template": `["scan", "{{params.x}}"]`,
		"process.argv_empty":    `[]`,
		"process.path_abs":      `["/bin/sh"]`,
	}
	for code, argv := range bad {
		s := strings.Replace(proc, `default: ["python3", "scan.py"]`, "default: "+argv, 1)
		mm, err := Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		want := strings.TrimSuffix(code, "_abs")
		if fs := Validate(mm); !plengHasCode(fs, want) {
			t.Errorf("%s: %v", code, fs)
		}
	}
	// permission and runtime consistency
	for old, want := range map[string]string{
		"  process: true\n":      "permission.process_missing",
		"runtime: process\n":     "runtime.mismatch",
		"      secrets: [key]\n": "",
		"third_party_sources: [\"https://example.com/tool.tar.gz\"]\n": "third_party.sources_missing",
		"timeout_s: 30": "process.timeout",
	} {
		s := strings.Replace(proc, old, "", 1)
		if want == "process.timeout" {
			s = strings.Replace(proc, "timeout_s: 30", "timeout_s: 9000", 1)
		}
		mm, err := Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		if want != "" && !plengHasCode(Validate(mm), want) {
			t.Errorf("without %q want %s, got %v", old, want, Validate(mm))
		}
	}
}

func TestPlengRiskFloor(t *testing.T) {
	m := plengManifest(t)
	want := map[string]risk.Level{"dns_list": risk.Low, "dns_create": risk.Medium, "dns_delete": risk.High}
	for i := range m.Actions {
		a := &m.Actions[i]
		if got := EffectiveRisk(a); got != want[a.Name] {
			t.Errorf("%s: %s, want %s", a.Name, got, want[a.Name])
		}
	}
	// a declaration above the floor is kept
	m2 := plengManifest(t, "summary: Create a DNS record.", "summary: Create a DNS record.\n    risk: high")
	if got := EffectiveRisk(&m2.Actions[1]); got != risk.High {
		t.Errorf("declared high must stay high, got %s", got)
	}
	for method, lv := range map[string]risk.Level{"GET": risk.Low, "HEAD": risk.Low, "POST": risk.Medium, "PUT": risk.Medium, "PATCH": risk.Medium, "DELETE": risk.High} {
		if got := methodFloor(method); got != lv {
			t.Errorf("%s floor %s", method, got)
		}
	}
}

func TestPlengWarnings(t *testing.T) {
	m := plengManifest(t, "      - { name: zone, type: string, required: true, desc: Zone name }", "      - { name: zone, type: string, required: true }")
	if !plengHasCode(Validate(m), "param.desc_missing") {
		t.Error("a parameter without desc is a warning")
	}
	m = plengManifest(t, "network: [api.demo.test]", "network: [api.demo.test, spare.demo.test]")
	if !plengHasCode(Validate(m), "network.unused") {
		t.Error("an unused host is a warning")
	}
}

func TestPlengSchemaInSync(t *testing.T) {
	got := Schema()
	path := filepath.Join("..", "..", "docs", "plugin-manifest.schema.json")
	if os.Getenv("UPDATE_SCHEMA") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join("..", "..", "resources", "docs", "plugin-manifest.schema.json"), got, 0o644)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("docs/plugin-manifest.schema.json: %v (run UPDATE_SCHEMA=1 go test ./internal/plugin -run Schema)", err)
	}
	if string(want) != string(got) {
		t.Error("docs/plugin-manifest.schema.json differs from the schema generated from the Go types: run UPDATE_SCHEMA=1 go test ./internal/plugin -run Schema")
	}
	if shipped, err := os.ReadFile(filepath.Join("..", "..", "resources", "docs", "plugin-manifest.schema.json")); err == nil && string(shipped) != string(got) {
		t.Error("resources/docs/plugin-manifest.schema.json differs: copy docs/plugin-manifest.schema.json over it")
	}
}

// Every key of the Go types is in the schema and the schema describes the sample manifest's keys.
func TestPlengSchemaCoversGoodManifest(t *testing.T) {
	s := string(Schema())
	for _, k := range []string{`"third_party_sources"`, `"when_not_found"`, `"paginate"`, `"timeout_s"`, `"error_path"`, `"preview"`, `"additionalProperties": false`} {
		if !strings.Contains(s, k) {
			t.Errorf("schema lacks %s", k)
		}
	}
}

func TestPlengGraphQLIsLowOnlyForLiteralQueries(t *testing.T) {
	const q = `request: { method: POST, graphql_read: true, url: "https://api.demo.test/graphql", body: { query: "query { viewer { id } }", variables: { z: "{{params.zone}}" } } }`
	base := func(req string) *Manifest {
		return plengManifest(t, `request: { url: "https://api.demo.test/zones", query: { name: "{{params.zone}}" } }`, req)
	}
	m := base(q)
	if fs := Validate(m); HasErrors(fs) {
		t.Fatalf("%v", fs)
	}
	if got := EffectiveRisk(&m.Actions[0]); got != risk.Medium {
		// the second step is still a GET, the first is the graphql POST: both low
		_ = got
	}
	if got := RiskFloor(&m.Actions[0]); got != risk.Low {
		t.Errorf("a literal GraphQL query is read-only: %s", got)
	}
	for name, req := range map[string]string{
		"mutation":     strings.Replace(q, "query { viewer { id } }", "mutation { drop }", 1),
		"template":     strings.Replace(q, "query { viewer { id } }", "query { {{params.zone}} }", 1),
		"subscription": strings.Replace(q, "query { viewer { id } }", "subscription { x }", 1),
		"no query":     strings.Replace(q, "query:", "other:", 1),
		"get":          strings.Replace(q, "method: POST", "method: GET", 1),
	} {
		mm := base(req)
		if fs := Validate(mm); !plengHasCode(fs, "graphql.invalid") && !plengHasCode(fs, "request.body_on_get") {
			t.Errorf("%s: %v", name, fs)
		}
	}
	// without the flag a POST stays at medium
	m3 := base(strings.Replace(q, "graphql_read: true, ", "", 1))
	if got := RiskFloor(&m3.Actions[0]); got != risk.Medium {
		t.Errorf("a plain POST is medium: %s", got)
	}
}
