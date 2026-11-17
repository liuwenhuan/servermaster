package plugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// SecretSource gives the secrets of a plugin. It is asked only when a request is about to be sent (or a process is
// about to start); the engine keeps the values for the one call and never writes them to a log, an error or a result.
type SecretSource interface {
	Secret(pluginID, profile, key string) (value string, ok bool, err error)
}

// SettingsSource gives the non-secret settings of one profile (key -> string, bool or int). Values that are not set
// may be left out: the defaults of the manifest apply.
type SettingsSource interface {
	Setting(pluginID, profile string) map[string]any
}

// SecretFunc and SettingsFunc adapt functions.
type SecretFunc func(pluginID, profile, key string) (string, bool, error)

func (f SecretFunc) Secret(id, p, k string) (string, bool, error) { return f(id, p, k) }

type SettingsFunc func(pluginID, profile string) map[string]any

func (f SettingsFunc) Setting(id, p string) map[string]any { return f(id, p) }

// CompileEnv is what the engine needs from the application.
type CompileEnv struct {
	Dir      string                              // the plugin directory (process actions)
	Profiles func() (names []string, def string) // profiles and the default; nil means one profile, "default"
	Settings SettingsSource
	Secrets  SecretSource
	Proc     ProcRunner
	Tr       func(string) string // translation of the manifest's text; nil leaves it as it is
	Net      NetOptions
	Limiter  *RateLimiter     // one per plugin; nil makes one (120 a minute)
	Clock    func() time.Time // {{now}} and {{today}}; nil = the system clock (tests set it)
	Source   string           // where the plugin comes from, for the approval text
}

func (e CompileEnv) tr(s string) string {
	if e.Tr != nil {
		return e.Tr(s)
	}
	return s
}

func (e CompileEnv) profiles() ([]string, string) {
	if e.Profiles != nil {
		n, d := e.Profiles()
		if d == "" && len(n) > 0 {
			d = n[0]
		}
		if d != "" {
			return n, d
		}
	}
	return []string{"default"}, "default"
}

// engine runs the actions of one manifest.
type engine struct {
	m       *Manifest
	env     CompileEnv
	g       *guard
	client  *http.Client
	limiter *RateLimiter
	setDecl map[string]*Setting
	rx      map[string]*regexp.Regexp
}

func newEngine(m *Manifest, env CompileEnv) *engine {
	e := &engine{m: m, env: env, setDecl: map[string]*Setting{}}
	for i := range m.Settings {
		e.setDecl[m.Settings[i].Key] = &m.Settings[i]
	}
	e.rx = map[string]*regexp.Regexp{}
	for _, a := range m.Actions {
		for _, p := range a.Params {
			if re, err := regexp.Compile(p.Pattern); p.Pattern != "" && err == nil {
				e.rx[p.Pattern] = re
			}
		}
	}
	e.g = newGuard(env.Net, m.Permissions.Network)
	e.client = e.g.client()
	e.limiter = env.Limiter
	if e.limiter == nil {
		e.limiter = NewRateLimiter(120)
	}
	if env.Net.Now != nil {
		e.limiter.SetClock(env.Net.Now)
	}
	return e
}

// ---- one call

type call struct {
	e        *engine
	profile  string
	settings map[string]any
	secrets  map[string]string
	scrub    *scrubber
	requests int
}

// Missing lists the settings the plugin needs and the profile does not have (required ones; secrets by key).
func Missing(m *Manifest, env CompileEnv, profile string) []string {
	var out []string
	st := map[string]any{}
	if env.Settings != nil {
		st = env.Settings.Setting(m.ID, profile)
	}
	for _, s := range m.Settings {
		if !s.Required {
			continue
		}
		if s.Type == "secret" {
			if env.Secrets != nil {
				if v, ok, _ := env.Secrets.Secret(m.ID, profile, s.Key); ok && v != "" {
					continue
				}
			}
			out = append(out, s.Key)
			continue
		}
		if v, ok := st[s.Key]; (ok && asString(v) != "") || s.Default != nil {
			continue
		}
		out = append(out, s.Key)
	}
	return out
}

