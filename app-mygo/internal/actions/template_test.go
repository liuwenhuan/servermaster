package actions

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/docs"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func argsJSON(t *testing.T, m map[string]any) string { return jsonText(t, m) }

const draft = `
spec: 2
id: my-cleanup
name: 清理缓存
group: 系统维护
risk: high
root: true
effects: {files: [/var/cache/myapp]}
params:
  - { name: 目录, type: string, default: myapp, pattern: "[a-z]+", help: 缓存目录名 }
  - { name: 口令, type: secret, default: "", help: 可选 }
scripts:
  linux: |
    rm -rf /var/cache/{{目录}}
    echo {{口令}} >/dev/null
`

func TestTemplateActionLevels(t *testing.T) {
	r := Default(&Env{})
	want := map[string]risk.Level{"list": risk.Low, "get": risk.Low, "schema": risk.Low, "validate": risk.Low, "dry_run": risk.Low,
		"save": risk.Medium, "delete": risk.High, "restore": risk.Medium}
	for op, lvl := range want {
		a, ok := r.Get("template." + op)
		if !ok {
			t.Fatalf("no template.%s", op)
		}
		if a.Level(Args{}) != lvl {
			t.Errorf("template.%s is %v, want %v", op, a.Level(Args{}), lvl)
		}
		if a.Describe == nil || len(a.Covers) == 0 {
			t.Errorf("template.%s lacks Describe or Covers", op)
		}
	}
	a, _ := r.Get("template.restore")
	if a.Level(Args{"reset_edit": true}) != risk.High {
		t.Error("reset_edit is not high")
	}
}

func TestTemplateSchemaAndList(t *testing.T) {
	e, _, _ := testEnv(t)
	s := jsonText(t, mustCall(t, e, "template.schema", `{}`).Data)
	for _, w := range []string{"__VPSM_RESULT__", "json_schema", "disk-usage", "service-check", "template.save"} {
		if !strings.Contains(s, w) {
			t.Errorf("schema result lacks %q", w)
		}
	}
	list := jsonText(t, mustCall(t, e, "template.list", `{}`).Data)
	if !strings.Contains(list, `"id":"xray"`) || !strings.Contains(list, `"builtin":true`) {
		t.Errorf("list %s", list)
	}
	get := jsonText(t, mustCall(t, e, "template.get", `{"id":"xray"}`).Data)
	if !strings.Contains(get, `"when":"协议 == VLESS+Reality"`) || !strings.Contains(get, `"scripts"`) {
		t.Errorf("get lacks the manifest: %.200s", get)
	}
	if _, err := call(t, e, "template.get", `{"id":"nope"}`); err == nil {
		t.Error("unknown id")
	}
}

func TestTemplateValidateDryRunSaveWorkflow(t *testing.T) {
	e, _, _ := testEnv(t)
	ctx := context.Background()
	// validate: findings, no side effects
	v := jsonText(t, mustCall(t, e, "template.validate", argsJSON(t, map[string]any{"manifest": draft})).Data)
	if !strings.Contains(v, `"ok":true`) {
		t.Fatalf("draft should pass: %s", v)
	}
	bad := strings.Replace(draft, "risk: high", "risk: low", 1)
	v = jsonText(t, mustCall(t, e, "template.validate", argsJSON(t, map[string]any{"manifest": bad})).Data)
	if !strings.Contains(v, `"ok":false`) || !strings.Contains(v, "risk-too-low") {
		t.Fatalf("low risk accepted: %s", v)
	}
	v = jsonText(t, mustCall(t, e, "template.validate", argsJSON(t, map[string]any{"manifest": "id: [", "sample_output": ""})).Data)
	if !strings.Contains(v, "manifest-parse") {
		t.Fatalf("parse error: %s", v)
	}
	v = jsonText(t, mustCall(t, e, "template.validate", argsJSON(t, map[string]any{"manifest": draft, "sample_output": "no result here"})).Data)
	if !strings.Contains(v, "result-absent") {
		t.Fatalf("sample output not checked: %s", v)
	}
	if us, _ := userTemplates(ctx, e); len(us) != 0 {
		t.Fatal("validate stored something")
	}

	// dry run of the draft for a server: rendered, rated, the secret never shown
	d := jsonText(t, mustCall(t, e, "template.dry_run", argsJSON(t, map[string]any{"manifest": draft, "server": "web-1",
		"params": map[string]any{"目录": "web", "口令": "REAL-SECRET-VALUE"}})).Data)
	if strings.Contains(d, "REAL-SECRET-VALUE") || !strings.Contains(d, "rm -rf /var/cache/web") || !strings.Contains(d, `"selected":"linux"`) || !strings.Contains(d, `'***'`) {
		t.Fatalf("dry run: %s", d)
	}
	if _, err := call(t, e, "template.dry_run", argsJSON(t, map[string]any{"manifest": draft, "params": map[string]any{"目录": "BAD1"}})); err == nil {
		t.Error("a value that breaks the pattern was accepted")
	}
	if _, err := call(t, e, "template.dry_run", `{}`); err == nil {
		t.Error("dry_run without template or manifest")
	}

	// save: refuses a manifest with errors, stores a good one
	if _, err := call(t, e, "template.save", argsJSON(t, map[string]any{"manifest": bad})); err == nil || !strings.Contains(err.Error(), "risk-too-low") {
		t.Fatalf("bad manifest saved: %v", err)
	}
	r := mustCall(t, e, "template.save", argsJSON(t, map[string]any{"manifest": draft}))
	if !strings.Contains(r.Summary, "created") {
		t.Errorf("summary %q", r.Summary)
	}
	us, _ := userTemplates(ctx, e)
	if len(us) != 1 || us[0].ID != "my-cleanup" || !us[0].Root || us[0].Effects == nil || us[0].Params[0].Pattern != "[a-z]+" || us[0].Params[1].Type != "secret" {
		t.Fatalf("stored %+v", us)
	}
	if r := mustCall(t, e, "template.save", argsJSON(t, map[string]any{"manifest": draft})); !strings.Contains(r.Summary, "updated") {
		t.Errorf("second save: %q", r.Summary)
	}
	// the saved command is dry-runnable by id
	d = jsonText(t, mustCall(t, e, "template.dry_run", `{"template":"my-cleanup"}`).Data)
	if !strings.Contains(d, "rm -rf /var/cache/myapp") {
		t.Errorf("by id: %s", d)
	}

	// delete is high risk and removes it
	a, _ := Default(e).Get("template.delete")
	if a.Level(Args{}) != risk.High {
		t.Error("delete is not high")
	}
	mustCall(t, e, "template.delete", `{"id":"my-cleanup"}`)
	if us, _ := userTemplates(ctx, e); len(us) != 0 {
		t.Fatalf("not deleted: %+v", us)
	}
}

