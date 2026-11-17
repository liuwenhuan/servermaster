// Package plugin is the plugin engine: it reads a plugin manifest (plugin.yaml), checks it, and compiles it into
// actions (internal/actions) that the assistant, MCP and the CLI call like any other. A declarative plugin describes
// HTTP requests with templates; the engine sends them itself (allow-listed hosts, https only, no private addresses,
// secrets injected only into the declared host), so no code of the plugin runs. A plugin of runtime "process" hands
// the call to a ProcRunner instead (internal/plugin/proc). See spec/design/plugins.md and plugins-contract.md.
package plugin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/risk"
	"gopkg.in/yaml.v3"
)

// APIVersion is the manifest interface version this engine understands.
const APIVersion = 1

// MaxManifestSize is the largest plugin.yaml accepted.
const MaxManifestSize = 256 << 10

// Manifest is plugin.yaml.
type Manifest struct {
	API         int    `yaml:"api" json:"api" desc:"Plugin interface version; must be 1."`
	ID          string `yaml:"id" json:"id" pattern:"^[a-z][a-z0-9-]{1,31}$" desc:"Lowercase letters, digits and hyphens; the domain of the actions (id.name)."`
	Name        string `yaml:"name" json:"name"`
	Version     string `yaml:"version" json:"version" pattern:"^[0-9]+\\.[0-9]+\\.[0-9]+([-+][0-9A-Za-z.-]+)?$" desc:"Semantic version."`
	Description string `yaml:"description" json:"description"`
	Author      string `yaml:"author,omitempty" json:"author,omitempty"`
	Homepage    string `yaml:"homepage,omitempty" json:"homepage,omitempty"`
	License     string `yaml:"license,omitempty" json:"license,omitempty"`
	MinApp      string `yaml:"min_app,omitempty" json:"min_app,omitempty" desc:"Oldest app version that can run the plugin."`

	Profiles          string   `yaml:"profiles,omitempty" json:"profiles,omitempty" enum:"single,multiple" desc:"Whether the user can keep several accounts (profiles) of this plugin. Default multiple."`
	Runtime           string   `yaml:"runtime,omitempty" json:"runtime,omitempty" enum:"http,process" desc:"http: declarative requests (recommended). process: actions may run a program of the plugin (third-party code)."`
	ThirdPartyCode    bool     `yaml:"third_party_code,omitempty" json:"third_party_code,omitempty" desc:"The plugin downloads or runs code that is not in the package at run time."`
	ThirdPartySources []string `yaml:"third_party_sources,omitempty" json:"third_party_sources,omitempty" desc:"https addresses that code comes from; required with third_party_code."`
	Sandbox           string   `yaml:"sandbox,omitempty" json:"sandbox,omitempty" enum:"none,strict" desc:"Reserved: strict isolates a process plugin where bwrap exists."`

	Permissions Permissions  `yaml:"permissions,omitempty" json:"permissions,omitempty"`
	Settings    []Setting    `yaml:"settings,omitempty" json:"settings,omitempty"`
	Auth        []AuthRule   `yaml:"auth,omitempty" json:"auth,omitempty"`
	Healthcheck *HealthSpec  `yaml:"healthcheck,omitempty" json:"healthcheck,omitempty"`
	Actions     []ActionSpec `yaml:"actions" json:"actions"`
}

// Permissions are declared in full; the user sees them when importing and enabling.
type Permissions struct {
	Network []string `yaml:"network,omitempty" json:"network,omitempty" desc:"Hosts the plugin may reach (https only), as host or host:port. No wildcards, no IP addresses."`
	Secrets []string `yaml:"secrets,omitempty" json:"secrets,omitempty" desc:"Keys of the settings of type secret the plugin uses."`
	Process bool     `yaml:"process,omitempty" json:"process,omitempty" desc:"The plugin runs a program on this computer (required by run: process actions)."`
}

