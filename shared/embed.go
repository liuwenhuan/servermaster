// Package shared embeds the assets both ServerMaster clients share: remote scripts, rules, templates,
// LLM tool definitions, design tokens, the SQLite schema and the shared test vectors.
package shared

import "embed"

// FS holds every shared asset, addressed by its path relative to this directory,
// for example "scripts/linux/collect.sh" or "rules/redact.yaml".
//
//go:embed scripts rules templates llm design schema.sql
var FS embed.FS

// TestData holds the shared test vectors (testdata/...). Only tests should use it.
//
//go:embed testdata
var TestData embed.FS

// Read returns the content of a shared asset and panics if it is missing; the set is fixed at build time.
func Read(path string) []byte {
	b, err := FS.ReadFile(path)
	if err != nil {
		panic("shared asset missing: " + path)
	}
	return b
}