func TestTemplateBuiltinsNeedExplicitOverwrite(t *testing.T) {
	e, _, _ := testEnv(t)
	ctx := context.Background()
	mine := strings.Replace(draft, "id: my-cleanup", "id: disk", 1)
	if _, err := call(t, e, "template.save", argsJSON(t, map[string]any{"manifest": mine})); err == nil || !strings.Contains(err.Error(), "overwrite_builtin") {
		t.Fatalf("built-in overwritten silently: %v", err)
	}
	if us, _ := userTemplates(ctx, e); len(us) != 0 {
		t.Fatal("stored despite the refusal")
	}
	mustCall(t, e, "template.save", argsJSON(t, map[string]any{"manifest": mine, "overwrite_builtin": true}))
	if got := jsonText(t, mustCall(t, e, "template.get", `{"id":"disk"}`).Data); !strings.Contains(got, "清理缓存") {
		t.Errorf("the edit is not what get shows: %.120s", got)
	}
	// reset the edit: the original is back
	if _, err := call(t, e, "template.restore", `{"reset_edit":true}`); err == nil {
		t.Error("reset_edit without id")
	}
	mustCall(t, e, "template.restore", `{"id":"disk","reset_edit":true}`)
	if got := jsonText(t, mustCall(t, e, "template.get", `{"id":"disk"}`).Data); strings.Contains(got, "清理缓存") {
		t.Errorf("edit not reset: %.120s", got)
	}
	// delete a built-in: hidden; restore brings it back (one, then all)
	mustCall(t, e, "template.delete", `{"id":"disk"}`)
	mustCall(t, e, "template.delete", `{"id":"top"}`)
	if _, err := call(t, e, "template.get", `{"id":"disk"}`); err == nil {
		t.Fatal("deleted built-in still there")
	}
	mustCall(t, e, "template.restore", `{"id":"disk"}`)
	if _, err := call(t, e, "template.get", `{"id":"disk"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, e, "template.get", `{"id":"top"}`); err == nil {
		t.Fatal("restore of one brought back the other")
	}
	mustCall(t, e, "template.restore", `{}`)
	if _, err := call(t, e, "template.get", `{"id":"top"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, e, "template.restore", `{"id":"my-own"}`); err == nil {
		t.Error("restore of a non-built-in")
	}
}

func TestExamplesSaveThroughTheAction(t *testing.T) {
	e, _, _ := testEnv(t)
	for _, n := range docs.Examples() {
		mustCall(t, e, "template.save", argsJSON(t, map[string]any{"manifest": docs.Example(n)}))
	}
	if us, _ := userTemplates(context.Background(), e); len(us) != len(docs.Examples()) {
		t.Fatalf("stored %d", len(us))
	}
}

func TestTemplateAuthoringGuide(t *testing.T) {
	g := TemplateAuthoringGuide()
	for _, w := range []string{"template.schema", "template.validate", "template.dry_run", "template.save", "secret", "non-interactive", "risk", "ops.template"} {
		if !strings.Contains(g, w) {
			t.Errorf("guide lacks %q", w)
		}
	}
	if len(g) > 3000 {
		t.Errorf("guide is %d bytes: keep it short", len(g))
	}
}

func userTemplates(ctx context.Context, e *Env) ([]templates.Template, error) {
	return templates.User(ctx, e.Core.Store)
}
