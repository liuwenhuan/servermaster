package plugin

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

// Severity of a finding. An error means the plugin must not be installed or enabled as it is.
type Severity string

const (
	SevError Severity = "error"
	SevWarn  Severity = "warn"
	SevInfo  Severity = "info"
)

// Finding is one thing the checks found. Code is stable (tests and the interface match on it); Where points into
// the manifest ("actions.dns_list.steps.z.request.url"); Message is for the author, in English.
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
		if f.Severity == SevError {
			return true
		}
	}
	return false
}

// ValidationError is returned by Compile for a manifest with errors.
type ValidationError struct{ Findings []Finding }

func (e *ValidationError) Error() string {
	var b strings.Builder
	b.WriteString("plugin manifest is not valid:")
	n := 0
	for _, f := range e.Findings {
		if f.Severity == SevError {
			b.WriteString("\n  " + f.String())
			if n++; n >= 8 {
				b.WriteString("\n  …")
				break
			}
		}
	}
	return b.String()
}

// Limits.
const (
	MaxActions        = 200
	MaxSettings       = 50
	MaxParams         = 30
	MaxStepsPerRun    = 10
	MaxPreviewSteps   = 5
	MaxRequestsPerRun = 50 // pages included
)

var forbiddenHeaders = map[string]bool{
	"authorization": true, "proxy-authorization": true, "cookie": true, "set-cookie": true, "host": true,
	"content-length": true, "transfer-encoding": true, "connection": true, "upgrade": true, "te": true, "trailer": true,
}

var headerRx = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

type fnd struct{ list []Finding }

func (f *fnd) add(sev Severity, code, where, format string, a ...any) {
	f.list = append(f.list, Finding{sev, code, where, fmt.Sprintf(format, a...)})
}
func (f *fnd) err(code, where, format string, a ...any)  { f.add(SevError, code, where, format, a...) }
func (f *fnd) warn(code, where, format string, a ...any) { f.add(SevWarn, code, where, format, a...) }

// hostKey normalizes a host or host:port: lower case, no trailing dot, the default port dropped.
func hostKey(h string) string {
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	return strings.TrimSuffix(h, ":443")
}

// tctx says what the templates of one place may refer to.
type tctx struct {
	roots  map[string]bool
	params map[string]*ParamSpec
	steps  map[string]bool
}

type vstate struct {
	m          *Manifest
	f          *fnd
	hosts      map[string]bool // permitted hosts (hostKey)
	usedHosts  map[string]bool
	settings   map[string]*Setting
	secretPerm map[string]bool
	secretUsed map[string]bool
}

// Validate checks a manifest against every rule of the plugin specification. Errors make the plugin unusable;
// warnings are advice. The manifest should have been through Parse (defaults filled in).
func Validate(m *Manifest) []Finding {
	f := &fnd{}
	v := &vstate{m: m, f: f, hosts: map[string]bool{}, usedHosts: map[string]bool{}, settings: map[string]*Setting{}, secretPerm: map[string]bool{}, secretUsed: map[string]bool{}}
	v.header()
	v.permissions()
	v.settingsCheck()
	v.auth()
	v.healthcheck()
	names := map[string]bool{}
	if len(m.Actions) == 0 {
		f.err("actions.empty", "actions", "a plugin needs at least one action")
	}
	if len(m.Actions) > MaxActions {
		f.err("actions.too_many", "actions", "at most %d actions", MaxActions)
	}
	for i := range m.Actions {
		a := &m.Actions[i]
		where := "actions." + a.Name
		if names[a.Name] {
			f.err("action.duplicate", where, "two actions are named %q", a.Name)
		}
		names[a.Name] = true
		v.action(a, where)
	}
	for h := range v.hosts {
		if !v.usedHosts[h] {
			f.warn("network.unused", "permissions.network", "host %s is declared but no request goes to it", h)
		}
	}
	for k := range v.secretPerm {
		if !v.secretUsed[k] {
			f.warn("secret.unused", "permissions.secrets", "secret %q is declared but used nowhere", k)
		}
	}
	return f.list
}