func (e *engine) newCall(profile string) (*call, error) {
	c := &call{e: e, profile: profile, settings: map[string]any{}, secrets: map[string]string{}, scrub: &scrubber{}}
	var raw map[string]any
	if e.env.Settings != nil {
		raw = e.env.Settings.Setting(e.m.ID, profile)
	}
	var missing []string
	for _, s := range e.m.Settings {
		if s.Type == "secret" {
			if e.env.Secrets == nil {
				if s.Required {
					missing = append(missing, s.Key)
				}
				continue
			}
			v, ok, err := e.env.Secrets.Secret(e.m.ID, profile, s.Key)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrNotConfigured, err)
			}
			// A key copied from a web page often carries a line break or spaces at its ends; in a header they make
			// the request invalid ("invalid header field value") or the service rejects the format.
			v = strings.TrimSpace(v)
			if ok && v != "" {
				c.secrets[s.Key] = v
				c.scrub.add(v)
			} else if s.Required {
				missing = append(missing, s.Key)
			}
			continue
		}
		v, ok := raw[s.Key]
		if sv, isStr := v.(string); isStr {
			v = strings.TrimSpace(sv)
		}
		if !ok || asString(v) == "" {
			if s.Default != nil {
				v, ok = s.Default, true
			}
		}
		if !ok || asString(v) == "" {
			if s.Required {
				missing = append(missing, s.Key)
			}
			continue
		}
		c.settings[s.Key] = coerceSetting(s.Type, v)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotConfigured, fmt.Sprintf(i18n.Tr("插件「%s」还没配置完整，缺少：%s"), e.m.Name, strings.Join(missing, ", ")))
	}
	return c, nil
}

func coerceSetting(typ string, v any) any {
	switch typ {
	case "int":
		switch x := v.(type) {
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				return n
			}
		case float64:
			return int(x)
		}
	case "bool":
		if s, ok := v.(string); ok {
			return s == "true" || s == "1"
		}
	}
	return v
}

func (c *call) scope(params map[string]any) *Scope {
	return &Scope{Params: params, Steps: map[string]any{}, Settings: c.settings, Account: c.profile, Now: c.e.env.Clock}
}

// ---- secret scrubbing

type scrubber struct{ vals []string }

func (s *scrubber) add(v string) {
	if len(v) < 4 {
		return
	}
	for _, x := range []string{v, url.QueryEscape(v), escapeStrict(v), base64.StdEncoding.EncodeToString([]byte(v)), base64.RawStdEncoding.EncodeToString([]byte(v))} {
		if x != "" && !slices.Contains(s.vals, x) {
			s.vals = append(s.vals, x)
		}
	}
	sort.Slice(s.vals, func(i, j int) bool { return len(s.vals[i]) > len(s.vals[j]) })
}

func (s *scrubber) str(x string) string {
	if s == nil {
		return x
	}
	for _, v := range s.vals {
		if strings.Contains(x, v) {
			x = strings.ReplaceAll(x, v, "***")
		}
	}
	return x
}

// value scrubs every string (and key) of a decoded JSON value.
func (s *scrubber) value(v any) any {
	if s == nil || len(s.vals) == 0 {
		return v
	}
	switch x := v.(type) {
	case string:
		return s.str(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = s.value(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[s.str(k)] = s.value(e)
		}
		return out
	case json.Number:
		if s.str(x.String()) != x.String() {
			return "***"
		}
	}
	return v
}

// ---- building a request

type builtReq struct {
	method string
	u      *url.URL
	header http.Header
	body   []byte
}

func omittable(err error) bool {
	var me *MissingError
	if errors.As(err, &me) {
		switch me.Ref.Root {
		case "params", "settings", "account":
			return true
		}
	}
	return false
}

func (c *call) build(r Request, sc *Scope) (*builtReq, error) {
	ut, err := ParseTemplate(r.URL)
	if err != nil {
		return nil, err
	}
	raw, err := ut.RenderURL(sc)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("bad address after the template: %v", c.scrub.str(err.Error()))
	}
	br := &builtReq{method: strings.ToUpper(r.Method), u: u, header: http.Header{}}
	if br.method == "" {
		br.method = "GET"
	}
	if len(r.Query) > 0 {
		q := u.Query()
		keys := make([]string, 0, len(r.Query))
		for k := range r.Query {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			vals, err := queryValues(r.Query[k], sc)
			if err != nil {
				return nil, fmt.Errorf("query %s: %w", k, err)
			}
			for i, v := range vals {
				if i == 0 {
					q.Set(k, v)
				} else {
					q.Add(k, v)
				}
			}
		}
		u.RawQuery = q.Encode()
	}
	for k, hv := range r.Headers {
		t, err := ParseTemplate(hv)
		if err != nil {
			return nil, err
		}
		s, err := t.Render(sc)
		if err != nil {
			if omittable(err) {
				continue
			}
			return nil, fmt.Errorf("header %s: %w", k, err)
		}
		if strings.ContainsAny(s, "\r\n\x00") {
			return nil, fmt.Errorf("header %s: a value has a line break", k)
		}
		br.header.Set(k, s)
	}
	if r.Body != nil {
		v, omit, err := renderBody(r.Body, sc)
		if err != nil {
			return nil, fmt.Errorf("body: %w", err)
		}
		if !omit {
			if r.GraphQLRead {
				if bm, ok := v.(map[string]any); !ok || !graphqlDocOK(bm) {
					return nil, errors.New("graphql: the request is not a plain GraphQL query (only query, variables, operationName; no mutation, subscription, @defer)")
				}
			}
			switch x := v.(type) {
			case string:
				br.body = []byte(x)
			default:
				b, err := json.Marshal(x)
				if err != nil {
					return nil, err
				}
				br.body = b
				if br.header.Get("Content-Type") == "" {
					br.header.Set("Content-Type", "application/json")
				}
			}
			if len(br.body) > 1<<20 {
				return nil, errors.New("request body is larger than 1 MB")
			}
		}
	}
	return br, nil
}

