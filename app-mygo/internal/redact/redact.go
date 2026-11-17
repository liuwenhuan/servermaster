// Package redact implements shared/rules/redact.yaml: it replaces sensitive values in text sent to a
// language model with stable, reversible placeholders such as ‹IP_1› or ‹fra-db-01.ip›.
package redact

import (
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/vpsmaster/shared"
	"gopkg.in/yaml.v3"
)

// Rules is the parsed rule file.
type Rules struct {
	Version       int      `yaml:"version"`
	MinKnownLen   int      `yaml:"min_known_len"`
	CommonUsers   []string `yaml:"common_users"`
	RedactPrivate bool     `yaml:"redact_private"`
	PrivateCIDRs  []string `yaml:"private_cidrs"`
	// PublicDomains are kept by rules of kind HOST (with their subdomains).
	PublicDomains []string `yaml:"public_domains"`
	// SecretKeys matches the names of fields whose value is a secret as a whole (RedactField).
	SecretKeys string `yaml:"secret_keys"`
	Rules      []Rule `yaml:"rules"`

	private   []netip.Prefix
	secretKey *regexp.Regexp
}

// Rule is one pattern rule.
type Rule struct {
	ID         string  `yaml:"id"`
	Kind       string  `yaml:"kind"`
	Pattern    string  `yaml:"pattern"`
	Group      int     `yaml:"group"`
	MinEntropy float64 `yaml:"min_entropy"`

	rx *regexp.Regexp
}

// Server is the known data of one server (L1 dictionary). Empty fields are ignored.
type Server struct {
	Alias      string `json:"alias"`
	IP         string `json:"ip"`
	Hostname   string `json:"hostname"`
	User       string `json:"user"`
	Password   string `json:"password"`
	Passphrase string `json:"passphrase"`
}

var (
	defaultOnce  sync.Once
	defaultRules *Rules
	defaultErr   error
)

// Default returns the rules embedded from shared/rules/redact.yaml.
func Default() (*Rules, error) {
	defaultOnce.Do(func() { defaultRules, defaultErr = Parse(shared.Read("rules/redact.yaml")) })
	return defaultRules, defaultErr
}

// Parse parses and compiles a rule file.
func Parse(data []byte) (*Rules, error) {
	var r Rules
	if err := yaml.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("redact rules: %w", err)
	}
	for i := range r.Rules {
		rx, err := regexp.Compile(r.Rules[i].Pattern)
		if err != nil {
			return nil, fmt.Errorf("redact rule %s: %w", r.Rules[i].ID, err)
		}
		r.Rules[i].rx = rx
	}
	if r.SecretKeys != "" {
		rx, err := regexp.Compile(r.SecretKeys)
		if err != nil {
			return nil, fmt.Errorf("redact secret_keys: %w", err)
		}
		r.secretKey = rx
	}
	for _, c := range r.PrivateCIDRs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return nil, fmt.Errorf("redact private cidr %s: %w", c, err)
		}
		r.private = append(r.private, p)
	}
	return &r, nil
}

type known struct{ value, placeholder string }

// isPublicDomain says whether a domain is one of PublicDomains or a subdomain of one.
func (r *Rules) isPublicDomain(v string) bool {
	v = strings.ToLower(v)
	for _, d := range r.PublicDomains {
		if v == d || strings.HasSuffix(v, "."+d) {
			return true
		}
	}
	return false
}

// Session redacts a sequence of texts with placeholders that stay stable for its lifetime.
// It is safe for concurrent use.
type Session struct {
	mu      sync.Mutex
	rules   *Rules
	known   []known
	byValue map[string]string // value -> placeholder (pattern rules)
	byPh    map[string]string // placeholder -> value (all, for Restore)
	counter map[string]int
	aliases map[string]bool // aliases of known servers: never replaced by a pattern rule
}

