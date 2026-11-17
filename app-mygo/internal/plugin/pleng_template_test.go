package plugin

import (
	"errors"
	"strconv"
	"testing"
	"time"
)

func plengScope() *Scope {
	return &Scope{
		Params:   map[string]any{"zone": "example.com", "n": float64(100), "flag": true, "evil": "../../admin?x=1&y=2#frag", "list": []any{"a", "b"}, "empty": ""},
		Steps:    map[string]any{"z": "zid1", "r": map[string]any{"result": []any{map[string]any{"id": "r0"}}}},
		Settings: map[string]any{"region": "eu"},
		Account:  "main",
	}
}

func TestPlengTemplateRender(t *testing.T) {
	sc := plengScope()
	ok := map[string]string{
		"plain":                            "plain",
		"{{params.zone}}":                  "example.com",
		"a-{{params.zone|upper}}-b":        "a-EXAMPLE.COM-b",
		"{{params.zone|lower}}":            "example.com",
		"{{params.n}}":                     "100",
		"{{params.flag}}":                  "true",
		"{{steps.z}}":                      "zid1",
		"{{steps.r.result.0.id}}":          "r0",
		"{{settings.region}}":              "eu",
		"{{account}}":                      "main",
		"{{params.list|json}}":             `["a","b"]`,
		"{{params.zone|json}}":             `"example.com"`,
		"{{params.nope|default:\"dflt\"}}": "dflt",
		"{{params.empty|default:x}}":       "x",
		"{{params.evil|urlencode}}":        "..%2F..%2Fadmin%3Fx%3D1%26y%3D2%23frag",
		"{{ params.zone }}":                "example.com",
	}
	for in, want := range ok {
		tp, err := ParseTemplate(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		got, err := tp.Render(sc)
		if err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestPlengTemplateErrors(t *testing.T) {
	for _, bad := range []string{"{{params.x", "{{foo.bar}}", "{{params}}", "{{params.a.b}}", "{{params.x|nope}}", "{{params.x|default}}", "{{params.x|lower:1}}", "{{params.a b}}", "{{steps.}}", "{{}}"} {
		if _, err := ParseTemplate(bad); err == nil {
			t.Errorf("%q should not parse", bad)
		}
	}
	sc := plengScope()
	for _, in := range []string{"{{params.missing}}", "{{steps.z.deeper}}", "{{steps.nope}}", "{{settings.none}}", "{{secret.x}}", "{{params.list}}"} {
		tp, _ := ParseTemplate(in)
		if _, err := tp.Render(sc); err == nil {
			t.Errorf("%q should fail to render", in)
		}
	}
	tp, _ := ParseTemplate("{{params.missing}}")
	_, err := tp.Render(sc)
	var me *MissingError
	if !errors.As(err, &me) || !errors.Is(err, ErrMissing) {
		t.Errorf("a missing value is a MissingError: %v", err)
	}
	// lenient (approval text) never fails on a missing value
	lc := *sc
	lc.Lenient = true
	if got, err := tp.Render(&lc); err != nil || got != "" {
		t.Errorf("lenient: %q %v", got, err)
	}
}

func TestPlengTemplateURLInjection(t *testing.T) {
	sc := plengScope()
	tp, _ := ParseTemplate("https://api.demo.test/zones/{{params.evil}}/dns?q={{params.evil}}")
	got, err := tp.RenderURL(sc)
	if err != nil {
		t.Fatal(err)
	}
	want := "https://api.demo.test/zones/..%2F..%2Fadmin%3Fx%3D1%26y%3D2%23frag/dns?q=..%2F..%2Fadmin%3Fx%3D1%26y%3D2%23frag"
	if got != want {
		t.Errorf("got %s", got)
	}
	for _, dots := range []string{"..", "."} {
		sc.Params["d"] = dots
		tp, _ := ParseTemplate("https://h.test/a/{{params.d}}/b")
		got, _ := tp.RenderURL(sc)
		if got == "https://h.test/a/"+dots+"/b" {
			t.Errorf("a dot segment must not pass: %s", got)
		}
	}
	// a quote in a json-filtered value cannot break out of a JSON string built by hand
	sc.Params["q"] = `x","admin":true,"y":"`
	tp, _ = ParseTemplate(`{"v":{{params.q|json}}}`)
	got, _ = tp.Render(sc)
	if got != `{"v":"x\",\"admin\":true,\"y\":\""}` {
		t.Errorf("json filter: %s", got)
	}
}

func TestPlengRenderValueKeepsType(t *testing.T) {
	sc := plengScope()
	for in, want := range map[string]any{"{{params.n}}": float64(100), "{{params.flag}}": true, "{{params.zone}}": "example.com", "x{{params.n}}": "x100"} {
		tp, _ := ParseTemplate(in)
		got, err := tp.RenderValue(sc)
		if err != nil || got != want {
			t.Errorf("%q: %#v %v", in, got, err)
		}
	}
	tp, _ := ParseTemplate("{{params.list}}")
	if got, _ := tp.RenderValue(sc); len(got.([]any)) != 2 {
		t.Error("a list stays a list")
	}
	tp, _ = ParseTemplate("{{params.nope}}")
	if _, err := tp.RenderValue(sc); !errors.Is(err, ErrMissing) {
		t.Error("missing")
	}
}

func TestPlengRefs(t *testing.T) {
	tp, _ := ParseTemplate("{{params.a}} {{steps.s.result.0}} {{settings.k|lower}} {{secret.t}} {{account}}")
	var got []string
	for _, r := range tp.Refs() {
		got = append(got, r.String())
	}
	want := []string{"params.a", "steps.s.result.0", "settings.k", "secret.t", "account"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%v", got)
		}
	}
}

func TestPlengTimeVariables(t *testing.T) {
	fixed := time.Date(2026, 11, 14, 10, 30, 0, 0, time.UTC)
	sc := &Scope{Now: func() time.Time { return fixed }}
	for in, want := range map[string]string{
		"{{now}}":                  "2026-11-14T10:30:00Z",
		"{{today}}":                "2026-11-14",
		"{{today | add_days(-7)}}": "2026-11-07",
		"{{today|add_days:3}}":     "2026-11-17",
		"{{now | add_hours(-24)}}": "2026-11-13T10:30:00Z",
		"{{now|add_days(1)}}":      "2026-11-15T10:30:00Z",
	} {
		tp, err := ParseTemplate(in)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if got, err := tp.Render(sc); err != nil || got != want {
			t.Errorf("%s = %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"{{today|add_days}}", "{{today|add_days(x)}}"} {
		if _, err := ParseTemplate(bad); err == nil {
			t.Errorf("%s", bad)
		}
	}
	tp, _ := ParseTemplate("{{params.zone|add_days(1)}}")
	if _, err := tp.Render(&Scope{Params: map[string]any{"zone": "x.com"}}); err == nil {
		t.Error("not a date")
	}
	if fs := Validate(plengManifest(t, `query: { name: "{{params.zone}}" }`, `query: { name: "{{params.zone}}", d: "{{today|add_days(-7)}}" }`)); HasErrors(fs) {
		t.Errorf("%v", fs)
	}
}

func TestPlengGraphQLRuntimeCheck(t *testing.T) {
	m := plengManifest(t, `request: { url: "https://api.demo.test/zones", query: { name: "{{params.zone}}" } }`,
		`request: { method: POST, graphql_read: true, url: "https://api.demo.test/graphql", body: { query: "query { a }", variables: { v: "{{params.zone}}" } } }`)
	r := plengNew(t, m, plengDemoService, nil)
	r.call("demo.dns_list", map[string]any{"zone": "x"})
	if r.srv.count() == 0 || r.srv.reqs[0].Method != "POST" || len(r.asks) != 0 {
		t.Errorf("a plain query is sent without approval: %+v asks=%d", r.srv.reqs, len(r.asks))
	}
	// extra field in the body: refused statically
	m2 := plengManifest(t, `request: { url: "https://api.demo.test/zones", query: { name: "{{params.zone}}" } }`,
		`request: { method: POST, graphql_read: true, url: "https://api.demo.test/graphql", body: { query: "query { a @defer }" } }`)
	if !plengHasCode(Validate(m2), "graphql.invalid") {
		t.Error("@defer")
	}
	// a variable cannot smuggle a mutation: the query is literal, variables are data
	if !graphqlDocOK(map[string]any{"query": "{ a }", "variables": map[string]any{"q": "mutation"}}) {
		t.Error("variables are data")
	}
	if graphqlDocOK(map[string]any{"query": "{ a }", "extra": 1}) {
		t.Error("extra key")
	}
}

func TestPlengShiftWithReferences(t *testing.T) {
	fixed := time.Date(2026, 11, 14, 10, 30, 0, 0, time.UTC)
	sc := &Scope{Now: func() time.Time { return fixed }, Params: map[string]any{"days": float64(7), "hours": float64(6), "frac": 1.5, "big": float64(99999), "s": "3"}, Settings: map[string]any{"back": 2}}
	ok := map[string]string{
		"{{today|add_days(-params.days)}}":      "2026-11-07",
		"{{today|add_days(params.days)}}":       "2026-11-21",
		"{{now|add_hours(-params.hours)}}":      "2026-11-14T04:30:00Z",
		"{{today|add_days(-settings.back)}}":    "2026-11-12",
		"{{today|add_days(-params.none ?? 1)}}": "2026-11-13",
		"{{now|add_hours(-params.none ?? 24)}}": "2026-11-13T10:30:00Z",
		"{{today|add_days(params.s)}}":          "2026-11-17",
	}
	for in, want := range ok {
		tp, err := ParseTemplate(in)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if got, err := tp.Render(sc); err != nil || got != want {
			t.Errorf("%s = %q %v", in, got, err)
		}
	}
	for _, in := range []string{"{{today|add_days(params.frac)}}", "{{today|add_days(params.big)}}", "{{today|add_days(-params.none)}}", "{{now|add_hours(params.big)}}"} {
		tp, _ := ParseTemplate(in)
		if _, err := tp.Render(sc); err == nil {
			t.Errorf("%s should fail", in)
		}
	}
	for _, in := range []string{"{{today|add_days(99999)}}", "{{today|add_days(secret.x)}}", "{{today|add_days(steps.a.b)}}", "{{today|add_days(1 ?? 2)}}", "{{today|add_days(params.x ?? y)}}"} {
		if _, err := ParseTemplate(in); err == nil {
			t.Errorf("%s should not parse", in)
		}
	}
	// references are checked by Validate like any other
	if fs := Validate(plengManifest(t, `query: { name: "{{params.zone}}" }`, `query: { name: "{{params.zone}}", d: "{{today|add_days(-params.ghost)}}" }`)); !plengHasCode(fs, "template.unknown_param") {
		t.Errorf("%v", fs)
	}
	// an optional parameter that is not given omits the query field (no default)
	tp, _ := ParseTemplate("{{today|add_days(-params.none)}}")
	if _, err := tp.RenderValue(sc); !errors.Is(err, ErrMissing) {
		t.Errorf("%v", err)
	}
}

func TestPlengEpochMs(t *testing.T) {
	fixed := time.Date(2026, 11, 14, 10, 30, 0, 0, time.UTC)
	sc := &Scope{Now: func() time.Time { return fixed }}
	tp, err := ParseTemplate("{{now|add_hours(-1)|epoch_ms}}")
	if err != nil {
		t.Fatal(err)
	}
	v, err := tp.RenderValue(sc)
	if err != nil || v != int64(fixed.Add(-time.Hour).UnixMilli()) {
		t.Errorf("typed number: %#v %v", v, err)
	}
	if s, _ := tp.Render(sc); s != strconv.FormatInt(fixed.Add(-time.Hour).UnixMilli(), 10) {
		t.Error(s)
	}
	tp, _ = ParseTemplate("{{today|epoch_ms}}")
	if s, _ := tp.Render(sc); s != strconv.FormatInt(time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC).UnixMilli(), 10) {
		t.Errorf("%s", s)
	}
	tp, _ = ParseTemplate("{{params.x|epoch_ms}}")
	if _, err := tp.Render(&Scope{Params: map[string]any{"x": "soon"}}); err == nil {
		t.Error("not a time")
	}
	if _, err := ParseTemplate("{{now|epoch_ms(1)}}"); err == nil {
		t.Error("no argument")
	}
}

func TestPlengUnixMsIsEpochMs(t *testing.T) {
	sc := &Scope{Now: func() time.Time { return time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC) }}
	a, _ := ParseTemplate("{{now|add_hours(-1)|unix_ms}}")
	b, _ := ParseTemplate("{{now|add_hours(-1)|epoch_ms}}")
	va, err := a.RenderValue(sc)
	vb, _ := b.RenderValue(sc)
	if err != nil || va != vb {
		t.Errorf("%v %v %v", va, vb, err)
	}
	if _, ok := va.(int64); !ok {
		t.Errorf("a number, not text: %#v", va)
	}
}
