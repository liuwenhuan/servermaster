package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// A test file of a plugin (tests/*.yaml) is one case or a list under `cases:`. A case runs one action against a
// scripted fake service; nothing leaves the machine:
//
//	name: dns_list finds the zone first
//	action: dns_list
//	params: { zone: example.com }
//	secrets: { api_token: tok_test_123 }      # fake values: they must never come back in any output
//	http:
//	  - request: { method: GET, url: https://api.cloudflare.com/client/v4/zones, query: { name: example.com },
//	               headers: { Authorization: "Bearer tok_test_123" } }
//	    respond: { status: 200, body: { result: [ { id: z1 } ] } }
//	expect:
//	  result: { count: 1 }                    # subset match
//	  requests: 2
//	  calls: ["GET https://api.cloudflare.com/client/v4/zones", ...]

// TestCase is one case of a test file.
type TestCase struct {
	Name     string            `yaml:"name"`
	Now      string            `yaml:"now"` // RFC3339: the clock of the case ({{now}}, {{today}})
	Action   string            `yaml:"action"`
	Params   map[string]any    `yaml:"params"`
	Account  string            `yaml:"account"`
	Profiles []string          `yaml:"profiles"`
	Settings map[string]any    `yaml:"settings"`
	Secrets  map[string]string `yaml:"secrets"`
	HTTP     []FakeRoute       `yaml:"http"`
	Process  *FakeProcess      `yaml:"process"`
	Expect   TestExpect        `yaml:"expect"`
}

// FakeRoute is one scripted answer: the first route whose request matches answers.
type FakeRoute struct {
	Request FakeMatch `yaml:"request"`
	Respond FakeReply `yaml:"respond"`
}

// FakeMatch selects requests. URL has no query and may end in * (prefix). Query, Headers and Body must be contained
// in the request.
type FakeMatch struct {
	Method  string            `yaml:"method"`
	URL     string            `yaml:"url"`
	Query   map[string]any    `yaml:"query"`
	Headers map[string]string `yaml:"headers"`
	Body    any               `yaml:"body"`
}

// FakeReply is the scripted answer. Body is JSON (a structure) or text; Raw is sent as it is.
type FakeReply struct {
	Status  int               `yaml:"status"`
	Headers map[string]string `yaml:"headers"`
	Body    any               `yaml:"body"`
	Raw     string            `yaml:"raw"`
	DelayMS int               `yaml:"delay_ms"`
}

// FakeProcess scripts the program of a process action.
type FakeProcess struct {
	OK      *bool  `yaml:"ok"`
	Error   string `yaml:"error"`
	Summary string `yaml:"summary"`
	Data    any    `yaml:"data"`
}

// TestExpect says what must hold. A case with no Error must succeed.
type TestExpect struct {
	Error    string   `yaml:"error"`       // the call fails and the error contains this
	Result   any      `yaml:"result"`      // contained in the result (maps: subset; lists: same length, elements contained)
	Summary  string   `yaml:"summary"`     // contained in the result summary
	Requests *int     `yaml:"requests"`    // number of requests the service got
	Calls    []string `yaml:"calls"`       // "METHOD url" of the requests, in order (no query)
	Risk     string   `yaml:"risk"`        // the risk of the call
	Describe string   `yaml:"describe"`    // contained in the approval text
	Objects  []string `yaml:"objects"`     // each contained in some line of the preview objects
	Params   any      `yaml:"proc_params"` // process actions: contained in the params given to the program
}

type testFile struct {
	TestCase `yaml:",inline"`
	Cases    []TestCase `yaml:"cases"`
}

func parseTestFile(b []byte) ([]TestCase, error) {
	var tf testFile
	if err := decodeStrict(b, &tf); err != nil {
		return nil, err
	}
	if len(tf.Cases) > 0 {
		if tf.Action != "" {
			return nil, errors.New("a file has either one case or cases:, not both")
		}
		for i := range tf.Cases {
			if tf.Cases[i].Name == "" {
				tf.Cases[i].Name = fmt.Sprintf("case %d", i+1)
			}
			if tf.Cases[i].Action == "" {
				return nil, fmt.Errorf("%s: action is required", tf.Cases[i].Name)
			}
		}
		return tf.Cases, nil
	}
	if tf.Action == "" {
		return nil, errors.New("action is required")
	}
	if tf.Name == "" {
		tf.Name = tf.Action
	}
	return []TestCase{tf.TestCase}, nil
}

// TestResult is the outcome of one case.
type TestResult struct {
	File     string
	Case     string
	Pass     bool
	Failures []string
	Requests int
	Duration time.Duration
}

