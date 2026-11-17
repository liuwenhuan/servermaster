package cmdspec

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/templates"
	"gopkg.in/yaml.v3"
)

// Severity of a finding. An error means the command must not be saved or run as it is.
type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
	Info    Severity = "info"
)

// Finding is one thing the linter found. Code is stable (tests and tools match on it); Where points into the
// manifest ("params.端口", "scripts.apt"); Message is for the author, in English.
type Finding struct {
	Severity Severity `json:"severity"`
	Code     string   `json:"code"`
	Where    string   `json:"where,omitempty"`
	Message  string   `json:"message"`
}

func (f Finding) String() string {
	w := ""
	if f.Where != "" {
		w = " [" + f.Where + "]"
	}
	return fmt.Sprintf("%s %s%s: %s", f.Severity, f.Code, w, f.Message)
}

// HasErrors says whether any finding is an error.
func HasErrors(fs []Finding) bool {
	for _, f := range fs {
		if f.Severity == Error {
			return true
		}
	}
	return false
}

// ParseManifest reads a manifest given as YAML or JSON. Unknown keys are an error, so a misspelled field is not
// silently ignored.
func ParseManifest(text string) (templates.Template, error) {
	var t templates.Template
	text = strings.TrimSpace(text)
	if text == "" {
		return t, fmt.Errorf("the manifest is empty")
	}
	if text[0] == '{' {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&t); err != nil {
			return t, fmt.Errorf("manifest (JSON): %w", err)
		}
	} else {
		dec := yaml.NewDecoder(strings.NewReader(text))
		dec.KnownFields(true)
		if err := dec.Decode(&t); err != nil {
			return t, fmt.Errorf("manifest (YAML): %w", err)
		}
	}
	t.Builtin, t.Modified = false, false
	t.ID = strings.TrimSpace(t.ID)
	return t, nil
}

type linter struct {
	t  templates.Template
	fs []Finding
}

func (l *linter) add(sev Severity, code, where, format string, a ...any) {
	l.fs = append(l.fs, Finding{Severity: sev, Code: code, Where: where, Message: fmt.Sprintf(format, a...)})
}

