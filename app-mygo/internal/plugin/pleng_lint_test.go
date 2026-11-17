package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

const plengEn = `{"演示插件":"Demo plugin","令牌":"Token","区域":"Region","到控制台创建，权限选 DNS":"Create it in the console","查看 {{params.zone}} 的 DNS 记录":"View DNS records of {{params.zone}}","找不到域名 {{params.zone}}":"No such zone {{params.zone}}","在 {{params.zone}} 新增 {{params.type}} {{params.name}}":"Add","删除 {{params.zone}} 里的记录 {{params.id}}":"Delete"}`

const plengTestFile = `
cases:
  - name: list finds the zone first
    action: dns_list
    params: { zone: example.com, type: A }
    secrets: { api_token: tok_fixture_9999 }
    http:
      - request: { method: GET, url: "https://api.demo.test/zones", query: { name: example.com }, headers: { Authorization: "Bearer tok_fixture_9999" } }
        respond: { status: 200, body: { result: [ { id: z1 } ] } }
      - request: { method: GET, url: "https://api.demo.test/zones/z1/dns", query: { type: A } }
        respond: { body: { result: [ { id: r1, type: A, name: a.example.com, content: "tok_fixture_9999" } ] } }
    expect:
      result: { count: 1, items: [ { id: r1, type: A } ] }
      requests: 2
      calls: ["GET https://api.demo.test/zones", "GET https://api.demo.test/zones/z1/dns"]
      risk: low
  - name: unknown zone
    action: dns_list
    params: { zone: nothing.test }
    secrets: { api_token: tok_fixture_9999 }
    http:
      - request: { url: "https://api.demo.test/zones" }
        respond: { body: { result: [] } }
    expect: { error: 找不到域名 nothing.test, requests: 1 }
  - name: create sends a typed body
    action: dns_create
    params: { zone: z1, type: TXT, name: t, ttl: 120 }
    secrets: { api_token: tok_fixture_9999 }
    http:
      - request: { method: POST, url: "https://api.demo.test/zones/z1/dns", body: { type: TXT, name: t, ttl: 120 } }
        respond: { body: { result: { id: n1, name: t } } }
    expect: { result: { id: n1 }, risk: medium, describe: 新增 TXT t }
  - name: delete shows the real record
    action: dns_delete
    params: { zone: z1, id: r1 }
    secrets: { api_token: tok_fixture_9999 }
    http:
      - request: { method: GET, url: "https://api.demo.test/zones/z1/dns/r1" }
        respond: { body: { result: { id: r1, type: A, name: a.example.com, content: 1.2.3.4 } } }
      - request: { method: DELETE, url: "https://api.demo.test/zones/z1/dns/r1" }
        respond: { body: { result: { id: r1 } } }
    expect: { risk: high, objects: [a.example.com, 1.2.3.4] }
`

func plengPackage(extra map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{
		"plugin.yaml":      {Data: []byte(plengGood)},
		"README.md":        {Data: []byte("# Demo")},
		"icon.svg":         {Data: []byte("<svg/>")},
		"i18n/en.json":     {Data: []byte(plengEn)},
		"tests/basic.yaml": {Data: []byte(plengTestFile)},
	}
	for k, v := range extra {
		if v == "" {
			delete(fsys, k)
		} else {
			fsys[k] = &fstest.MapFile{Data: []byte(v)}
		}
	}
	return fsys
}

func TestPlengLintCleanPackage(t *testing.T) {
	for _, f := range Lint(plengPackage(nil), LintOptions{}) {
		if f.Severity != SevInfo {
			t.Errorf("unexpected %s", f)
		}
	}
}

