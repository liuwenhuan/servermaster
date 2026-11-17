package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Templates: literal text with {{ref|filter|filter:arg}} holes. There are no expressions, loops or functions.
//
//	{{params.x}} {{steps.id.path}} {{settings.x}} {{secret.x}} {{account}}
//	filters: urlencode json lower upper default:"v"

// Ref is what a hole refers to.
type Ref struct {
	Root string   // params, steps, settings, secret, account
	Path []string // params.x -> [x]; steps.id.result.0 -> [id result 0]
}

func (r Ref) String() string {
	if r.Root == "account" || r.Root == "now" || r.Root == "today" {
		return r.Root
	}
	return r.Root + "." + strings.Join(r.Path, ".")
}

type filter struct {
	name string
	arg  string
	has  bool
	// add_days / add_hours: a constant (n), or a reference to a parameter or setting (ref, with neg for a leading
	// minus), with an optional default after ??
	n   int
	ref *Ref
	neg bool
	def *int
}

type expr struct {
	ref     Ref
	filters []filter
}

type tpart struct {
	lit string
	ex  *expr
}

// Template is a parsed template string.
type Template struct {
	src   string
	parts []tpart
}

// ErrMissing is wrapped by the error of a hole whose value is not there (an optional parameter that was not given, a
// setting that is not set, a step without value).
var ErrMissing = errors.New("value missing")

// MissingError says which reference had no value.
type MissingError struct{ Ref Ref }

func (e *MissingError) Error() string { return "no value for " + e.Ref.String() }
func (e *MissingError) Unwrap() error { return ErrMissing }

var knownFilters = map[string]bool{"urlencode": true, "json": true, "lower": true, "upper": true, "default": true, "add_days": true, "add_hours": true, "epoch_ms": true, "unix_ms": true}

// ParseTemplate parses a template string.
func ParseTemplate(s string) (*Template, error) {
	t := &Template{src: s}
	rest := s
	for {
		i := strings.Index(rest, "{{")
		if i < 0 {
			if rest != "" {
				t.parts = append(t.parts, tpart{lit: rest})
			}
			return t, nil
		}
		if i > 0 {
			t.parts = append(t.parts, tpart{lit: rest[:i]})
		}
		rest = rest[i+2:]
		j := strings.Index(rest, "}}")
		if j < 0 {
			return nil, fmt.Errorf("%q: {{ is not closed", s)
		}
		ex, err := parseExpr(rest[:j])
		if err != nil {
			return nil, fmt.Errorf("%q: %v", s, err)
		}
		t.parts = append(t.parts, tpart{ex: ex})
		rest = rest[j+2:]
	}
}

// Refs lists the references of the template (including the ones in add_days / add_hours arguments).
func (t *Template) Refs() []Ref {
	var out []Ref
	for _, p := range t.parts {
		if p.ex != nil {
			out = append(out, p.ex.ref)
			for _, f := range p.ex.filters {
				if f.ref != nil {
					out = append(out, *f.ref)
				}
			}
		}
	}
	return out
}

// Filters lists the names of the filters used.
func (t *Template) Filters() []string {
	var out []string
	for _, p := range t.parts {
		if p.ex != nil {
			for _, f := range p.ex.filters {
				out = append(out, f.name)
			}
		}
	}
	return out
}

// HasHoles says whether the template has any {{ }}.
func (t *Template) HasHoles() bool {
	for _, p := range t.parts {
		if p.ex != nil {
			return true
		}
	}
	return false
}

// single returns the expression when the whole template is exactly one hole.
func (t *Template) single() *expr {
	if len(t.parts) == 1 && t.parts[0].ex != nil {
		return t.parts[0].ex
	}
	return nil
}

func parseExpr(s string) (*expr, error) {
	segs := splitFilters(s)
	head := strings.TrimSpace(segs[0])
	ref, err := parseRef(head)
	if err != nil {
		return nil, err
	}
	ex := &expr{ref: ref}
	for _, f := range segs[1:] {
		f = strings.TrimSpace(f)
		name, arg, has := f, "", false
		if k := strings.Index(f, "("); k > 0 && strings.HasSuffix(f, ")") {
			name, arg, has = strings.TrimSpace(f[:k]), strings.TrimSpace(f[k+1:len(f)-1]), true
		} else if k := strings.Index(f, ":"); k >= 0 {
			name, arg, has = strings.TrimSpace(f[:k]), strings.TrimSpace(f[k+1:]), true
			if len(arg) >= 2 && (arg[0] == '"' && arg[len(arg)-1] == '"' || arg[0] == '\'' && arg[len(arg)-1] == '\'') {
				arg = arg[1 : len(arg)-1]
			}
		}
		if !knownFilters[name] {
			return nil, fmt.Errorf("unknown filter %q", name)
		}
		if name == "add_days" || name == "add_hours" {
			fl, err := parseShift(name, arg, has)
			if err != nil {
				return nil, err
			}
			ex.filters = append(ex.filters, fl)
			continue
		} else if (name == "default") != has {
			if name == "default" {
				return nil, errors.New("default needs a value: default:\"x\"")
			}
			return nil, fmt.Errorf("filter %s takes no argument", name)
		}
		ex.filters = append(ex.filters, filter{name: name, arg: arg, has: has})
	}
	return ex, nil
}

