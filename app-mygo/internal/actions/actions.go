// Package actions is the one place where what the app can do is declared. Every way of driving the app — the in-app
// assistant, the MCP server, the CLI — calls the same actions, so a feature that is an action is available to all of
// them, with the same argument checks, the same risk levels and the same approval rules.
//
// An Action has a domain ("server") and an operation ("add"), typed parameters (turned into a JSON Schema), a risk
// level, and a Run function that mostly just calls the Core. The registry checks the arguments, asks for approval when
// the risk is above read-only (unless the caller's policy approves it by itself), runs the action and records it.
//
// Rule of the project: a feature of the app is not finished until it is an action (or is listed in Exempt with the
// reason). TestCoreMethodsCovered enforces it for the Core.
package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// ParamType is the type of an action parameter.
type ParamType string

const (
	String  ParamType = "string"
	Int     ParamType = "int"
	Number  ParamType = "number"
	Bool    ParamType = "bool"
	Enum    ParamType = "enum"    // a string out of Param.Enum
	Strings ParamType = "strings" // an array of strings
	Object  ParamType = "object"  // a JSON object, checked by the action itself (Param.Props describe it for the schema)
	Secret  ParamType = "secret"  // a string that is a password, key or token: see the secrets rule in Call
	FileRef ParamType = "file"    // a local file: an attachment id for the in-app assistant, a path for the others (files.go)
)

// Param is one parameter of an action.
type Param struct {
	Name     string
	Type     ParamType
	Desc     string // English, one sentence: it is what the model reads
	Required bool
	Enum     []string // for Enum
	Default  any      // documentation only
	Props    []Param  // for Object: its fields
	FileOut  bool     // for FileRef: the file is written (a save location) rather than read
	Suggest  string   // for FileRef with FileOut: the file name proposed in the save dialog
	// Keep, for FileRef: the reference is not turned into a path before Run; the action looks the attachment up itself
	// (file.go), so it keeps the name, the hash and generated content. The caller rules of checkFileRefs still apply.
	Keep bool
	// NoAudit: the value is content (a generated file's text): the audit trail and the logged arguments show only its
	// size.
	NoAudit bool
}

// Action is one thing the app can do.
type Action struct {
	Domain string // "server", "group", "billing", "settings", "template", …
	// Plugin is the id of the plugin this action comes from ("" for the app's own actions); PluginVersion its version.
	// External callers (MCP, CLI) reach plugin actions only through the gate of the registry (SetExternalGate).
	Plugin, PluginVersion string
	Op                    string // "list", "add", "update", "delete", …
	Summary               string // English: what it does, for the model and for MCP

	Params []Param

	// Risk is the level of the action; RiskOf, when set, decides from the arguments (for example a setting that is
	// harmless to change, or a delete that is high).
	Risk   risk.Level
	RiskOf func(Args) risk.Level
	// RiskIn is RiskOf with the Env, for a level that depends on stored data (the template a call names, say). It
	// wins over RiskOf when both are set.
	RiskIn func(*Env, Args) risk.Level

	// Describe says in one line, in the interface language (i18n.Tr), what is about to happen: it is what the user
	// is asked to approve. Without it a generic line is made from the name and the arguments.
	Describe func(Args) string

	// Prepare, when set, runs before the risk is decided and the user is asked. It may read what the call refers to
	// (an attachment, say) and returns what the approval needs: a risk level that is added to the action's own, a
	// Preview of the real content, and a Verify that is called after the approval, right before Run, so that content
	// that changed in between aborts the call. An error refuses the call.
	Prepare func(ctx context.Context, e *Env, a Args) (*Prepared, error)

	// MaskIn hides, in m (a shallow copy of the arguments for the audit trail and a generic Describe), values that are
	// secret although their parameter is not: the secret parameters of a template inside `params`, say. It must replace
	// a nested value with a copy, never change the one in args.
	MaskIn func(e *Env, args Args, m map[string]any)

	// Covers lists the Core methods (or other features) this action makes available; TestCoreMethodsCovered reads it.
	Covers []string

	// Run does it. The result is returned as JSON to the caller; keep it small and free of credentials.
	Run func(ctx context.Context, e *Env, a Args) (Result, error)
}

