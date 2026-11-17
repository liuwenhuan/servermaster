package templates

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/store"
)

func f64(v float64) *float64 { return &v }

func specTpl() Template {
	return Template{ID: "t", Name: "t", Risk: "medium", Params: []Param{
		{Name: "协议", Type: TChoice, Default: "A", Options: []string{"A", "B"}},
		{Name: "端口", Type: TInt, Default: 80, Min: f64(1), Max: f64(65535)},
		{Name: "名字", Type: TString, Pattern: "[a-z]+", When: "协议 == B"},
		{Name: "口令", Type: TSecret},
		{Name: "开", Type: TBool},
	}, Scripts: map[string]string{"linux": "echo {{协议}} {{端口}} {{名字}} {{口令}} {{#if 开}}on{{else}}off{{/if}}"}}
}

func TestRenderChecksValues(t *testing.T) {
	tp := specTpl()
	s := tp.Scripts["linux"]
	out, err := tp.Render(s, map[string]any{"口令": "a b'c"}, false)
	if err != nil || out != "echo A 80 '' 'a b'\\''c' off" && !strings.HasPrefix(out, "echo A 80  ") {
		t.Fatalf("%q %v", out, err)
	}
	if !strings.Contains(out, "a b") || strings.Count(out, "a b") != 1 {
		t.Fatalf("secret must stay one word: %q", out)
	}
	for name, v := range map[string]map[string]any{
		"choice": {"协议": "C"}, "int": {"端口": "abc"}, "min": {"端口": 0}, "max": {"端口": 70000},
		"pattern": {"协议": "B", "名字": "A1"}, "bool": {"开": "maybe"},
	} {
		if _, err := tp.Render(s, v, false); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// a hidden parameter is not checked and takes its default
	if _, err := tp.Render(s, map[string]any{"名字": "A1"}, false); err != nil {
		t.Errorf("hidden param checked: %v", err)
	}
	if out, err := tp.Render(s, map[string]any{"端口": "8080", "开": "true"}, false); err != nil || !strings.Contains(out, " 8080 ") || !strings.HasSuffix(out, "on") {
		t.Errorf("coerce: %q %v", out, err)
	}
	if !tp.Visible(tp.Params[2], map[string]any{"协议": "B"}) || tp.Visible(tp.Params[2], nil) {
		t.Error("visibility")
	}
	if got := tp.SecretNames(); len(got) != 1 || got[0] != "口令" {
		t.Error(got)
	}
}

func TestSaveKeepsSpecFields(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tp := specTpl()
	tp.ID, tp.Root, tp.Timeout, tp.Needs, tp.Result, tp.Spec, tp.Description = "u1", true, 90, []string{"curl|wget"}, true, 2, "d"
	tp.Effects = &Effects{Ports: []string{"80"}}
	tp.Risk = "high"
	if err := Save(context.Background(), st, tp); err != nil {
		t.Fatal(err)
	}
	us, _ := User(context.Background(), st)
	if len(us) != 1 {
		t.Fatal(us)
	}
	g := us[0]
	if !g.Root || g.Timeout != 90 || g.Needs[0] != "curl|wget" || !g.Result || g.Spec != 2 || g.Description != "d" || g.Effects.Ports[0] != "80" {
		t.Fatalf("%+v", g)
	}
	if g.Params[2].When != "协议 == B" || g.Params[1].Max == nil || g.Params[3].Type != TSecret {
		t.Fatalf("%+v", g.Params)
	}
	// a plain template still stores the plain list
	plain := Template{ID: "u2", Name: "p", Risk: "low", Scripts: map[string]string{"linux": "uptime"}}
	if row := toRow(plain); strings.HasPrefix(row.Params, "{") {
		t.Errorf("row %s", row.Params)
	}
}

func TestQuoteWordWindowsTypographicQuotes(t *testing.T) {
	for _, q := range []string{"'", "‘", "’", "‚", "‛"} {
		got := quoteWord("a"+q+";calc;"+q+"b", true)
		want := "'a" + q + q + ";calc;" + q + q + "b'"
		if got != want {
			t.Errorf("%U: got %q want %q", []rune(q)[0], got, want)
		}
	}
}
