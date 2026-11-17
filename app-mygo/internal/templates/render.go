package templates

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/remote"
)

var (
	ifRx  = regexp.MustCompile(`(?s)\{\{#if ([^}]+)\}\}(.*?)(?:\{\{else\}\}(.*?))?\{\{/if\}\}`)
	varRx = regexp.MustCompile(`\{\{([^#/}][^}]*)\}\}`)
)

// Reserved are names a script may write as {{host}} and {{name}} without declaring them: Render leaves them in the
// text, so that a script can put them into its result (a share link needs the address of the server it ran on,
// which only the app knows). A declared parameter of that name wins.
var Reserved = []string{"host", "name"}

// IsReserved says whether a name is one of Reserved.
func IsReserved(name string) bool {
	for _, r := range Reserved {
		if r == name {
			return true
		}
	}
	return false
}

// Refs lists the parameter names a script refers to: vars from {{name}}, conds from {{#if name}}.
func Refs(script string) (vars, conds []string) {
	for _, m := range ifRx.FindAllStringSubmatch(script, -1) {
		conds = append(conds, strings.TrimSpace(m[1]))
	}
	rest := ifRx.ReplaceAllString(script, "")
	for _, m := range varRx.FindAllStringSubmatch(rest, -1) {
		vars = append(vars, strings.TrimSpace(m[1]))
	}
	// names used inside the branches of an {{#if}} are references too
	for _, m := range ifRx.FindAllStringSubmatch(script, -1) {
		for _, b := range m[2:] {
			for _, v := range varRx.FindAllStringSubmatch(b, -1) {
				vars = append(vars, strings.TrimSpace(v[1]))
			}
		}
	}
	return vars, conds
}

// Effective is the value of every parameter that has one: what was given (a blank string counts as not given),
// else the default. It does not look at `when`.
func (t Template) Effective(values map[string]any) map[string]any {
	eff := map[string]any{}
	for _, p := range t.Params {
		if v, ok := values[p.Name]; ok && v != nil && !empty(v) {
			eff[p.Name] = v
		} else if p.Default != nil {
			eff[p.Name] = p.Default
		}
	}
	return eff
}

// Visible says whether a parameter is shown for the values chosen so far. A parameter without `when` (or with one
// that does not parse: the linter reports that) is always shown.
func (t Template) Visible(p Param, values map[string]any) bool {
	return t.visibleIn(p, t.Effective(values))
}

func (t Template) visibleIn(p Param, eff map[string]any) bool {
	if strings.TrimSpace(p.When) == "" {
		return true
	}
	w, err := ParseWhen(p.When)
	if err != nil {
		return true
	}
	return w.Eval(eff)
}

func zero(p Param) any {
	if p.Type == TBool {
		return false
	}
	return ""
}

// Resolve turns the values a user gave into the values a script is rendered with: defaults fill the gaps,
// hidden parameters (`when`) take their default, and with check the values are checked against the manifest
// (required, type, options, pattern, min and max).
func (t Template) Resolve(values map[string]any, check bool) (map[string]any, error) {
	eff := t.Effective(values)
	out := map[string]any{}
	for _, p := range t.Params {
		if !t.visibleIn(p, eff) {
			if p.Default != nil {
				out[p.Name] = p.Default
			} else {
				out[p.Name] = zero(p)
			}
			continue
		}
		v, ok := eff[p.Name]
		if !ok {
			if p.Required && check {
				return nil, fmt.Errorf(i18n.Tr("参数「%s」不能为空"), p.Name)
			}
			out[p.Name] = zero(p)
			continue
		}
		if check {
			var err error
			if v, err = checkValue(p, v); err != nil {
				return nil, err
			}
		}
		out[p.Name] = v
	}
	return out, nil
}

