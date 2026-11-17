package templates

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEmbedDirectives(t *testing.T) {
	fsys := fstest.MapFS{
		"scripts/a.sh":     {Data: []byte("echo a\necho {{param}}\n\n")},
		"scripts/outer.sh": {Data: []byte("echo outer\n{{@embed scripts/a.sh}}\necho end\n")},
		"scripts/l1.sh":    {Data: []byte("{{@embed scripts/l2.sh}}")},
		"scripts/l2.sh":    {Data: []byte("{{@embed scripts/l3.sh}}")},
		"scripts/l3.sh":    {Data: []byte("{{@embed scripts/l4.sh}}")},
		"scripts/l4.sh":    {Data: []byte("deep")},
		"scripts/loop.sh":  {Data: []byte("{{@embed scripts/loop.sh}}")},
		"scripts/crlf.sh":  {Data: []byte("one\r\ntwo\r\n")},
		"scripts/big.ps1":  {Data: []byte(strings.Repeat("Write-Host 'hello'\n", 200))},
	}
	exp := func(s string) (string, error) { return expandFrom(fsys, s, 0) }

	got, err := exp("before\n{{@embed scripts/a.sh}}\nafter")
	if err != nil || got != "before\necho a\necho {{param}}\nafter" {
		t.Errorf("plain embed: %q %v", got, err)
	}
	// nested, an inline use, several uses, CRLF files
	got, err = exp("x\n{{@embed scripts/outer.sh}}\ny {{@embed scripts/crlf.sh}} z")
	if err != nil || got != "x\necho outer\necho a\necho {{param}}\necho end\ny one\ntwo z" {
		t.Errorf("nested: %q %v", got, err)
	}
	// depth: three levels of files below the template are fine, four are not
	if got, err = exp("{{@embed scripts/l2.sh}}"); err != nil || got != "deep" {
		t.Errorf("3 levels: %q %v", got, err)
	}
	if _, err = exp("{{@embed scripts/l1.sh}}"); err == nil || !strings.Contains(err.Error(), "deeper") {
		t.Errorf("4 levels: %v", err)
	}
	if _, err = exp("{{@embed scripts/loop.sh}}"); err == nil {
		t.Errorf("a file that embeds itself")
	}
	// gzip + base64, one line, round trips
	got, err = exp("B='{{@gzb64 scripts/big.ps1}}'")
	if err != nil || !strings.HasPrefix(got, "B='") || strings.ContainsAny(got, "\n{}") {
		t.Fatalf("gzb64: %q %v", got, err)
	}
	raw, err := base64.StdEncoding.DecodeString(got[3 : len(got)-1])
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	back, _ := io.ReadAll(zr)
	if string(back) != strings.Repeat("Write-Host 'hello'\n", 200) {
		t.Errorf("gzb64 does not round trip: %d bytes", len(back))
	}
	if len(got) > 400 {
		t.Errorf("not compressed: %d characters for 3800 bytes", len(got))
	}
	again, _ := exp("B='{{@gzb64 scripts/big.ps1}}'")
	if again != got {
		t.Errorf("gzb64 output is not reproducible")
	}
	// errors: missing file, escaping paths, misspelled directive
	for _, bad := range []string{
		"{{@embed scripts/missing.sh}}",
		"{{@embed ../secret}}",
		"{{@embed /etc/passwd}}",
		"{{@embed scripts/../scripts/a.sh}}",
		"{{@include scripts/a.sh}}",
		"{{@embed}}",
	} {
		if _, err := exp(bad); err == nil {
			t.Errorf("%q should be an error", bad)
		}
	}
	// a script without directives is returned untouched
	if got, err := exp("echo {{x}}"); err != nil || got != "echo {{x}}" {
		t.Errorf("untouched: %q %v", got, err)
	}
}

// The embedded files of the shared assets exist: every directive of the built-in templates expands.
func TestBuiltinDirectivesExpand(t *testing.T) {
	all, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tpl := range all {
		for k, s := range tpl.Scripts {
			if strings.Contains(s, "{{@") {
				t.Errorf("%s/%s: directive left in the script", tpl.ID, k)
			}
		}
		if tpl.ID == "agent-install" {
			n++
			lin := tpl.Scripts["linux"]
			if !strings.Contains(lin, "ServerMaster host agent · collector") || !strings.Contains(lin, "VPSM_EOF") || strings.Count(lin, "\nVPSM_EOF\n") != 2 {
				t.Errorf("agent-install: scripts not pasted into the heredocs")
			}
			if !strings.Contains(tpl.Scripts["windows"], "$B64_AGENT") {
				t.Errorf("agent-install: windows script not expanded")
			}
		}
	}
	if n != 1 {
		t.Errorf("agent-install templates: %d", n)
	}
}