// queryValues renders the value of a query key: a scalar, or a list of scalars (repeated key). A value that is
// missing leaves the key out.
func queryValues(v any, sc *Scope) ([]string, error) {
	switch x := v.(type) {
	case []any:
		var out []string
		for _, e := range x {
			s, err := queryValues(e, sc)
			if err != nil {
				return nil, err
			}
			out = append(out, s...)
		}
		return out, nil
	case string:
		t, err := ParseTemplate(x)
		if err != nil {
			return nil, err
		}
		val, err := t.RenderValue(sc)
		if err != nil {
			if omittable(err) {
				return nil, nil
			}
			return nil, err
		}
		// A filter whose value is empty (an optional parameter passed as "", a setting left blank) is left out:
		// "?name=" or "?account.name=" asks the service for items whose name is empty, which matches nothing.
		if t.HasHoles() {
			if s, ok := val.(string); val == nil || ok && strings.TrimSpace(s) == "" {
				return nil, nil
			}
		}
		if l, ok := val.([]any); ok {
			return queryValues(l, &Scope{})
		}
		switch val.(type) {
		case map[string]any:
			return nil, errors.New("an object cannot be a query value")
		}
		return []string{asString(val)}, nil
	case nil:
		return nil, nil
	case map[string]any:
		return nil, errors.New("an object cannot be a query value")
	}
	return []string{asString(v)}, nil
}

// renderBody renders a JSON-like structure: strings are templates (a whole-value template keeps its type); a field
// whose value is missing is left out.
func renderBody(x any, sc *Scope) (val any, omit bool, err error) {
	switch t := x.(type) {
	case string:
		tp, err := ParseTemplate(t)
		if err != nil {
			return nil, false, err
		}
		v, err := tp.RenderValue(sc)
		if err != nil {
			if omittable(err) {
				return nil, true, nil
			}
			return nil, false, err
		}
		return v, false, nil
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			v, om, err := renderBody(e, sc)
			if err != nil {
				return nil, false, fmt.Errorf("%s: %w", k, err)
			}
			if !om {
				out[k] = v
			}
		}
		return out, false, nil
	case []any:
		out := make([]any, 0, len(t))
		for _, e := range t {
			v, om, err := renderBody(e, sc)
			if err != nil {
				return nil, false, err
			}
			if !om {
				out = append(out, v)
			}
		}
		return out, false, nil
	}
	return x, false, nil
}

// ---- sending

func (c *call) authFor(u *url.URL) (http.Header, error) {
	h := http.Header{}
	key := hostKey(u.Host)
	for _, r := range c.e.m.Auth {
		if hostKey(r.Host) != key {
			continue
		}
		t, err := ParseTemplate(r.Value)
		if err != nil {
			return nil, err
		}
		s, err := t.Render(&Scope{Secrets: c.secrets, Settings: c.settings, Account: c.profile})
		if err != nil {
			if errors.Is(err, ErrMissing) {
				continue // an optional credential that is not set
			}
			return nil, err
		}
		// A key pasted together with its scheme ("Bearer abc") would be sent as "Bearer Bearer abc".
		if f := strings.Fields(s); len(f) >= 3 && strings.EqualFold(f[0], "bearer") && strings.EqualFold(f[1], "bearer") {
			s = f[0] + " " + strings.Join(f[2:], " ")
		}
		c.scrub.add(s)
		h.Set(r.Header, s)
	}
	return h, nil
}