func checkValue(p Param, v any) (any, error) {
	switch p.Type {
	case TBool:
		switch x := v.(type) {
		case bool:
			return x, nil
		case string:
			if b, ok := parseBoolWord(x); ok {
				return b, nil
			}
		}
		return nil, fmt.Errorf(i18n.Tr("参数「%s」必须是 true 或 false"), p.Name)
	case TInt:
		var n float64
		switch x := v.(type) {
		case int:
			n = float64(x)
		case float64:
			n = x
		case string:
			i, err := strconv.Atoi(strings.TrimSpace(x))
			if err != nil {
				return nil, fmt.Errorf(i18n.Tr("参数「%s」必须是整数"), p.Name)
			}
			n, v = float64(i), i
		default:
			return nil, fmt.Errorf(i18n.Tr("参数「%s」必须是整数"), p.Name)
		}
		if n != float64(int64(n)) {
			return nil, fmt.Errorf(i18n.Tr("参数「%s」必须是整数"), p.Name)
		}
		if p.Min != nil && n < *p.Min {
			return nil, fmt.Errorf(i18n.Tr("参数「%s」不能小于 %v"), p.Name, *p.Min)
		}
		if p.Max != nil && n > *p.Max {
			return nil, fmt.Errorf(i18n.Tr("参数「%s」不能大于 %v"), p.Name, *p.Max)
		}
		return v, nil
	case TChoice:
		s := strings.TrimSpace(fmt.Sprint(v))
		if len(p.Options) > 0 {
			for _, o := range p.Options {
				if o == s {
					return s, nil
				}
			}
			return nil, fmt.Errorf(i18n.Tr("参数「%s」必须是其中之一：%s"), p.Name, strings.Join(p.Options, " / "))
		}
		return s, nil
	case TString, TSecret, "":
		s := fmt.Sprint(v)
		if p.Pattern != "" {
			if rx, err := regexp.Compile("^(?:" + p.Pattern + ")$"); err == nil && !rx.MatchString(s) {
				return nil, fmt.Errorf(i18n.Tr("参数「%s」的格式不对（要求 %s）"), p.Name, p.Pattern)
			}
		}
		n := float64(utf8.RuneCountInString(s))
		if p.Min != nil && n < *p.Min {
			return nil, fmt.Errorf(i18n.Tr("参数「%s」长度不能小于 %v"), p.Name, *p.Min)
		}
		if p.Max != nil && n > *p.Max {
			return nil, fmt.Errorf(i18n.Tr("参数「%s」长度不能大于 %v"), p.Name, *p.Max)
		}
	}
	return v, nil
}

// SampleValues are values that satisfy the manifest where that can be known: defaults, else a bool off, an int at
// its lower bound (or 1), the first option of a choice, a sample word. The linter and the risk check render with them.
func (t Template) SampleValues() map[string]any {
	vals := map[string]any{}
	for _, p := range t.Params {
		switch {
		case p.Default != nil:
			vals[p.Name] = p.Default
		case p.Type == TBool:
			vals[p.Name] = false
		case p.Type == TInt:
			n := 1
			if p.Min != nil {
				n = int(*p.Min)
			}
			vals[p.Name] = n
		case p.Type == TChoice && len(p.Options) > 0:
			vals[p.Name] = p.Options[0]
		default:
			vals[p.Name] = "x"
		}
	}
	return vals
}

// Render fills a script with values. Values are quoted for the target shell; a required parameter
// without a value, or a value that breaks the manifest (type, options, pattern, range), is an error. Unknown
// {{names}} are an error, so typos never reach a server.
func (t Template) Render(script string, values map[string]any, windows bool) (string, error) {
	vals, err := t.Resolve(values, true)
	if err != nil {
		return "", err
	}
	return t.substitute(script, vals, windows)
}

// RenderRaw is Render without checking the values: for the linter and the risk check, which render with samples.
func (t Template) RenderRaw(script string, values map[string]any, windows bool) (string, error) {
	vals, _ := t.Resolve(values, false)
	return t.substitute(script, vals, windows)
}

func (t Template) substitute(script string, vals map[string]any, windows bool) (string, error) {
	types := map[string]string{}
	for _, p := range t.Params {
		types[p.Name] = p.Type
	}
	out := ifRx.ReplaceAllStringFunc(script, func(m string) string {
		g := ifRx.FindStringSubmatch(m)
		if truthy(vals[strings.TrimSpace(g[1])]) {
			return g[2]
		}
		return g[3]
	})
	var err error
	out = varRx.ReplaceAllStringFunc(out, func(m string) string {
		name := strings.TrimSpace(m[2 : len(m)-2])
		v, ok := vals[name]
		if !ok && IsReserved(name) {
			return m // for the app to fill into the result: see Reserved
		}
		if !ok {
			if err == nil {
				err = fmt.Errorf("unknown parameter %q in template %s", name, t.ID)
			}
			return m
		}
		if types[name] == TSecret {
			return quoteWord(fmt.Sprint(v), windows)
		}
		return quote(v, windows)
	})
	return out, err
}

func empty(v any) bool { s, ok := v.(string); return ok && strings.TrimSpace(s) == "" }

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		b, _ := strconv.ParseBool(x)
		return b
	case int:
		return x != 0
	}
	return false
}

var psQuoteEsc = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")

func quoteWord(w string, windows bool) string {
	if windows {
		// PowerShell treats the typographic single quotes (U+2018..U+201B) like ' : a doubled one stays inside the string.
		return "'" + psQuoteEsc.Replace(w) + "'"
	}
	return remote.Quote(w)
}

// quote renders a value for the shell. Strings with spaces are split into words first, so
// "htop fail2ban" becomes two package arguments, each quoted on its own. (A secret is one word: see substitute.)
func quote(v any, windows bool) string {
	switch x := v.(type) {
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	words := strings.Fields(fmt.Sprint(v))
	for i, w := range words {
		words[i] = quoteWord(w, windows)
	}
	return strings.Join(words, " ")
}