// splitFilters splits on | outside quotes.
func splitFilters(s string) []string {
	var out []string
	var q byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case q != 0:
			if c == q {
				q = 0
			}
		case c == '"' || c == '\'':
			q = c
		case c == '|':
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func segOK(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func parseRef(s string) (Ref, error) {
	if s == "account" || s == "now" || s == "today" {
		return Ref{Root: s}, nil
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return Ref{}, fmt.Errorf("%q is not a reference (params.x, steps.id.path, settings.x, secret.x, account)", s)
	}
	switch parts[0] {
	case "params", "steps", "settings", "secret":
	default:
		return Ref{}, fmt.Errorf("unknown root %q in {{%s}}", parts[0], s)
	}
	for _, p := range parts[1:] {
		if !segOK(p) {
			return Ref{}, fmt.Errorf("bad path segment %q in {{%s}}", p, s)
		}
	}
	if parts[0] != "steps" && len(parts) != 2 {
		return Ref{}, fmt.Errorf("{{%s}}: %s has no sub-paths", s, parts[0])
	}
	return Ref{Root: parts[0], Path: parts[1:]}, nil
}

// ---- rendering

// Scope is what a template is rendered against.
type Scope struct {
	Params   map[string]any
	Steps    map[string]any
	Settings map[string]any
	Secrets  map[string]string // only set for the auth rules
	Account  string
	Now      func() time.Time // the clock for {{now}} and {{today}}; nil = time.Now
	// Lenient renders a missing value as an empty string instead of failing (the text shown for approval).
	Lenient bool
}

type renderKind int

const (
	kindPlain renderKind = iota // free text
	kindURL                     // values are escaped so they cannot change the structure of the URL
)

// Render renders the template to a string.
func (t *Template) Render(sc *Scope) (string, error) { return t.render(sc, kindPlain) }

// RenderURL renders a URL: every inserted value is percent-escaped.
func (t *Template) RenderURL(sc *Scope) (string, error) { return t.render(sc, kindURL) }

func (t *Template) render(sc *Scope, kind renderKind) (string, error) {
	var b strings.Builder
	for _, p := range t.parts {
		if p.ex == nil {
			b.WriteString(p.lit)
			continue
		}
		v, err := p.ex.eval(sc)
		if err != nil {
			if sc.Lenient && errors.Is(err, ErrMissing) {
				continue
			}
			return "", err
		}
		s, err := p.ex.text(v, kind)
		if err != nil {
			return "", err
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

// RenderValue renders a template that goes into a JSON body or a query: a template that is exactly one hole keeps
// the type of the value (a number stays a number); a missing value comes back as ErrMissing, so that the caller can
// leave the field out. Other templates are rendered as text.
func (t *Template) RenderValue(sc *Scope) (any, error) {
	if ex := t.single(); ex != nil {
		v, err := ex.eval(sc)
		if err != nil {
			return nil, err
		}
		return v, nil
	}
	return t.render(sc, kindPlain)
}

// eval resolves the reference and applies the filters.
func (ex *expr) eval(sc *Scope) (any, error) {
	v, found := ex.ref.lookup(sc)
	if !found || v == nil {
		v = nil
		found = false
	}
	if s, ok := v.(string); ok && s == "" {
		found = false
	}
	var out any = v
	for _, f := range ex.filters {
		switch f.name {
		case "default":
			if !found {
				out, found = f.arg, true
			}
			continue
		}
		if !found {
			return nil, &MissingError{ex.ref}
		}
		switch f.name {
		case "lower":
			out = strings.ToLower(asString(out))
		case "add_days", "add_hours":
			n, err := f.amount(sc)
			if err != nil {
				return nil, err
			}
			s, err := addTime(asString(out), n, f.name == "add_hours")
			if err != nil {
				return nil, err
			}
			out = s
		case "epoch_ms", "unix_ms":
			t, err := parseTimeValue(asString(out))
			if err != nil {
				return nil, err
			}
			out = t.UnixMilli()
		case "upper":
			out = strings.ToUpper(asString(out))
		case "json":
			b, err := json.Marshal(out)
			if err != nil {
				return nil, err
			}
			out = string(b)
		case "urlencode":
			out = escapeStrict(asString(out))
		}
	}
	if !found {
		return nil, &MissingError{ex.ref}
	}
	return out, nil
}

func (ex *expr) hasFilter(name string) bool {
	for _, f := range ex.filters {
		if f.name == name {
			return true
		}
	}
	return false
}

// text turns a value into text for a string position.
func (ex *expr) text(v any, kind renderKind) (string, error) {
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case bool, float64, float32, int, int64, json.Number:
		s = asString(x)
	default:
		return "", fmt.Errorf("%s is a list or object: use |json", ex.ref)
	}
	if kind == kindURL && !ex.hasFilter("urlencode") {
		s = escapeStrict(s)
	}
	if kind == kindURL && (s == "." || s == "..") {
		s = strings.ReplaceAll(s, ".", "%2E") // a dot segment would climb out of the path
	}
	return s, nil
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1e15 {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case float32:
		return asString(float64(x))
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case json.Number:
		return x.String()
	case nil:
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// escapeStrict percent-escapes everything but the unreserved characters.
func escapeStrict(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

func (r Ref) lookup(sc *Scope) (any, bool) {
	switch r.Root {
	case "account":
		return sc.Account, sc.Account != ""
	case "now", "today":
		now := time.Now
		if sc.Now != nil {
			now = sc.Now
		}
		if r.Root == "today" {
			return now().UTC().Format("2006-01-02"), true
		}
		return now().UTC().Format(time.RFC3339), true
	case "params":
		v, ok := sc.Params[r.Path[0]]
		return v, ok
	case "settings":
		v, ok := sc.Settings[r.Path[0]]
		return v, ok
	case "secret":
		v, ok := sc.Secrets[r.Path[0]]
		return v, ok
	case "steps":
		v, ok := sc.Steps[r.Path[0]]
		if !ok {
			return nil, false
		}
		return getPath(v, r.Path[1:])
	}
	return nil, false
}

// getPath follows a path of object keys and list indexes.
func getPath(v any, path []string) (any, bool) {
	for _, p := range path {
		switch x := v.(type) {
		case map[string]any:
			n, ok := x[p]
			if !ok {
				return nil, false
			}
			v = n
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}

// splitPath splits "result.0.id".
func splitPath(p string) []string {
	if p == "" {
		return nil
	}
	return strings.Split(p, ".")
}

func pathOK(p string) bool {
	if p == "" {
		return true
	}
	for _, s := range strings.Split(p, ".") {
		if !segOK(s) {
			return false
		}
	}
	return true
}

// setPath sets a value in nested maps (used to put a joined list back).
func setPath(root any, path []string, val any) bool {
	if len(path) == 0 {
		return false
	}
	m, ok := root.(map[string]any)
	if !ok {
		return false
	}
	if len(path) == 1 {
		m[path[0]] = val
		return true
	}
	return setPath(m[path[0]], path[1:], val)
}

// addTime adds days or hours to an RFC3339 time or a YYYY-MM-DD date and gives the same format back.
func addTime(s string, n int, hours bool) (string, error) {
	d := time.Duration(n) * 24 * time.Hour
	if hours {
		d = time.Duration(n) * time.Hour
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Add(d).Format(time.RFC3339), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Add(d).Format("2006-01-02"), nil
	}
	return "", fmt.Errorf("%q is not a date (YYYY-MM-DD) or a time (RFC3339)", s)
}

// parseShift reads the argument of add_days / add_hours: 7, -7, params.days, -params.days, settings.x, and
// "params.days ?? 7" for a default when the parameter was not given.
func parseShift(name, arg string, has bool) (filter, error) {
	bad := fmt.Errorf("%s needs a whole number or a parameter: %s(-7), %s(-params.days), %s(params.days ?? 7)", name, name, name, name)
	f := filter{name: name, arg: arg, has: true}
	if !has || arg == "" {
		return f, bad
	}
	ref := arg
	if i := strings.Index(arg, "??"); i >= 0 {
		ref = strings.TrimSpace(arg[:i])
		d, err := strconv.Atoi(strings.TrimSpace(arg[i+2:]))
		if err != nil {
			return f, bad
		}
		f.def = &d
	}
	if n, err := strconv.Atoi(ref); err == nil {
		if f.def != nil {
			return f, bad
		}
		f.n = n
		return f, checkShift(name, n)
	}
	if strings.HasPrefix(ref, "-") {
		f.neg = true
		ref = strings.TrimSpace(ref[1:])
	}
	r, err := parseRef(ref)
	if err != nil || (r.Root != "params" && r.Root != "settings") {
		return f, bad
	}
	f.ref = &r
	return f, nil
}

func checkShift(name string, n int) error {
	limit := 3650
	if name == "add_hours" {
		limit = 87600
	}
	if n > limit || n < -limit {
		return fmt.Errorf("%s: %d is outside +-%d", name, n, limit)
	}
	return nil
}

// amount is the number to add, for this scope.
func (f filter) amount(sc *Scope) (int, error) {
	if f.ref == nil {
		return f.n, nil
	}
	v, ok := f.ref.lookup(sc)
	if !ok || v == nil || asString(v) == "" {
		if f.def == nil {
			return 0, &MissingError{*f.ref}
		}
		v = *f.def
	}
	var n int
	switch x := v.(type) {
	case float64:
		if x != float64(int(x)) {
			return 0, fmt.Errorf("%s must be a whole number", f.ref)
		}
		n = int(x)
	default:
		i, ok := toInt(v)
		if !ok {
			return 0, fmt.Errorf("%s must be a whole number", f.ref)
		}
		n = i
	}
	if f.neg {
		n = -n
	}
	if err := checkShift(f.name, n); err != nil {
		return 0, err
	}
	return n, nil
}

// parseTimeValue reads an RFC3339 time or a YYYY-MM-DD date (UTC).
func parseTimeValue(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("%q is not a date (YYYY-MM-DD) or a time (RFC3339)", s)
}
