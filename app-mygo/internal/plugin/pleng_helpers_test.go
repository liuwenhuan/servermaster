package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

const plengToken = "tok_SECRET_123456"

// plengGood is a small but complete manifest: read with two steps, create with a typed body, delete with a preview.
const plengGood = `
api: 1
id: demo
name: Demo
version: 1.0.0
description: 演示插件
permissions:
  network: [api.demo.test]
  secrets: [api_token]
settings:
  - { key: api_token, label: 令牌, type: secret, required: true, help: "到控制台创建，权限选 DNS" }
  - { key: region, label: 区域, type: string, default: eu }
auth:
  - { host: api.demo.test, header: Authorization, value: "Bearer {{secret.api_token}}" }
healthcheck:
  request: { method: GET, url: "https://api.demo.test/verify" }
  expect: { path: result.status, equals: active }
actions:
  - name: dns_list
    summary: List DNS records of a zone.
    describe: 查看 {{params.zone}} 的 DNS 记录
    params:
      - { name: zone, type: string, required: true, desc: Zone name }
      - { name: type, type: choice, choices: [A, TXT], desc: Record type filter }
    steps:
      - id: z
        request: { url: "https://api.demo.test/zones", query: { name: "{{params.zone}}" } }
        pick: result.0.id
        when_not_found: { error: "找不到域名 {{params.zone}}" }
      - id: r
        request: { url: "https://api.demo.test/zones/{{steps.z}}/dns", query: { type: "{{params.type}}", per_page: 100 } }
    result: { from: steps.r.result, fields: [id, type, name], limit: 100 }
  - name: dns_create
    summary: Create a DNS record.
    describe: 在 {{params.zone}} 新增 {{params.type}} {{params.name}}
    params:
      - { name: zone, type: string, required: true, desc: Zone id }
      - { name: type, type: choice, choices: [A, TXT], required: true, desc: Type }
      - { name: name, type: string, required: true, desc: Name }
      - { name: ttl, type: int, default: 1, min: 1, max: 86400, desc: TTL }
      - { name: proxied, type: bool, desc: Proxy }
      - { name: comment, type: string, desc: Comment }
    steps:
      - id: c
        request:
          method: POST
          url: "https://api.demo.test/zones/{{params.zone}}/dns"
          body: { type: "{{params.type}}", name: "{{params.name}}", ttl: "{{params.ttl}}", proxied: "{{params.proxied}}", comment: "{{params.comment}}" }
    result: { from: steps.c.result, fields: [id, name] }
  - name: dns_delete
    summary: Delete a DNS record.
    describe: 删除 {{params.zone}} 里的记录 {{params.id}}
    params:
      - { name: zone, type: string, required: true, desc: Zone id }
      - { name: id, type: string, required: true, desc: Record id }
    preview:
      steps:
        - id: p
          request: { url: "https://api.demo.test/zones/{{params.zone}}/dns/{{params.id}}" }
      show: { from: steps.p.result, fields: [type, name, content] }
    steps:
      - id: d
        request: { method: DELETE, url: "https://api.demo.test/zones/{{params.zone}}/dns/{{params.id}}" }
`

// plengManifest parses plengGood after applying edits (old -> new) so that each test can break one thing.
func plengManifest(t *testing.T, edits ...string) *Manifest {
	t.Helper()
	m, err := Parse([]byte(plengText(edits...)))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return m
}

func plengText(edits ...string) string {
	s := plengGood
	for i := 0; i+1 < len(edits); i += 2 {
		if !strings.Contains(s, edits[i]) {
			panic("edit target not found: " + edits[i])
		}
		s = strings.Replace(s, edits[i], edits[i+1], 1)
	}
	return s
}

func plengCodes(fs []Finding) map[string]bool {
	m := map[string]bool{}
	for _, f := range fs {
		m[f.Code] = true
	}
	return m
}

func plengHasCode(fs []Finding, code string) bool { return plengCodes(fs)[code] }

// plengServer is a scriptable fake service: it keeps the requests and answers with the function.
type plengServer struct {
	mu   sync.Mutex
	reqs []plengReq
	fn   func(w http.ResponseWriter, r *http.Request, n int)
}

type plengReq struct {
	Method, Host, Path, Query, Auth, Body string
}

func (s *plengServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 1<<16)
	n, _ := r.Body.Read(b)
	s.mu.Lock()
	s.reqs = append(s.reqs, plengReq{r.Method, r.Host, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), string(b[:n])})
	count := len(s.reqs)
	s.mu.Unlock()
	s.fn(w, r, count)
}

func (s *plengServer) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.reqs) }

func plengJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// plengRig compiles a manifest against a fake service.
type plengRig struct {
	t    *testing.T
	srv  *plengServer
	fake *FakeNet
	env  CompileEnv
	reg  *actions.Registry
	host *recordHost
	asks []actions.Request
}

func plengNew(t *testing.T, m *Manifest, fn func(w http.ResponseWriter, r *http.Request, n int), tweak func(*CompileEnv)) *plengRig {
	t.Helper()
	srv := &plengServer{fn: fn}
	fake, nopt := NewFakeNet(srv)
	t.Cleanup(fake.Close)
	env := CompileEnv{
		Profiles: func() ([]string, string) { return []string{"main", "alt"}, "main" },
		Settings: SettingsFunc(func(string, string) map[string]any { return map[string]any{} }),
		Secrets: SecretFunc(func(_, p, k string) (string, bool, error) {
			if k == "api_token" {
				if p == "alt" {
					return "tok_ALT_ACCOUNT_99", true, nil
				}
				return plengToken, true, nil
			}
			return "", false, nil
		}),
		Net: nopt,
	}
	if tweak != nil {
		tweak(&env)
	}
	acts, err := Compile(m, env)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	host := &recordHost{}
	return &plengRig{t: t, srv: srv, fake: fake, env: env, reg: actions.New(&actions.Env{Host: host}, acts...), host: host}
}

func (r *plengRig) call(name string, args map[string]any) (actions.Result, error) {
	r.t.Helper()
	raw, _ := json.Marshal(args)
	return r.reg.Call(context.Background(), actions.Caller{Source: "test", Approve: func(_ context.Context, q actions.Request) error {
		r.asks = append(r.asks, q)
		return nil
	}}, name, raw)
}

func plengJSONOf(v any) string { b, _ := json.Marshal(v); return string(b) }

func plengIs(err error, target error) bool { return errors.Is(err, target) }

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
