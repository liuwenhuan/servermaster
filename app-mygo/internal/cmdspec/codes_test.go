package cmdspec

import (
	"os"
	"regexp"
	"testing"
)

func lintSource(t *testing.T) string {
	b, err := os.ReadFile("lint.go")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var codeRx = regexp.MustCompile(`l\.add\((?:Error|Warning|Info), "([a-z-]+)"`)

func lintCodes(src string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range codeRx.FindAllStringSubmatch(src, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}