// Name is "domain.op".
func (a Action) Name() string { return a.Domain + "." + a.Op }

// Level is the risk of a call with these arguments.
func (a Action) Level(args Args) risk.Level { return a.LevelIn(nil, args) }

// LevelIn is Level with the Env (nil is allowed: RiskIn then gets a nil Env and must cope).
func (a Action) LevelIn(e *Env, args Args) risk.Level {
	if a.RiskIn != nil {
		return a.RiskIn(e, args)
	}
	if a.RiskOf != nil {
		return a.RiskOf(args)
	}
	return a.Risk
}

// Result is what an action returns: Summary is a line for the user, Data goes to the caller as JSON.
type Result struct {
	Summary string
	Data    any
	// Content says Data carries the content of a user's file: callers that keep a transcript (the assistant's audit
	// trail) keep only Summary.
	Content bool
}

// Host is what the app (the GUI) gives to the actions: ways to refresh what is on screen, to ask the user for a
// secret, and to keep the audit trail. Tests use a fake.
type Host interface {
	// Reload is called after servers, groups or billing changed: the app re-reads them from the Core.
	Reload(ctx context.Context) error
	// ReloadSettings is called after settings changed: the app re-reads them.
	ReloadSettings(ctx context.Context) error
	// AskSecret asks the user to type a secret in a dialog (never through a model). prompt says what for.
	AskSecret(ctx context.Context, prompt string) (string, error)
	// Record keeps one line of the audit trail of the actions.
	Record(e Event)
}

// Event is one audited call.
type Event struct {
	Source  string // "assistant", "mcp", "cli", "gui"
	Token   string // the name of the access token of an external caller
	Action  string
	Level   risk.Level
	Args    string // JSON, secrets masked
	Verdict string // "auto" (approved without asking: see AutoBy), "approved", "denied", "read" (read-only, no approval needed)
	// AutoBy says, for Verdict "auto", what approved the call: AutoPolicy (the auto-approve settings) or AutoSession
	// (the level the user chose for one assistant conversation); Policy the level that did it ("medium" …), when known.
	AutoBy string `json:",omitempty"`
	Policy string `json:",omitempty"`
	Err    string
	// Detail is JSON about the files of the call (name, size, SHA-256, kind, targets, remote path, result line); never
	// their content. Empty for calls without files.
	Detail string
	// Plugin, PluginVersion and Profile are set for the actions of a plugin: which plugin and version, and the profile
	// (account) the call used (the one the caller named, or the plugin's default).
	Plugin, PluginVersion, Profile string
}

// Env is what Run functions work with.
type Env struct {
	Core *core.Core
	Host Host
	// Files turns the file references of an assistant call into local paths (see FileResolver); nil when the app has
	// no attachments (then an assistant call with a file reference fails).
	Files FileResolver
	// Plugins is the plugin manager (nil: the plugin actions answer that plugins are not available).
	Plugins PluginService
	// Terminals gives the terminal actions the terminals the user has open (nil: there is no terminal window).
	Terminals TerminalService
	// OpenExternal opens a link with the device's default application (the app's Shell.OpenExternal); nil where the
	// environment cannot (tests, headless).
	OpenExternal func(url string) error
}

// Caller says who is calling and how approvals are given.
type Caller struct {
	Source string // "assistant", "mcp", "cli"
	Token  string // access token name, for external callers

	// Files resolves the file references of this caller (the attachments of one conversation); when nil, Env.Files is
	// used. A resolver that also has a `FileSet() *files.Set` method lets the file actions read the attachments.
	Files FileResolver
	// Redact hides what must not reach a model in text read from a file (placeholders, secrets, local paths). The
	// assistant sets it; file.peek refuses to answer an assistant call without it.
	Redact func(string) string
	// Progress, when set, hears about running file transfers and notes for the conversation (see Progress).
	Progress func(Progress)
	// Image takes a picture the user allowed (file.view) and gives it to the conversation; it refuses when the model
	// takes no pictures. Nil: pictures cannot be given (MCP, CLI).
	Image func(files.PreparedImage) error

	// Allow is called first: it says whether the action is allowed for this caller at all (token scopes, an action
	// list, servers). A non-nil error refuses the call.
	Allow func(Request) error
	// Auto says whether the approval policy approves this request without asking (the "auto-approve up to <level>"
	// settings). Nil means never.
	Auto func(Request) bool
	// AutoBy, when set, replaces Auto: it returns what approves the request without asking ("" for nothing, else
	// AutoPolicy, AutoSession …) and the level that does it, which the audit trail keeps (Event.AutoBy, Event.Policy).
	// It is never asked about read-only calls nor about a Preview with AlwaysAsk.
	AutoBy func(Request) (by, policy string)
	// AskLow: read-only calls are asked too (an assistant conversation in which the user approves everything).
	AskLow bool
	// Approve asks the user. Nil means everything above read-only is denied.
	Approve func(ctx context.Context, r Request) error
}