// Setting is one field of the settings form.
type Setting struct {
	Key      string   `yaml:"key" json:"key" pattern:"^[a-z][a-z0-9_]*$"`
	Label    string   `yaml:"label" json:"label"`
	Type     string   `yaml:"type" json:"type" enum:"string,secret,bool,int,choice"`
	Required bool     `yaml:"required,omitempty" json:"required,omitempty"`
	Default  any      `yaml:"default,omitempty" json:"default,omitempty"`
	Choices  []string `yaml:"choices,omitempty" json:"choices,omitempty"`
	Help     string   `yaml:"help,omitempty" json:"help,omitempty" desc:"Markdown shown on the settings page (where to get the key, which permissions to give it)."`
}

// AuthRule puts a credential into the requests to one host. The value may use {{secret.x}} and {{settings.x}}.
type AuthRule struct {
	Host   string `yaml:"host" json:"host"`
	Header string `yaml:"header" json:"header"`
	Value  string `yaml:"value" json:"value"`
}

// HealthSpec is the read-only request behind "test connection".
type HealthSpec struct {
	Request Request `yaml:"request" json:"request"`
	Expect  *Expect `yaml:"expect,omitempty" json:"expect,omitempty"`
	// Fallback checks are tried in order when the request above is answered with an HTTP error or does not meet its
	// expectation (for example a token check endpoint that only knows one kind of token). The first one that passes
	// makes the test pass; its note is shown with the result. A network error stops at once.
	Fallback []HealthProbe `yaml:"fallback,omitempty" json:"fallback,omitempty" desc:"Further read-only checks tried in order when the request fails with an HTTP error or its expectation is not met; the first that passes makes the test pass."`
	// Details are read-only requests made after a passing test; each adds one line (label: value) to the result,
	// for example how many items the credential can see.
	Details []HealthDetail `yaml:"details,omitempty" json:"details,omitempty" desc:"Facts shown after a passing test: label and the value at path in the answer of a read-only request."`
}

// HealthProbe is one fallback check of the connection test.
type HealthProbe struct {
	Request Request `yaml:"request" json:"request"`
	Expect  *Expect `yaml:"expect,omitempty" json:"expect,omitempty"`
	Note    string  `yaml:"note,omitempty" json:"note,omitempty" desc:"Shown when this check is the one that passed."`
}

// HealthDetail is one fact of a passing connection test.
type HealthDetail struct {
	Label    string  `yaml:"label" json:"label"`
	Request  Request `yaml:"request" json:"request"`
	Path     string  `yaml:"path" json:"path" desc:"Path of the value in the answer."`
	Filter   *Filter `yaml:"filter,omitempty" json:"filter,omitempty" desc:"Applied to the answer first; a failure is shown as the value."`
	Distinct string  `yaml:"distinct,omitempty" json:"distinct,omitempty" desc:"When path is a list: show the distinct values of this field of its items."`
}

// Expect is a condition on a response body: the value at Path equals Equals (or exists when Equals is not given).
type Expect struct {
	Path   string `yaml:"path" json:"path"`
	Equals any    `yaml:"equals,omitempty" json:"equals,omitempty"`
}

// ActionSpec is one action of the plugin.
type ActionSpec struct {
	Name     string       `yaml:"name" json:"name" pattern:"^[a-z][a-z0-9_]*$"`
	Summary  string       `yaml:"summary" json:"summary" desc:"English, one sentence: what the model reads."`
	Describe string       `yaml:"describe" json:"describe" desc:"Chinese one-liner (template over params) the user is asked to approve."`
	Risk     string       `yaml:"risk,omitempty" json:"risk,omitempty" enum:"low,medium,high" desc:"Cannot be lower than the floor of the methods used."`
	Params   []ParamSpec  `yaml:"params,omitempty" json:"params,omitempty"`
	Run      string       `yaml:"run,omitempty" json:"run,omitempty" enum:"http,process"`
	Steps    []Step       `yaml:"steps,omitempty" json:"steps,omitempty"`
	Preview  *PreviewSpec `yaml:"preview,omitempty" json:"preview,omitempty"`
	Result   *ResultSpec  `yaml:"result,omitempty" json:"result,omitempty"`
	Process  *ProcessSpec `yaml:"process,omitempty" json:"process,omitempty"`
}

