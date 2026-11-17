package wire

// The rig of the end-to-end tests of the plugin system: a real store, core, action registry, plugin manager (built-in
// Cloudflare plugin included), a scripted language model on a real assistant session, and an HTTPS service that stands
// in for api.cloudflare.com. Nothing here talks to the network.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/mgr"
	"github.com/vpsmaster/app-mygo/internal/plugin/proc"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// pwireToken values are what the tests must never find outside the keychain and the Authorization header.
const (
	pwireTokA = "cfut_PWIRE_secret_token_AAAA1111"
	pwireTokB = "cfut_PWIRE_secret_token_BBBB2222"
)

// pwireReq is one request the fake Cloudflare saw.
type pwireReq struct {
	Method, Path, Query, Auth, Body string
}

// pwireCF is the fake Cloudflare: one zone per token.
type pwireCF struct {
	mu    sync.Mutex
	reqs  []pwireReq
	zones map[string]string // token -> the zone it can see
	recs  map[string][]map[string]any
	next  int
	fn    *plugin.FakeNet
	net   plugin.NetOptions
}

func pwireNewCF(t *testing.T) *pwireCF {
	f := &pwireCF{zones: map[string]string{pwireTokA: "example.com", pwireTokB: "other.org"}, recs: map[string][]map[string]any{}}
	f.recs["example.com"] = []map[string]any{{"id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "type": "A", "name": "www.example.com", "content": "1.2.3.4", "ttl": 1, "proxied": false}}
	f.fn, f.net = plugin.NewFakeNet(http.HandlerFunc(f.serve))
	t.Cleanup(f.fn.Close)
	return f
}

func pwireJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *pwireCF) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body := ""
	if r.Body != nil {
		b := make([]byte, 1<<16)
		n, _ := r.Body.Read(b)
		body = string(b[:n])
	}
	auth := r.Header.Get("Authorization")
	f.reqs = append(f.reqs, pwireReq{r.Method, r.URL.Path, r.URL.RawQuery, auth, body})
	zone, ok := f.zones[strings.TrimPrefix(auth, "Bearer ")]
	if !ok {
		pwireJSON(w, 403, map[string]any{"success": false, "errors": []map[string]any{{"message": "Invalid API Token"}}})
		return
	}
	zid := "zid-" + zone
	p := strings.TrimPrefix(r.URL.Path, "/client/v4")
	switch {
	case p == "/user/tokens/verify":
		pwireJSON(w, 200, map[string]any{"success": true, "result": map[string]any{"id": "tokid", "status": "active"}})
	case p == "/zones":
		res := []map[string]any{}
		if n := r.URL.Query().Get("name"); n == "" || n == zone {
			res = append(res, map[string]any{"id": zid, "name": zone, "status": "active", "paused": false, "type": "full",
				"plan": map[string]any{"name": "Free"}, "name_servers": []string{"a.ns.test", "b.ns.test"}, "account": map[string]any{"name": "Acme"}})
		}
		pwireJSON(w, 200, map[string]any{"success": true, "result": res, "result_info": map[string]any{"total_pages": 1}})
	case p == "/zones/"+zid+"/dns_records" && r.Method == "GET":
		pwireJSON(w, 200, map[string]any{"success": true, "result": f.recs[zone], "result_info": map[string]any{"total_pages": 1}})
	case p == "/zones/"+zid+"/dns_records" && r.Method == "POST":
		var rec map[string]any
		_ = json.Unmarshal([]byte(body), &rec)
		f.next++
		rec["id"] = hex.EncodeToString([]byte(fmt.Sprintf("%016d", f.next)))
		f.recs[zone] = append(f.recs[zone], rec)
		pwireJSON(w, 200, map[string]any{"success": true, "result": rec})
	case strings.HasPrefix(p, "/zones/"+zid+"/dns_records/"):
		id := strings.TrimPrefix(p, "/zones/"+zid+"/dns_records/")
		for i, rec := range f.recs[zone] {
			if rec["id"] != id {
				continue
			}
			if r.Method == "DELETE" {
				f.recs[zone] = append(f.recs[zone][:i:i], f.recs[zone][i+1:]...)
				pwireJSON(w, 200, map[string]any{"success": true, "result": map[string]any{"id": id}})
				return
			}
			pwireJSON(w, 200, map[string]any{"success": true, "result": rec})
			return
		}
		pwireJSON(w, 404, map[string]any{"success": false, "errors": []map[string]any{{"message": "Record does not exist"}}})
	case p == "/graphql" && zone == "other.org": // GraphQL answers a refusal with HTTP 200 and the message in the body
		pwireJSON(w, 200, map[string]any{"data": nil, "errors": []map[string]any{{"message": "Actor does not have permission analytics.read for zone"}}})
	case p == "/graphql":
		pwireJSON(w, 200, map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []map[string]any{{"httpRequests1dGroups": []map[string]any{
			{"dimensions": map[string]any{"date": "2026-11-13"}, "sum": map[string]any{"requests": 120, "threats": 3}}}}}}}})
	default:
		pwireJSON(w, 404, map[string]any{"success": false, "errors": []map[string]any{{"message": "no route " + p}}})
	}
}