// Request is a call waiting for approval.
type Request struct {
	Action   Action
	Args     Args
	Level    risk.Level
	Describe string // what is about to happen, one line
	Source   string
	Token    string
	// Preview is the real content the approval is about (files: name, size, hash, risky lines, target …); nil for
	// actions without one. See assistant-files-contract.md, "审批预览数据结构".
	Preview *Preview
}

// Errors; Code is what MCP and the CLI report.
var (
	ErrUnknownAction = errors.New("unknown action")
	ErrBadArgs       = errors.New("bad arguments")
	ErrDenied        = errors.New("the user did not approve this")
	ErrNotAllowed    = errors.New("this caller is not allowed to do this")
)

// Error carries a machine-readable code.
type Error struct {
	Code string
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func fail(code string, base error, format string, a ...any) error {
	return &Error{Code: code, Err: fmt.Errorf("%w: %s", base, fmt.Sprintf(format, a...))}
}

// Code returns the code of an error from Call ("exec_failed" for any other).
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return "exec_failed"
}

// Registry holds the actions.
type Registry struct {
	env     *Env
	mu      sync.RWMutex // plugins register and unregister actions while calls are running
	actions map[string]Action
	order   []string
	gate    func(source string, a Action) error
	local   func(a Action) error // see SetLocalGate
}

// SetLocalGate sets the check every call from the app itself (its window, the assistant inside it, plugins it runs:
// any source that is not external) must pass before it runs. The window's view mode uses it to let only reads through.
// External callers (Source "mcp" or "cli") have their own switches and tokens and do not pass it. Nil lets everything
// through.
func (r *Registry) SetLocalGate(g func(a Action) error) {
	r.mu.Lock()
	r.local = g
	r.mu.Unlock()
}

// SetExternalGate sets the check that every call from an external source (Source "mcp" or "cli") to an action that
// belongs to a plugin must pass; the same function decides which plugin actions an external caller is shown (see
// ListFor). It is how the per-plugin and global MCP/CLI switches are enforced. A nil gate lets nothing through.
func (r *Registry) SetExternalGate(g func(source string, a Action) error) {
	r.mu.Lock()
	r.gate = g
	r.mu.Unlock()
}

// IsExternal says whether a call source is an outside caller.
func IsExternal(source string) bool { return source == "mcp" || source == "cli" }

// Visible says whether a caller of this source is shown the action (plugin actions of an external caller only when the
// gate lets them through).
func (r *Registry) Visible(source string, a Action) bool {
	if a.Plugin == "" || !IsExternal(source) {
		return true
	}
	r.mu.RLock()
	g := r.gate
	r.mu.RUnlock()
	return g != nil && g(source, a) == nil
}

// ListFor is List without the actions the source may not see.
func (r *Registry) ListFor(source string) []Action {
	var out []Action
	for _, a := range r.List() {
		if r.Visible(source, a) {
			out = append(out, a)
		}
	}
	return out
}

// Unregister removes actions by name (unknown names are ignored); plugins use it when they are turned off.
func (r *Registry) Unregister(names ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, n := range names {
		if _, ok := r.actions[n]; !ok {
			continue
		}
		delete(r.actions, n)
		r.order = slices.DeleteFunc(r.order, func(x string) bool { return x == n })
	}
}

// UnregisterPlugin removes every action of the plugin and returns their names.
func (r *Registry) UnregisterPlugin(id string) []string {
	r.mu.RLock()
	var names []string
	for n, a := range r.actions {
		if a.Plugin == id {
			names = append(names, n)
		}
	}
	r.mu.RUnlock()
	r.Unregister(names...)
	return names
}