func (v *vstate) header() {
	m, f := v.m, v.f
	if m.API != APIVersion {
		f.err("api.unsupported", "api", "api must be %d (got %d)", APIVersion, m.API)
	}
	if !idRx.MatchString(m.ID) {
		f.err("id.invalid", "id", "id %q must be 2-32 characters: lowercase letters, digits, hyphens, starting with a letter", m.ID)
	} else if slices.Contains(ReservedIDs, m.ID) {
		f.err("id.reserved", "id", "id %q is the domain of an action of the app", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" {
		f.err("name.missing", "name", "name is required")
	}
	if !versionRx.MatchString(m.Version) {
		f.err("version.invalid", "version", "version %q is not a semantic version (1.2.3)", m.Version)
	}
	if m.MinApp != "" && !versionRx.MatchString(m.MinApp) {
		f.err("min_app.invalid", "min_app", "min_app %q is not a semantic version", m.MinApp)
	}
	if strings.TrimSpace(m.Description) == "" {
		f.warn("description.missing", "description", "a description helps the user decide")
	}
	if m.Homepage != "" {
		if u, err := url.Parse(m.Homepage); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
			f.warn("homepage.invalid", "homepage", "homepage should be an http(s) address")
		}
	}
	if !slices.Contains([]string{"single", "multiple"}, m.Profiles) {
		f.err("profiles.invalid", "profiles", "profiles must be single or multiple")
	}
	if !slices.Contains([]string{"http", "process"}, m.Runtime) {
		f.err("runtime.invalid", "runtime", "runtime must be http or process")
	}
	if m.Sandbox != "" && !slices.Contains([]string{"none", "strict"}, m.Sandbox) {
		f.err("sandbox.invalid", "sandbox", "sandbox must be none or strict")
	}
	if m.ThirdPartyCode && len(m.ThirdPartySources) == 0 {
		f.err("third_party.sources_missing", "third_party_sources", "third_party_code needs third_party_sources: where the code comes from")
	}
	for _, s := range m.ThirdPartySources {
		if u, err := url.Parse(s); err != nil || u.Scheme != "https" || u.Host == "" {
			f.err("third_party.source_invalid", "third_party_sources", "%q is not an https address", s)
		}
	}
	if len(m.ThirdPartySources) > 0 && !m.ThirdPartyCode {
		f.warn("third_party.flag_missing", "third_party_code", "third_party_sources is given but third_party_code is not true")
	}
	if m.Runtime == "process" && !HasProcess(m) {
		f.warn("runtime.no_process_action", "runtime", "runtime is process but no action has run: process")
	}
}

func (v *vstate) permissions() {
	m, f := v.m, v.f
	for _, h := range m.Permissions.Network {
		k := hostKey(h)
		if !hostRx.MatchString(k) && !hostRx.MatchString(k+":443") {
			f.err("network.host_invalid", "permissions.network", "%q is not a host name (no scheme, path, wildcard or IP address; host or host:port)", h)
			continue
		}
		if net.ParseIP(strings.Split(k, ":")[0]) != nil {
			f.err("network.host_invalid", "permissions.network", "%q is an IP address", h)
			continue
		}
		v.hosts[k] = true
	}
	if HasProcess(m) && !m.Permissions.Process {
		f.err("permission.process_missing", "permissions.process", "actions run a process: declare permissions.process: true")
	}
	if m.Permissions.Process && !HasProcess(m) {
		f.warn("permission.process_unused", "permissions.process", "permissions.process is declared but no action runs a process")
	}
	for _, s := range m.Permissions.Secrets {
		v.secretPerm[s] = true
	}
}