// NewSession starts a session with the given known servers.
func (r *Rules) NewSession(servers []Server) *Session {
	s := &Session{rules: r, byValue: map[string]string{}, byPh: map[string]string{}, counter: map[string]int{}, aliases: map[string]bool{}}
	common := map[string]bool{}
	for _, u := range r.CommonUsers {
		common[u] = true
	}
	for _, sv := range servers {
		if sv.Alias != "" {
			s.aliases[sv.Alias] = true
		}
		for _, f := range []struct{ name, v string }{
			{"ip", sv.IP}, {"hostname", sv.Hostname}, {"user", sv.User}, {"password", sv.Password}, {"passphrase", sv.Passphrase},
		} {
			if len(f.v) < r.MinKnownLen || (f.name == "user" && common[f.v]) {
				continue
			}
			ph := "‹" + sv.Alias + "." + f.name + "›"
			s.known = append(s.known, known{f.v, ph})
			s.byPh[ph] = f.v
		}
	}
	// Longest first; stable so equal lengths keep server order.
	slices.SortStableFunc(s.known, func(a, b known) int { return len(b.value) - len(a.value) })
	return s
}

// AddServer makes the session know one more server (one that was added while it was running): its address, host name,
// user and passwords are replaced from now on. A server it already knows is left alone.
func (s *Session) AddServer(sv Server) {
	s.mu.Lock()
	defer s.mu.Unlock()
	common := map[string]bool{}
	for _, u := range s.rules.CommonUsers {
		common[u] = true
	}
	if sv.Alias != "" {
		s.aliases[sv.Alias] = true
	}
	for _, f := range []struct{ name, v string }{
		{"ip", sv.IP}, {"hostname", sv.Hostname}, {"user", sv.User}, {"password", sv.Password}, {"passphrase", sv.Passphrase},
	} {
		if len(f.v) < s.rules.MinKnownLen || (f.name == "user" && common[f.v]) {
			continue
		}
		ph := "‹" + sv.Alias + "." + f.name + "›"
		if _, ok := s.byPh[ph]; ok {
			continue
		}
		s.known = append(s.known, known{f.v, ph})
		s.byPh[ph] = f.v
	}
	slices.SortStableFunc(s.known, func(a, b known) int { return len(b.value) - len(a.value) })
}

// Redact returns the redacted text and the number of replaced occurrences.
func (s *Session) Redact(text string) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, k := range s.known {
		if n := strings.Count(text, k.value); n > 0 {
			count += n
			text = strings.ReplaceAll(text, k.value, k.placeholder)
		}
	}
	for i := range s.rules.Rules {
		r := &s.rules.Rules[i]
		matches := r.rx.FindAllStringSubmatchIndex(text, -1)
		if matches == nil {
			continue
		}
		phs := placeholderRx.FindAllStringIndex(text, -1)
		var b strings.Builder
		pos := 0
		for _, m := range matches {
			st, en := m[2*r.Group], m[2*r.Group+1]
			if st < 0 || insideAny(phs, st, en) {
				continue
			}
			v := text[st:en]
			if s.aliases[v] {
				continue
			}
			if r.Kind == "IP" && !s.rules.RedactPrivate && s.rules.isPrivate(v) {
				continue
			}
			if r.Kind == "HOST" && s.rules.isPublicDomain(v) {
				continue
			}
			if r.MinEntropy > 0 && (entropy(v) < r.MinEntropy || wordy(v)) {
				continue
			}
			b.WriteString(text[pos:st])
			b.WriteString(s.placeholder(r.Kind, v))
			pos = en
			count++
		}
		b.WriteString(text[pos:])
		text = b.String()
	}
	return text, count
}