// New makes a registry with the given actions. Names must be unique.
func New(env *Env, list ...Action) *Registry {
	r := &Registry{env: env, actions: map[string]Action{}}
	r.Register(list...)
	return r
}

// Register adds actions; it panics on a duplicate or an action without Run (a programming error).
func (r *Registry) Register(list ...Action) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range list {
		if a.Run == nil || a.Domain == "" || a.Op == "" {
			panic("actions: incomplete action " + a.Name())
		}
		if _, dup := r.actions[a.Name()]; dup {
			panic("actions: duplicate " + a.Name())
		}
		r.actions[a.Name()] = a
		r.order = append(r.order, a.Name())
	}
}

// Get returns the action of a name.
func (r *Registry) Get(name string) (Action, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.actions[name]
	return a, ok
}

// List returns all actions in registration order.
func (r *Registry) List() []Action {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Action, 0, len(r.order))
	for _, n := range r.order {
		out = append(out, r.actions[n])
	}
	return out
}

// Domains returns the domain names, sorted.
func (r *Registry) Domains() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := map[string]bool{}
	var out []string
	for _, a := range r.actions {
		if !seen[a.Domain] {
			seen[a.Domain] = true
			out = append(out, a.Domain)
		}
	}
	sort.Strings(out)
	return out
}

