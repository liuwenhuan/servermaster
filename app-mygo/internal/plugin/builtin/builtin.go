// Package builtin embeds the official plugins: one directory per plugin (<id>/plugin.yaml and its files). They are
// treated like any plugin package (same manifest, same checks) and are marked official.
package builtin

import (
	"embed"
	"io/fs"
	"sort"
)

// FS holds the plugin directories. The pattern matches this file too, so the package builds before the first plugin
// directory exists.
//
//go:embed *
var FS embed.FS

// IDs lists the ids of the embedded plugins (directories with a plugin.yaml).
func IDs() []string {
	ents, _ := fs.ReadDir(FS, ".")
	var out []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if _, err := fs.Stat(FS, e.Name()+"/plugin.yaml"); err == nil {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// Sub returns the files of one plugin as a file system rooted at its directory.
func Sub(id string) (fs.FS, error) { return fs.Sub(FS, id) }
