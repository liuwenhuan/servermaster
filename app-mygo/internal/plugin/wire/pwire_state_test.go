package wire

import (
	"context"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/portable"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// "Installed, not enabled yet" is state of the manager: it survives a restart and ends when the plugin is enabled.
func TestPwirePendingSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	a := pwireNew(t)
	pwireInstallDemo(t, a, "pend")
	pending := func(r *pwireRig) bool {
		for _, s := range r.M.List(ctx) {
			if s.ID == "pend" {
				return s.Pending
			}
		}
		t.Fatal("not listed")
		return false
	}
	if !pending(a) {
		t.Fatal("a fresh install is not pending")
	}
	b := pwireNewIn(t, a.Dir, a.CF) // the same folders and database: the app started again
	if !pending(b) {
		t.Fatal("pending lost at restart")
	}
	pwireConfigureDemo(t, b, "pend", "x")
	if err := b.M.Enable(ctx, "pend", false); err != nil {
		t.Fatal(err)
	}
	if pending(b) {
		t.Fatal("still pending after enabling")
	}
	if err := b.M.Disable(ctx, "pend"); err != nil {
		t.Fatal(err)
	}
	if pending(b) {
		t.Fatal("a plugin that was on and is off again is not 'new'")
	}
}

// Leaving custom commands out of an export works; the default keeps them.
func TestPwireExportWithoutCommands(t *testing.T) {
	ctx := context.Background()
	a := pwireNew(t)
	if err := templates.Save(ctx, a.St, templates.Template{ID: "pwire-cmd", Name: "c", Risk: "low", Scripts: map[string]string{"linux": "echo hi"}}); err != nil {
		t.Fatal(err)
	}
	with, _ := portable.ExportWith(ctx, a.St, portable.ExportOptions{Plugins: a.M})
	without, _ := portable.ExportWith(ctx, a.St, portable.ExportOptions{Plugins: a.M, SkipCommands: true})
	if len(with.Templates) != 1 || len(without.Templates) != 0 {
		t.Fatalf("templates: %d / %d", len(with.Templates), len(without.Templates))
	}
	sealed, _, err := portable.ExportSecureWith(ctx, a.St, a.Sec, "pw-long-enough-1", portable.ExportOptions{SkipCommands: true})
	if err != nil {
		t.Fatal(err)
	}
	pv, err := portable.PreviewFile(ctx, a.St, sealed, "pw-long-enough-1", portable.PreviewOptions{})
	if err != nil || len(pv.Commands) != 0 {
		t.Fatalf("%v %+v", err, pv.Commands)
	}
	_ = strings.Contains
}