// Call runs the action `name` with JSON arguments, as caller c:
// 1. the arguments are checked against the parameters (types, required, enum);
// 2. the caller's Allow decides whether it may call it at all;
// 3. above read-only, the policy (Auto) or the user (Approve) must approve it;
// 4. it runs, and the call is recorded (secrets masked).
//
// Secrets: parameters of type Secret may carry a real value (typed in a dialog, or a placeholder the caller has
// restored). They are masked in the audit trail and in the text shown for approval, and never returned.
func (r *Registry) Call(ctx context.Context, c Caller, name string, raw json.RawMessage) (Result, error) {
	a, ok := r.Get(name)
	if !ok {
		return Result{}, fail("unknown_action", ErrUnknownAction, "%s", name)
	}
	if !IsExternal(c.Source) {
		r.mu.RLock()
		lg := r.local
		r.mu.RUnlock()
		if lg != nil {
			if err := lg(a); err != nil {
				r.record(Event{Source: c.Source, Token: c.Token, Action: name, Level: a.Risk, Verdict: "denied", Err: err.Error()})
				return Result{}, &Error{Code: "not_allowed", Err: fmt.Errorf("%w: %v", ErrNotAllowed, err)}
			}
		}
	}
	if a.Plugin != "" && IsExternal(c.Source) {
		r.mu.RLock()
		g := r.gate
		r.mu.RUnlock()
		var gerr error
		if g == nil {
			gerr = errors.New("plugin actions are not open to external callers")
		} else {
			gerr = g(c.Source, a)
		}
		if gerr != nil {
			r.record(Event{Source: c.Source, Token: c.Token, Action: name, Level: a.Risk, Verdict: "denied", Err: gerr.Error()})
			return Result{}, &Error{Code: "not_allowed", Err: fmt.Errorf("%w: %v", ErrNotAllowed, gerr)}
		}
	}
	if a.Plugin != "" && strings.Contains(string(raw), "‹SECRET_") {
		// plugin actions take no secrets as arguments: the user puts them into the plugin's settings
		return Result{}, fail("bad_args", ErrBadArgs, "%s: arguments of plugin actions never carry secrets; the user enters them in the plugin's settings", name)
	}
	args, err := ParseArgs(a, raw)
	if err != nil {
		return Result{}, err
	}
	if err := checkFileRefs(a, args, c); err != nil {
		return Result{}, err
	}
	ctx = withCallInfo(ctx, &callInfo{caller: c})
	req := Request{Action: a, Args: args, Level: a.LevelIn(r.env, args), Source: c.Source, Token: c.Token}
	var prep *Prepared
	if a.Prepare != nil {
		p, err := a.Prepare(ctx, r.env, args)
		if err != nil {
			r.record(Event{Source: c.Source, Token: c.Token, Action: name, Level: req.Level, Args: maskedJSON(r.env, a, args), Verdict: "denied", Err: err.Error()})
			return Result{}, err
		}
		if p != nil {
			prep = p
			req.Level = max(req.Level, p.Level)
			req.Preview = p.Preview
			ctx = context.WithValue(ctx, preparedKey{}, p.State)
		}
	}
	if hasLocalPath(a, args, c) {
		req.Level = max(req.Level, risk.High) // an outside caller names a path on this machine
	}
	req.Describe = describe(r.env, a, args)
	if req.Preview != nil && req.Preview.Describe != "" {
		req.Describe = req.Preview.Describe
	}
	ev := Event{Source: c.Source, Token: c.Token, Action: name, Level: req.Level, Args: maskedJSON(r.env, a, args), Detail: req.Preview.auditJSON("")}
	if a.Plugin != "" {
		ev.Plugin, ev.PluginVersion, ev.Profile = a.Plugin, a.PluginVersion, args.Str("account")
		if ev.Profile == "" && r.env != nil && r.env.Plugins != nil {
			ev.Profile = r.env.Plugins.DefaultProfile(a.Plugin)
		}
	}
	if c.Allow != nil {
		if err := c.Allow(req); err != nil {
			ev.Verdict, ev.Err = "denied", err.Error()
			r.record(ev)
			return Result{}, &Error{Code: "not_allowed", Err: fmt.Errorf("%w: %v", ErrNotAllowed, err)}
		}
	}
	autoBy, policy := "", ""
	if req.Level > risk.Low && !(req.Preview != nil && req.Preview.AlwaysAsk) { // authorized_keys writes are asked every time
		autoBy, policy = c.autoBy(req)
	}
	switch {
	case req.Level == risk.Low && !c.AskLow:
		ev.Verdict = "read"
	case autoBy != "":
		ev.Verdict, ev.AutoBy, ev.Policy = "auto", autoBy, policy
	case c.Approve == nil:
		ev.Verdict, ev.Err = "denied", "no one to ask"
		r.record(ev)
		return Result{}, &Error{Code: "denied", Err: ErrDenied}
	default:
		if err := c.Approve(ctx, req); err != nil {
			ev.Verdict, ev.Err = "denied", err.Error()
			r.record(ev)
			if errors.Is(err, ErrDenied) {
				return Result{}, &Error{Code: "denied", Err: ErrDenied}
			}
			return Result{}, err
		}
		ev.Verdict = "approved"
	}
	if args, err = resolveFileRefs(ctx, r.env, a, args, c); err != nil {
		ev.Err = err.Error()
		r.record(ev)
		return Result{}, err
	}
	if prep != nil && prep.Verify != nil {
		// what was approved must be what runs: a file that changed since the approval stops the call
		if err := prep.Verify(); err != nil {
			ev.Err = err.Error()
			r.record(ev)
			return Result{}, &Error{Code: "changed", Err: err}
		}
	}
	res, err := a.Run(ctx, r.env, args)
	if err != nil {
		ev.Err = err.Error()
	}
	if req.Preview != nil {
		ev.Detail = req.Preview.auditJSON(res.Summary)
	}
	r.record(ev)
	return res, err
}

// What approved a call without asking (Event.AutoBy).
const (
	AutoPolicy  = "settings" // the auto-approve settings
	AutoSession = "session"  // the level the user chose for one assistant conversation
)

func (c Caller) autoBy(req Request) (string, string) {
	if c.AutoBy != nil {
		return c.AutoBy(req)
	}
	if c.Auto != nil && c.Auto(req) {
		return AutoPolicy, ""
	}
	return "", ""
}

func (r *Registry) record(e Event) {
	if r.env != nil && r.env.Host != nil {
		r.env.Host.Record(e)
	}
}

func describe(e *Env, a Action, args Args) string {
	if a.Describe != nil {
		return a.Describe(args)
	}
	return a.Name() + " " + maskedJSON(e, a, args)
}