// ParamSpec is one parameter of an action.
type ParamSpec struct {
	Name     string   `yaml:"name" json:"name" pattern:"^[a-z][a-z0-9_]*$"`
	Type     string   `yaml:"type" json:"type" enum:"string,int,number,bool,choice,strings,object"`
	Desc     string   `yaml:"desc" json:"desc" desc:"English, one sentence."`
	Required bool     `yaml:"required,omitempty" json:"required,omitempty"`
	Choices  []string `yaml:"choices,omitempty" json:"choices,omitempty"`
	Default  any      `yaml:"default,omitempty" json:"default,omitempty" desc:"Used when the parameter is not given."`
	Min      *float64 `yaml:"min,omitempty" json:"min,omitempty"`
	Max      *float64 `yaml:"max,omitempty" json:"max,omitempty"`
	MaxLen   int      `yaml:"max_len,omitempty" json:"max_len,omitempty"`
	Pattern  string   `yaml:"pattern,omitempty" json:"pattern,omitempty" desc:"Regular expression a string value must match."`
}

// Request is one HTTP request, as templates.
type Request struct {
	Method  string            `yaml:"method,omitempty" json:"method,omitempty" enum:"GET,HEAD,POST,PUT,PATCH,DELETE"`
	URL     string            `yaml:"url" json:"url" desc:"https URL; the host must be literal and declared in permissions.network."`
	Query   map[string]any    `yaml:"query,omitempty" json:"query,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty" json:"headers,omitempty" desc:"Extra headers; credentials go to auth, not here."`
	Body    any               `yaml:"body,omitempty" json:"body,omitempty" desc:"JSON structure or text; strings in it are templates."`
	// GraphQL marks a POST that only reads: a GraphQL query. The engine checks it (see graphqlReadOK) and then
	// treats the request as read-only for the risk floor.
	GraphQLRead bool `yaml:"graphql_read,omitempty" json:"graphql_read,omitempty" desc:"A POST that only sends a GraphQL query (body.query is a literal query; only query, variables, operationName; no mutation, subscription, @defer): counts as read-only. Checked again on the rendered request."`
}

// Step is one request of an action; later steps use earlier ones as {{steps.id.path}}.
type Step struct {
	ID           string        `yaml:"id" json:"id" pattern:"^[a-z][a-z0-9_]*$"`
	Request      Request       `yaml:"request" json:"request"`
	Pick         string        `yaml:"pick,omitempty" json:"pick,omitempty" desc:"Path in the response (result.0.id); the step's value becomes that."`
	WhenNotFound *WhenNotFound `yaml:"when_not_found,omitempty" json:"when_not_found,omitempty"`
	Paginate     *Paginate     `yaml:"paginate,omitempty" json:"paginate,omitempty"`
	ErrorPath    string        `yaml:"error_path,omitempty" json:"error_path,omitempty" desc:"Path of the error message in an error response."`
	Filter       *Filter       `yaml:"filter,omitempty" json:"filter,omitempty" desc:"Keep only the items of a list in the answer that match a value (case-insensitive), before pick."`
}

// Filter keeps the items of a list whose fields match a value, on this side: for a choice the user types in the
// settings (an account name, part of it, or its id) that the service would only match exactly and case-sensitively.
// The value is compared case-insensitively with each of Paths: items with an exact match win; without one, items
// where the value is contained are kept. An empty value keeps everything. When the list is not empty but nothing
// matches, the step fails with Error and the distinct values at Show; when Unique is given and the kept items have
// more than one value there, the step fails with Ambiguous and those values.
type Filter struct {
	Items     string   `yaml:"items,omitempty" json:"items,omitempty" desc:"Path of the list in the answer; default result."`
	Paths     []string `yaml:"paths" json:"paths" desc:"Fields of an item compared with value (exact first, then contains; case-insensitive)."`
	Value     string   `yaml:"value" json:"value" desc:"Template of the value, usually a setting; empty keeps every item."`
	Show      string   `yaml:"show,omitempty" json:"show,omitempty" desc:"Field whose distinct values are listed when nothing matches."`
	Error     string   `yaml:"error,omitempty" json:"error,omitempty" desc:"Message (template) when nothing matches; the values of show are added."`
	Unique    string   `yaml:"unique,omitempty" json:"unique,omitempty" desc:"Field that must have one value over the kept items (for example the account id)."`
	Ambiguous string   `yaml:"ambiguous,omitempty" json:"ambiguous,omitempty" desc:"Message (template) when unique has several values; the values of show are added."`
}