func (f *pwireCF) seen() []pwireReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pwireReq(nil), f.reqs...)
}

// count of requests with this method whose path contains frag.
func (f *pwireCF) count(method, frag string) int {
	n := 0
	for _, r := range f.seen() {
		if r.Method == method && strings.Contains(r.Path, frag) {
			n++
		}
	}
	return n
}

func (f *pwireCF) last(method, frag string) (pwireReq, bool) {
	l := f.seen()
	for i := len(l) - 1; i >= 0; i-- {
		if l[i].Method == method && strings.Contains(l[i].Path, frag) {
			return l[i], true
		}
	}
	return pwireReq{}, false
}

// pwireHost is the actions.Host of the tests: it keeps the audit trail and (optionally) takes plugin drafts.
type pwireHost struct {
	mu     sync.Mutex
	Events []actions.Event
	Drafts []actions.PluginDraft
	noSub  bool
}

func (h *pwireHost) Reload(context.Context) error         { return nil }
func (h *pwireHost) ReloadSettings(context.Context) error { return nil }
func (h *pwireHost) AskSecret(context.Context, string) (string, error) {
	return "", nil
}
func (h *pwireHost) Record(e actions.Event) {
	h.mu.Lock()
	h.Events = append(h.Events, e)
	h.mu.Unlock()
}
func (h *pwireHost) events() []actions.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]actions.Event(nil), h.Events...)
}

// pwireSubmitHost adds the optional PluginSubmitter (the app's chat card) to the host.
type pwireSubmitHost struct{ *pwireHost }

func (h pwireSubmitHost) PluginDraftSubmitted(_ context.Context, d actions.PluginDraft) error {
	h.mu.Lock()
	h.Drafts = append(h.Drafts, d)
	h.mu.Unlock()
	return nil
}

// pwireRig is everything.
type pwireRig struct {
	T      *testing.T
	Dir    string
	DB     string
	St     *store.Store
	C      *core.Core
	Sec    *core.MemSecrets
	Host   *pwireHost
	Reg    *actions.Registry
	M      *mgr.Manager
	CF     *pwireCF
	Runner *proc.Runner
	Env    *actions.Env
	Change int // OnChange calls
}

func pwireNew(t *testing.T) *pwireRig { return pwireNewIn(t, t.TempDir(), nil) }

// pwireRealNet, when set by a test, replaces the fake service by the real network (the opt-in read-only test).
var pwireRealNet *plugin.NetOptions

// pwireNewIn builds a rig in dir (a second rig on another dir is "another machine"). cf may be shared.
func pwireNewIn(t *testing.T, dir string, cf *pwireCF) *pwireRig {
	t.Helper()
	r := &pwireRig{T: t, Dir: dir}
	r.DB = filepath.Join(dir, "t.db")
	st, err := store.Open(r.DB)
	if err != nil {
		t.Fatal(err)
	}
	r.St = st
	t.Cleanup(func() { st.Close() })
	r.Sec = &core.MemSecrets{}
	r.C = core.New(core.Options{Store: st, Secrets: r.Sec, Background: time.Hour})
	t.Cleanup(r.C.Close)
	r.Host = &pwireHost{}
	r.Env = &actions.Env{Core: r.C, Host: pwireSubmitHost{r.Host}}
	r.Reg = actions.Default(r.Env)
	if cf == nil {
		cf = pwireNewCF(t)
	}
	r.CF = cf
	r.Runner = &proc.Runner{DataRoot: filepath.Join(dir, "plugin-data")}
	r.M = mgr.New(mgr.Options{Core: r.C, Registry: r.Reg, Dir: filepath.Join(dir, "plugins"), Proc: r.Runner, Net: pwireNet(cf),
		OnChange: func() { r.Change++ }})
	r.Runner.SandboxFor = r.M.SandboxFor
	r.Env.Plugins = r.M
	if err := r.M.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

// configureCF is what the user does in the settings: token into the keychain, test, enable.
func (r *pwireRig) configureCF(profile, tok string) {
	r.T.Helper()
	ctx := context.Background()
	if err := r.M.SetSecret(ctx, "cloudflare", profile, "api_token", tok); err != nil {
		r.T.Fatal(err)
	}
}

func (r *pwireRig) call(source, action, args string, approve func(actions.Request) error) (actions.Result, error) {
	if approve == nil {
		approve = func(actions.Request) error { return nil }
	}
	c := actions.Caller{Source: source, Approve: func(_ context.Context, q actions.Request) error { return approve(q) }}
	return r.Reg.Call(context.Background(), c, action, json.RawMessage(args))
}

// --- the assistant with a scripted model ---

type pwireStep struct {
	text  string
	calls []llm.ToolCall
}

// pwireModel plays steps and keeps everything it was sent.
type pwireModel struct {
	mu    sync.Mutex
	steps []pwireStep
	sent  []string // JSON of every request's messages
	tools [][]string
}

func (m *pwireModel) Stream(_ context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, _ := json.Marshal(msgs)
	m.sent = append(m.sent, string(b))
	var names []string
	for _, t := range tools {
		names = append(names, t.Function.Name)
	}
	m.tools = append(m.tools, names)
	if len(m.steps) == 0 {
		return llm.Message{Role: "assistant", Content: "done"}, nil
	}
	st := m.steps[0]
	m.steps = m.steps[1:]
	if st.text != "" {
		onDelta(llm.Delta{Content: st.text})
	}
	return llm.Message{Role: "assistant", Content: st.text, ToolCalls: st.calls}, nil
}

func (m *pwireModel) hasTool(i int, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range m.tools[i] {
		if n == name {
			return true
		}
	}
	return false
}

func (m *pwireModel) allSent() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.sent, "\n")
}