func (v *vstate) settingsCheck() {
	m, f := v.m, v.f
	if len(m.Settings) > MaxSettings {
		f.err("settings.too_many", "settings", "at most %d settings", MaxSettings)
	}
	for i := range m.Settings {
		s := &m.Settings[i]
		w := "settings." + s.Key
		if !nameRx.MatchString(s.Key) {
			f.err("setting.key_invalid", w, "key %q must be lowercase letters, digits, underscores", s.Key)
			continue
		}
		if _, dup := v.settings[s.Key]; dup {
			f.err("setting.duplicate", w, "two settings are named %q", s.Key)
		}
		v.settings[s.Key] = s
		if strings.TrimSpace(s.Label) == "" {
			f.err("setting.label_missing", w, "label is required")
		}
		switch s.Type {
		case "string", "secret", "bool", "int":
		case "choice":
			if len(s.Choices) == 0 {
				f.err("setting.choices_missing", w, "a choice setting needs choices")
			}
		default:
			f.err("setting.type_invalid", w, "type %q is not one of string, secret, bool, int, choice", s.Type)
		}
		if s.Type == "secret" {
			if s.Default != nil {
				f.err("setting.secret_default", w, "a secret has no default")
			}
			if !v.secretPerm[s.Key] {
				f.err("secret.undeclared", w, "secret %q must be listed in permissions.secrets", s.Key)
			}
			if strings.TrimSpace(s.Help) == "" {
				f.warn("help.missing", w, "a secret needs help: where does the user get it and which permissions does it need")
			}
		}
		if s.Default != nil {
			switch s.Type {
			case "string":
				if _, ok := s.Default.(string); !ok {
					f.err("setting.default_type", w, "default must be a string")
				}
			case "bool":
				if _, ok := s.Default.(bool); !ok {
					f.err("setting.default_type", w, "default must be true or false")
				}
			case "int":
				if _, ok := s.Default.(int); !ok {
					f.err("setting.default_type", w, "default must be an integer")
				}
			case "choice":
				if d, ok := s.Default.(string); !ok || !slices.Contains(s.Choices, d) {
					f.err("setting.default_type", w, "default must be one of the choices")
				}
			}
		}
	}
	for k := range v.secretPerm {
		if s, ok := v.settings[k]; !ok || s.Type != "secret" {
			f.err("secret.not_a_setting", "permissions.secrets", "%q is not a setting of type secret", k)
		}
	}
}

// secretKeys is the set of settings of type secret.
func (v *vstate) isSecret(k string) bool { s, ok := v.settings[k]; return ok && s.Type == "secret" }

func (v *vstate) auth() {
	m, f := v.m, v.f
	for i, r := range m.Auth {
		w := fmt.Sprintf("auth.%d", i)
		k := hostKey(r.Host)
		if !v.hosts[k] {
			f.err("auth.host_undeclared", w, "auth host %q is not in permissions.network", r.Host)
		}
		if !headerRx.MatchString(r.Header) || strings.EqualFold(r.Header, "host") || strings.EqualFold(r.Header, "content-length") {
			f.err("auth.header_invalid", w, "%q is not a usable header name", r.Header)
		}
		v.checkTemplate(r.Value, w+".value", tctx{roots: map[string]bool{"secret": true, "settings": true}}, true)
	}
}

