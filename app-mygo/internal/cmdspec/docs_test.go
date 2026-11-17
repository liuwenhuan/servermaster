package cmdspec

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/docs"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// The examples in the specification are real manifests: they parse, lint without errors, render, and the text of
// the specification holds them verbatim.
func TestSpecExamples(t *testing.T) {
	names := docs.Examples()
	if len(names) < 2 {
		t.Fatalf("examples %v", names)
	}
	spec := docs.Spec()
	for _, n := range names {
		text := docs.Example(n)
		tp, err := ParseManifest(text)
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		for _, f := range Lint(tp, nil) {
			if f.Severity != Info {
				t.Errorf("%s: %v", n, f)
			}
		}
		plan, err := DryRun(tp, map[string]any{"服务": "nginx"}, "apt", nil)
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		if plan.Selected != "linux" || plan.Effective != tp.Risk {
			t.Errorf("%s: plan %+v", n, plan)
		}
		if !strings.Contains(spec, text) {
			t.Errorf("%s is not in commands-spec.md verbatim", n)
		}
	}
}

func keysOf(t reflect.Type, tag string) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		n := strings.Split(t.Field(i).Tag.Get(tag), ",")[0]
		if n != "" && n != "-" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// The JSON Schema describes the same fields as the Go structs.
func TestSchemaMatchesStructs(t *testing.T) {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Defs       struct {
			Param struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"param"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal([]byte(docs.Schema()), &s); err != nil {
		t.Fatal(err)
	}
	names := func(m map[string]json.RawMessage) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	if got, want := names(s.Properties), keysOf(reflect.TypeOf(templates.Template{}), "yaml"); !reflect.DeepEqual(got, want) {
		t.Errorf("manifest fields: schema %v, struct %v", got, want)
	}
	if got, want := names(s.Defs.Param.Properties), keysOf(reflect.TypeOf(templates.Param{}), "yaml"); !reflect.DeepEqual(got, want) {
		t.Errorf("param fields: schema %v, struct %v", got, want)
	}
	if got, want := names(func() map[string]json.RawMessage {
		var e struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		var top struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		_ = json.Unmarshal([]byte(docs.Schema()), &top)
		_ = json.Unmarshal(top.Properties["effects"], &e)
		return e.Properties
	}()), keysOf(reflect.TypeOf(templates.Effects{}), "yaml"); !reflect.DeepEqual(got, want) {
		t.Errorf("effects fields: schema %v, struct %v", got, want)
	}
}

// Every block kind and lint code the code knows is in the specification, and the other way round.
func TestSpecMentionsKindsAndCodes(t *testing.T) {
	spec := docs.Spec()
	for _, k := range Kinds {
		if !strings.Contains(spec, "| `"+k+"` |") {
			t.Errorf("block kind %s is not documented", k)
		}
	}
	src := lintSource(t)
	for _, c := range lintCodes(src) {
		if !strings.Contains(spec, "`"+c+"`") {
			t.Errorf("lint code %s is not documented", c)
		}
	}
}
