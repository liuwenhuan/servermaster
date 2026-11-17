package gui

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/templates"
)

func TestTemplateManagement(t *testing.T) {
	a := fixture(t)
	for _, size := range [][2]int{{1100, 720}, {420, 760}} {
		name := map[bool]string{true: "wide", false: "narrow"}[size[0] > 800]
		a.openSettings("自定义指令")
		tt := ui.NewTester(a.View, size[0], size[1])
		settle(tt)
		if !tt.HasText("内置指令") || !tt.HasText("还没有自己的自定义指令") {
			t.Fatalf("list: %q", tt.Texts())
		}
		shot(t, tt, "templates-list-"+name)
		if err := tt.Click("新建自定义指令"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		ts := a.settings.tpl
		if ts.edit == nil {
			t.Fatal("editor not open")
		}
		// A destructive script declared read-only must be refused with the rule's reason.
		ts.edit.name, ts.edit.risk = "清空临时目录", 0
		*ts.edit.scripts["linux"] = "rm -rf /var/tmp/*"
		if err := tt.Click("保存"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if ts.edit == nil || ts.edit.err == "" {
			t.Fatalf("expected validation error, edit=%v", ts.edit)
		}
		shot(t, tt, "templates-error-"+name)
		ts.edit.risk = 2
		ts.edit.params = []*tplParamEdit{{name: "dir", def: "/var/tmp"}}
		if err := tt.Click("保存"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if ts.edit != nil {
			t.Fatalf("not saved: %s", ts.edit.err)
		}
		user, _ := templates.User(context.Background(), a.Core.Store)
		if len(user) != 1 || user[0].Name != "清空临时目录" || user[0].Risk != "high" || len(user[0].Params) != 1 {
			t.Fatalf("stored %+v", user)
		}
		if !tt.HasText("清空临时目录") {
			t.Fatalf("not listed: %q", tt.Texts())
		}
		shot(t, tt, "templates-saved-"+name)
		// It shows up in the batch panel.
		a.openBatch([]string{"tokyo-web-01"})
		settle(tt)
		if !tt.HasText("清空临时目录") {
			t.Fatalf("batch chips: %q", tt.Texts())
		}
		a.batch = nil
		// Delete needs two clicks.
		a.openSettings("自定义指令")
		settle(tt)
		_ = tt.Click("删除")
		settle(tt)
		if err := tt.Click("确认删除"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if user, _ = templates.User(context.Background(), a.Core.Store); len(user) != 0 {
			t.Fatalf("not deleted: %+v", user)
		}
	}
}

// Built-in commands show the same edit and delete buttons as the user's own; deleting one hides it until restored.
func TestBuiltinCommandsCanBeEditedAndDeletedInTheUI(t *testing.T) {
	a := fixture(t)
	a.openSettings("自定义指令")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	ts := a.settings.tplPage()
	n := len(ts.all)
	if n == 0 || !tt.HasText("系统升级") {
		t.Fatalf("no built-in commands listed: %q", tt.Texts())
	}
	// edit the first built-in: the editor opens on it, and saving keeps the id
	var first = ts.all[0]
	ts.edit = newTplEdit(&first)
	ts.edit.name = "系统升级（我的）"
	a.saveTemplate(ts)
	if ts.edit != nil {
		t.Fatalf("not saved: %s", ts.edit.err)
	}
	settle(tt)
	if !tt.HasText("系统升级（我的）") || !tt.HasText("已修改") {
		t.Fatalf("edit not shown: %q", tt.Texts())
	}
	// delete it (two clicks: the second confirms), then restore
	if err := templates.Delete(t.Context(), a.Core.Store, first.ID); err != nil {
		t.Fatal(err)
	}
	ts.reload(a)
	settle(tt)
	if len(ts.all) != n-1 || !tt.HasText("恢复已删除的内置指令（1）") {
		t.Fatalf("deleted built-in still listed (%d of %d): %q", len(ts.all), n, tt.Texts())
	}
	if err := tt.Click("恢复已删除的内置指令（1）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(ts.all) != n {
		t.Fatalf("not restored: %d of %d", len(ts.all), n)
	}
}

// Editing a command in the form keeps what the form has no field for (root, timeout, needs, effects, choice and
// `when` of a parameter).
func TestEditingKeepsSpecFields(t *testing.T) {
	all, err := templates.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	var x templates.Template
	for _, tp := range all {
		if tp.ID == "xray" {
			x = tp
		}
	}
	e := newTplEdit(&x)
	e.name = "我的 Xray"
	got := e.template()
	if !got.Root || got.Timeout != x.Timeout || len(got.Needs) != len(x.Needs) || got.Effects == nil || !got.Result || got.Spec != 2 {
		t.Fatalf("meta lost: %+v", got)
	}
	var seen int
	for _, p := range got.Params {
		op, _ := x.Param(p.Name)
		if p.Type != op.Type || p.When != op.When || len(p.Options) != len(op.Options) || (p.Min == nil) != (op.Min == nil) {
			t.Errorf("param %s: %+v, was %+v", p.Name, p, op)
		}
		seen++
	}
	if seen != len(x.Params) {
		t.Errorf("params %d of %d", seen, len(x.Params))
	}
}