func (v *vstate) healthcheck() {
	h := v.m.Healthcheck
	if h == nil {
		return
	}
	f := v.f
	m := strings.ToUpper(h.Request.Method)
	if m != "GET" && m != "HEAD" {
		f.err("healthcheck.not_read_only", "healthcheck", "the connection test must be GET or HEAD")
	}
	v.request(h.Request, "healthcheck.request", tctx{roots: map[string]bool{"settings": true, "account": true}}, false)
	if h.Expect != nil && !pathOK(h.Expect.Path) {
		f.err("healthcheck.path_invalid", "healthcheck.expect.path", "bad path %q", h.Expect.Path)
	}
	for i, p := range h.Fallback {
		w := fmt.Sprintf("healthcheck.fallback[%d]", i)
		if m := strings.ToUpper(p.Request.Method); m != "GET" && m != "HEAD" {
			f.err("healthcheck.not_read_only", w, "the connection test must be GET or HEAD")
		}
		v.request(p.Request, w+".request", tctx{roots: map[string]bool{"settings": true, "account": true}}, false)
		if p.Expect != nil && !pathOK(p.Expect.Path) {
			f.err("healthcheck.path_invalid", w+".expect.path", "bad path %q", p.Expect.Path)
		}
	}
	for i, d := range h.Details {
		w := fmt.Sprintf("healthcheck.details[%d]", i)
		if m := strings.ToUpper(d.Request.Method); m != "GET" && m != "HEAD" {
			f.err("healthcheck.not_read_only", w, "the connection test must be GET or HEAD")
		}
		v.request(d.Request, w+".request", tctx{roots: map[string]bool{"settings": true, "account": true}}, false)
		if strings.TrimSpace(d.Label) == "" || !pathOK(d.Path) || d.Path == "" {
			f.err("healthcheck.path_invalid", w, "a detail needs a label and a path")
		}
		if d.Filter != nil {
			v.filterSpec(d.Filter, w+".filter", tctx{roots: map[string]bool{"settings": true, "account": true}})
		}
		if !pathOK(d.Distinct) {
			f.err("healthcheck.path_invalid", w+".distinct", "bad path %q", d.Distinct)
		}
	}
}

func (v *vstate) action(a *ActionSpec, where string) {
	f := v.f
	if !nameRx.MatchString(a.Name) {
		f.err("action.name_invalid", where, "action name %q must be lowercase letters, digits, underscores", a.Name)
	}
	if strings.TrimSpace(a.Summary) == "" {
		f.err("summary.missing", where, "summary (English, one sentence) is required: it is what the model reads")
	}
	if strings.TrimSpace(a.Describe) == "" {
		f.err("describe.missing", where, "describe (the line the user approves) is required")
	}
	if a.Risk != "" {
		lv, err := risk.ParseLevel(a.Risk)
		if err != nil {
			f.err("risk.invalid", where+".risk", "risk must be low, medium or high")
		} else if floor := RiskFloor(a); lv < floor {
			f.err("risk.below_floor", where+".risk", "risk %s is below %s, the lowest for the methods this action uses", lv, floor)
		}
	}
	// parameters
	pm := map[string]*ParamSpec{}
	if len(a.Params) > MaxParams {
		f.err("params.too_many", where, "at most %d parameters", MaxParams)
	}
	for i := range a.Params {
		p := &a.Params[i]
		pw := where + ".params." + p.Name
		switch {
		case !nameRx.MatchString(p.Name):
			f.err("param.name_invalid", pw, "parameter name %q must be lowercase letters, digits, underscores", p.Name)
		case p.Name == "account" || p.Name == "op":
			f.err("param.reserved", pw, "%q is reserved", p.Name)
		case pm[p.Name] != nil:
			f.err("param.duplicate", pw, "two parameters are named %q", p.Name)
		}
		pm[p.Name] = p
		switch p.Type {
		case "string", "int", "number", "bool", "strings", "object":
		case "choice":
			if len(p.Choices) == 0 {
				f.err("param.choices_missing", pw, "a choice parameter needs choices")
			}
		case "secret":
			f.err("param.secret", pw, "an action takes no secret parameter: secrets are settings the user fills in")
		default:
			f.err("param.type_invalid", pw, "type %q is not one of string, int, number, bool, choice, strings, object", p.Type)
		}
		if strings.TrimSpace(p.Desc) == "" {
			f.warn("param.desc_missing", pw, "desc (English) tells the model what to pass")
		}
		if p.Pattern != "" {
			if _, err := regexp.Compile(p.Pattern); err != nil {
				f.err("param.pattern_invalid", pw, "pattern: %v", err)
			}
		}
		if p.Required && p.Default != nil {
			f.warn("param.required_default", pw, "a required parameter never uses its default")
		}
		if p.Default != nil && !defaultFits(p) {
			f.err("param.default_type", pw, "default does not fit the type %s", p.Type)
		}
	}
	switch a.Run {
	case "http":
		v.httpAction(a, where, pm)
	case "process":
		v.processAction(a, where)
	default:
		f.err("run.invalid", where+".run", "run must be http or process")
	}
	ctx := tctx{roots: map[string]bool{"params": true, "account": true}, params: pm}
	v.checkTemplate(a.Describe, where+".describe", ctx, false)
}