var (
	idRx       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	paramRx    = regexp.MustCompile(`^[^\s{}#/][^{}]*$`)
	portRx     = regexp.MustCompile(`^\d{1,5}(-\d{1,5})?(/(tcp|udp))?$`)
	refRx      = regexp.MustCompile(`^\{\{[^{}]+\}\}(/(tcp|udp))?$`)
	serviceRx  = regexp.MustCompile(`^[A-Za-z0-9@._:{}-]+$`)
	needRx     = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]*(\|[a-z0-9][a-z0-9._+-]*)*$`)
	pkgInstall = regexp.MustCompile(`\b(apt|apt-get|dnf|yum|zypper)\b[^\n|;&]*\b(install|remove|purge|upgrade|dist-upgrade|autoremove)\b`)
	yesFlag    = regexp.MustCompile(`(^|\s)(-y|-yy|--yes|--assume-yes|-qq|-n|--non-interactive)(\s|$)`)
	interact   = regexp.MustCompile(`(?m)(?:^|[;&|(]|\bthen|\bdo|\belse)\s*(vim?|nano|emacs|less|more|top|htop|watch)\s`)
	sudoRx     = regexp.MustCompile(`(?m)(?:^|[;&|(]|\bthen|\bdo|\belse)\s*sudo\s`)
	needsRoot  = regexp.MustCompile(`\b(systemctl\s+(start|stop|restart|enable|disable|reload|mask|daemon-reload)|apt(-get)?\s+(install|remove|upgrade|purge)|dnf\s+(install|remove|upgrade)|yum\s+(install|remove|upgrade)|apk\s+(add|del)|useradd|usermod|userdel|ufw\s|iptables|nft\s|firewall-cmd|modprobe|sysctl\s+-w|mount\s|umount\s)`)
	writesSys  = regexp.MustCompile(`>>?\s*"?/(etc|usr|opt|var|root|boot|lib)/`)
	secretLine = regexp.MustCompile(`(?i)(pass(?:word|wd)?|token|secret|api[_-]?key)\s*[=:]\s*["']?([A-Za-z0-9+/_.\-]{8,})`)
	privKey    = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	svcAction  = regexp.MustCompile(`\bsystemctl\s+(start|stop|restart|enable|disable|reload)\b`)
	firewall   = regexp.MustCompile(`\b(ufw\s+(allow|deny|limit|delete)|firewall-cmd|iptables|nft\s+add)\b`)
)

// commandNeeds maps a program a script runs to the name `needs` uses for it.
var commandNeeds = []struct {
	rx   *regexp.Regexp
	need string
}{
	{regexp.MustCompile(`(^|[^\w.-])curl\s`), "curl"},
	{regexp.MustCompile(`(^|[^\w.-])wget\s`), "wget"},
	{regexp.MustCompile(`(^|[^\w.-])systemctl\s`), "systemd"},
	{regexp.MustCompile(`(^|[^\w.-])docker\s`), "docker"},
	{regexp.MustCompile(`(^|[^\w.-])openssl\s`), "openssl"},
	{regexp.MustCompile(`(^|[^\w.-])jq\s`), "jq"},
	{regexp.MustCompile(`(^|[^\w.-])git\s`), "git"},
	{regexp.MustCompile(`(^|[^\w.-])python3?\s`), "python3"},
	{regexp.MustCompile(`(^|[^\w.-])bash\s`), "bash"},
}

// Lint checks a manifest: its shape, the parameters and how the scripts use them, shell syntax, the declared risk
// against what the risk rules say, the declared effects, and whether the result protocol is used sanely. rules may
// be nil (the shared rules).
func Lint(t templates.Template, rules *risk.Rules) []Finding {
	if rules == nil {
		rules, _ = risk.Default()
	}
	l := &linter{t: t}
	l.shape()
	l.params()
	l.references()
	l.scripts(rules)
	l.effects()
	l.needs()
	l.result()
	sort.SliceStable(l.fs, func(i, j int) bool { return rank(l.fs[i].Severity) < rank(l.fs[j].Severity) })
	return l.fs
}

func rank(s Severity) int {
	switch s {
	case Error:
		return 0
	case Warning:
		return 1
	}
	return 2
}

func (l *linter) scriptKeys() []string {
	var ks []string
	for k := range l.t.Scripts {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (l *linter) shape() {
	t := l.t
	switch {
	case t.ID == "":
		l.add(Error, "id-missing", "id", "id is required")
	case !idRx.MatchString(t.ID):
		l.add(Warning, "id-format", "id", "use a short id of lower-case letters, digits, '.', '_' and '-' (got %q)", t.ID)
	}
	if strings.TrimSpace(t.Name) == "" {
		l.add(Error, "name-missing", "name", "name is required")
	}
	if strings.TrimSpace(t.Group) == "" {
		l.add(Warning, "group-missing", "group", "group is empty: the command is listed without a group")
	}
	if t.Spec != 0 && t.Spec != 2 {
		l.add(Error, "spec-version", "spec", "unsupported spec version %d (this app reads 2)", t.Spec)
	}
	if _, err := risk.ParseLevel(t.Risk); err != nil {
		l.add(Error, "risk-invalid", "risk", "risk must be low, medium or high (got %q)", t.Risk)
	}
	if t.Timeout < 0 || t.Timeout > 86400 {
		l.add(Error, "timeout-range", "timeout", "timeout is in seconds, 1 to 86400 (0 means the default of 30 minutes)")
	} else if t.Timeout > 3600 {
		l.add(Warning, "timeout-long", "timeout", "a timeout over an hour keeps a connection and a batch slot busy")
	}
	if len(t.Scripts) == 0 {
		l.add(Error, "scripts-missing", "scripts", "at least one script is required")
	}
	for _, k := range l.scriptKeys() {
		if !contains(templates.ScriptKeys, k) {
			l.add(Error, "script-key", "scripts."+k, "unknown script key %q (use %s)", k, strings.Join(templates.ScriptKeys, ", "))
		}
		if strings.TrimSpace(t.Scripts[k]) == "" {
			l.add(Error, "script-empty", "scripts."+k, "the script is empty")
		}
	}
	if _, ok := t.Scripts["windows"]; ok {
		l.add(Info, "windows-unchecked", "scripts.windows", "PowerShell scripts are not syntax-checked here")
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (l *linter) params() {
	t := l.t
	seen := map[string]bool{}
	graph := map[string][]string{}
	for _, p := range t.Params {
		at := "params." + p.Name
		switch {
		case strings.TrimSpace(p.Name) == "":
			l.add(Error, "param-name", "params", "a parameter has no name")
			continue
		case !paramRx.MatchString(p.Name):
			l.add(Error, "param-name", at, "a parameter name cannot contain braces or start with # or /")
		case seen[p.Name]:
			l.add(Error, "param-duplicate", at, "declared twice")
		}
		seen[p.Name] = true
		if !contains(templates.ParamTypes, p.Type) {
			l.add(Error, "param-type", at, "unknown type %q (use %s)", p.Type, strings.Join(templates.ParamTypes, ", "))
			continue
		}
		if strings.TrimSpace(p.Help) == "" {
			l.add(Info, "param-help", at, "no help text: the form shows the name only")
		}
		switch p.Type {
		case templates.TChoice:
			if len(p.Options) == 0 {
				l.add(Error, "choice-options", at, "a choice needs options")
			} else if p.Default != nil && !contains(p.Options, fmt.Sprint(p.Default)) {
				l.add(Error, "choice-default", at, "the default %v is not one of the options", p.Default)
			}
		case templates.TSecret:
			if p.Default != nil && fmt.Sprint(p.Default) != "" {
				l.add(Warning, "secret-default", at, "a secret with a default is stored in the manifest in clear text")
			}
			if len(p.Options) > 0 {
				l.add(Error, "secret-options", at, "a secret cannot offer options (they would be shown)")
			}
		case templates.TBool:
			if p.Default != nil {
				if _, ok := p.Default.(bool); !ok {
					l.add(Error, "bool-default", at, "the default of a bool must be true or false")
				}
			}
			if p.Pattern != "" || p.Min != nil || p.Max != nil || len(p.Options) > 0 {
				l.add(Warning, "bool-rules", at, "pattern, min, max and options do not apply to a bool")
			}
		case templates.TInt:
			if p.Default != nil {
				switch d := p.Default.(type) {
				case int:
					l.checkRange(p, float64(d), at)
				case float64:
					if d != float64(int64(d)) {
						l.add(Error, "int-default", at, "the default of an int must be a whole number")
					} else {
						l.checkRange(p, d, at)
					}
				default:
					l.add(Error, "int-default", at, "the default of an int must be a whole number")
				}
			}
			if p.Pattern != "" {
				l.add(Warning, "int-pattern", at, "pattern does not apply to an int: use min and max")
			}
		}
		if p.Type != templates.TBool && p.Type != templates.TInt && p.Min != nil && p.Max != nil && *p.Min > *p.Max {
			l.add(Error, "min-max", at, "min is above max")
		}
		if p.Type == templates.TInt && p.Min != nil && p.Max != nil && *p.Min > *p.Max {
			l.add(Error, "min-max", at, "min is above max")
		}
		if p.Pattern != "" {
			if rx, err := regexp.Compile("^(?:" + p.Pattern + ")$"); err != nil {
				l.add(Error, "pattern-syntax", at, "the pattern does not compile: %v", err)
			} else if p.Default != nil && fmt.Sprint(p.Default) != "" && p.Type != templates.TInt && !rx.MatchString(fmt.Sprint(p.Default)) {
				l.add(Error, "pattern-default", at, "the default does not match the pattern")
			}
		}
		if strings.TrimSpace(p.When) != "" {
			w, err := templates.ParseWhen(p.When)
			if err != nil {
				l.add(Error, "when-syntax", at, "when %q: %v", p.When, err)
				continue
			}
			for _, r := range w.Refs() {
				switch {
				case r == p.Name:
					l.add(Error, "when-self", at, "a parameter cannot depend on itself")
				case !t.HasParam(r):
					l.add(Error, "when-unknown", at, "when refers to %q, which is not a parameter", r)
				default:
					graph[p.Name] = append(graph[p.Name], r)
				}
			}
			if p.Required {
				l.add(Info, "when-required", at, "a required parameter that can be hidden is only required while it is shown")
			}
		}
	}
	for name := range graph {
		if cyc(graph, name, name, map[string]bool{}) {
			l.add(Error, "when-cycle", "params."+name, "the when conditions depend on each other in a circle")
		}
	}
}

func (l *linter) checkRange(p templates.Param, v float64, at string) {
	if p.Min != nil && v < *p.Min || p.Max != nil && v > *p.Max {
		l.add(Error, "int-default", at, "the default is outside min and max")
	}
}

func cyc(g map[string][]string, from, target string, seen map[string]bool) bool {
	for _, n := range g[from] {
		if n == target {
			return true
		}
		if !seen[n] {
			seen[n] = true
			if cyc(g, n, target, seen) {
				return true
			}
		}
	}
	return false
}

func (l *linter) references() {
	used := map[string]bool{}
	for _, k := range l.scriptKeys() {
		vars, conds := templates.Refs(l.t.Scripts[k])
		for _, v := range vars {
			used[v] = true
			if !l.t.HasParam(v) && !templates.IsReserved(v) {
				l.add(Error, "ref-unknown", "scripts."+k, "{{%s}} is not a declared parameter", v)
			}
		}
		for _, c := range conds {
			used[c] = true
			if !l.t.HasParam(c) {
				l.add(Error, "ref-unknown", "scripts."+k, "{{#if %s}} is not a declared parameter", c)
			}
		}
		if strings.Count(l.t.Scripts[k], "{{#if") != strings.Count(l.t.Scripts[k], "{{/if}}") {
			l.add(Error, "if-unbalanced", "scripts."+k, "{{#if}} and {{/if}} do not match (blocks cannot be nested)")
		}
	}
	for _, p := range l.t.Params {
		if !used[p.Name] && len(l.t.Scripts) > 0 {
			l.add(Warning, "param-unused", "params."+p.Name, "no script uses this parameter")
		}
	}
}

func (l *linter) variants() []map[string]any {
	base := l.t.SampleValues()
	out := []map[string]any{base}
	hasBool := false
	on := map[string]any{}
	for k, v := range base {
		on[k] = v
	}
	for _, p := range l.t.Params {
		if p.Type == templates.TBool {
			on[p.Name] = true
			hasBool = true
		}
	}
	if hasBool {
		out = append(out, on)
	}
	return out
}

func (l *linter) scripts(rules *risk.Rules) {
	declared, derr := risk.ParseLevel(l.t.Risk)
	for _, k := range l.scriptKeys() {
		raw := l.t.Scripts[k]
		at := "scripts." + k
		win := k == "windows"
		var first string
		for i, vals := range l.variants() {
			out, err := l.t.RenderRaw(raw, vals, win)
			if err != nil {
				l.add(Error, "render", at, "%v", err)
				break
			}
			if i > 0 && out == first {
				continue
			}
			if i == 0 {
				first = out
			}
			if !win {
				if msg := shellSyntax(out); msg != "" {
					l.add(Error, "shell-syntax", at, "%s", msg)
					break
				}
			}
			if derr == nil {
				if actual := rules.Classify(out); actual > declared {
					if i == 0 {
						l.add(Error, "risk-too-low", at, "declared risk is %s but the risk rules rate this script %s", declared, actual)
					} else {
						l.add(Warning, "risk-optional", at, "with the optional switches on, the risk rules rate this script %s, above the declared %s", actual, declared)
					}
				}
			}
		}
		l.hygiene(k, raw)
	}
}

func shellSyntax(script string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-n")
	cmd.Stdin = strings.NewReader(script)
	var buf bytes.Buffer
	cmd.Stderr, cmd.Stdout = &buf, &buf
	if err := cmd.Run(); err != nil {
		if _, ok := err.(*exec.Error); ok {
			return "" // no sh on this machine: nothing to check with
		}
		return strings.TrimSpace(strings.ReplaceAll(buf.String(), "sh: ", ""))
	}
	return ""
}

var heredocStart = regexp.MustCompile(`<<-?\s*(?:'([A-Za-z_][A-Za-z0-9_]*)'|"([A-Za-z_][A-Za-z0-9_]*)"|([A-Za-z_][A-Za-z0-9_]*))`)

// stripHeredocs drops the bodies of here-documents: text a script writes into a file (a script, a unit, a cron
// file) is data, not commands the script runs, so `needs` must not be derived from it.
func stripHeredocs(s string) string {
	var out []string
	end := ""
	for _, ln := range strings.Split(s, "\n") {
		if end != "" {
			if strings.TrimSpace(ln) == end {
				end = ""
			}
			continue
		}
		out = append(out, ln)
		if m := heredocStart.FindStringSubmatch(ln); m != nil {
			end = m[1] + m[2] + m[3]
		}
	}
	return strings.Join(out, "\n")
}

func stripComments(s string) string {
	var out []string
	for _, ln := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "#") {
			continue
		}
		out = append(out, ln)
	}
	return strings.Join(out, "\n")
}

func (l *linter) hygiene(key, raw string) {
	at := "scripts." + key
	body := stripComments(raw)
	if privKey.MatchString(body) {
		l.add(Error, "secret-in-script", at, "a private key is written into the script: take it as a secret parameter")
	}
	for _, m := range secretLine.FindAllStringSubmatch(body, -1) {
		l.add(Warning, "secret-in-script", at, "%q looks like a credential written into the script: use a secret parameter", strings.TrimSpace(m[0]))
		break
	}
	if key == "windows" {
		return
	}
	if sudoRx.MatchString(body) {
		l.add(Warning, "sudo", at, "do not call sudo: set root: true and the app runs the script as root when the login user is allowed to")
	}
	if interact.MatchString(body) {
		l.add(Error, "interactive", at, "the script starts an interactive program (editor, pager, top...): it has no terminal")
	}
	for _, ln := range strings.Split(body, "\n") {
		if m := pkgInstall.FindString(ln); m != "" && !yesFlag.MatchString(ln) {
			l.add(Warning, "no-yes", at, "%q may ask for confirmation: add -y (and DEBIAN_FRONTEND=noninteractive)", strings.TrimSpace(m))
			break
		}
	}
	if !l.t.Root && (needsRoot.MatchString(body) || writesSys.MatchString(body)) {
		l.add(Warning, "needs-root", at, "the script changes the system but the manifest does not say root: true")
	}
}

func (l *linter) effects() {
	e := l.t.Effects
	if e != nil {
		for i, p := range e.Ports {
			if !portRx.MatchString(p) && !refRx.MatchString(p) {
				l.add(Error, "effects-port", fmt.Sprintf("effects.ports[%d]", i), "%q is not a port (443, 443/tcp, 8000-8010 or {{param}})", p)
			} else if refs := refName(p); refs != "" && !l.t.HasParam(refs) {
				l.add(Error, "effects-ref", fmt.Sprintf("effects.ports[%d]", i), "{{%s}} is not a declared parameter", refs)
			}
		}
		for i, f := range e.Files {
			if !strings.HasPrefix(f, "/") && !strings.HasPrefix(f, "~/") && !strings.HasPrefix(f, "{{") {
				l.add(Error, "effects-file", fmt.Sprintf("effects.files[%d]", i), "%q: use an absolute path", f)
			}
		}
		for i, s := range e.Services {
			if !serviceRx.MatchString(s) {
				l.add(Error, "effects-service", fmt.Sprintf("effects.services[%d]", i), "%q is not a service name", s)
			}
		}
		if !e.Empty() {
			if d, err := risk.ParseLevel(l.t.Risk); err == nil && d == risk.Low {
				l.add(Error, "effects-risk", "effects", "a command that opens ports, writes files or manages services is not low risk")
			}
		}
	}
	var all strings.Builder
	for _, k := range l.scriptKeys() {
		all.WriteString(stripComments(l.t.Scripts[k]) + "\n")
	}
	body := all.String()
	if firewall.MatchString(body) && (e == nil || len(e.Ports) == 0) {
		l.add(Warning, "effects-ports-missing", "effects.ports", "the script changes the firewall: declare the ports it opens")
	}
	if svcAction.MatchString(body) && (e == nil || len(e.Services) == 0) {
		l.add(Warning, "effects-services-missing", "effects.services", "the script starts, stops or enables services: declare them")
	}
	if writesSys.MatchString(body) && (e == nil || len(e.Files) == 0) {
		l.add(Warning, "effects-files-missing", "effects.files", "the script writes files under /etc, /usr, /opt or /var: declare them")
	}
}

func refName(s string) string {
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/tcp"), "/udp")
	if strings.HasPrefix(s, "{{") && strings.HasSuffix(s, "}}") {
		return strings.TrimSpace(s[2 : len(s)-2])
	}
	return ""
}

func (l *linter) needs() {
	declared := map[string]bool{}
	for i, n := range l.t.Needs {
		if !needRx.MatchString(n) {
			l.add(Error, "needs-syntax", fmt.Sprintf("needs[%d]", i), "%q: use a program name, or alternatives like curl|wget", n)
			continue
		}
		for _, alt := range strings.Split(n, "|") {
			declared[alt] = true
		}
	}
	var all strings.Builder
	for _, k := range l.scriptKeys() {
		if k != "windows" {
			all.WriteString(stripHeredocs(stripComments(l.t.Scripts[k])) + "\n")
		}
	}
	body := all.String()
	for _, c := range commandNeeds {
		if c.rx.MatchString(body) && !declared[c.need] {
			l.add(Warning, "needs-missing", "needs", "the script uses %s: add it to needs", c.need)
		}
	}
}

func (l *linter) result() {
	var with, without []string
	for _, k := range l.scriptKeys() {
		s := l.t.Scripts[k]
		switch {
		case strings.Contains(s, Marker):
			with = append(with, k)
			for _, ln := range strings.Split(s, "\n") {
				if strings.Contains(ln, Marker) && !strings.Contains(ln, `"ok"`) && !strings.Contains(ln, `\"ok\"`) && !strings.Contains(ln, "$") {
					l.add(Warning, "result-ok", "scripts."+k, "the result line has no \"ok\" field: %s", strings.TrimSpace(ln))
				}
			}
		case strings.Contains(s, "__VPSM_XRAY__"):
			with = append(with, k)
			l.add(Info, "result-legacy", "scripts."+k, "__VPSM_XRAY__ is the legacy result line, accepted for the Xray command only: use %s", Marker)
		default:
			without = append(without, k)
		}
	}
	switch {
	case len(with) > 0 && len(without) > 0:
		l.add(Warning, "result-inconsistent", "scripts", "scripts %s end with a result line but %s do not", strings.Join(with, ", "), strings.Join(without, ", "))
	case len(with) == 0 && l.t.Result:
		l.add(Error, "result-missing", "result", "the manifest says result: true but no script prints %s", Marker)
	case len(with) > 0 && !l.t.Result:
		l.add(Info, "result-undeclared", "result", "scripts print a result line: add result: true so the app expects it")
	}
}

// CheckOutput lints a sample of what a script would print: is there a result line, does it parse, are its blocks
// complete. It is how an author tests the result JSON without running anything.
func CheckOutput(out string) []Finding {
	var fs []Finding
	b := []byte(out)
	if !Has(b) {
		return []Finding{{Severity: Error, Code: "result-absent", Where: "output", Message: "no " + Marker + " line with valid JSON in the sample output"}}
	}
	r, _ := Parse(b, "203.0.113.1", "sample")
	for _, p := range r.Problems() {
		fs = append(fs, Finding{Severity: Error, Code: "result-block", Where: "output", Message: p})
	}
	last := ""
	for _, ln := range strings.Split(strings.TrimRight(out, "\n \r"), "\n") {
		last = ln
	}
	if !strings.Contains(last, Marker) && !strings.Contains(last, "__VPSM_XRAY__") {
		fs = append(fs, Finding{Severity: Warning, Code: "result-not-last", Where: "output", Message: "the result line is not the last line of the output"})
	}
	return fs
}