// RedactField is Redact for the string value of a named field of structured data (a JSON tool result decoded string
// by string). When the name says the field holds a secret (secret_keys: password, token, api_key, 密码 …) the whole
// value becomes ‹SECRET_n› unless it is empty or already a placeholder; known values are replaced first. Any other
// field is redacted like text. key "" is plain text.
func (s *Session) RedactField(key, value string) (string, int) {
	out, n := s.Redact(value)
	if key == "" || s.rules.secretKey == nil || !s.rules.secretKey.MatchString(key) || strings.TrimSpace(out) == "" {
		return out, n
	}
	if loc := placeholderRx.FindStringIndex(out); loc != nil && loc[0] == 0 && loc[1] == len(out) {
		return out, n
	}
	if out == "***" || out == SecretMask {
		return out, n
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.placeholder("SECRET", value), max(n, 1)
}

// insideAny says whether [st,en) lies within one of the spans (placeholders already in the text).
func insideAny(spans [][]int, st, en int) bool {
	for _, p := range spans {
		if st >= p[0] && en <= p[1] {
			return true
		}
	}
	return false
}

// AddSecret registers a secret the user typed outside the chat text (the assistant's ask_secret) and returns its
// placeholder, ‹SECRET_n›. It is restored only for a host-bound use (RestoreForHost) and, like a server password, it
// becomes a known value: wherever it shows up later (command output, the terminal) it is replaced by the placeholder.
func (s *Session) AddSecret(value string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ph := s.placeholder("SECRET", value)
	if len(value) >= s.rules.MinKnownLen && !slices.ContainsFunc(s.known, func(k known) bool { return k.value == value }) {
		s.known = append(s.known, known{value, ph})
		slices.SortStableFunc(s.known, func(a, b known) int { return len(b.value) - len(a.value) })
	}
	return ph
}

// HideSecrets puts the placeholders of the secrets this session knows (server passwords and passphrases, typed
// secrets, secrets found by the rules) back in place of their values, longest first. Other values (addresses, names)
// stay as they are: it makes the form of a text the user may see and the app may keep — an approval card, the job
// history — without the passwords in it.
func (s *Session) HideSecrets(text string) string {
	s.mu.Lock()
	type pair struct{ value, ph string }
	var list []pair
	for ph, v := range s.byPh {
		if isSecretPh(ph) && len(v) >= s.rules.MinKnownLen {
			list = append(list, pair{v, ph})
		}
	}
	s.mu.Unlock()
	slices.SortFunc(list, func(a, b pair) int {
		if d := len(b.value) - len(a.value); d != 0 {
			return d
		}
		return strings.Compare(a.ph, b.ph)
	})
	for _, p := range list {
		text = strings.ReplaceAll(text, p.value, p.ph)
	}
	return text
}

// isSecretPh says whether a placeholder stands for a secret (SECRET_n, *.password, *.passphrase).
func isSecretPh(ph string) bool {
	inner := strings.TrimSuffix(strings.TrimPrefix(ph, "‹"), "›")
	return strings.HasPrefix(inner, "SECRET_") || strings.HasSuffix(inner, ".password") || strings.HasSuffix(inner, ".passphrase")
}

func (s *Session) placeholder(kind, value string) string {
	if ph, ok := s.byValue[value]; ok {
		return ph
	}
	s.counter[kind]++
	ph := fmt.Sprintf("‹%s_%d›", kind, s.counter[kind])
	s.byValue[value] = ph
	s.byPh[ph] = value
	return ph
}

var placeholderRx = regexp.MustCompile(`‹[^‹›\s]{1,80}›`)

// ErrUnknownPlaceholder is returned by Restore when text names a placeholder this session never issued.
type ErrUnknownPlaceholder struct{ Placeholder string }

func (e ErrUnknownPlaceholder) Error() string { return "unknown placeholder " + e.Placeholder }

// ErrSecretPlaceholder is returned by Restore when a text that is not bound for the host alone (a template parameter,
// an action argument) names a secret.
type ErrSecretPlaceholder struct{ Placeholder string }

func (e ErrSecretPlaceholder) Error() string {
	return "secret placeholder not accepted here: " + e.Placeholder
}

// Restore replaces placeholders in a model-written command with their real values. Placeholders for
// secrets (SECRET_n, *.password, *.passphrase) are refused, as are placeholders the session never issued.
func (s *Session) Restore(text string) (string, error) { return s.restore(text, false) }

// RestoreForHost is Restore for a command that goes straight to the host (an SSH exec or the terminal): it
// never passes through the model again, so the placeholders of secrets are restored too. Placeholders the
// session never issued are still refused.
func (s *Session) RestoreForHost(text string) (string, error) { return s.restore(text, true) }

func (s *Session) restore(text string, secrets bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	out := placeholderRx.ReplaceAllStringFunc(text, func(ph string) string {
		if err != nil {
			return ph
		}
		inner := ph[len("‹") : len(ph)-len("›")]
		if !secrets && (strings.HasPrefix(inner, "SECRET_") || strings.HasSuffix(inner, ".password") || strings.HasSuffix(inner, ".passphrase")) {
			err = ErrSecretPlaceholder{ph}
			return ph
		}
		v, ok := s.byPh[ph]
		if !ok {
			err = ErrUnknownPlaceholder{ph}
			return ph
		}
		return v
	})
	return out, err
}

// Mapping returns a copy of placeholder -> value for display in the audit view.
func (s *Session) Mapping() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := make(map[string]string, len(s.byPh))
	for k, v := range s.byPh {
		m[k] = v
	}
	return m
}