func defaultFits(p *ParamSpec) bool {
	switch p.Type {
	case "string":
		_, ok := p.Default.(string)
		return ok
	case "int":
		_, ok := p.Default.(int)
		return ok
	case "number":
		switch p.Default.(type) {
		case int, float64:
			return true
		}
		return false
	case "bool":
		_, ok := p.Default.(bool)
		return ok
	case "choice":
		s, ok := p.Default.(string)
		return ok && slices.Contains(p.Choices, s)
	}
	return true
}

func (v *vstate) httpAction(a *ActionSpec, where string, pm map[string]*ParamSpec) {
	f := v.f
	if a.Process != nil {
		f.err("action.process_section", where+".process", "an http action has no process section")
	}
	if len(a.Steps) == 0 {
		f.err("steps.empty", where+".steps", "an http action needs at least one step")
	}
	if len(a.Steps) > MaxStepsPerRun {
		f.err("steps.too_many", where+".steps", "at most %d steps", MaxStepsPerRun)
	}
	seen := map[string]bool{}
	// preview steps run first and are visible to the later steps
	if a.Preview != nil {
		pv := a.Preview
		pw := where + ".preview"
		if len(pv.Steps) == 0 || len(pv.Steps) > MaxPreviewSteps {
			f.err("preview.steps", pw, "a preview has 1 to %d steps", MaxPreviewSteps)
		}
		if RiskFloor(a) == risk.Low {
			f.warn("preview.useless", pw, "a read-only action needs no preview")
		}
		for i := range pv.Steps {
			s := &pv.Steps[i]
			if m := strings.ToUpper(s.Request.Method); m != "GET" && m != "HEAD" {
				f.err("preview.not_read_only", pw+".steps."+s.ID, "a preview only reads: GET or HEAD")
			}
			v.step(s, pw+".steps."+s.ID, pm, seen)
		}
		v.resultSpec(&pv.Show, pw+".show", pm, seen, true)
		if len(pv.Show.Fields) == 0 {
			f.warn("preview.no_fields", pw+".show", "show.fields keeps the preview short: list what identifies the object")
		}
	} else {
		for _, s := range a.Steps {
			if stepFloor(s.Request) == risk.High {
				f.warn("preview.missing", where, "a delete should have a preview that shows the real object the user is approving")
				break
			}
		}
	}
	for i := range a.Steps {
		s := &a.Steps[i]
		v.step(s, where+".steps."+s.ID, pm, seen)
	}
	if a.Result != nil {
		v.resultSpec(a.Result, where+".result", pm, seen, false)
	} else if RiskFloor(a) == risk.Low && len(a.Steps) > 0 {
		f.warn("result.missing", where, "without result the action returns only {ok:true}: map the fields the model needs")
	}
}