// RunTestsDir runs the tests of a plugin directory.
func RunTestsDir(dir string) ([]TestResult, error) { return RunTests(os.DirFS(dir)) }

// RunTests runs tests/*.yaml of the plugin in fsys against a fake service. The manifest is validated first (a
// manifest with errors is one failing result). Besides what a case expects, every case is checked for leaks: a
// secret it supplied must not appear in the result, the error, the approval text or the audit line.
func RunTests(fsys fs.FS) ([]TestResult, error) { return RunTestsAt(fsys, nil) }

// RunTestsAt is RunTests with a clock for the cases that do not set `now:` themselves (nil = the system clock).
func RunTestsAt(fsys fs.FS, clock func() time.Time) ([]TestResult, error) {
	data, err := fs.ReadFile(fsys, "plugin.yaml")
	if err != nil {
		return nil, err
	}
	m, err := Parse(data)
	if err != nil {
		return []TestResult{{File: "plugin.yaml", Case: "manifest", Failures: []string{err.Error()}}}, nil
	}
	if fs := Validate(m); HasErrors(fs) {
		var msgs []string
		for _, f := range fs {
			if f.Severity == SevError {
				msgs = append(msgs, f.String())
			}
		}
		return []TestResult{{File: "plugin.yaml", Case: "manifest", Failures: msgs}}, nil
	}
	files, _ := fs.Glob(fsys, "tests/*.y*ml")
	sort.Strings(files)
	var out []TestResult
	for _, f := range files {
		b, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		cases, err := parseTestFile(b)
		if err != nil {
			out = append(out, TestResult{File: f, Case: "file", Failures: []string{err.Error()}})
			continue
		}
		for _, c := range cases {
			r := runCase(m, c, clock)
			r.File = f
			out = append(out, r)
		}
	}
	return out, nil
}

// fakeService answers the requests of one case from its routes and keeps them.
type fakeService struct {
	mu     sync.Mutex
	routes []FakeRoute
	got    []fakeRequest
	miss   []string
}

type fakeRequest struct {
	Method string
	URL    string // https://host/path, no query
	Query  url.Values
	Header http.Header
	Body   any
}

func (f *fakeService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var bv any
	if len(body) > 0 {
		if json.Unmarshal(body, &bv) != nil {
			bv = string(body)
		}
	}
	req := fakeRequest{Method: r.Method, URL: "https://" + r.Host + r.URL.Path, Query: r.URL.Query(), Header: r.Header, Body: bv}
	f.mu.Lock()
	f.got = append(f.got, req)
	var why []string
	var hit *FakeRoute
	for i := range f.routes {
		reason := matchRoute(&f.routes[i].Request, req)
		if reason == "" {
			hit = &f.routes[i]
			break
		}
		why = append(why, fmt.Sprintf("route %d: %s", i+1, reason))
	}
	if hit == nil {
		f.miss = append(f.miss, fmt.Sprintf("no route answers %s %s?%s (%s)", req.Method, req.URL, req.Query.Encode(), strings.Join(why, "; ")))
	}
	f.mu.Unlock()
	if hit == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(599)
		_, _ = w.Write([]byte(`{"error":"no fixture matches this request"}`))
		return
	}
	rp := hit.Respond
	if rp.DelayMS > 0 {
		time.Sleep(time.Duration(rp.DelayMS) * time.Millisecond)
	}
	for k, v := range rp.Headers {
		w.Header().Set(k, v)
	}
	status := rp.Status
	if status == 0 {
		status = 200
	}
	switch {
	case rp.Raw != "":
		w.WriteHeader(status)
		_, _ = w.Write([]byte(rp.Raw))
	case rp.Body != nil:
		if s, ok := rp.Body.(string); ok {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(s))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(normalizeYAML(rp.Body))
	default:
		w.WriteHeader(status)
	}
}

// matchRoute returns "" when the request matches, or the first reason it does not.
func matchRoute(m *FakeMatch, r fakeRequest) string {
	if m.Method != "" && !strings.EqualFold(m.Method, r.Method) {
		return "method is " + r.Method
	}
	if m.URL != "" {
		if strings.HasSuffix(m.URL, "*") {
			if !strings.HasPrefix(r.URL, strings.TrimSuffix(m.URL, "*")) {
				return "url is " + r.URL
			}
		} else if m.URL != r.URL {
			return "url is " + r.URL
		}
	}
	for k, v := range m.Query {
		got, ok := r.Query[k]
		if !ok || len(got) == 0 {
			return "query " + k + " is missing"
		}
		if asString(v) != got[0] {
			return fmt.Sprintf("query %s is %q", k, got[0])
		}
	}
	for k, v := range m.Headers {
		if got := r.Header.Get(k); got != v {
			if got == "" {
				return "header " + k + " is missing"
			}
			return "header " + k + " differs"
		}
	}
	if m.Body != nil {
		if bad := subset(normalizeYAML(m.Body), r.Body, "body"); len(bad) > 0 {
			return bad[0]
		}
	}
	return ""
}