// maskedJSON is the arguments as JSON with the values of secret parameters hidden (and what MaskIn hides inside
// them: the secret parameters of a template, say).
func maskedJSON(e *Env, a Action, args Args) string {
	m := map[string]any{}
	for k, v := range args {
		m[k] = v
	}
	if a.MaskIn != nil {
		a.MaskIn(e, args, m)
	}
	for _, p := range a.Params {
		if p.Type == Secret {
			if _, ok := m[p.Name]; ok {
				m[p.Name] = "***"
			}
		}
		if s, ok := m[p.Name].(string); ok && p.NoAudit {
			m[p.Name] = fmt.Sprintf("‹%d bytes›", len(s))
		} else if v, ok := m[p.Name]; ok && p.NoAudit && p.Type == Object {
			b, _ := json.Marshal(v)
			m[p.Name] = fmt.Sprintf("‹%d bytes›", len(b))
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// Args are the checked arguments of a call.
type Args map[string]any

// Str returns a string argument ("" when absent).
func (a Args) Str(name string) string { s, _ := a[name].(string); return s }

// Int returns an integer argument (0 when absent).
func (a Args) Int(name string) int {
	switch v := a[name].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// Num returns a number argument (0 when absent).
func (a Args) Num(name string) float64 {
	switch v := a[name].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return 0
}

// Bool returns a boolean argument (false when absent).
func (a Args) Bool(name string) bool { b, _ := a[name].(bool); return b }

// Has says whether the argument was given.
func (a Args) Has(name string) bool { _, ok := a[name]; return ok }

// Strings returns a string-array argument.
func (a Args) Strings(name string) []string {
	var out []string
	switch v := a[name].(type) {
	case []string:
		return v
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// Obj returns an object argument.
func (a Args) Obj(name string) Args {
	switch v := a[name].(type) {
	case map[string]any:
		return Args(v)
	case Args:
		return v
	}
	return nil
}

// ParseArgs decodes JSON arguments and checks them against the parameters of the action.
func ParseArgs(a Action, raw json.RawMessage) (Args, error) {
	args := Args{}
	if s := strings.TrimSpace(string(raw)); s != "" && s != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, fail("bad_args", ErrBadArgs, "%s: not a JSON object: %v", a.Name(), err)
		}
	}
	known := map[string]Param{}
	for _, p := range a.Params {
		known[p.Name] = p
	}
	for k := range args {
		if _, ok := known[k]; !ok {
			return nil, fail("bad_args", ErrBadArgs, "%s: unknown parameter %q", a.Name(), k)
		}
	}
	for _, p := range a.Params {
		v, ok := args[p.Name]
		if !ok || v == nil {
			if p.Required {
				return nil, fail("bad_args", ErrBadArgs, "%s: %q is required", a.Name(), p.Name)
			}
			delete(args, p.Name)
			continue
		}
		if err := checkType(p, v); err != nil {
			return nil, fail("bad_args", ErrBadArgs, "%s: %q %v", a.Name(), p.Name, err)
		}
	}
	return args, nil
}

func checkType(p Param, v any) error {
	switch p.Type {
	case String, Secret, FileRef:
		if _, ok := v.(string); !ok {
			return errors.New("must be a string")
		}
	case Enum:
		s, ok := v.(string)
		if !ok || !slices.Contains(p.Enum, s) {
			return fmt.Errorf("must be one of %s", strings.Join(p.Enum, ", "))
		}
	case Int:
		f, ok := v.(float64)
		if !ok || f != float64(int64(f)) {
			return errors.New("must be an integer")
		}
	case Number:
		if _, ok := v.(float64); !ok {
			return errors.New("must be a number")
		}
	case Bool:
		if _, ok := v.(bool); !ok {
			return errors.New("must be true or false")
		}
	case Strings:
		arr, ok := v.([]any)
		if !ok {
			return errors.New("must be an array of strings")
		}
		for _, x := range arr {
			if _, ok := x.(string); !ok {
				return errors.New("must be an array of strings")
			}
		}
	case Object:
		if _, ok := v.(map[string]any); !ok {
			return errors.New("must be an object")
		}
	}
	return nil
}

// Schema is the JSON Schema of the parameters of one action.
func Schema(a Action) json.RawMessage { return paramsSchema(a.Params) }

func paramsSchema(ps []Param) json.RawMessage {
	props := map[string]any{}
	var required []string
	for _, p := range ps {
		props[p.Name] = paramSchema(p)
		if p.Required {
			required = append(required, p.Name)
		}
	}
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	b, _ := json.Marshal(m)
	return b
}

func paramSchema(p Param) map[string]any {
	m := map[string]any{}
	if p.Desc != "" {
		m["description"] = p.Desc
	}
	switch p.Type {
	case String, Secret:
		m["type"] = "string"
	case FileRef:
		m["type"] = "string"
		note := " The in-app assistant gives the id of an attachment (f1, f2, …), never a path; other callers give an absolute local path, which needs the highest approval."
		if p.FileOut {
			note = " The in-app assistant gives \"" + FileAskUser + "\": the user then chooses the location in a save dialog; other callers give an absolute local path (highest approval) or \"" + FileAskUser + "\"."
		}
		m["description"] = strings.TrimSpace(p.Desc + note)
	case Enum:
		m["type"] = "string"
		m["enum"] = p.Enum
	case Int:
		m["type"] = "integer"
	case Number:
		m["type"] = "number"
	case Bool:
		m["type"] = "boolean"
	case Strings:
		m["type"] = "array"
		m["items"] = map[string]any{"type": "string"}
	case Object:
		m["type"] = "object"
		if len(p.Props) > 0 {
			var sub map[string]any
			_ = json.Unmarshal(paramsSchema(p.Props), &sub)
			m["properties"] = sub["properties"]
			if r, ok := sub["required"]; ok {
				m["required"] = r
			}
		}
	}
	if p.Default != nil {
		m["default"] = p.Default
	}
	return m
}

// ToolDef is a tool as the model or an MCP client sees it.
type ToolDef struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// MCPTools is one tool per action, named "domain_op".
func (r *Registry) MCPTools() []ToolDef {
	var out []ToolDef
	for _, a := range r.List() {
		out = append(out, ToolDef{Name: a.Domain + "_" + a.Op, Description: a.Summary + riskNote(a), Schema: Schema(a)})
	}
	return out
}

func riskNote(a Action) string {
	switch a.Risk {
	case risk.Medium:
		return " (changes something: needs the user's approval)"
	case risk.High:
		return " (high risk: needs the user's approval)"
	}
	return ""
}

// DomainTools is one tool per domain, for a model that should not be shown dozens of tools: {"op": "<operation>",
// …that operation's parameters}. The description lists the operations; `describe_action` gives the details.
func (r *Registry) DomainTools() []ToolDef { return r.DomainToolsWhere(nil) }

// DomainToolsWhere is DomainTools with only the actions keep accepts (nil keeps all); a domain left without any
// action is not offered. The writing assistants use it to see a few operations of a domain and nothing else.
func (r *Registry) DomainToolsWhere(keep func(Action) bool) []ToolDef {
	var out []ToolDef
	for _, d := range r.Domains() {
		var ops []string
		var lines []string
		props := map[string]any{}
		for _, a := range r.List() {
			if a.Domain != d || keep != nil && !keep(a) {
				continue
			}
			ops = append(ops, a.Op)
			var names []string
			for _, p := range a.Params {
				names = append(names, p.Name)
				if _, ok := props[p.Name]; !ok {
					ps := paramSchema(p)
					props[p.Name] = ps
				}
			}
			lines = append(lines, fmt.Sprintf("- %s(%s): %s%s", a.Op, strings.Join(names, ", "), a.Summary, riskNote(a)))
		}
		if len(ops) == 0 {
			continue
		}
		props["op"] = map[string]any{"type": "string", "enum": ops, "description": "The operation."}
		schema, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": []string{"op"}})
		out = append(out, ToolDef{Name: d, Description: "Operations on " + d + ":\n" + strings.Join(lines, "\n") + "\nCall describe_action for the exact parameters of one operation.", Schema: schema})
	}
	return out
}

// Describe returns the documentation of one action ("domain.op") for describe_action: parameters, risk, summary.
func (r *Registry) Describe(name string) (map[string]any, bool) {
	a, ok := r.Get(name)
	if !ok {
		return nil, false
	}
	var schema any
	_ = json.Unmarshal(Schema(a), &schema)
	return map[string]any{"name": a.Name(), "summary": a.Summary, "risk": a.Risk.String(), "parameters": schema}, true
}