func (r *Rules) isPrivate(v string) bool {
	a, err := netip.ParseAddr(v)
	if err != nil {
		return false
	}
	for _, p := range r.private {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// wordy reports whether a long run the entropy rule caught is made of words - a file path
// (/home/user/app-mygo/build/linux-amd64/servermaster_0), a snake_case or kebab-case name - rather than a random key.
// Mixed characters make a path's entropy as high as a key's, so the entropy alone flagged every long path. A key
// split on / _ - gives random-looking parts; a path gives mostly lowercase words. It needs at least three parts, and
// two thirds of them words (letters, optionally followed by digits: amd64, v2).
func wordy(v string) bool {
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == '/' || r == '_' || r == '-' })
	if len(parts) < 3 {
		return false
	}
	words := 0
	for _, p := range parts {
		if wordRx.MatchString(p) {
			words++
		}
	}
	return words*3 >= len(parts)*2
}

var wordRx = regexp.MustCompile(`^[A-Za-z][a-z]+[0-9]*$|^[0-9]{1,4}$`)

func entropy(s string) float64 {
	counts := map[rune]int{}
	n := 0
	for _, r := range s {
		counts[r]++
		n++
	}
	h := 0.0
	for _, c := range counts {
		p := float64(c) / float64(n)
		h -= p * math.Log2(p)
	}
	return h
}

// Replacement is one thing the session hid: the placeholder the model saw and the real value it stands for.
type Replacement struct {
	Placeholder string
	Value       string
	Secret      bool // a password, passphrase or typed secret: the value is not meant to be shown
}

// Used lists the replacements whose placeholder occurs in texts (what was actually sent), in order of first
// appearance.
func (s *Session) Used(texts ...string) []Replacement {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Replacement
	seen := map[string]bool{}
	for _, t := range texts {
		for _, ph := range placeholderRx.FindAllString(t, -1) {
			v, ok := s.byPh[ph]
			if !ok || seen[ph] {
				continue
			}
			seen[ph] = true
			inner := ph[len("‹") : len(ph)-len("›")]
			out = append(out, Replacement{ph, v, strings.HasPrefix(inner, "SECRET_") || strings.HasSuffix(inner, ".password") || strings.HasSuffix(inner, ".passphrase")})
		}
	}
	return out
}

// SecretMask is what MaskSecrets puts in place of a secret: a placeholder that no session can restore.
const SecretMask = "‹SECRET›"

// MaskSecrets replaces what the SECRET rules recognise (passwords after "password=", keys, tokens, credentials in
// URLs, long random strings) with SecretMask and returns how many it replaced. Placeholders already in the text stay.
// It is for text kept on this computer that is shown or handed out again (the history of sent messages): nothing it
// hides can be brought back.
func (r *Rules) MaskSecrets(text string) (string, int) {
	count := 0
	for i := range r.Rules {
		ru := &r.Rules[i]
		if ru.Kind != "SECRET" {
			continue
		}
		matches := ru.rx.FindAllStringSubmatchIndex(text, -1)
		if matches == nil {
			continue
		}
		var b strings.Builder
		pos := 0
		for _, m := range matches {
			st, en := m[2*ru.Group], m[2*ru.Group+1]
			if st < 0 || st < pos {
				continue
			}
			v := text[st:en]
			if ru.MinEntropy > 0 && (entropy(v) < ru.MinEntropy || wordy(v)) {
				continue
			}
			if placeholderRx.MatchString(v) && placeholderRx.FindString(v) == v {
				continue
			}
			b.WriteString(text[pos:st])
			b.WriteString(SecretMask)
			pos = en
			count++
		}
		b.WriteString(text[pos:])
		text = b.String()
	}
	return text, count
}