// do sends one request and returns the status and the body (at most MaxBody).
func (c *call) do(ctx context.Context, br *builtReq) (int, []byte, http.Header, error) {
	g := c.e.g
	if err := g.checkURL(br.u); err != nil {
		return 0, nil, nil, err
	}
	if c.e.env.Net.Proxy != nil {
		if err := g.checkResolved(ctx, br.u.Hostname()); err != nil {
			return 0, nil, nil, err
		}
	}
	if c.requests >= MaxRequestsPerRun {
		return 0, nil, nil, fmt.Errorf("%s", i18n.Tr("一次调用的请求太多，已中止"))
	}
	if !c.e.limiter.Allow() {
		return 0, nil, nil, fmt.Errorf("%w: %s", ErrRateLimited, i18n.Tr("插件请求太频繁，请稍后再试"))
	}
	c.requests++
	ctx, cancel := context.WithTimeout(ctx, c.e.env.Net.timeout())
	defer cancel()
	var body io.Reader
	if br.body != nil {
		body = bytes.NewReader(br.body)
	}
	req, err := http.NewRequestWithContext(ctx, br.method, br.u.String(), body)
	if err != nil {
		return 0, nil, nil, err
	}
	for k, vs := range br.header {
		req.Header[k] = slices.Clone(vs)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	req.Header.Set("User-Agent", "plugin-engine/1")
	ah, err := c.authFor(br.u)
	if err != nil {
		return 0, nil, nil, err
	}
	for k, vs := range ah {
		req.Header[k] = vs
	}
	resp, err := c.e.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, nil, nil, &scrubbedError{msg: c.scrub.str(err.Error()), err: err}
	}
	defer resp.Body.Close()
	max := c.e.env.Net.maxBody()
	if resp.ContentLength > max {
		return 0, nil, nil, fmt.Errorf("%w: %s", ErrTooLarge, i18n.Tr("响应超过 2 MB，已放弃"))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return 0, nil, nil, errors.New(c.scrub.str(err.Error()))
	}
	if int64(len(data)) > max {
		return 0, nil, nil, fmt.Errorf("%w: %s", ErrTooLarge, i18n.Tr("响应超过 2 MB，已放弃"))
	}
	return resp.StatusCode, data, resp.Header, nil
}

// scrubbedError keeps the kind of an error (errors.Is still works) but shows only the text with secrets removed.
type scrubbedError struct {
	msg string
	err error
}

func (e *scrubbedError) Error() string { return e.msg }
func (e *scrubbedError) Unwrap() error { return e.err }

func parseBody(data []byte) any {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err == nil && !dec.More() {
		return v
	}
	if !utf8.Valid(data) {
		return nil
	}
	return string(data)
}

// httpError builds the error of a non-2xx answer.
func (c *call) httpError(status int, data []byte, errPath string) error {
	v := parseBody(data)
	msg := ""
	if errPath != "" {
		msg = errorText(v, errPath)
	}
	if msg == "" {
		for _, p := range []string{"errors.0.message", "error.message", "message", "error", "detail", "error_description"} {
			if x, ok := getPath(v, splitPath(p)); ok {
				if s, ok := x.(string); ok && s != "" {
					msg = errorText(v, p)
					break
				}
			}
		}
	}
	if msg == "" {
		if s, ok := v.(string); ok {
			msg = s
		}
	}
	return &HTTPError{Status: status, Message: c.scrub.str(clipBytes(msg, 300))}
}

// errorText is the message at path in an error answer, with what services put next to it: the first message of a
// chain of causes and the error code (Cloudflare: {"code": 6003, "message": "Invalid request headers",
// "error_chain": [{"code": 6111, "message": "Invalid format for Authorization header"}]}). Without them the user
// only sees the vague outer message.
func errorText(body any, path string) string {
	parts := splitPath(path)
	x, ok := getPath(body, parts)
	if !ok {
		return ""
	}
	msg := asString(x)
	if msg == "" || len(parts) == 0 {
		return msg
	}
	parent, _ := getPath(body, parts[:len(parts)-1])
	pm, ok := parent.(map[string]any)
	if !ok {
		return msg
	}
	if ch, ok := getPath(pm, []string{"error_chain", "0", "message"}); ok {
		if s := asString(ch); s != "" && s != msg {
			msg += ": " + s
		}
	}
	if code, ok := pm["code"]; ok {
		if s := asString(code); s != "" && len(s) <= 20 {
			msg += " (code " + s + ")"
		}
	}
	return msg
}

