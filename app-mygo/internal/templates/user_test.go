package templates

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func TestBuiltinsPassOwnValidation(t *testing.T) {
	rules, _ := risk.Default()
	bs, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		if err := Validate(b, rules); err != nil {
			t.Errorf("builtin %s: %v", b.ID, err)
		}
	}
}

func TestValidate(t *testing.T) {
	rules, _ := risk.Default()
	tests := []struct {
		name    string
		t       Template
		wantErr string // substring; "" = valid
	}{
		{"ok read-only", Template{ID: "u1", Name: "磁盘", Risk: "low", Scripts: map[string]string{"linux": "df -h"}}, ""},
		{"declared too low", Template{ID: "u2", Name: "重启", Risk: "low", Scripts: map[string]string{"linux": "systemctl restart nginx"}}, "medium"},
		{"high hidden in one script", Template{ID: "u3", Name: "x", Risk: "medium", Scripts: map[string]string{"linux": "ls", "apt": "rm -rf /tmp/x"}}, "apt"},
		{"high declared high", Template{ID: "u4", Name: "x", Risk: "high", Scripts: map[string]string{"linux": "rm -rf /tmp/x"}}, ""},
		{"param fills command", Template{ID: "u5", Name: "x", Risk: "low", Params: []Param{{Name: "p", Type: "string"}}, Scripts: map[string]string{"linux": "cat {{p}}"}}, ""},
		{"default-on branch is rated", Template{ID: "u6", Name: "x", Risk: "low", Params: []Param{{Name: "r", Type: "bool", Default: true}}, Scripts: map[string]string{"linux": "uptime\n{{#if r}}reboot{{/if}}"}}, "high"},
		{"bad risk", Template{ID: "u7", Name: "x", Risk: "none", Scripts: map[string]string{"linux": "ls"}}, "风险等级"},
		{"no scripts", Template{ID: "u8", Name: "x", Risk: "low"}, "脚本"},
		{"empty id and name", Template{Risk: "low", Scripts: map[string]string{"linux": "ls"}}, "ID"},
		{"windows read-only", Template{ID: "u9", Name: "x", Risk: "low", Scripts: map[string]string{"windows": "Get-Process"}}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.t, rules)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestSaveMergeDelete(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u := Template{ID: "my-disk", Name: "磁盘检查", Group: "我的", Risk: "low",
		Params: []Param{{Name: "path", Type: "string", Default: "/"}}, Scripts: map[string]string{"linux": "df -h {{path}}"}}
	if err := Save(ctx, st, u); err != nil {
		t.Fatal(err)
	}
	var ve *ValidationError
	if err := Save(ctx, st, Template{ID: "bad", Name: "x", Risk: "low", Scripts: map[string]string{"linux": "reboot"}}); !errors.As(err, &ve) || len(ve.Risks) != 1 {
		t.Errorf("risk validation: %v", err)
	}
	all, err := All(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Builtin()
	if len(all) != len(b)+1 || all[len(all)-1].ID != "my-disk" || all[len(all)-1].Builtin || !all[0].Builtin {
		t.Fatalf("merge: %d templates, last %+v", len(all), all[len(all)-1])
	}
	got := all[len(all)-1]
	if out, err := got.Render(got.Scripts["linux"], nil, false); err != nil || out != "df -h /" {
		t.Errorf("render %q %v", out, err)
	}
	if err := Delete(ctx, st, "my-disk"); err != nil {
		t.Fatal(err)
	}
	if us, _ := User(ctx, st); len(us) != 0 {
		t.Error("user template survived delete")
	}
}

// A built-in command can be edited (the edit replaces it in place, marked as modified), reset, and deleted;
// deleting hides it until it is restored.
func TestBuiltinCommandsCanBeEditedAndDeleted(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	b, _ := Builtin()
	first := b[0]
	all, _ := All(ctx, st)
	if len(all) != len(b) {
		t.Fatalf("%d templates, want %d", len(all), len(b))
	}
	edited := first
	edited.Name = "我改过的名字"
	if err := Save(ctx, st, edited); err != nil {
		t.Fatal(err)
	}
	all, _ = All(ctx, st)
	if len(all) != len(b) || all[0].ID != first.ID || all[0].Name != "我改过的名字" || !all[0].Builtin || !all[0].Modified {
		t.Fatalf("edit did not replace the built-in in place: %+v", all[0])
	}
	if err := Reset(ctx, st, first.ID); err != nil {
		t.Fatal(err)
	}
	all, _ = All(ctx, st)
	if all[0].Name != first.Name || all[0].Modified {
		t.Fatalf("reset: %+v", all[0])
	}
	if err := Delete(ctx, st, first.ID); err != nil {
		t.Fatal(err)
	}
	all, _ = All(ctx, st)
	if len(all) != len(b)-1 || all[0].ID == first.ID {
		t.Fatalf("delete: %d templates", len(all))
	}
	if h := Hidden(ctx, st); len(h) != 1 || h[0] != first.ID {
		t.Fatalf("hidden %v", h)
	}
	if err := RestoreDeleted(ctx, st); err != nil {
		t.Fatal(err)
	}
	if all, _ = All(ctx, st); len(all) != len(b) || all[0].ID != first.ID {
		t.Fatalf("restore: %d templates", len(all))
	}
	// saving a deleted built-in brings it back
	_ = Delete(ctx, st, first.ID)
	if err := Save(ctx, st, first); err != nil {
		t.Fatal(err)
	}
	if all, _ = All(ctx, st); len(all) != len(b) {
		t.Fatalf("save after delete: %d templates", len(all))
	}
}