func (v *vstate) step(s *Step, where string, pm map[string]*ParamSpec, seen map[string]bool) {
	f := v.f
	if !nameRx.MatchString(s.ID) {
		f.err("step.id_invalid", where, "step id %q must be lowercase letters, digits, underscores", s.ID)
	}
	if seen[s.ID] {
		f.err("step.duplicate", where, "two steps are named %q", s.ID)
	}
	ctx := tctx{roots: map[string]bool{"params": true, "steps": true, "settings": true, "account": true}, params: pm, steps: seen}
	v.request(s.Request, where+".request", ctx, true)
	if s.Pick != "" && !pathOK(s.Pick) {
		f.err("step.pick_invalid", where+".pick", "bad path %q", s.Pick)
	}
	if s.ErrorPath != "" && !pathOK(s.ErrorPath) {
		f.err("step.error_path_invalid", where+".error_path", "bad path %q", s.ErrorPath)
	}
	if s.WhenNotFound != nil {
		if s.Pick == "" {
			f.warn("step.when_not_found_no_pick", where, "when_not_found checks the picked value: add pick")
		}
		v.checkTemplate(s.WhenNotFound.Error, where+".when_not_found.error", ctx, false)
	}
	if s.Filter != nil {
		v.filterSpec(s.Filter, where+".filter", ctx)
	}
	if p := s.Paginate; p != nil {
		if m := strings.ToUpper(s.Request.Method); m != "GET" {
			f.err("paginate.method", where+".paginate", "only a GET is paginated")
		}
		if !nameRx.MatchString(p.PageParam) {
			f.err("paginate.page_param", where+".paginate", "page_param is required")
		}
		if p.PerPageParam != "" && !nameRx.MatchString(p.PerPageParam) {
			f.err("paginate.per_page_param", where+".paginate", "bad per_page_param")
		}
		if p.PerPage < 1 || p.PerPage > 1000 {
			f.err("paginate.per_page", where+".paginate", "per_page must be 1-1000")
		}
		if p.MaxPages < 1 || p.MaxPages > 20 {
			f.err("paginate.max_pages", where+".paginate", "max_pages must be 1-20")
		}
		if !pathOK(p.Items) || !pathOK(p.TotalPages) {
			f.err("paginate.path", where+".paginate", "bad items or total_pages path")
		}
		if s.Pick != "" && !strings.HasPrefix(s.Pick, p.Items) {
			f.warn("paginate.pick_outside", where, "pick is not under the paginated list %q", p.Items)
		}
	}
	seen[s.ID] = true
}

func (v *vstate) request(r Request, where string, ctx tctx, allowBody bool) {
	f := v.f
	switch strings.ToUpper(r.Method) {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE":
	default:
		f.err("request.method_invalid", where+".method", "method %q is not one of GET, HEAD, POST, PUT, PATCH, DELETE", r.Method)
	}
	if r.GraphQLRead && !graphqlReadOK(r) {
		f.err("graphql.invalid", where+".graphql_read", "graphql needs a POST whose body.query is a literal query: no template, no mutation or subscription")
	}
	v.checkURL(r.URL, where+".url", ctx)
	for k, val := range r.Query {
		if !nameRxLoose.MatchString(k) {
			f.err("request.query_key", where+".query", "bad query key %q", k)
		}
		v.walkValue(val, where+".query."+k, ctx)
	}
	for k, val := range r.Headers {
		hw := where + ".headers." + k
		lk := strings.ToLower(k)
		if !headerRx.MatchString(k) {
			f.err("request.header_invalid", hw, "bad header name %q", k)
		}
		if forbiddenHeaders[lk] {
			f.err("request.header_credential", hw, "header %s is set by the engine or by auth: credentials go to the auth section", k)
		}
		for _, a := range v.m.Auth {
			if strings.EqualFold(a.Header, k) {
				f.err("request.header_credential", hw, "header %s is an auth header", k)
			}
		}
		if strings.ContainsAny(val, "\r\n") {
			f.err("request.header_newline", hw, "a header value has no line breaks")
		}
		v.checkTemplate(val, hw, ctx, false)
	}
	if r.Body != nil {
		m := strings.ToUpper(r.Method)
		if m == "GET" || m == "HEAD" {
			f.err("request.body_on_get", where+".body", "%s has no body", m)
		}
		v.walkValue(r.Body, where+".body", ctx)
	}
}

var nameRxLoose = regexp.MustCompile(`^[A-Za-z0-9_.\[\]-]+$`)