// clipBytes shortens s to at most n bytes without cutting a character.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// ---- steps

type notFoundError struct{ msg string }

func (e *notFoundError) Error() string        { return e.msg }
func (e *notFoundError) Is(target error) bool { return target == ErrNotFound }

func isEmptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case json.Number:
		n, err := x.Int64()
		return int(n), err == nil
	case float64:
		return int(x), true
	case int:
		return x, true
	case string:
		n, err := strconv.Atoi(x)
		return n, err == nil
	}
	return 0, false
}

func (c *call) runSteps(ctx context.Context, steps []Step, sc *Scope) error {
	for i := range steps {
		if err := c.runStep(ctx, &steps[i], sc); err != nil {
			return err
		}
	}
	return nil
}

func (c *call) runStep(ctx context.Context, s *Step, sc *Scope) error {
	br, err := c.build(s.Request, sc)
	if err != nil {
		return fmt.Errorf("%s: %w", s.ID, err)
	}
	var val any
	if p := s.Paginate; p != nil {
		val, err = c.paginate(ctx, br, s, p)
	} else {
		var status int
		var data []byte
		status, data, _, err = c.do(ctx, br)
		if err == nil {
			if status < 200 || status > 299 {
				return c.httpError(status, data, s.ErrorPath)
			}
			val = parseBody(data)
			// GraphQL answers an error with HTTP 200 and the message in the body ("errors"): a step that names its
			// error path treats a message found there as a failure instead of handing back an empty result.
			if s.ErrorPath != "" {
				if msg := errorText(val, s.ErrorPath); msg != "" {
					return &HTTPError{Status: status, Message: c.scrub.str(clipBytes(msg, 300))}
				}
			}
		}
	}
	if err != nil {
		return err
	}
	val = c.scrub.value(val)
	if s.Filter != nil {
		if val, err = c.filter(val, s.Filter, sc); err != nil {
			return err
		}
	}
	if s.Pick != "" {
		v, ok := getPath(val, splitPath(s.Pick))
		if !ok {
			v = nil
		}
		val = v
	}
	if s.WhenNotFound != nil && isEmptyValue(val) {
		msg := s.ID
		if t, err := ParseTemplate(s.WhenNotFound.Error); err == nil {
			lc := *sc
			lc.Lenient = true
			if m, err := t.Render(&lc); err == nil {
				msg = m
			}
		}
		return &notFoundError{c.scrub.str(msg)}
	}
	sc.Steps[s.ID] = val
	return nil
}

func (c *call) paginate(ctx context.Context, br *builtReq, s *Step, p *Paginate) (any, error) {
	var first any
	var acc []any
	items := splitPath(p.Items)
	for page := 1; page <= p.MaxPages; page++ {
		pr := *br
		u := *br.u
		q := u.Query()
		q.Set(p.PageParam, strconv.Itoa(page))
		if p.PerPageParam != "" {
			q.Set(p.PerPageParam, strconv.Itoa(p.PerPage))
		}
		u.RawQuery = q.Encode()
		pr.u = &u
		status, data, _, err := c.do(ctx, &pr)
		if err != nil {
			return nil, err
		}
		if status < 200 || status > 299 {
			return nil, c.httpError(status, data, s.ErrorPath)
		}
		body := parseBody(data)
		if page == 1 {
			first = body
		}
		got, _ := getPath(body, items)
		list, _ := got.([]any)
		acc = append(acc, list...)
		if len(list) == 0 {
			break
		}
		if p.TotalPages != "" {
			if tv, ok := getPath(body, splitPath(p.TotalPages)); ok {
				if n, ok := toInt(tv); ok {
					if page >= n {
						break
					}
					continue
				}
			}
		}
		if len(list) < p.PerPage {
			break
		}
	}
	if len(items) == 0 {
		return acc, nil
	}
	if acc == nil {
		acc = []any{}
	}
	if !setPath(first, items, acc) {
		return acc, nil
	}
	return first, nil
}