// WhenNotFound turns an empty pick into this error (a template).
type WhenNotFound struct {
	Error string `yaml:"error" json:"error"`
}

// Paginate fetches several pages of a GET and joins the lists.
type Paginate struct {
	PageParam    string `yaml:"page_param" json:"page_param"`
	PerPageParam string `yaml:"per_page_param,omitempty" json:"per_page_param,omitempty"`
	PerPage      int    `yaml:"per_page,omitempty" json:"per_page,omitempty"`
	MaxPages     int    `yaml:"max_pages,omitempty" json:"max_pages,omitempty"`
	Items        string `yaml:"items,omitempty" json:"items,omitempty" desc:"Path of the list in the response; default result."`
	TotalPages   string `yaml:"total_pages,omitempty" json:"total_pages,omitempty" desc:"Path of the page count in the response, if there is one."`
}

// PreviewSpec reads (GET only) the real objects a change touches, before the user is asked to approve it.
type PreviewSpec struct {
	Steps []Step     `yaml:"steps" json:"steps"`
	Show  ResultSpec `yaml:"show" json:"show"`
	Title string     `yaml:"title,omitempty" json:"title,omitempty"`
}

// ResultSpec maps a response to what the caller gets.
type ResultSpec struct {
	From    string   `yaml:"from" json:"from" desc:"steps.<id>[.path] to take the result from."`
	Fields  []string `yaml:"fields,omitempty" json:"fields,omitempty" desc:"Fields to keep (path, or name=path). Without it everything under from is returned."`
	Limit   int      `yaml:"limit,omitempty" json:"limit,omitempty"`
	Summary string   `yaml:"summary,omitempty" json:"summary,omitempty" desc:"One-line template for the user."`
	Empty   string   `yaml:"empty,omitempty" json:"empty,omitempty" desc:"Template of the summary when the list is empty (why it may be empty, what to check)."`
}

// ProcessSpec describes how a run: process action starts its program.
type ProcessSpec struct {
	Command  map[string][]string `yaml:"command" json:"command" desc:"argv by platform: linux, darwin, windows or default. argv[0] is a path inside the plugin or a bare interpreter name."`
	TimeoutS int                 `yaml:"timeout_s,omitempty" json:"timeout_s,omitempty" desc:"Seconds, 1-600; default 60."`
	Secrets  []string            `yaml:"secrets,omitempty" json:"secrets,omitempty" desc:"Secrets handed to the process in the request JSON."`
}

// ParseError is a manifest that cannot be read at all.
type ParseError struct{ Err error }

func (e *ParseError) Error() string { return "plugin.yaml: " + e.Err.Error() }
func (e *ParseError) Unwrap() error { return e.Err }

// Parse reads a manifest (YAML or JSON). Unknown fields are an error, so a misspelled key is not ignored. The
// defaults are filled in (Normalize). It does not Validate.
func Parse(data []byte) (*Manifest, error) {
	if len(data) > MaxManifestSize {
		return nil, &ParseError{fmt.Errorf("larger than %d KB", MaxManifestSize>>10)}
	}
	var m Manifest
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, &ParseError{errors.New("empty")}
		}
		return nil, &ParseError{err}
	}
	Normalize(&m)
	return &m, nil
}

// Normalize fills in the defaults.
func Normalize(m *Manifest) {
	if m.Profiles == "" {
		m.Profiles = "multiple"
	}
	if m.Runtime == "" {
		m.Runtime = "http"
	}
	norm := func(r *Request) {
		r.Method = strings.ToUpper(strings.TrimSpace(r.Method))
		if r.Method == "" {
			r.Method = "GET"
		}
	}
	if m.Healthcheck != nil {
		norm(&m.Healthcheck.Request)
		for i := range m.Healthcheck.Fallback {
			norm(&m.Healthcheck.Fallback[i].Request)
		}
		for i := range m.Healthcheck.Details {
			norm(&m.Healthcheck.Details[i].Request)
		}
	}
	for i := range m.Actions {
		a := &m.Actions[i]
		if a.Run == "" {
			a.Run = "http"
		}
		for j := range a.Steps {
			norm(&a.Steps[j].Request)
			normPaginate(a.Steps[j].Paginate)
		}
		if a.Preview != nil {
			for j := range a.Preview.Steps {
				norm(&a.Preview.Steps[j].Request)
			}
		}
		if a.Process != nil && a.Process.TimeoutS == 0 {
			a.Process.TimeoutS = 60
		}
	}
}

