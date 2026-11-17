package templates

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"sync"

	"github.com/vpsmaster/shared"
)

// Built-in templates may pull in files of the shared assets, so that a big script (the host agent) lives in its own
// file, is tested as a file, and still ships inside one command:
//
//	{{@embed scripts/linux/agent.sh}}   the file as it is
//	{{@gzb64 scripts/windows/agent.ps1}} the file gzip-compressed and base64-encoded (one line)
//
// The directive may stand on a line of its own or inside a line (`$B = '{{@gzb64 path}}'`), and the path is
// relative to shared/. Embedded text is expanded again, up to MaxEmbedDepth levels. Directives are expanded when the
// built-in templates are loaded, before any parameter is rendered: `{{param}}` placeholders inside an embedded
// file are rendered like the rest of the script, so a file that is meant to be copied verbatim (a script the host
// will run, like agent.sh) must not contain `{{` at all (a test checks that for the agent scripts); the gzb64 form
// is never rendered. Only built-in templates have directives: a user's template cannot read files of the program.

// MaxEmbedDepth is how deep {{@embed}} may nest.
const MaxEmbedDepth = 3

var directiveRx = regexp.MustCompile(`\{\{@(embed|gzb64)[ \t]+([^\s{}]+)[ \t]*\}\}`)

// ExpandDirectives replaces the {{@embed …}} and {{@gzb64 …}} lines of a built-in script with the files they name.
func ExpandDirectives(script string) (string, error) {
	return expandFrom(shared.FS, script, 0)
}

func expandFrom(fsys fs.FS, script string, depth int) (string, error) {
	if !strings.Contains(script, "{{@") {
		return script, nil
	}
	// A misspelled directive is an error too, never left in the script.
	if n := strings.Count(script, "{{@"); n != len(directiveRx.FindAllStringIndex(script, -1)) {
		return "", fmt.Errorf("a {{@…}} directive must be {{@embed path}} or {{@gzb64 path}}")
	}
	if depth >= MaxEmbedDepth {
		return "", fmt.Errorf("{{@embed}} nested deeper than %d levels", MaxEmbedDepth)
	}
	var err error
	out := directiveRx.ReplaceAllStringFunc(script, func(m string) string {
		if err != nil {
			return m
		}
		g := directiveRx.FindStringSubmatch(m)
		kind, p := g[1], g[2]
		if clean := path.Clean(p); clean != p || strings.HasPrefix(p, "/") || p == ".." || strings.HasPrefix(p, "../") {
			err = fmt.Errorf("{{@%s %s}}: the path must be relative to shared/ and clean", kind, p)
			return m
		}
		data, rerr := fs.ReadFile(fsys, p)
		if rerr != nil {
			err = fmt.Errorf("{{@%s %s}}: %w", kind, p, rerr)
			return m
		}
		text := strings.TrimRight(string(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))), "\n")
		if kind == "gzb64" {
			var buf bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
			zw.Write([]byte(text + "\n"))
			zw.Close()
			return base64.StdEncoding.EncodeToString(buf.Bytes())
		}
		text, err = expandFrom(fsys, text, depth+1)
		return text
	})
	return out, err
}

// expandBuiltin expands the directives in every script of a built-in template.
func expandBuiltin(t *Template) error {
	for k, s := range t.Scripts {
		if !strings.Contains(s, "{{@") {
			continue
		}
		expandedMu.Lock()
		out, ok := expandedCache[s]
		expandedMu.Unlock()
		if !ok {
			var err error
			if out, err = ExpandDirectives(s); err != nil {
				return fmt.Errorf("builtin template %s, script %s: %w", t.ID, k, err)
			}
			expandedMu.Lock()
			expandedCache[s] = out
			expandedMu.Unlock()
		}
		t.Scripts[k] = out
	}
	return nil
}

// Builtin is called often and the shared files never change while the program runs: expand each script once.
var (
	expandedMu    sync.Mutex
	expandedCache = map[string]string{}
)