// walkValue checks every string of a JSON-like structure as a template; keys are literal.
func (v *vstate) walkValue(x any, where string, ctx tctx) {
	switch t := x.(type) {
	case string:
		v.checkTemplate(t, where, ctx, false)
	case map[string]any:
		for k, e := range t {
			if strings.Contains(k, "{{") {
				v.f.err("template.in_key", where, "keys are literal; %q has a template", k)
			}
			v.walkValue(e, where+"."+k, ctx)
		}
	case []any:
		for i, e := range t {
			v.walkValue(e, fmt.Sprintf("%s.%d", where, i), ctx)
		}
	}
}

func (v *vstate) checkURL(raw, where string, ctx tctx) {
	f := v.f
	const pre = "https://"
	if !strings.HasPrefix(raw, pre) {
		if strings.HasPrefix(strings.ToLower(raw), "http://") {
			f.err("url.not_https", where, "only https is allowed")
		} else {
			f.err("url.not_literal_https", where, "the url must start with https:// and a literal host (templates only after the host)")
		}
		return
	}
	rest := raw[len(pre):]
	end := strings.IndexAny(rest, "/?#")
	auth := rest
	if end >= 0 {
		auth = rest[:end]
	}
	if strings.Contains(auth, "{{") {
		f.err("url.host_template", where, "the host of a url is literal: no template before the first /")
		return
	}
	if strings.ContainsAny(auth, "@\\ ") {
		f.err("url.host_invalid", where, "bad host %q", auth)
		return
	}
	k := hostKey(auth)
	if !v.hosts[k] {
		f.err("url.host_undeclared", where, "host %q is not in permissions.network", auth)
		return
	}
	v.usedHosts[k] = true
	v.checkTemplate(raw, where, ctx, false)
}

// checkTemplate parses a template and checks its references against what the place may refer to.
func (v *vstate) checkTemplate(s, where string, ctx tctx, auth bool) {
	f := v.f
	t, err := ParseTemplate(s)
	if err != nil {
		f.err("template.syntax", where, "%v", err)
		return
	}
	for _, r := range t.Refs() {
		if r.Root == "now" || r.Root == "today" {
			continue
		}
		if !ctx.roots[r.Root] {
			if r.Root == "secret" {
				f.err("secret.outside_auth", where, "{{%s}}: secrets can be used only in the auth section", r)
			} else {
				f.err("template.root_not_allowed", where, "{{%s}} cannot be used here", r)
			}
			continue
		}
		switch r.Root {
		case "params":
			if ctx.params[r.Path[0]] == nil {
				f.err("template.unknown_param", where, "{{%s}}: no such parameter", r)
			}
		case "steps":
			if !ctx.steps[r.Path[0]] {
				f.err("template.unknown_step", where, "{{%s}}: no earlier step with this id", r)
			}
		case "settings":
			st, ok := v.settings[r.Path[0]]
			switch {
			case !ok:
				f.err("template.unknown_setting", where, "{{%s}}: no such setting", r)
			case st.Type == "secret":
				f.err("secret.outside_auth", where, "{{%s}} is a secret: use {{secret.%s}} in the auth section", r, r.Path[0])
			}
		case "secret":
			if !v.isSecret(r.Path[0]) {
				f.err("template.unknown_secret", where, "{{%s}}: no such secret setting", r)
			} else {
				v.secretUsed[r.Path[0]] = true
			}
		}
	}
}

func (v *vstate) filterSpec(fl *Filter, where string, ctx tctx) {
	f := v.f
	if len(fl.Paths) == 0 {
		f.err("filter.paths", where, "a filter needs paths")
	}
	for _, p := range append([]string{fl.Items, fl.Show, fl.Unique}, fl.Paths...) {
		if !pathOK(p) {
			f.err("filter.path", where, "bad path %q", p)
		}
	}
	v.checkTemplate(fl.Value, where+".value", ctx, false)
	if fl.Error != "" {
		v.checkTemplate(fl.Error, where+".error", ctx, false)
	}
	if fl.Ambiguous != "" {
		v.checkTemplate(fl.Ambiguous, where+".ambiguous", ctx, false)
	}
}

