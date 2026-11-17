package assistant

import (
	"regexp"
	"strings"

	"github.com/vpsmaster/shared"
)

var tagRx = regexp.MustCompile(`\{\{(#if [A-Za-z_]+|else|/if|[A-Za-z_]+)\}\}`)

// renderPrompt fills the template: {{name}}, {{#if name}}…{{else}}…{{/if}} (nestable). A variable is
// false when empty.
func renderPrompt(tpl string, vars map[string]string) string {
	type level struct{ parent, cond, inElse bool }
	var stack []level
	active := func() bool {
		if len(stack) == 0 {
			return true
		}
		l := stack[len(stack)-1]
		return l.parent && (l.cond != l.inElse)
	}
	var b strings.Builder
	pos := 0
	for _, m := range tagRx.FindAllStringSubmatchIndex(tpl, -1) {
		if active() {
			b.WriteString(tpl[pos:m[0]])
		}
		pos = m[1]
		tag := tpl[m[2]:m[3]]
		switch {
		case strings.HasPrefix(tag, "#if "):
			stack = append(stack, level{parent: active(), cond: vars[strings.TrimPrefix(tag, "#if ")] != ""})
		case tag == "else":
			if len(stack) > 0 {
				stack[len(stack)-1].inElse = true
			}
		case tag == "/if":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		default:
			if active() {
				b.WriteString(vars[tag])
			}
		}
	}
	if active() {
		b.WriteString(tpl[pos:])
	}
	out := b.String()
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(out) + "\n"
}

// systemPrompt renders shared/llm/system-prompt.md for a scope.
func systemPrompt(vars map[string]string) string {
	return renderPrompt(string(shared.Read("llm/system-prompt.md")), vars)
}