func normPaginate(p *Paginate) {
	if p == nil {
		return
	}
	if p.PerPage == 0 {
		p.PerPage = 100
	}
	if p.MaxPages == 0 {
		p.MaxPages = 5
	}
	if p.Items == "" {
		p.Items = "result"
	}
}

// IsDangerous says whether the plugin runs third-party code on this computer: runtime process, a run: process
// action, or code fetched at run time. (A package that carries executable files is also dangerous; the import
// code sees the files.)
func IsDangerous(m *Manifest) bool {
	if m.Runtime == "process" || m.ThirdPartyCode {
		return true
	}
	for _, a := range m.Actions {
		if a.Run == "process" {
			return true
		}
	}
	return false
}

// HasProcess says whether some action runs a process.
func HasProcess(m *Manifest) bool {
	for _, a := range m.Actions {
		if a.Run == "process" {
			return true
		}
	}
	return false
}

// methodFloor is the lowest risk of an HTTP method.
func methodFloor(method string) risk.Level {
	switch strings.ToUpper(method) {
	case "", "GET", "HEAD":
		return risk.Low
	case "DELETE":
		return risk.High
	}
	return risk.Medium
}

// RiskFloor is the lowest risk the action may have: the highest floor of the methods of its steps (preview steps are
// read-only and do not count); a process action is at least medium.
func RiskFloor(a *ActionSpec) risk.Level {
	if a.Run == "process" {
		return risk.Medium
	}
	lv := risk.Low
	for _, s := range a.Steps {
		lv = max(lv, stepFloor(s.Request))
	}
	return lv
}

// stepFloor is methodFloor, except that a GraphQL query sent by POST is read-only when it provably is a query.
func stepFloor(r Request) risk.Level {
	if r.GraphQLRead && graphqlReadOK(r) {
		return risk.Low
	}
	return methodFloor(r.Method)
}

var graphqlWriteRx = regexp.MustCompile(`(?i)\b(mutation|subscription)\b|@(defer|stream)\b`)

// graphqlDocOK says whether a rendered body is a plain GraphQL query: only query, variables and operationName, and
// the query has no mutation, subscription, @defer or @stream (a query operation cannot change data).
func graphqlDocOK(body map[string]any) bool {
	for k := range body {
		if k != "query" && k != "variables" && k != "operationName" {
			return false
		}
	}
	q, ok := body["query"].(string)
	return ok && !graphqlWriteRx.MatchString(q) && strings.Contains(q, "{")
}

// graphqlReadOK says whether a request is a POST of a literal GraphQL query (no template in body.query), which is
// what lets it count as read-only before anything runs.
func graphqlReadOK(r Request) bool {
	if strings.ToUpper(r.Method) != "POST" {
		return false
	}
	body, ok := r.Body.(map[string]any)
	if !ok {
		return false
	}
	if q, _ := body["query"].(string); strings.Contains(q, "{{") {
		return false
	}
	return graphqlDocOK(body)
}

// EffectiveRisk is the declared risk, but never below the floor. An undeclared risk is the floor.
func EffectiveRisk(a *ActionSpec) risk.Level {
	lv := RiskFloor(a)
	if d, err := risk.ParseLevel(a.Risk); a.Risk != "" && err == nil {
		lv = max(lv, d)
	}
	return lv
}

// ReservedIDs are the domains of the app's own actions: a plugin cannot take them.
var ReservedIDs = []string{
	"server", "group", "billing", "traffic", "settings", "template", "plugin", "plugins", "file", "files", "model", "models",
	"data", "ops", "domain", "domains", "remote", "transfer", "xray", "assistant", "mcp", "cli", "core", "app", "system",
	"list", "describe", "token", "tokens", "monitor", "agent", "ssh", "net", "nettest", "history", "share", "geoip",
}

var (
	idRx      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
	nameRx    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	versionRx = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$`)
	hostRx    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9](:[0-9]{1,5})?$`)
)