func TestPlengLintFindings(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]string
		opt   LintOptions
		code  string
	}{
		{"no manifest", map[string]string{"plugin.yaml": ""}, LintOptions{}, "manifest.missing"},
		{"bad manifest", map[string]string{"plugin.yaml": "api: ["}, LintOptions{}, "manifest.parse"},
		{"unknown field", map[string]string{"plugin.yaml": plengGood + "\nextra: 1\n"}, LintOptions{}, "manifest.parse"},
		{"executable", map[string]string{"bin/run.sh": "#!/bin/sh"}, LintOptions{}, "files.executable"},
		{"exe", map[string]string{"x.exe": "MZ"}, LintOptions{}, "files.executable"},
		{"odd type", map[string]string{"data.bin": "x"}, LintOptions{}, "files.type"},
		{"git dir", map[string]string{".git/config": "x"}, LintOptions{}, "files.vcs"},
		{"readme", map[string]string{"README.md": ""}, LintOptions{}, "readme.missing"},
		{"big icon", map[string]string{"icon.svg": strings.Repeat("x", MaxIconBytes+1)}, LintOptions{}, "icon.too_large"},
		{"no english", map[string]string{"i18n/en.json": ""}, LintOptions{}, "i18n.missing_file"},
		{"incomplete english", map[string]string{"i18n/en.json": `{"strings":{"演示插件":"Demo"}}`}, LintOptions{}, "i18n.missing"},
		{"bad english", map[string]string{"i18n/en.json": `[1]`}, LintOptions{}, "i18n.invalid"},
		{"no tests", map[string]string{"tests/basic.yaml": ""}, LintOptions{}, "tests.none"},
		{"bad tests", map[string]string{"tests/basic.yaml": "action: x\nbogus: 1"}, LintOptions{}, "tests.invalid"},
		{"test unknown action", map[string]string{"tests/basic.yaml": "action: nope"}, LintOptions{}, "tests.unknown_action"},
		{"conflict", nil, LintOptions{ExistingActions: []string{"demo.dns_list"}}, "action.conflict"},
		{"manifest error is a finding", map[string]string{"plugin.yaml": strings.Replace(plengGood, "api: 1", "api: 9", 1)}, LintOptions{}, "api.unsupported"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := Lint(plengPackage(c.extra), c.opt)
			if !plengHasCode(fs, c.code) {
				t.Errorf("want %s, got %v", c.code, fs)
			}
		})
	}
	// scripts are acceptable in a package that declares a process runtime
	proc := strings.Replace(plengGood, "description: 演示插件", "description: 演示插件\nruntime: process", 1)
	fs := Lint(plengPackage(map[string]string{"plugin.yaml": proc, "bin/run.sh": "x"}), LintOptions{})
	if plengHasCode(fs, "files.executable") || !plengHasCode(fs, "files.executable_listed") {
		t.Errorf("process plugin: %v", fs)
	}
}

func TestPlengLintDirSymlinkAndMode(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string, mode os.FileMode) {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("plugin.yaml", plengGood, 0o644)
	write("README.md", "x", 0o644)
	write("data.json", "{}", 0o755)
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link.md")); err != nil {
		t.Skip("no symlinks")
	}
	fs := LintDir(dir, LintOptions{})
	if !plengHasCode(fs, "files.symlink") || !plengHasCode(fs, "files.executable") {
		t.Errorf("%v", fs)
	}
}

func TestPlengRunTestsPass(t *testing.T) {
	res, err := RunTests(plengPackage(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 4 {
		t.Fatalf("%d results: %+v", len(res), res)
	}
	for _, r := range res {
		if !r.Pass {
			t.Errorf("%s / %s: %v", r.File, r.Case, r.Failures)
		}
	}
	if res[0].Requests != 2 {
		t.Errorf("requests %d", res[0].Requests)
	}
}

func TestPlengRunTestsDetectsFailures(t *testing.T) {
	run := func(file string) TestResult {
		t.Helper()
		res, err := RunTests(plengPackage(map[string]string{"tests/basic.yaml": file}))
		if err != nil || len(res) != 1 {
			t.Fatalf("%v %+v", err, res)
		}
		return res[0]
	}
	base := `
action: dns_list
params: { zone: example.com }
secrets: { api_token: tok_fixture_9999 }
http:
  - request: { url: "https://api.demo.test/zones" }
    respond: { body: { result: [ { id: z1 } ] } }
  - request: { url: "https://api.demo.test/zones/z1/dns" }
    respond: { body: { result: [ { id: r1, type: A, name: n } ] } }
`
	if r := run(base + "expect: { result: { count: 1 } }"); !r.Pass {
		t.Fatalf("base case: %v", r.Failures)
	}
	bad := map[string]string{
		"wrong result":   base + "expect: { result: { count: 2 } }",
		"wrong requests": base + "expect: { requests: 5 }",
		"wrong call":     base + "expect: { calls: [\"GET https://api.demo.test/other\"] }",
		"expect error":   base + "expect: { error: boom }",
		"wrong risk":     base + "expect: { risk: high }",
		"wrong summary":  base + "expect: { summary: nope }",
		"missing header": strings.Replace(base, `request: { url: "https://api.demo.test/zones" }`, `request: { url: "https://api.demo.test/zones", headers: { Authorization: "Bearer other" } }`, 1),
		"unrouted":       strings.Replace(base, `"https://api.demo.test/zones/z1/dns"`, `"https://api.demo.test/elsewhere"`, 1),
	}
	for name, f := range bad {
		if r := run(f); r.Pass {
			t.Errorf("%s: should fail", name)
		}
	}
	// a leaking fixture: the secret in the response ends up in the result only as ***
	leak := strings.Replace(base, "{ id: r1, type: A, name: n }", "{ id: r1, type: A, name: tok_fixture_9999 }", 1) + "expect: { result: { count: 1 } }"
	if r := run(leak); !r.Pass {
		t.Errorf("the engine scrubs the echoed secret, so the leak check passes: %v", r.Failures)
	}
}

func TestPlengRunTestsManifestErrors(t *testing.T) {
	res, err := RunTests(plengPackage(map[string]string{"plugin.yaml": strings.Replace(plengGood, "api: 1", "api: 7", 1)}))
	if err != nil || len(res) != 1 || res[0].Pass {
		t.Errorf("%v %+v", err, res)
	}
}