// normalizeYAML makes yaml-decoded values JSON-shaped (map[string]any, []any, float64 for numbers).
func normalizeYAML(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = normalizeYAML(e)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[fmt.Sprint(k)] = normalizeYAML(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normalizeYAML(e)
		}
		return out
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return v
}

// subset reports where `got` does not contain `want`.
func subset(want, got any, where string) []string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return []string{where + ": expected an object"}
		}
		var out []string
		keys := make([]string, 0, len(w))
		for k := range w {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			gv, ok := g[k]
			if !ok {
				out = append(out, where+"."+k+": missing")
				continue
			}
			out = append(out, subset(w[k], gv, where+"."+k)...)
		}
		return out
	case []any:
		g, ok := got.([]any)
		if !ok {
			return []string{where + ": expected a list"}
		}
		if len(g) != len(w) {
			return []string{fmt.Sprintf("%s: expected %d elements, got %d", where, len(w), len(g))}
		}
		var out []string
		for i := range w {
			out = append(out, subset(w[i], g[i], fmt.Sprintf("%s.%d", where, i))...)
		}
		return out
	}
	if asString(want) != asString(got) {
		return []string{fmt.Sprintf("%s: expected %s, got %s", where, asString(want), asString(got))}
	}
	return nil
}

type recordHost struct {
	mu     sync.Mutex
	events []actions.Event
}

func (h *recordHost) Reload(context.Context) error         { return nil }
func (h *recordHost) ReloadSettings(context.Context) error { return nil }
func (h *recordHost) AskSecret(context.Context, string) (string, error) {
	return "", errors.New("no one to ask")
}
func (h *recordHost) Record(e actions.Event) {
	h.mu.Lock()
	h.events = append(h.events, e)
	h.mu.Unlock()
}

type fakeProc struct {
	spec *FakeProcess
	got  *ProcRequest
}

func (p *fakeProc) RunProcess(_ context.Context, req ProcRequest) (ProcResult, error) {
	p.got = &req
	if p.spec == nil {
		return ProcResult{}, errors.New("the case has no process: section")
	}
	ok := p.spec.OK == nil || *p.spec.OK
	return ProcResult{OK: ok, Error: p.spec.Error, Summary: p.spec.Summary, Data: normalizeYAML(p.spec.Data)}, nil
}

