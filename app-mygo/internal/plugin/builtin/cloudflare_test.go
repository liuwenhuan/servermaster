package builtin_test

import (
	"io/fs"
	"testing"

	"github.com/vpsmaster/app-mygo/docs"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/builtin"
)

// check holds a plugin to the linter (errors and warnings) and runs its fixtures.
func check(t *testing.T, fsys fs.FS) {
	t.Helper()
	for _, f := range plugin.Lint(fsys, plugin.LintOptions{}) {
		if f.Severity == plugin.SevError || f.Severity == plugin.SevWarn {
			t.Errorf("%s", f)
		}
	}
	res, err := plugin.RunTests(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) == 0 {
		t.Error("no test cases ran")
	}
	for _, r := range res {
		if !r.Pass {
			t.Errorf("%s / %s: %v", r.File, r.Case, r.Failures)
		}
	}
}

// The official Cloudflare plugin is linted and its fixtures run.
func TestCloudflarePlugin(t *testing.T) {
	sub, err := builtin.Sub("cloudflare")
	if err != nil {
		t.Fatal(err)
	}
	check(t, sub)
}

// The example plugins of the specification (docs/plugin-examples) are held to the same checks.
func TestSpecExamples(t *testing.T) {
	ents, err := fs.ReadDir(docs.FS, "plugin-examples")
	if err != nil || len(ents) == 0 {
		t.Fatalf("no plugin examples: %v", err)
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		t.Run(e.Name(), func(t *testing.T) {
			sub, err := fs.Sub(docs.FS, "plugin-examples/"+e.Name())
			if err != nil {
				t.Fatal(err)
			}
			check(t, sub)
		})
	}
}