// pwireCall makes a tool call of the action domain.op with extra args.
func pwireCall(id, domain, op string, args map[string]any) llm.ToolCall {
	if args == nil {
		args = map[string]any{}
	}
	args["op"] = op
	b, _ := json.Marshal(args)
	var tc llm.ToolCall
	tc.ID, tc.Type = id, "function"
	tc.Function.Name, tc.Function.Arguments = domain, string(b)
	return tc
}

// pwireExec: the assistant needs an executor; plugins never use it.
type pwireExec struct{ assistant.Executor }

func (pwireExec) Servers(context.Context) ([]assistant.ServerInfo, error) { return nil, nil }

// pwireTurn is the log of one turn.
type pwireTurn struct {
	Events   []assistant.Event
	Confirms []assistant.Event
	Results  map[string]assistant.Event // tool name -> last result
	Texts    []string
}

func (s *pwireTurn) results(name string) []assistant.Event {
	var out []assistant.Event
	for _, e := range s.Events {
		if e.Kind == assistant.EvToolResult && e.Name == name {
			out = append(out, e)
		}
	}
	return out
}

type pwireSession struct {
	S     *assistant.Session
	Model *pwireModel
	t     *testing.T
}

func (r *pwireRig) session(steps ...pwireStep) *pwireSession {
	r.T.Helper()
	m := &pwireModel{steps: steps}
	s, err := assistant.New(context.Background(), assistant.Config{
		Scope: assistant.Scope{Kind: assistant.ScopeAll}, Model: m, Executor: pwireExec{}, Actions: r.Reg, Store: r.St,
		MaxSteps:     12,
		PluginPrompt: func() string { return r.M.PromptSection(context.Background()) },
		// the user's approval policy of the tests: everything that is not read-only is asked
		ActionAuto: func(actions.Request) bool { return false },
	})
	if err != nil {
		r.T.Fatal(err)
	}
	return &pwireSession{S: s, Model: m, t: r.T}
}

// turn runs one user message; approve decides every approval card.
func (ps *pwireSession) turn(text string, approve func(assistant.Event) bool, more ...pwireStep) pwireTurn {
	ps.t.Helper()
	if len(more) > 0 {
		ps.Model.mu.Lock()
		ps.Model.steps = append(ps.Model.steps, more...)
		ps.Model.mu.Unlock()
	}
	var tl pwireTurn
	for ev := range ps.S.Turn(context.Background(), text) {
		tl.Events = append(tl.Events, ev)
		switch ev.Kind {
		case assistant.EvConfirm:
			tl.Confirms = append(tl.Confirms, ev)
			ok := approve != nil && approve(ev)
			ps.S.Approve(ev.ConfirmID, ok)
		case assistant.EvError:
			ps.t.Fatalf("turn failed: %v", ev.Err)
		case assistant.EvDelta:
			tl.Texts = append(tl.Texts, ev.Text)
		}
	}
	return tl
}

func pwireYes(assistant.Event) bool { return true }

// pwireFiles are the files of the small http plugin that the AI, export and backup tests use.
func pwireDemoFiles(id string) map[string]string {
	return map[string]string{
		"plugin.yaml": fmt.Sprintf(`api: 1
id: %s
name: Demo %s
version: 1.0.0
description: 端到端测试用的小插件
profiles: multiple
permissions:
  network: [api.pwire.test]
  secrets: [api_key]
settings:
  - { key: api_key, label: 密钥, type: secret, required: true }
  - { key: region, label: 区域, type: string, default: eu }
auth:
  - { host: api.pwire.test, header: X-Key, value: "{{secret.api_key}}" }
actions:
  - name: whoami
    summary: Who am I.
    describe: 查看身份
    risk: low
    steps:
      - id: r
        request: { url: "https://api.pwire.test/who" }
    result: { from: steps.r, fields: [name] }
`, id, id),
		"README.md": "# demo\n",
	}
}

func pwireWrite(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		fp := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// pwireDBText is the whole database file (and its journal) as text: what a leak would be found in.
func (r *pwireRig) dbText() string {
	var sb strings.Builder
	for _, suf := range []string{"", "-wal", "-shm", "-journal"} {
		if b, err := os.ReadFile(r.DB + suf); err == nil {
			sb.Write(b)
		}
	}
	return sb.String()
}

var _ = url.QueryEscape

func pwireNet(cf *pwireCF) plugin.NetOptions {
	if pwireRealNet != nil {
		return *pwireRealNet
	}
	return cf.net
}
