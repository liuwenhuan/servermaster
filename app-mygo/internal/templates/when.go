package templates

import (
	"fmt"
	"strings"
)

// A `when:` expression decides whether a parameter is shown (and checked) for the values chosen so far:
//
//	协议 == Shadowsocks
//	协议 != VLESS+Reality && 保留现有配置
//	协议 in [VLESS+Reality, VMess+WebSocket]
//	!保留现有配置 || (模式 == full)
//
// A bare name is true when that parameter is true / non-empty / non-zero; "==" and "!=" compare the text of the
// value with a word or a "quoted string"; "in [...]" tests membership. && binds tighter than ||.
type When struct {
	root whenNode
	refs []string
}

type whenNode interface {
	eval(vals map[string]any) bool
}

// ParseWhen parses a when expression.
func ParseWhen(expr string) (*When, error) {
	toks, err := whenTokens(expr)
	if err != nil {
		return nil, err
	}
	if len(toks) == 0 {
		return nil, fmt.Errorf("empty expression")
	}
	p := &whenParser{toks: toks}
	n, err := p.or()
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.toks) {
		return nil, fmt.Errorf("unexpected %q", p.toks[p.pos].text)
	}
	return &When{root: n, refs: p.refs}, nil
}

// Refs lists the parameters the expression reads.
func (w *When) Refs() []string { return w.refs }

// Eval evaluates the expression for the values.
func (w *When) Eval(vals map[string]any) bool { return w.root.eval(vals) }

type whenTok struct {
	text   string
	quoted bool
}

func whenTokens(s string) ([]whenTok, error) {
	var out []whenTok
	rs := []rune(s)
	for i := 0; i < len(rs); {
		r := rs[i]
		switch {
		case r == ' ' || r == '\t' || r == '\n':
			i++
		case r == '(' || r == ')' || r == '[' || r == ']' || r == ',':
			out = append(out, whenTok{text: string(r)})
			i++
		case r == '&' || r == '|':
			if i+1 < len(rs) && rs[i+1] == r {
				out = append(out, whenTok{text: string(rs[i : i+2])})
				i += 2
			} else {
				return nil, fmt.Errorf("use %c%c", r, r)
			}
		case r == '=':
			if i+1 < len(rs) && rs[i+1] == '=' {
				out = append(out, whenTok{text: "=="})
				i += 2
			} else {
				return nil, fmt.Errorf("use == to compare")
			}
		case r == '!':
			if i+1 < len(rs) && rs[i+1] == '=' {
				out = append(out, whenTok{text: "!="})
				i += 2
			} else {
				out = append(out, whenTok{text: "!"})
				i++
			}
		case r == '"' || r == '\'':
			j := i + 1
			for j < len(rs) && rs[j] != r {
				j++
			}
			if j >= len(rs) {
				return nil, fmt.Errorf("unterminated quote")
			}
			out = append(out, whenTok{text: string(rs[i+1 : j]), quoted: true})
			i = j + 1
		default:
			j := i
			for j < len(rs) && !strings.ContainsRune(" \t\n()[],&|=!\"'", rs[j]) {
				j++
			}
			out = append(out, whenTok{text: string(rs[i:j])})
			i = j
		}
	}
	return out, nil
}

type whenParser struct {
	toks []whenTok
	pos  int
	refs []string
}

func (p *whenParser) peek() (whenTok, bool) {
	if p.pos < len(p.toks) {
		return p.toks[p.pos], true
	}
	return whenTok{}, false
}

func (p *whenParser) is(s string) bool {
	t, ok := p.peek()
	return ok && !t.quoted && t.text == s
}

func (p *whenParser) or() (whenNode, error) {
	l, err := p.and()
	if err != nil {
		return nil, err
	}
	for p.is("||") {
		p.pos++
		r, err := p.and()
		if err != nil {
			return nil, err
		}
		l = whenOr{l, r}
	}
	return l, nil
}

func (p *whenParser) and() (whenNode, error) {
	l, err := p.unary()
	if err != nil {
		return nil, err
	}
	for p.is("&&") {
		p.pos++
		r, err := p.unary()
		if err != nil {
			return nil, err
		}
		l = whenAnd{l, r}
	}
	return l, nil
}

func (p *whenParser) unary() (whenNode, error) {
	switch {
	case p.is("!"):
		p.pos++
		n, err := p.unary()
		return whenNot{n}, err
	case p.is("("):
		p.pos++
		n, err := p.or()
		if err != nil {
			return nil, err
		}
		if !p.is(")") {
			return nil, fmt.Errorf("missing )")
		}
		p.pos++
		return n, nil
	}
	t, ok := p.peek()
	if !ok {
		return nil, fmt.Errorf("the expression ends too early")
	}
	if !t.quoted && strings.ContainsAny(t.text, "()[],&|=!") && len(t.text) <= 2 {
		return nil, fmt.Errorf("unexpected %q", t.text)
	}
	p.pos++
	name := t.text
	p.refs = append(p.refs, name)
	switch {
	case p.is("==") || p.is("!="):
		neg := p.is("!=")
		p.pos++
		v, ok := p.peek()
		if !ok || (!v.quoted && strings.ContainsAny(v.text, "()[],&|=!") && len(v.text) <= 2) {
			return nil, fmt.Errorf("a value is missing after the comparison")
		}
		p.pos++
		return whenCmp{name: name, vals: []string{v.text}, neg: neg}, nil
	case p.is("in"):
		p.pos++
		if !p.is("[") {
			return nil, fmt.Errorf("expected [ after in")
		}
		p.pos++
		var list []string
		for {
			v, ok := p.peek()
			if !ok {
				return nil, fmt.Errorf("missing ]")
			}
			if !v.quoted && v.text == "]" {
				p.pos++
				break
			}
			if !v.quoted && v.text == "," {
				p.pos++
				continue
			}
			list = append(list, v.text)
			p.pos++
		}
		if len(list) == 0 {
			return nil, fmt.Errorf("the list after in is empty")
		}
		return whenCmp{name: name, vals: list}, nil
	}
	return whenRef{name}, nil
}

type whenOr struct{ l, r whenNode }
type whenAnd struct{ l, r whenNode }
type whenNot struct{ n whenNode }
type whenRef struct{ name string }
type whenCmp struct {
	name string
	vals []string
	neg  bool
}

func (n whenOr) eval(v map[string]any) bool  { return n.l.eval(v) || n.r.eval(v) }
func (n whenAnd) eval(v map[string]any) bool { return n.l.eval(v) && n.r.eval(v) }
func (n whenNot) eval(v map[string]any) bool { return !n.n.eval(v) }
func (n whenRef) eval(v map[string]any) bool {
	switch x := v[n.name].(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		if b, ok := parseBoolWord(x); ok {
			return b
		}
		return strings.TrimSpace(x) != ""
	case int:
		return x != 0
	case float64:
		return x != 0
	}
	return true
}
func (n whenCmp) eval(v map[string]any) bool {
	got := ""
	if x, ok := v[n.name]; ok && x != nil {
		got = strings.TrimSpace(fmt.Sprint(x))
	}
	hit := false
	for _, w := range n.vals {
		if got == w {
			hit = true
		}
	}
	return hit != n.neg
}

func parseBoolWord(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}
