package actions

import (
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/templates"
)

// The audit copy of an ops.run_template call (MCP, CLI) hides the template's secret parameters inside `params`, and
// leaves the arguments that run untouched.
func TestRunTemplateAuditMasksSecretParams(t *testing.T) {
	old := opsLookup
	defer func() { opsLookup = old }()
	opsLookup = func(id string) (templates.Template, bool) {
		return templates.Template{ID: id, Params: []templates.Param{{Name: "user", Type: templates.TString}, {Name: "口令", Type: templates.TSecret}}}, id == "mk-user"
	}
	a, ok := Default(nil).Get("ops.run_template")
	if !ok {
		t.Fatal("no ops.run_template")
	}
	args := Args{"template": "mk-user", "servers": []any{"web-1"}, "params": map[string]any{"user": "bob", "口令": "S3cret-Pw!"}}
	got := maskedJSON(nil, a, args)
	if strings.Contains(got, "S3cret-Pw!") || !strings.Contains(got, `"口令":"***"`) || !strings.Contains(got, `"user":"bob"`) {
		t.Fatalf("audit args %s", got)
	}
	if args.Obj("params")["口令"] != "S3cret-Pw!" {
		t.Fatal("the arguments that run were changed")
	}
}
