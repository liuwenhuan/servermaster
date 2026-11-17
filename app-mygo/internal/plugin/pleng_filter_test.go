package plugin

import (
	"errors"
	"strings"
	"testing"
)

func TestPlengFilterExactBeatsContainsAndExplains(t *testing.T) {
	c := &call{e: &engine{}, scrub: &scrubber{}}
	body := func() any {
		return map[string]any{"result": []any{
			map[string]any{"id": "z1", "account": map[string]any{"id": "a1", "name": "Acme"}},
			map[string]any{"id": "z2", "account": map[string]any{"id": "a2", "name": "Acme Corp"}},
			map[string]any{"id": "z3", "account": map[string]any{"id": "a2", "name": "Acme Corp"}},
		}}
	}
	f := &Filter{Paths: []string{"account.id", "account.name"}, Value: "{{settings.acc}}", Show: "account.name", Unique: "account.id",
		Error: "no account {{settings.acc}}", Ambiguous: "several accounts"}
	ids := func(v any) string {
		var out []string
		for _, it := range v.(map[string]any)["result"].([]any) {
			out = append(out, it.(map[string]any)["id"].(string))
		}
		return strings.Join(out, ",")
	}
	run := func(acc string) (any, error) {
		sc := &Scope{Settings: map[string]any{}}
		if acc != "" {
			sc.Settings["acc"] = acc
		}
		return c.filter(body(), f, sc)
	}
	if v, err := run("ACME"); err != nil || ids(v) != "z1" { // exact (any case) wins over "Acme Corp"
		t.Fatalf("exact: %v %v", v, err)
	}
	if v, err := run("corp"); err != nil || ids(v) != "z2,z3" {
		t.Fatalf("contains: %v %v", v, err)
	}
	if v, err := run("A2"); err != nil || ids(v) != "z2,z3" {
		t.Fatalf("id: %v %v", v, err)
	}
	_, err := run("nobody")
	if !errors.Is(err, ErrNotFound) || err.Error() != "no account nobody。可选：Acme、Acme Corp" {
		t.Fatalf("no match: %v", err)
	}
	if _, err := run(""); err == nil || !strings.Contains(err.Error(), "several accounts") { // unique: a1 and a2
		t.Fatalf("ambiguous: %v", err)
	}
	f.Unique = ""
	if v, err := run(""); err != nil || ids(v) != "z1,z2,z3" { // empty value keeps everything
		t.Fatalf("empty: %v %v", v, err)
	}
	// an empty list is not a mismatch (the caller's when_not_found / result.empty explain it)
	if v, err := c.filter(map[string]any{"result": []any{}}, f, &Scope{Settings: map[string]any{"acc": "x"}}); err != nil || v == nil {
		t.Fatalf("empty list: %v %v", v, err)
	}
}