// ---- filter

// filterError is a filter that kept nothing, or kept items of several accounts (or whatever unique names).
type filterError struct{ msg string }

func (e *filterError) Error() string        { return e.msg }
func (e *filterError) Is(target error) bool { return target == ErrNotFound }

// filter applies a Filter to the list in an answer (see Filter) and puts the kept items back in place.
func (c *call) filter(val any, f *Filter, sc *Scope) (any, error) {
	items := f.Items
	if items == "" {
		items = "result"
	}
	path := splitPath(items)
	got, ok := getPath(val, path)
	list, isList := got.([]any)
	if !ok || !isList {
		return val, nil
	}
	want := ""
	if t, err := ParseTemplate(f.Value); err == nil {
		if s, err := t.Render(sc); err == nil {
			want = strings.ToLower(strings.TrimSpace(s))
		} else if !omittable(err) {
			return nil, err
		}
	}
	render := func(tmpl string) string {
		t, err := ParseTemplate(c.e.env.tr(tmpl))
		if err != nil {
			return tmpl
		}
		lc := *sc
		lc.Lenient = true
		s, err := t.Render(&lc)
		if err != nil {
			return tmpl
		}
		return s
	}
	kept := list
	if want != "" && len(list) > 0 {
		var exact, part []any
		for _, it := range list {
			e, p := false, false
			for _, fp := range f.Paths {
				x, ok := getPath(it, splitPath(fp))
				if !ok {
					continue
				}
				v := strings.ToLower(strings.TrimSpace(asString(x)))
				if v == "" {
					continue
				}
				if v == want {
					e = true
				} else if strings.Contains(v, want) {
					p = true
				}
			}
			if e {
				exact = append(exact, it)
			} else if p {
				part = append(part, it)
			}
		}
		kept = exact
		if len(kept) == 0 {
			kept = part
		}
		if len(kept) == 0 {
			msg := render(f.Error)
			if msg == "" {
				msg = fmt.Sprintf(i18n.Tr("「%s」没有匹配到任何一项"), strings.TrimSpace(want))
			}
			if vals := distinctValues(list, f.Show); len(vals) > 0 {
				msg += i18n.Tr("。可选：") + strings.Join(vals, "、")
			}
			return nil, &filterError{c.scrub.str(msg)}
		}
	}
	if f.Unique != "" && len(kept) > 1 {
		if u := distinctValues(kept, f.Unique); len(u) > 1 {
			msg := render(f.Ambiguous)
			if msg == "" {
				msg = i18n.Tr("匹配到多项，无法确定用哪一个")
			}
			show := f.Show
			if show == "" {
				show = f.Unique
			}
			msg += i18n.Tr("。可选：") + strings.Join(distinctValues(kept, show), "、")
			return nil, &filterError{c.scrub.str(msg)}
		}
	}
	if kept == nil {
		kept = []any{}
	}
	if len(path) == 0 {
		return kept, nil
	}
	if !setPath(val, path, kept) {
		return kept, nil
	}
	return val, nil
}

// distinctValues lists the different values of a field over items, in order of appearance (at most 20).
func distinctValues(list []any, field string) []string {
	if field == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, it := range list {
		x, ok := getPath(it, splitPath(field))
		if !ok {
			continue
		}
		s := asString(x)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) == 20 {
			break
		}
	}
	return out
}

// ---- results

const maxResultBytes = 60 << 10

// lookupFrom resolves "steps.<id>.path".
func lookupFrom(from string, sc *Scope) (any, bool) {
	parts := splitPath(from)
	if len(parts) < 2 || parts[0] != "steps" {
		return nil, false
	}
	v, ok := sc.Steps[parts[1]]
	if !ok {
		return nil, false
	}
	return getPath(v, parts[2:])
}

func pickFields(obj any, fields []string) any {
	m, ok := obj.(map[string]any)
	if !ok || len(fields) == 0 {
		return obj
	}
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		name, p := splitField(f)
		if v, ok := getPath(m, splitPath(p)); ok {
			out[name] = v
		}
	}
	return out
}

