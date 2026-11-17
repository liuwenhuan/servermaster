package docs

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The documents are shipped with the app: mygo copies resources/ next to the executable, so resources/docs holds the
// same files as this directory (which is what is built into the program). After editing one, copy it over:
//
//	cp -r docs/*.md docs/*.json docs/examples docs/plugin-examples resources/docs/
func TestPackagedDocsAreInSync(t *testing.T) {
	var files []string
	_ = fs.WalkDir(FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if len(files) < 6 {
		t.Fatalf("too few embedded documents: %v", files)
	}
	for _, f := range files {
		a, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join("..", "resources", "docs", f))
		if err != nil {
			t.Fatalf("%s is not in resources/docs (it ships with the app): %v", f, err)
		}
		if string(a) != string(b) {
			t.Errorf("resources/docs/%s differs from docs/%s: copy it over", f, f)
		}
	}
	// nothing extra in resources/docs either
	_ = filepath.WalkDir(filepath.Join("..", "resources", "docs"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(filepath.Join("..", "resources", "docs"), p)
		if _, e := FS.ReadFile(filepath.ToSlash(rel)); e != nil {
			t.Errorf("resources/docs/%s is not in docs/: remove it or add the source", rel)
		}
		return nil
	})
}

func TestPluginDocAccessors(t *testing.T) {
	if !strings.Contains(PluginSpec(), "api: 1") {
		t.Error("PluginSpec empty or wrong")
	}
	if !strings.Contains(PluginSchema(), "\"$schema\"") {
		t.Error("PluginSchema empty or wrong")
	}
	ex := PluginExamples()
	for _, want := range []string{"hello/plugin.yaml", "github/plugin.yaml", "hello-process/plugin.yaml"} {
		if ex[want] == "" {
			t.Errorf("PluginExamples lacks %s", want)
		}
	}
}
