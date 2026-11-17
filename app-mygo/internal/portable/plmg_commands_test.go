package portable

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/templates"
)

func plmgCmd(id, name, script string) templates.Template {
	return templates.Template{ID: id, Name: name, Risk: "low", Scripts: map[string]string{"linux": script}}
}

// plmgFile exports a store holding the given user commands.
func plmgFile(t *testing.T, cmds ...templates.Template) []byte {
	t.Helper()
	ctx := context.Background()
	src := openMem(t)
	for _, c := range cmds {
		if err := templates.Save(ctx, src, c); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Export(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(cfg)
	return b
}

func TestPlmgCommandsPreviewMarksConflicts(t *testing.T) {
	ctx := context.Background()
	builtin, err := templates.Builtin()
	if err != nil || len(builtin) == 0 {
		t.Skip("no built-in commands")
	}
	data := plmgFile(t, plmgCmd("plmg-new", "新的", "echo new"), plmgCmd("plmg-same", "重名", "echo file"), plmgCmd(builtin[0].ID, "改过的内置", "echo edited"))
	dst := openMem(t)
	if err := templates.Save(ctx, dst, plmgCmd("plmg-same", "本机的", "echo local")); err != nil {
		t.Fatal(err)
	}
	pv, err := PreviewFile(ctx, dst, data, "", PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]CommandItem{}
	for _, c := range pv.Commands {
		got[c.ID] = c
	}
	if len(got) != 3 || got["plmg-new"].Exists || !got["plmg-same"].Exists || !got[builtin[0].ID].BuiltinID {
		t.Fatalf("%+v", pv.Commands)
	}
}

func TestPlmgCommandSelectionAndConflicts(t *testing.T) {
	ctx := context.Background()
	builtin, err := templates.Builtin()
	if err != nil || len(builtin) == 0 {
		t.Skip("no built-in commands")
	}
	bid := builtin[0].ID
	data := plmgFile(t, plmgCmd("plmg-new", "新的", "echo new"), plmgCmd("plmg-same", "重名", "echo file"), plmgCmd("plmg-skip", "不要", "echo skip"), plmgCmd(bid, "改过的内置", "echo edited"))
	run := func(sel *Selection) (Report, map[string]templates.Template) {
		dst := openMem(t)
		if err := templates.Save(ctx, dst, plmgCmd("plmg-same", "本机的", "echo local")); err != nil {
			t.Fatal(err)
		}
		rep, err := ImportSelected(ctx, dst, data, "", ImportOptions{}, sel)
		if err != nil {
			t.Fatal(err)
		}
		us, _ := templates.User(ctx, dst)
		m := map[string]templates.Template{}
		for _, u := range us {
			m[u.ID] = u
		}
		return rep, m
	}
	cmd := func(id string, c CommandChoice) *Selection {
		return &Selection{Commands: map[string]CommandChoice{id: c}}
	}

	// only chosen ones
	rep, us := run(cmd("plmg-new", CommandChoice{Import: true}))
	if _, ok := us["plmg-new"]; !ok || len(us) != 2 || len(rep.CommandsSkipped) != 3 {
		t.Fatalf("chosen only: %v %+v", us, rep)
	}
	if us["plmg-same"].Scripts["linux"] != "echo local" {
		t.Fatal("an unchosen command changed the local one")
	}
	// conflict: default is skip
	_, us = run(cmd("plmg-same", CommandChoice{Import: true}))
	if us["plmg-same"].Scripts["linux"] != "echo local" {
		t.Fatal("a conflict was resolved without a choice")
	}
	// overwrite
	_, us = run(cmd("plmg-same", CommandChoice{Import: true, OnConflict: "overwrite"}))
	if us["plmg-same"].Scripts["linux"] != "echo file" {
		t.Fatal("overwrite did not overwrite")
	}
	// rename keeps both
	rep, us = run(cmd("plmg-same", CommandChoice{Import: true, OnConflict: "rename"}))
	if rep.CommandsRenamed["plmg-same"] != "plmg-same-2" || us["plmg-same"].Scripts["linux"] != "echo local" || us["plmg-same-2"].Scripts["linux"] != "echo file" {
		t.Fatalf("rename: %v %+v", us, rep)
	}
	// a built-in command is never overwritten, whatever the choice
	for _, oc := range []string{"", "skip", "overwrite"} {
		rep, us = run(cmd(bid, CommandChoice{Import: true, OnConflict: oc}))
		if _, ok := us[bid]; ok || len(rep.TemplatesSaved) != 0 || len(rep.Warnings) == 0 {
			t.Fatalf("builtin with %q: %v %+v", oc, us, rep)
		}
	}
	rep, us = run(cmd(bid, CommandChoice{Import: true, OnConflict: "rename"}))
	if rep.CommandsRenamed[bid] != bid+"-2" || us[bid+"-2"].Scripts["linux"] != "echo edited" {
		t.Fatalf("builtin renamed: %v %+v", us, rep)
	}
	// the old behaviour without a selection: everything is imported
	rep, us = run(nil)
	if len(rep.TemplatesSaved) != 4 || us["plmg-same"].Scripts["linux"] != "echo file" {
		t.Fatalf("legacy: %+v", rep)
	}
}