func runCase(m *Manifest, c TestCase, clock func() time.Time) (res TestResult) {
	start := time.Now()
	res.Case = c.Name
	fail := func(f string, a ...any) { res.Failures = append(res.Failures, fmt.Sprintf(f, a...)) }
	defer func() { res.Duration = time.Since(start); res.Pass = len(res.Failures) == 0 }()

	svc := &fakeService{routes: c.HTTP}
	fake, nopt := NewFakeNet(svc)
	defer fake.Close()
	profiles := c.Profiles
	if len(profiles) == 0 {
		profiles = []string{"default"}
	}
	proc := &fakeProc{spec: c.Process}
	env := CompileEnv{
		Profiles: func() ([]string, string) { return profiles, profiles[0] },
		Settings: SettingsFunc(func(string, string) map[string]any { return c.Settings }),
		Secrets: SecretFunc(func(_, _, k string) (string, bool, error) {
			v, ok := c.Secrets[k]
			return v, ok, nil
		}),
		Proc:  proc,
		Net:   nopt,
		Clock: clock,
	}
	if c.Now != "" {
		t, err := time.Parse(time.RFC3339, c.Now)
		if err != nil {
			fail("now: %v", err)
			return
		}
		env.Clock = func() time.Time { return t }
	}
	acts, err := Compile(m, env)
	if err != nil {
		fail("compile: %v", err)
		return
	}
	host := &recordHost{}
	reg := actions.New(&actions.Env{Host: host}, acts...)
	name := m.ID + "." + c.Action
	act, ok := reg.Get(name)
	if !ok {
		fail("no action %s", name)
		return
	}
	args := map[string]any{}
	for k, v := range c.Params {
		args[k] = normalizeYAML(v)
	}
	if c.Account != "" {
		args["account"] = c.Account
	}
	raw, _ := json.Marshal(args)
	var asked *actions.Request
	caller := actions.Caller{Source: "test", Approve: func(_ context.Context, r actions.Request) error {
		asked = &r
		return nil
	}}
	callCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	result, callErr := reg.Call(callCtx, caller, name, raw)

	svc.mu.Lock()
	got := append([]fakeRequest(nil), svc.got...)
	miss := append([]string(nil), svc.miss...)
	svc.mu.Unlock()
	res.Requests = len(got)
	for _, mm := range miss {
		fail("%s", mm)
	}

	// what the case expects
	ex := c.Expect
	var resultJSON any
	if callErr == nil {
		b, _ := json.Marshal(result.Data)
		_ = json.Unmarshal(b, &resultJSON)
	}
	switch {
	case ex.Error != "":
		if callErr == nil {
			fail("expected an error containing %q, but the call succeeded", ex.Error)
		} else if !strings.Contains(callErr.Error(), ex.Error) {
			fail("error is %q, expected it to contain %q", callErr.Error(), ex.Error)
		}
	case callErr != nil:
		fail("the call failed: %v", callErr)
	}
	if ex.Result != nil && callErr == nil {
		for _, b := range subset(normalizeYAML(ex.Result), resultJSON, "result") {
			fail("%s", b)
		}
	}
	if ex.Summary != "" && !strings.Contains(result.Summary, ex.Summary) {
		fail("summary is %q, expected it to contain %q", result.Summary, ex.Summary)
	}
	if ex.Requests != nil && *ex.Requests != len(got) {
		fail("the service got %d requests, expected %d", len(got), *ex.Requests)
	}
	if len(ex.Calls) > 0 {
		var calls []string
		for _, g := range got {
			calls = append(calls, g.Method+" "+g.URL)
		}
		if strings.Join(calls, "\n") != strings.Join(ex.Calls, "\n") {
			fail("requests were\n    %s\nexpected\n    %s", strings.Join(calls, "\n    "), strings.Join(ex.Calls, "\n    "))
		}
	}
	if ex.Risk != "" {
		want, err := risk.ParseLevel(ex.Risk)
		if err != nil {
			fail("expect.risk: %v", err)
		} else if act.Level(actions.Args(args)) != want {
			fail("risk is %s, expected %s", act.Level(actions.Args(args)), want)
		}
	}
	describe := ""
	if act.Describe != nil {
		describe = act.Describe(actions.Args(args))
	}
	if ex.Describe != "" && !strings.Contains(describe, ex.Describe) {
		fail("approval text is %q, expected it to contain %q", describe, ex.Describe)
	}
	if len(ex.Objects) > 0 {
		var objs []string
		if asked != nil && asked.Preview != nil && asked.Preview.Plugin != nil {
			objs = asked.Preview.Plugin.Objects
		}
		for _, w := range ex.Objects {
			found := false
			for _, o := range objs {
				if strings.Contains(o, w) {
					found = true
				}
			}
			if !found {
				fail("the approval preview does not show %q (it shows %q)", w, objs)
			}
		}
	}
	if ex.Params != nil {
		if proc.got == nil {
			fail("the program was not started")
		} else {
			b, _ := json.Marshal(proc.got.Params)
			var pv any
			_ = json.Unmarshal(b, &pv)
			for _, bad := range subset(normalizeYAML(ex.Params), pv, "proc_params") {
				fail("%s", bad)
			}
		}
	}
	// approval must have been asked for anything above read-only
	if act.Level(actions.Args(args)) > risk.Low && callErr == nil && asked == nil {
		fail("a call above read-only was not sent for approval")
	}

	// leaks: nothing secret in any output
	var outputs []string
	if callErr != nil {
		outputs = append(outputs, "error: "+callErr.Error())
	}
	b, _ := json.Marshal(result)
	outputs = append(outputs, "result: "+string(b), "describe: "+describe)
	if asked != nil {
		b, _ := json.Marshal(asked.Preview)
		outputs = append(outputs, "approval: "+asked.Describe, "preview: "+string(b))
	}
	host.mu.Lock()
	for _, e := range host.events {
		b, _ := json.Marshal(e)
		outputs = append(outputs, "audit: "+string(b))
	}
	host.mu.Unlock()
	for k, sv := range c.Secrets {
		if len(sv) < 4 {
			continue
		}
		for _, o := range outputs {
			if strings.Contains(o, sv) {
				fail("secret %q appears in the output (%s…)", k, o[:min(len(o), 24)])
			}
		}
	}
	return
}