// mapResult builds what the caller gets from the result spec.
func mapResult(spec *ResultSpec, sc *Scope, sc2 *scrubber, tr func(string) string) (any, string) {
	if tr == nil {
		tr = func(s string) string { return s }
	}
	v, _ := lookupFrom(spec.From, sc)
	var data any
	summary := ""
	switch x := v.(type) {
	case []any:
		limit := spec.Limit
		if limit <= 0 {
			limit = 200
		}
		items := make([]any, 0, min(len(x), limit))
		size := 0
		truncated := false
		for i, e := range x {
			if i >= limit {
				truncated = true
				break
			}
			m := pickFields(e, spec.Fields)
			b, _ := json.Marshal(m)
			if size += len(b); size > maxResultBytes && len(items) > 0 {
				truncated = true
				break
			}
			items = append(items, m)
		}
		data = map[string]any{"count": len(x), "truncated": truncated, "items": items}
		summary = fmt.Sprintf(i18n.Tr("共 %d 条"), len(x))
		if truncated {
			summary += fmt.Sprintf(i18n.Tr("，只返回前 %d 条"), len(items))
		}
		if len(x) == 0 && spec.Empty != "" {
			// An empty list is the answer the user least understands ("it cannot read anything"): the manifest says
			// why it may be empty and what to check. It goes to the data too, so the assistant reads it.
			if t, err := ParseTemplate(tr(spec.Empty)); err == nil {
				lc := *sc
				lc.Lenient = true
				if s, err := t.Render(&lc); err == nil && s != "" {
					data.(map[string]any)["note"] = s
					return sc2.value(data), sc2.str(s)
				}
			}
		}
	case nil:
		data = map[string]any{}
	default:
		data = pickFields(v, spec.Fields)
	}
	if spec.Summary != "" {
		if t, err := ParseTemplate(spec.Summary); err == nil {
			lc := *sc
			lc.Lenient = true
			if s, err := t.Render(&lc); err == nil {
				summary = s
			}
		}
	}
	return sc2.value(data), sc2.str(summary)
}

// previewLines turns the objects of a preview into one line each.
func previewLines(spec *ResultSpec, sc *Scope, scr *scrubber) []string {
	v, _ := lookupFrom(spec.From, sc)
	var objs []any
	switch x := v.(type) {
	case []any:
		objs = x
	case nil:
	default:
		objs = []any{x}
	}
	const maxLines = 20
	var out []string
	for i, o := range objs {
		if i >= maxLines {
			out = append(out, fmt.Sprintf(i18n.Tr("…另有 %d 项"), len(objs)-maxLines))
			break
		}
		out = append(out, scr.str(oneLine(o, spec.Fields)))
	}
	return out
}

func oneLine(o any, fields []string) string {
	m, ok := o.(map[string]any)
	if !ok {
		return clip(asString(o), 200)
	}
	var parts []string
	if len(fields) == 0 {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, k+": "+clip(asString(m[k]), 80))
		}
		return clip(strings.Join(parts, " · "), 240)
	}
	for _, f := range fields {
		name, p := splitField(f)
		if v, ok := getPath(m, splitPath(p)); ok {
			parts = append(parts, name+": "+clip(asString(v), 80))
		}
	}
	return clip(strings.Join(parts, " · "), 240)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// ---- health check

// HealthResult is the answer of the connection test.
type HealthResult struct {
	OK       bool
	Status   int
	Message  string // for the user, secrets removed
	Duration time.Duration
}

// RunHealthcheck is Healthcheck under the name the manager uses.
func RunHealthcheck(ctx context.Context, m *Manifest, env CompileEnv, profile string) (HealthResult, error) {
	return Healthcheck(ctx, m, env, profile)
}

