// Package docs embeds the command specification, so the app can hand it to the assistant (template.schema) and the
// tests can hold the examples in it to the linter.
package docs

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed commands-spec.md command-manifest.schema.json examples/*.yaml plugins-spec.md plugin-manifest.schema.json plugin-examples
var FS embed.FS

// PluginSpec is the text of plugins-spec.md (the plugin specification).
func PluginSpec() string { b, _ := FS.ReadFile("plugins-spec.md"); return string(b) }

// PluginSchema is the JSON Schema of plugin.yaml.
func PluginSchema() string { b, _ := FS.ReadFile("plugin-manifest.schema.json"); return string(b) }

// PluginExamples returns the example plugin packages as relative path -> content, for example
// "hello/plugin.yaml" or "hello-process/run.py".
func PluginExamples() map[string]string {
	out := map[string]string{}
	_ = fs.WalkDir(FS, "plugin-examples", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if b, e := FS.ReadFile(p); e == nil {
			out[strings.TrimPrefix(p, "plugin-examples/")] = string(b)
		}
		return nil
	})
	return out
}

// Spec is the text of commands-spec.md.
func Spec() string { b, _ := FS.ReadFile("commands-spec.md"); return string(b) }

// Schema is the JSON Schema of the manifest.
func Schema() string { b, _ := FS.ReadFile("command-manifest.schema.json"); return string(b) }

// Example returns an example manifest by file name ("disk-usage.yaml").
func Example(name string) string { b, _ := FS.ReadFile("examples/" + name); return string(b) }

// Examples lists the example file names.
func Examples() []string {
	ents, _ := FS.ReadDir("examples")
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// ShippedPath is where the documents are installed: a docs directory next to the executable (mygo copies
// resources/ there).
func ShippedPath(exe string) string { return filepath.Join(filepath.Dir(exe), "docs") }

// Extract writes the built-in documents into dir (for a copy that runs from source and has no shipped docs).
func Extract(dir string) error {
	return fs.WalkDir(FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dst := filepath.Join(dir, p)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := FS.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
}