func (v *vstate) resultSpec(r *ResultSpec, where string, pm map[string]*ParamSpec, steps map[string]bool, preview bool) {
	f := v.f
	if !strings.HasPrefix(r.From, "steps.") {
		f.err("result.from_invalid", where+".from", "from must be steps.<id>[.path]")
	} else {
		parts := strings.Split(r.From, ".")
		if !steps[parts[1]] || !pathOK(strings.Join(parts[1:], ".")) {
			f.err("result.from_invalid", where+".from", "from %q does not name an earlier step", r.From)
		}
	}
	for _, fl := range r.Fields {
		_, p := splitField(fl)
		if !pathOK(p) || p == "" {
			f.err("result.field_invalid", where+".fields", "bad field %q (path, or name=path)", fl)
		}
	}
	if r.Limit < 0 || r.Limit > 1000 {
		f.err("result.limit", where+".limit", "limit must be 0-1000")
	}
	if r.Summary != "" {
		v.checkTemplate(r.Summary, where+".summary", tctx{roots: map[string]bool{"params": true, "steps": true, "settings": true, "account": true}, params: pm, steps: steps}, false)
	}
	if r.Empty != "" {
		v.checkTemplate(r.Empty, where+".empty", tctx{roots: map[string]bool{"params": true, "steps": true, "settings": true, "account": true}, params: pm, steps: steps}, false)
	}
}

// splitField splits "name=path" or "path" into the output name and the path.
func splitField(s string) (name, p string) {
	if i := strings.Index(s, "="); i >= 0 {
		return s[:i], s[i+1:]
	}
	parts := strings.Split(s, ".")
	return parts[len(parts)-1], s
}

func (v *vstate) processAction(a *ActionSpec, where string) {
	f := v.f
	if v.m.Runtime != "process" {
		f.err("runtime.mismatch", where+".run", "run: process needs runtime: process in the manifest")
	}
	if len(a.Steps) > 0 || a.Preview != nil {
		f.err("action.steps_with_process", where, "a process action has no steps or preview")
	}
	p := a.Process
	if p == nil {
		f.err("process.missing", where+".process", "a process action needs a process section")
		return
	}
	pw := where + ".process"
	if len(p.Command) == 0 {
		f.err("process.command_missing", pw+".command", "command: a map from platform (linux, darwin, windows, default) to argv")
	}
	for plat, argv := range p.Command {
		if !slices.Contains([]string{"linux", "darwin", "windows", "default"}, plat) {
			f.err("process.platform", pw+".command", "unknown platform %q", plat)
		}
		if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
			f.err("process.argv_empty", pw+".command."+plat, "argv is empty")
			continue
		}
		for _, x := range argv {
			if strings.Contains(x, "{{") {
				f.err("process.argv_template", pw+".command."+plat, "no templates in the command line: parameters reach the program in the request JSON")
			}
		}
		if err := checkProcPath(argv[0]); err != nil {
			f.err("process.path", pw+".command."+plat, "%v", err)
		}
	}
	if p.TimeoutS < 1 || p.TimeoutS > 600 {
		f.err("process.timeout", pw+".timeout_s", "timeout_s must be 1-600")
	}
	for _, s := range p.Secrets {
		if !v.secretPerm[s] {
			f.err("process.secret_undeclared", pw+".secrets", "secret %q is not in permissions.secrets", s)
		} else {
			v.secretUsed[s] = true
		}
	}
}

// checkProcPath: argv[0] is a bare name (an interpreter looked up in PATH) or a relative path inside the plugin.
func checkProcPath(p string) error {
	if !strings.ContainsAny(p, `/\`) {
		return nil
	}
	if strings.HasPrefix(p, "~") || path.IsAbs(strings.ReplaceAll(p, `\`, "/")) || regexp.MustCompile(`^[A-Za-z]:`).MatchString(p) {
		return errors.New("the program path must be relative to the plugin directory")
	}
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return errors.New("the program path must stay inside the plugin directory")
		}
	}
	return nil
}
