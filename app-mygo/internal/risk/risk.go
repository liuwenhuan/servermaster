// Package risk implements shared/rules/risk.yaml: it rates a shell or PowerShell command as low
// (read-only, may run without asking), medium (changes the server, needs confirmation) or high
// (destructive, needs a second confirmation).
package risk

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/vpsmaster/shared"
	"gopkg.in/yaml.v3"
)

// Level is a risk level; higher is riskier.
type Level int

const (
	Low Level = iota
	Medium
	High
)

func (l Level) String() string { return [...]string{"low", "medium", "high"}[l] }

// ParseLevel parses "low", "medium" or "high".
func ParseLevel(s string) (Level, error) {
	switch s {
	case "low":
		return Low, nil
	case "medium":
		return Medium, nil
	case "high":
		return High, nil
	}
	return Medium, fmt.Errorf("unknown risk level %q", s)
}

// Rules is the compiled rule file.
type Rules struct {
	def   Level
	whole []wholeRule
	lv    [3][]*regexp.Regexp // indexed by Level
}

type wholeRule struct {
	level Level
	id    string
	rx    *regexp.Regexp
}

type file struct {
	Default string `yaml:"default"`
	Whole   []struct {
		Level   string `yaml:"level"`
		ID      string `yaml:"id"`
		Pattern string `yaml:"pattern"`
	} `yaml:"whole"`
	High   []string `yaml:"high"`
	Medium []string `yaml:"medium"`
	Low    []string `yaml:"low"`
}

var (
	defaultOnce  sync.Once
	defaultRules *Rules
	defaultErr   error
)

// Default returns the rules embedded from shared/rules/risk.yaml.
func Default() (*Rules, error) {
	defaultOnce.Do(func() { defaultRules, defaultErr = Parse(shared.Read("rules/risk.yaml")) })
	return defaultRules, defaultErr
}

// Parse compiles a rule file.
func Parse(data []byte) (*Rules, error) {
	var f file
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("risk rules: %w", err)
	}
	r := &Rules{}
	var err error
	if r.def, err = ParseLevel(f.Default); err != nil {
		return nil, err
	}
	for _, w := range f.Whole {
		l, err := ParseLevel(w.Level)
		if err != nil {
			return nil, err
		}
		rx, err := regexp.Compile(w.Pattern)
		if err != nil {
			return nil, fmt.Errorf("risk rule %s: %w", w.ID, err)
		}
		r.whole = append(r.whole, wholeRule{l, w.ID, rx})
	}
	for lvl, pats := range map[Level][]string{High: f.High, Medium: f.Medium, Low: f.Low} {
		for _, p := range pats {
			rx, err := regexp.Compile(p)
			if err != nil {
				return nil, fmt.Errorf("risk %s pattern %q: %w", lvl, p, err)
			}
			r.lv[lvl] = append(r.lv[lvl], rx)
		}
	}
	return r, nil
}

var (
	prefixRx   = regexp.MustCompile(`^(?:sudo(?:\s+-\S+)*\s+|env\s+(?:\S+=\S*\s+)+|[A-Za-z_][A-Za-z0-9_]*=\S*\s+|nohup\s+|time\s+|timeout\s+\S+\s+|(?:if|then|else|elif|do|while|until|!)\s+|&\s*)`)
	splitRx    = regexp.MustCompile(`\n|;|&&|\|\||\|`)
	redirectRx = regexp.MustCompile(`(?:^|[^0-9&>])>>?\s*(\S+)`)
)

// Classify rates a command.
func (r *Rules) Classify(cmd string) Level {
	lvl := Low
	for _, w := range r.whole {
		if w.rx.MatchString(cmd) {
			lvl = max(lvl, w.level)
		}
	}
	for _, seg := range splitRx.Split(cmd, -1) {
		lvl = max(lvl, r.segment(seg))
	}
	return lvl
}

func (r *Rules) segment(seg string) Level {
	seg = strings.TrimSpace(seg)
	for {
		loc := prefixRx.FindStringIndex(seg)
		if loc == nil {
			break
		}
		seg = strings.TrimLeft(seg[loc[1]:], " \t")
	}
	switch seg {
	case "", "fi", "done", "esac", "{", "}", "then", "else", "do":
		return Low
	}
	lvl, matched := r.def, false
	for _, l := range []Level{High, Medium, Low} {
		for _, rx := range r.lv[l] {
			if rx.MatchString(seg) {
				lvl, matched = l, true
				break
			}
		}
		if matched {
			break
		}
	}
	for _, m := range redirectRx.FindAllStringSubmatch(seg, -1) {
		if t := m[1]; t != "/dev/null" && !strings.HasPrefix(t, "&") {
			lvl = max(lvl, Medium)
		}
	}
	return lvl
}