// Healthcheck runs the connection test of the manifest for one profile: the request (and its fallbacks, in order,
// while they are answered with an HTTP error or miss their expectation), then the details of a passing test. The
// message says what was checked and, on failure, what the service answered (status, message, code).
func Healthcheck(ctx context.Context, m *Manifest, env CompileEnv, profile string) (HealthResult, error) {
	h := m.Healthcheck
	if h == nil {
		return HealthResult{}, errors.New(i18n.Tr("这个插件没有提供连接测试"))
	}
	e := newEngine(m, env)
	c, err := e.newCall(profile)
	if err != nil {
		return HealthResult{}, err
	}
	start := time.Now()
	probes := append([]HealthProbe{{Request: h.Request, Expect: h.Expect}}, h.Fallback...)
	var res HealthResult
	var fails []string
	passed := -1
	var passNote string
	for i, p := range probes {
		status, note, err := c.probe(ctx, p)
		res.Status = status
		if err == nil {
			passed, passNote = i, note
			break
		}
		var he *HTTPError
		var ex *expectError
		if !errors.As(err, &he) && !errors.As(err, &ex) { // the network, the guard, the configuration: no fallback helps
			res.Duration = time.Since(start)
			res.Message = c.scrub.str(err.Error())
			return res, &scrubbedError{msg: res.Message, err: err}
		}
		fails = append(fails, c.scrub.str(probeLabel(p.Request)+"："+err.Error()))
	}
	if passed < 0 {
		res.Duration = time.Since(start)
		res.Message = strings.Join(fails, "\n")
		return res, errors.New(res.Message)
	}
	var lines []string
	if passNote != "" {
		lines = append(lines, passNote)
	}
	if passed > 0 {
		lines = append(lines, e.env.tr(probes[passed].Note))
		lines = append(lines, i18n.Tr("前面的检查没有通过：")+strings.Join(fails, "；"))
	}
	for _, d := range h.Details {
		lines = append(lines, c.detail(ctx, d))
	}
	res.OK = true
	res.Duration = time.Since(start)
	var keep []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			keep = append(keep, l)
		}
	}
	res.Message = c.scrub.str(strings.Join(keep, "\n"))
	if res.Message == "" {
		res.Message = i18n.Tr("连接正常")
	}
	return res, nil
}

// expectError is a test answer that did not meet its expectation.
type expectError struct{ msg string }

func (e *expectError) Error() string { return e.msg }

// probeLabel names a check by the path of its address (what the user can look up in the service's documentation).
func probeLabel(r Request) string {
	u := r.URL
	if p, err := url.Parse(u); err == nil && p.Path != "" {
		u = p.Path
	}
	return u
}

// probe runs one check; note describes what a passing answer showed (path = value).
func (c *call) probe(ctx context.Context, p HealthProbe) (int, string, error) {
	br, err := c.build(p.Request, c.scope(nil))
	if err != nil {
		return 0, "", err
	}
	status, data, _, err := c.do(ctx, br)
	if err != nil {
		return status, "", err
	}
	if status < 200 || status > 299 {
		return status, "", c.httpError(status, data, "")
	}
	if p.Expect == nil {
		return status, "", nil
	}
	body := c.scrub.value(parseBody(data))
	got, ok := getPath(body, splitPath(p.Expect.Path))
	switch {
	case !ok:
		msg := fmt.Sprintf(i18n.Tr("返回内容里没有 %s"), p.Expect.Path)
		if he := c.httpError(status, data, ""); he.(*HTTPError).Message != "" {
			msg += "（" + he.(*HTTPError).Message + "）"
		}
		return status, "", &expectError{msg}
	case p.Expect.Equals != nil && asString(got) != asString(p.Expect.Equals):
		return status, "", &expectError{fmt.Sprintf(i18n.Tr("%s 是 %s，应为 %s"), p.Expect.Path, clip(asString(got), 60), asString(p.Expect.Equals))}
	}
	if p.Expect.Equals != nil {
		return status, fmt.Sprintf("%s = %s", p.Expect.Path, clip(asString(got), 60)), nil
	}
	return status, "", nil
}

// detail is one line "label: value" of a passing test; a failure is shown in the line, it does not fail the test.
func (c *call) detail(ctx context.Context, d HealthDetail) string {
	label := c.e.env.tr(d.Label)
	br, err := c.build(d.Request, c.scope(nil))
	if err != nil {
		return label + "：" + c.scrub.str(err.Error())
	}
	status, data, _, err := c.do(ctx, br)
	if err != nil {
		return label + "：" + c.scrub.str(err.Error())
	}
	if status < 200 || status > 299 {
		return label + "：" + i18n.Tr("读取失败") + "（" + c.httpError(status, data, "").Error() + "）"
	}
	body := c.scrub.value(parseBody(data))
	if d.Filter != nil {
		if body, err = c.filter(body, d.Filter, c.scope(nil)); err != nil {
			return label + "：" + err.Error()
		}
	}
	v, ok := getPath(body, splitPath(d.Path))
	if !ok {
		return label + "：" + i18n.Tr("未知")
	}
	if d.Distinct != "" {
		l, _ := v.([]any)
		vals := distinctValues(l, d.Distinct)
		if len(vals) == 0 {
			return label + "：" + i18n.Tr("无")
		}
		return label + "：" + clip(strings.Join(vals, "、"), 240)
	}
	return label + "：" + clip(asString(v), 120)
}
