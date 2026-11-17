package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/docs"
)

// plmgDir writes the files of a docs example into a temporary plugin directory.
func plmgDir(t *testing.T, example string) string {
	t.Helper()
	dir := t.TempDir()
	n := 0
	for p, c := range docs.PluginExamples() {
		rest, ok := strings.CutPrefix(p, example+"/")
		if !ok {
			continue
		}
		dst := filepath.Join(dir, filepath.FromSlash(rest))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n == 0 {
		t.Skip("example " + example + " is not in the docs")
	}
	return dir
}

func TestPlmgPluginLintTestPack(t *testing.T) {
	dir := plmgDir(t, "hello")
	e, out, _ := env(t, "")
	if code := Run(context.Background(), []string{"plugin", "lint", dir}, e); code != 0 {
		t.Fatalf("lint exit %d: %s", code, out)
	}
	if !strings.Contains(out.String(), "no errors") {
		t.Fatalf("lint output: %s", out)
	}
	e, out, _ = env(t, "")
	if code := Run(context.Background(), []string{"plugin", "test", dir}, e); code != 0 || !strings.Contains(out.String(), "pass") {
		t.Fatalf("test exit %d: %s", code, out)
	}
	zip := filepath.Join(t.TempDir(), "hello.zip")
	e, out, _ = env(t, "")
	if code := Run(context.Background(), []string{"plugin", "pack", dir, "-o", zip}, e); code != 0 {
		t.Fatalf("pack exit %d: %s", code, out)
	}
	if fi, err := os.Stat(zip); err != nil || fi.Size() == 0 || !strings.Contains(out.String(), "SHA-256") {
		t.Fatalf("pack: %v %s", err, out)
	}
	// the package lints too
	e, out, _ = env(t, "")
	if code := Run(context.Background(), []string{"plugin", "lint", zip}, e); code != 0 {
		t.Fatalf("lint package exit %d: %s", code, out)
	}
}

func TestPlmgPluginLintFailsOnErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("api: 1\nid: broken\nname: B\nversion: 1.0.0\nactions: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e, out, _ := env(t, "")
	if code := Run(context.Background(), []string{"plugin", "lint", dir, "--json"}, e); code == 0 {
		t.Fatalf("a manifest without actions passed lint: %s", out)
	}
	if !strings.Contains(out.String(), `"ok": false`) {
		t.Fatalf("json: %s", out)
	}
	e, _, errb := env(t, "")
	if code := Run(context.Background(), []string{"plugin"}, e); code != 2 || !strings.Contains(errb.String(), "usage") {
		t.Fatalf("no subcommand: %d %s", code, errb)
	}
}
