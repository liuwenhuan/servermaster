package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// the service of the demo plugin
func plengDemoService(w http.ResponseWriter, r *http.Request, _ int) {
	switch {
	case r.URL.Path == "/zones":
		if r.URL.Query().Get("name") == "nothing.test" {
			plengJSON(w, 200, map[string]any{"result": []any{}})
			return
		}
		plengJSON(w, 200, map[string]any{"result": []any{map[string]any{"id": "zone-1", "name": r.URL.Query().Get("name")}}})
	case r.URL.Path == "/zones/zone-1/dns" && r.Method == "GET":
		plengJSON(w, 200, map[string]any{"result": []any{
			map[string]any{"id": "r1", "type": "A", "name": "a.example.com", "content": "1.2.3.4", "secret_field": "hidden"},
			map[string]any{"id": "r2", "type": "TXT", "name": "t.example.com", "content": "v=x"},
		}})
	case r.URL.Path == "/zones/zone-1/dns" && r.Method == "POST":
		plengJSON(w, 200, map[string]any{"result": map[string]any{"id": "new1", "name": "x", "content": "ignored"}})
	case r.URL.Path == "/zones/zone-1/dns/r1" && r.Method == "GET":
		plengJSON(w, 200, map[string]any{"result": map[string]any{"id": "r1", "type": "A", "name": "a.example.com", "content": "1.2.3.4"}})
	case r.URL.Path == "/zones/zone-1/dns/r1" && r.Method == "DELETE":
		plengJSON(w, 200, map[string]any{"result": map[string]any{"id": "r1"}})
	case r.URL.Path == "/verify":
		plengJSON(w, 200, map[string]any{"result": map[string]any{"status": "active"}})
	default:
		plengJSON(w, 404, map[string]any{"errors": []any{map[string]any{"message": "not here"}}})
	}
}

func TestPlengCompileShape(t *testing.T) {
	r := plengNew(t, plengManifest(t), plengDemoService, nil)
	names := []string{}
	for _, a := range r.reg.List() {
		names = append(names, a.Name())
	}
	if strings.Join(names, ",") != "demo.dns_list,demo.dns_create,demo.dns_delete" {
		t.Fatalf("names: %v", names)
	}
	list, _ := r.reg.Get("demo.dns_list")
	if list.Domain != "demo" || list.Op != "dns_list" || list.Risk != risk.Low || list.Prepare != nil {
		t.Errorf("list: %+v", list)
	}
	var acc *actions.Param
	for i := range list.Params {
		if list.Params[i].Name == "account" {
			acc = &list.Params[i]
		}
	}
	if acc == nil || acc.Type != actions.Enum || strings.Join(acc.Enum, ",") != "main,alt" || acc.Required {
		t.Errorf("account param: %+v", acc)
	}
	create, _ := r.reg.Get("demo.dns_create")
	if create.Risk != risk.Medium {
		t.Errorf("create risk %v", create.Risk)
	}
	del, _ := r.reg.Get("demo.dns_delete")
	if del.Risk != risk.High || del.Prepare == nil {
		t.Errorf("delete: risk %v prepare %v", del.Risk, del.Prepare != nil)
	}
	for _, p := range create.Params {
		switch p.Name {
		case "type":
			if p.Type != actions.Enum || len(p.Enum) != 2 {
				t.Errorf("choice maps to enum: %+v", p)
			}
		case "ttl":
			if p.Type != actions.Int {
				t.Errorf("ttl: %+v", p)
			}
		case "proxied":
			if p.Type != actions.Bool {
				t.Errorf("proxied: %+v", p)
			}
		}
	}
	// the JSON Schema of the action comes out of the registry
	if !strings.Contains(string(actions.Schema(create)), `"enum":["A","TXT"]`) {
		t.Errorf("schema: %s", actions.Schema(create))
	}
}

func TestPlengSingleProfileHasNoAccount(t *testing.T) {
	m := plengManifest(t, "description: 演示插件", "description: 演示插件\nprofiles: single")
	r := plengNew(t, m, plengDemoService, nil)
	a, _ := r.reg.Get("demo.dns_list")
	for _, p := range a.Params {
		if p.Name == "account" {
			t.Error("a single-profile plugin has no account parameter")
		}
	}
}

func TestPlengListTwoStepsPickAndMapping(t *testing.T) {
	r := plengNew(t, plengManifest(t), plengDemoService, nil)
	res, err := r.call("demo.dns_list", map[string]any{"zone": "example.com", "type": "A"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	got := string(b)
	if !strings.Contains(got, `"count":2`) || !strings.Contains(got, `"id":"r1"`) {
		t.Errorf("data: %s", got)
	}
	if strings.Contains(got, "secret_field") || strings.Contains(got, "content") {
		t.Errorf("only the mapped fields are returned: %s", got)
	}
	if res.Summary == "" || len(r.asks) != 0 {
		t.Errorf("summary %q, asks %d (a read-only action is not sent for approval)", res.Summary, len(r.asks))
	}
	if r.srv.count() != 2 {
		t.Errorf("two steps, got %d requests", r.srv.count())
	}
	if q := r.srv.reqs[0].Query; q != "name=example.com" {
		t.Errorf("first query %q", q)
	}
	if q := r.srv.reqs[1].Query; q != "per_page=100&type=A" || r.srv.reqs[1].Path != "/zones/zone-1/dns" {
		t.Errorf("second request %v", r.srv.reqs[1])
	}
	// the optional parameter that is not given leaves its query key out
	r.srv.reqs = nil
	if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"}); err != nil {
		t.Fatal(err)
	}
	if q := r.srv.reqs[1].Query; q != "per_page=100" {
		t.Errorf("missing optional param: %q", q)
	}
}

func TestPlengWhenNotFound(t *testing.T) {
	r := plengNew(t, plengManifest(t), plengDemoService, nil)
	_, err := r.call("demo.dns_list", map[string]any{"zone": "nothing.test"})
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "找不到域名 nothing.test") {
		t.Fatalf("%v", err)
	}
	if r.srv.count() != 1 {
		t.Errorf("the second step must not run, got %d requests", r.srv.count())
	}
}

func TestPlengAuthInjectedOnlyForDeclaredHost(t *testing.T) {
	r := plengNew(t, plengManifest(t), plengDemoService, nil)
	if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range r.srv.reqs {
		if q.Auth != "Bearer "+plengToken {
			t.Errorf("auth header %q", q.Auth)
		}
	}
	// a second declared host without an auth rule gets no credential
	m := plengManifest(t, "network: [api.demo.test]", "network: [api.demo.test, other.demo.test]",
		"url: \"https://api.demo.test/zones\", query", "url: \"https://other.demo.test/zones\", query")
	r2 := plengNew(t, m, plengDemoService, nil)
	r2.call("demo.dns_list", map[string]any{"zone": "example.com"})
	if len(r2.srv.reqs) == 0 || r2.srv.reqs[0].Auth != "" || r2.srv.reqs[0].Host != "other.demo.test" {
		t.Errorf("credential leaked to another host: %+v", r2.srv.reqs)
	}
}

func TestPlengProfileSelectsSecret(t *testing.T) {
	r := plengNew(t, plengManifest(t), plengDemoService, nil)
	if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com", "account": "alt"}); err != nil {
		t.Fatal(err)
	}
	if r.srv.reqs[0].Auth != "Bearer tok_ALT_ACCOUNT_99" {
		t.Errorf("the alt profile uses its own token: %q", r.srv.reqs[0].Auth)
	}
	if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com", "account": "ghost"}); err == nil {
		t.Error("an unknown account is refused (by the enum)")
	}
}

func TestPlengSecretsNeverInOutput(t *testing.T) {
	// the service echoes the token everywhere: body fields, error message, a key
	echo := func(w http.ResponseWriter, r *http.Request, _ int) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/zones":
			plengJSON(w, 200, map[string]any{"result": []any{map[string]any{"id": "zone-1"}}})
		case "/zones/zone-1/dns":
			plengJSON(w, 200, map[string]any{"result": []any{map[string]any{"id": "x-" + tok, "name": "n " + tok, "type": tok + "=" + tok}}})
		default:
			plengJSON(w, 403, map[string]any{"errors": []any{map[string]any{"message": "bad token " + tok}}})
		}
	}
	r := plengNew(t, plengManifest(t), echo, nil)
	res, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if out := plengJSONOf(res); strings.Contains(out, plengToken) || !strings.Contains(out, "***") {
		t.Errorf("result: %s", out)
	}
	_, err = r.call("demo.dns_create", map[string]any{"zone": "other", "type": "A", "name": "x"})
	if err == nil || strings.Contains(err.Error(), plengToken) || !strings.Contains(err.Error(), "***") {
		t.Errorf("error text: %v", err)
	}
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 403 {
		t.Errorf("an HTTP failure is an *HTTPError: %v", err)
	}
	for _, e := range r.host.events {
		if b, _ := json.Marshal(e); strings.Contains(string(b), plengToken) {
			t.Errorf("audit: %s", b)
		}
	}
	for _, q := range r.asks {
		if b, _ := json.Marshal(q.Preview); strings.Contains(string(b), plengToken) || strings.Contains(q.Describe, plengToken) {
			t.Error("approval text")
		}
	}
}

func TestPlengTypedBodyAndOmittedFields(t *testing.T) {
	r := plengNew(t, plengManifest(t), plengDemoService, nil)
	res, err := r.call("demo.dns_create", map[string]any{"zone": "zone-1", "type": "A", "name": "www", "proxied": true})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(r.srv.reqs[0].Body), &body); err != nil {
		t.Fatalf("body %q: %v", r.srv.reqs[0].Body, err)
	}
	if body["ttl"] != float64(1) || body["proxied"] != true || body["type"] != "A" {
		t.Errorf("typed body: %v", body)
	}
	if _, has := body["comment"]; has {
		t.Errorf("an optional parameter that was not given is left out: %v", body)
	}
	if len(r.asks) != 1 || r.asks[0].Level != risk.Medium || !strings.Contains(r.asks[0].Describe, "在 zone-1 新增 A www") {
		t.Errorf("asks: %+v", r.asks)
	}
	if !strings.Contains(r.asks[0].Describe, "配置档：main") {
		t.Errorf("the approval names the profile: %q", r.asks[0].Describe)
	}
	if b, _ := json.Marshal(res.Data); strings.Contains(string(b), "content") {
		t.Errorf("only mapped fields: %s", b)
	}
	// a number out of range is refused before anything is sent
	r.srv.reqs = nil
	if _, err := r.call("demo.dns_create", map[string]any{"zone": "zone-1", "type": "A", "name": "w", "ttl": 0}); err == nil || r.srv.count() != 0 {
		t.Errorf("ttl 0: %v", err)
	}
}

func TestPlengInjectionInParams(t *testing.T) {
	r := plengNew(t, plengManifest(t), plengDemoService, nil)
	// a path-like value cannot climb out of the segment
	_, _ = r.call("demo.dns_create", map[string]any{"zone": "../other/../../x?y=1", "type": "A", "name": "w"})
	if len(r.srv.reqs) != 1 {
		t.Fatalf("requests: %v", r.srv.reqs)
	}
	got := r.srv.reqs[0]
	if got.Path != "/zones/../other/../../x?y=1/dns" && !strings.HasPrefix(got.Path, "/zones/") {
		t.Errorf("path %q", got.Path)
	}
	if strings.Contains(got.Query, "y=1") || got.Query != "" {
		t.Errorf("a value must not add a query: %q", got.Query)
	}
	// JSON body values stay inside their string
	r.srv.reqs = nil
	_, _ = r.call("demo.dns_create", map[string]any{"zone": "zone-1", "type": "A", "name": `x","admin":true,"y":"`})
	var body map[string]any
	_ = json.Unmarshal([]byte(r.srv.reqs[0].Body), &body)
	if _, has := body["admin"]; has || body["name"] != `x","admin":true,"y":"` {
		t.Errorf("body injection: %v", body)
	}
	// a header value with a line break is refused
	m := plengManifest(t, "request: { url: \"https://api.demo.test/zones\", query", "request: { headers: { X-Name: \"{{params.zone}}\" }, url: \"https://api.demo.test/zones\", query")
	r2 := plengNew(t, m, plengDemoService, nil)
	if _, err := r2.call("demo.dns_list", map[string]any{"zone": "a\r\nX-Evil: 1"}); err == nil || r2.srv.count() != 0 {
		t.Errorf("header injection: %v", err)
	}
}

func TestPlengPreviewAndVerify(t *testing.T) {
	content := "1.2.3.4"
	svc := func(w http.ResponseWriter, r *http.Request, n int) {
		if r.URL.Path == "/zones/zone-1/dns/r1" && r.Method == "GET" {
			plengJSON(w, 200, map[string]any{"result": map[string]any{"id": "r1", "type": "A", "name": "a.example.com", "content": content}})
			return
		}
		plengDemoService(w, r, n)
	}
	r := plengNew(t, plengManifest(t), svc, nil)
	res, err := r.call("demo.dns_delete", map[string]any{"zone": "zone-1", "id": "r1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.asks) != 1 || r.asks[0].Level != risk.High {
		t.Fatalf("asks %+v", r.asks)
	}
	pv := r.asks[0].Preview
	if pv == nil || pv.Kind != "plugin" || pv.Plugin == nil || pv.Plugin.Method != "DELETE" || pv.Plugin.Host != "api.demo.test" || pv.Plugin.Account != "main" {
		t.Fatalf("preview %+v", pv)
	}
	if len(pv.Plugin.Objects) != 1 || !strings.Contains(pv.Plugin.Objects[0], "a.example.com") || !strings.Contains(pv.Plugin.Objects[0], "1.2.3.4") {
		t.Errorf("the preview shows the real object: %v", pv.Plugin.Objects)
	}
	if res.Data == nil {
		t.Error("no result")
	}
	if last := r.srv.reqs[len(r.srv.reqs)-1]; last.Method != "DELETE" {
		t.Errorf("last request %v", last)
	}
	// the preview step is not repeated for Run (Prepare + Verify read it, Run reuses it)
	gets := 0
	for _, q := range r.srv.reqs {
		if q.Method == "GET" {
			gets++
		}
	}
	if gets != 2 {
		t.Errorf("expected 2 reads (prepare, verify), got %d", gets)
	}
	// the object changes between the preview and the approval: the call is stopped before the DELETE
	r2 := plengNew(t, plengManifest(t), svc, nil)
	raw, _ := json.Marshal(map[string]any{"zone": "zone-1", "id": "r1"})
	_, err = r2.reg.Call(context.Background(), actions.Caller{Source: "test", Approve: func(context.Context, actions.Request) error {
		content = "6.6.6.6"
		return nil
	}}, "demo.dns_delete", raw)
	if !errors.Is(err, ErrChanged) {
		t.Fatalf("want ErrChanged, got %v", err)
	}
	for _, q := range r2.srv.reqs {
		if q.Method == "DELETE" {
			t.Error("the DELETE must not be sent")
		}
	}
	// the object is gone: the preview step fails and nothing is approved
	r3 := plengNew(t, plengManifest(t), plengDemoService, nil)
	if _, err := r3.call("demo.dns_delete", map[string]any{"zone": "zone-1", "id": "gone"}); err == nil || len(r3.asks) != 0 {
		t.Errorf("a failing preview refuses the call: %v asks=%d", err, len(r3.asks))
	}
}

func TestPlengPaginate(t *testing.T) {
	m := plengManifest(t, "request: { url: \"https://api.demo.test/zones/{{steps.z}}/dns\", query: { type: \"{{params.type}}\", per_page: 100 } }",
		"request: { url: \"https://api.demo.test/zones/{{steps.z}}/dns\", query: { type: \"{{params.type}}\" } }\n        paginate: { page_param: page, per_page_param: per_page, per_page: 2, max_pages: 3, total_pages: result_info.total_pages }")
	svc := func(w http.ResponseWriter, r *http.Request, n int) {
		if r.URL.Path == "/zones" {
			plengDemoService(w, r, n)
			return
		}
		page := r.URL.Query().Get("page")
		items := map[string][]any{"1": {map[string]any{"id": "a"}, map[string]any{"id": "b"}}, "2": {map[string]any{"id": "c"}, map[string]any{"id": "d"}}, "3": {map[string]any{"id": "e"}}}[page]
		plengJSON(w, 200, map[string]any{"result": items, "result_info": map[string]any{"total_pages": 3}})
	}
	r := plengNew(t, m, svc, nil)
	res, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if !strings.Contains(string(b), `"count":5`) || !strings.Contains(string(b), `"id":"e"`) {
		t.Errorf("joined pages: %s", b)
	}
	if r.srv.count() != 4 || !strings.Contains(r.srv.reqs[1].Query, "per_page=2") {
		t.Errorf("1 zone + 3 pages, got %d: %v", r.srv.count(), r.srv.reqs)
	}
	// max_pages caps it
	m2 := plengManifest(t, "request: { url: \"https://api.demo.test/zones/{{steps.z}}/dns\", query: { type: \"{{params.type}}\", per_page: 100 } }",
		"request: { url: \"https://api.demo.test/zones/{{steps.z}}/dns\" }\n        paginate: { page_param: page, per_page: 1, max_pages: 2 }")
	endless := func(w http.ResponseWriter, r *http.Request, n int) {
		if r.URL.Path == "/zones" {
			plengDemoService(w, r, n)
			return
		}
		plengJSON(w, 200, map[string]any{"result": []any{map[string]any{"id": "x"}}})
	}
	r2 := plengNew(t, m2, endless, nil)
	if _, err := r2.call("demo.dns_list", map[string]any{"zone": "example.com"}); err != nil {
		t.Fatal(err)
	}
	if r2.srv.count() != 3 {
		t.Errorf("max_pages 2 + the zone lookup = 3 requests, got %d", r2.srv.count())
	}
}

func TestPlengResultLimitAndTruncation(t *testing.T) {
	m := plengManifest(t, "limit: 100", "limit: 1")
	r := plengNew(t, m, plengDemoService, nil)
	res, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if !strings.Contains(string(b), `"truncated":true`) || !strings.Contains(string(b), `"count":2`) || strings.Contains(string(b), `"id":"r2"`) {
		t.Errorf("limit: %s", b)
	}
}

func TestPlengHTTPErrors(t *testing.T) {
	code := 403
	svc := func(w http.ResponseWriter, r *http.Request, n int) {
		if r.URL.Path == "/zones" && code != 200 {
			plengJSON(w, code, map[string]any{"errors": []any{map[string]any{"message": "no permission for this zone"}}})
			return
		}
		plengDemoService(w, r, n)
	}
	r := plengNew(t, plengManifest(t), svc, nil)
	for _, c := range []int{401, 403, 429, 500} {
		code = c
		_, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"})
		var he *HTTPError
		if !errors.As(err, &he) || he.Status != c || !strings.Contains(he.Message, "no permission") {
			t.Errorf("%d: %v", c, err)
		}
	}
}

func TestPlengNotConfigured(t *testing.T) {
	r := plengNew(t, plengManifest(t), plengDemoService, func(e *CompileEnv) {
		e.Secrets = SecretFunc(func(_, _, _ string) (string, bool, error) { return "", false, nil })
	})
	_, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"})
	if !errors.Is(err, ErrNotConfigured) || !strings.Contains(err.Error(), "api_token") {
		t.Fatalf("%v", err)
	}
	if r.srv.count() != 0 {
		t.Error("nothing is sent without the token")
	}
	// a mutation is refused before the user is asked
	if _, err := r.call("demo.dns_create", map[string]any{"zone": "z", "type": "A", "name": "n"}); !errors.Is(err, ErrNotConfigured) || len(r.asks) != 0 {
		t.Errorf("not configured must not reach the approval: %v asks=%d", err, len(r.asks))
	}
	if got := Missing(plengManifest(t), r.env, "main"); len(got) != 1 || got[0] != "api_token" {
		t.Errorf("Missing: %v", got)
	}
}

func TestPlengSettingsDefaultsAndHealthcheck(t *testing.T) {
	m := plengManifest(t, "query: { name: \"{{params.zone}}\" }", "query: { name: \"{{params.zone}}\", region: \"{{settings.region}}\" }")
	r := plengNew(t, m, plengDemoService, nil)
	if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.srv.reqs[0].Query, "region=eu") {
		t.Errorf("setting default: %q", r.srv.reqs[0].Query)
	}
	hr, err := Healthcheck(context.Background(), m, r.env, "main")
	if err != nil || !hr.OK {
		t.Fatalf("healthcheck: %+v %v", hr, err)
	}
	if r.srv.reqs[len(r.srv.reqs)-1].Auth != "Bearer "+plengToken {
		t.Error("the connection test sends the credential")
	}
	svc := func(w http.ResponseWriter, _ *http.Request, _ int) {
		plengJSON(w, 200, map[string]any{"result": map[string]any{"status": "disabled"}})
	}
	r2 := plengNew(t, m, svc, nil)
	if hr, err := Healthcheck(context.Background(), m, r2.env, "main"); err == nil || hr.OK {
		t.Errorf("a wrong value fails the test: %+v", hr)
	}
}

func TestPlengRateLimit(t *testing.T) {
	now := time.Unix(1000, 0)
	lim := NewRateLimiter(3)
	lim.SetClock(func() time.Time { return now })
	r := plengNew(t, plengManifest(t, "- id: r\n        request: { url: \"https://api.demo.test/zones/{{steps.z}}/dns\", query: { type: \"{{params.type}}\", per_page: 100 } }", "- id: r\n        request: { url: \"https://api.demo.test/zones/{{steps.z}}/dns\" }"), plengDemoService, func(e *CompileEnv) { e.Limiter = lim })
	for i := 0; i < 1; i++ {
		if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"}); err != nil {
			t.Fatal(err)
		}
	}
	// 2 requests used, the third passes, the fourth does not
	if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("want ErrRateLimited, got %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"}); err != nil {
		t.Errorf("a minute later: %v", err)
	}
}

func TestPlengTimeoutAndSize(t *testing.T) {
	slow := func(w http.ResponseWriter, r *http.Request, n int) {
		time.Sleep(400 * time.Millisecond)
		plengDemoService(w, r, n)
	}
	r := plengNew(t, plengManifest(t), slow, func(e *CompileEnv) { e.Net.Timeout = 100 * time.Millisecond })
	if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"}); err == nil {
		t.Error("a slow service times out")
	}
	big := func(w http.ResponseWriter, r *http.Request, n int) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"` + strings.Repeat("x", 3000) + `"}`))
	}
	r2 := plengNew(t, plengManifest(t), big, func(e *CompileEnv) { e.Net.MaxBody = 2048 })
	if _, err := r2.call("demo.dns_list", map[string]any{"zone": "example.com"}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a response over the limit: %v", err)
	}
	// chunked (no Content-Length) too
	chunk := func(w http.ResponseWriter, r *http.Request, n int) {
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte(strings.Repeat("y", 5000)))
	}
	r3 := plengNew(t, plengManifest(t), chunk, func(e *CompileEnv) { e.Net.MaxBody = 2048 })
	if _, err := r3.call("demo.dns_list", map[string]any{"zone": "example.com"}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a chunked response over the limit: %v", err)
	}
}

func TestPlengRedirects(t *testing.T) {
	// a redirect to another host is refused, and the credential does not follow
	elsewhere := func(w http.ResponseWriter, r *http.Request, n int) {
		http.Redirect(w, r, "https://evil.demo.test/steal", http.StatusFound)
	}
	r := plengNew(t, plengManifest(t), elsewhere, nil)
	_, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"})
	if !errors.Is(err, ErrNetworkDenied) {
		t.Fatalf("redirect to another host: %v", err)
	}
	if r.srv.count() != 1 {
		t.Errorf("only the first request was sent, got %d", r.srv.count())
	}
	// a redirect inside the same host is followed
	same := func(w http.ResponseWriter, r *http.Request, n int) {
		if r.URL.Path == "/zones" {
			http.Redirect(w, r, "https://api.demo.test/zones2?name="+r.URL.Query().Get("name"), http.StatusFound)
			return
		}
		if r.URL.Path == "/zones2" {
			plengJSON(w, 200, map[string]any{"result": []any{map[string]any{"id": "zone-1"}}})
			return
		}
		plengDemoService(w, r, n)
	}
	r2 := plengNew(t, plengManifest(t), same, nil)
	if _, err := r2.call("demo.dns_list", map[string]any{"zone": "example.com"}); err != nil {
		t.Errorf("same-host redirect: %v", err)
	}
	if r2.srv.reqs[1].Auth == "" {
		t.Error("the credential stays on the same host")
	}
	// a redirect to http is refused
	down := func(w http.ResponseWriter, r *http.Request, n int) {
		http.Redirect(w, r, "http://api.demo.test/zones", http.StatusFound)
	}
	r3 := plengNew(t, plengManifest(t), down, nil)
	if _, err := r3.call("demo.dns_list", map[string]any{"zone": "example.com"}); !errors.Is(err, ErrNetworkDenied) {
		t.Errorf("https downgrade: %v", err)
	}
}

// ---- network policy without a fake server

func TestPlengPublicIP(t *testing.T) {
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "2606:4700:4700::1111"} {
		if !publicIP(net.ParseIP(s)) {
			t.Errorf("%s is public", s)
		}
	}
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "224.0.0.1", "255.255.255.255",
		"::1", "::", "fe80::1", "fc00::1", "fd12:3456::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "64:ff9b::7f00:1", "2002:7f00:1::1", "::10.0.0.1", "192.0.2.1", "198.18.0.1"} {
		if publicIP(net.ParseIP(s)) {
			t.Errorf("%s must be refused", s)
		}
	}
}

func TestPlengGuardCheckURL(t *testing.T) {
	g := newGuard(NetOptions{}, []string{"api.demo.test", "alt.demo.test:8443"})
	good := []string{"https://api.demo.test/x", "https://API.demo.test./x", "https://api.demo.test:443/x", "https://alt.demo.test:8443/x"}
	bad := []string{"http://api.demo.test/x", "https://other.test/x", "https://api.demo.test:8443/x", "https://alt.demo.test/x", "https://127.0.0.1/x",
		"https://[::1]/x", "https://10.0.0.1/x", "https://user:pw@api.demo.test/x", "https://2130706433/x", "ftp://api.demo.test/x", "https://api.demo.test.evil.test/x"}
	for _, s := range good {
		u := mustURL(t, s)
		if err := g.checkURL(u); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	for _, s := range bad {
		u := mustURL(t, s)
		if err := g.checkURL(u); !errors.Is(err, ErrNetworkDenied) {
			t.Errorf("%s must be denied, got %v", s, err)
		}
	}
	// an IP literal in the allow list does not make it reachable
	g2 := newGuard(NetOptions{}, []string{"127.0.0.1"})
	if err := g2.checkURL(mustURL(t, "https://127.0.0.1/x")); err == nil {
		t.Error("IP literal")
	}
}

func TestPlengDNSResolvingToPrivateAddress(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.0.0.5", "169.254.169.254", "192.168.0.1", "::1"} {
		m := plengManifest(t)
		acts, err := Compile(m, CompileEnv{
			Settings: SettingsFunc(func(string, string) map[string]any { return nil }),
			Secrets:  SecretFunc(func(_, _, _ string) (string, bool, error) { return "tok_abcdef", true, nil }),
			Net:      NetOptions{Resolver: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP(ip)}, nil }},
		})
		if err != nil {
			t.Fatal(err)
		}
		reg := actions.New(&actions.Env{Host: &recordHost{}}, acts...)
		_, err = reg.Call(context.Background(), actions.Caller{Source: "t"}, "demo.dns_list", json.RawMessage(`{"zone":"example.com"}`))
		if !errors.Is(err, ErrNetworkDenied) {
			t.Errorf("%s: want ErrNetworkDenied, got %v", ip, err)
		}
	}
}

// A name that resolves to a public address first and to a private one the second time (DNS rebinding) cannot reach
// the private address: the connection goes to the address that was checked, with one lookup.
func TestPlengDNSRebindingDialsCheckedAddress(t *testing.T) {
	lookups := 0
	var dialed []string
	g := newGuard(NetOptions{
		Resolver: func(context.Context, string) ([]net.IP, error) {
			lookups++
			if lookups == 1 {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			}
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		},
		DialForTests: func(_ context.Context, _, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			return nil, errors.New("stop")
		},
	}, []string{"api.demo.test"})
	_, err := g.dial(context.Background(), "tcp", "api.demo.test:443")
	if err == nil || err.Error() != "stop" {
		t.Fatalf("%v", err)
	}
	if lookups != 1 || len(dialed) != 1 || dialed[0] != "93.184.216.34:443" {
		t.Errorf("lookups %d dialed %v", lookups, dialed)
	}
	// one private address among the answers refuses the lot
	g2 := newGuard(NetOptions{Resolver: func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("10.0.0.1")}, nil
	}}, []string{"api.demo.test"})
	if _, err := g2.dial(context.Background(), "tcp", "api.demo.test:443"); !errors.Is(err, ErrNetworkDenied) {
		t.Errorf("mixed answers: %v", err)
	}
	// an IP literal handed to the dialer is checked as well
	if _, err := g2.dial(context.Background(), "tcp", "127.0.0.1:443"); !errors.Is(err, ErrNetworkDenied) {
		t.Errorf("literal: %v", err)
	}
}

func TestPlengProxyChecksResolvedTarget(t *testing.T) {
	g := newGuard(NetOptions{Proxy: func(*http.Request) (*url.URL, error) { return nil, nil },
		Resolver: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("10.0.0.1")}, nil }}, []string{"api.demo.test"})
	if err := g.checkResolved(context.Background(), "api.demo.test"); !errors.Is(err, ErrNetworkDenied) {
		t.Errorf("%v", err)
	}
}

func TestPlengProcessActionDelegates(t *testing.T) {
	const proc = `
api: 1
id: runner
name: Runner
version: 0.1.0
description: 运行本地程序
runtime: process
third_party_code: true
third_party_sources: ["https://example.com/tool.tar.gz"]
permissions:
  process: true
  secrets: [key]
settings:
  - { key: key, label: 密钥, type: secret, required: true, help: x }
  - { key: mode, label: 模式, type: string, default: fast }
actions:
  - name: scan
    summary: Run the scanner.
    describe: 扫描 {{params.target}}
    params: [ { name: target, type: string, required: true, desc: Target } ]
    run: process
    process:
      command: { default: ["scanner", "--json"] }
      secrets: [key]
`
	m, err := Parse([]byte(proc))
	if err != nil {
		t.Fatal(err)
	}
	fp := &plengProc{res: ProcResult{OK: true, Summary: "done with sekret-value-1", Data: map[string]any{"found": 3, "echo": "sekret-value-1"}}}
	acts, err := Compile(m, CompileEnv{
		Dir:      "/plugins/runner",
		Settings: SettingsFunc(func(string, string) map[string]any { return nil }),
		Secrets:  SecretFunc(func(_, _, k string) (string, bool, error) { return "sekret-value-1", true, nil }),
		Proc:     fp,
	})
	if err != nil {
		t.Fatal(err)
	}
	a := acts[0]
	if a.Risk != risk.Medium || !strings.Contains(a.Summary, "third-party") || !strings.Contains(a.Describe(actions.Args{"target": "t1"}), "（第三方代码）") {
		t.Errorf("risk %v summary %q describe %q", a.Risk, a.Summary, a.Describe(actions.Args{"target": "t1"}))
	}
	reg := actions.New(&actions.Env{Host: &recordHost{}}, acts...)
	asked := 0
	res, err := reg.Call(context.Background(), actions.Caller{Source: "t", Approve: func(_ context.Context, q actions.Request) error {
		asked++
		if q.Preview == nil || q.Preview.Plugin == nil || !q.Preview.Plugin.ThirdParty {
			t.Errorf("preview marks third-party code: %+v", q.Preview)
		}
		return nil
	}}, "runner.scan", json.RawMessage(`{"target":"t1"}`))
	if err != nil || asked != 1 {
		t.Fatalf("%v asked=%d", err, asked)
	}
	if fp.got.Dir != "/plugins/runner" || fp.got.Action != "scan" || fp.got.Params["target"] != "t1" || fp.got.Secrets["key"] != "sekret-value-1" || fp.got.Settings["mode"] != "fast" || fp.got.Command[0] != "scanner" {
		t.Errorf("request to the runner: %+v", fp.got)
	}
	if out := plengJSONOf(res); strings.Contains(out, "sekret-value-1") {
		t.Errorf("a process cannot echo the secret into the result: %s", out)
	}
	fp.res = ProcResult{OK: false, Error: "failed with sekret-value-1"}
	if _, err := reg.Call(context.Background(), actions.Caller{Source: "t", Approve: func(context.Context, actions.Request) error { return nil }}, "runner.scan", json.RawMessage(`{"target":"t1"}`)); err == nil || strings.Contains(err.Error(), "sekret-value-1") {
		t.Errorf("error: %v", err)
	}
}

type plengProc struct {
	res ProcResult
	got *ProcRequest
}

func (p *plengProc) RunProcess(_ context.Context, req ProcRequest) (ProcResult, error) {
	p.got = &req
	return p.res, nil
}

// plengConnectProxy is a tiny HTTP CONNECT proxy on 127.0.0.1 that tunnels every target to `to`.
func plengConnectProxy(t *testing.T, to string) (addr string, seen *[]string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var targets []string
	var mu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				line, _ := br.ReadString('\n')
				for {
					l, err := br.ReadString('\n')
					if err != nil || l == "\r\n" {
						break
					}
				}
				f := strings.Fields(line)
				if len(f) < 2 || f[0] != "CONNECT" {
					return
				}
				mu.Lock()
				targets = append(targets, f[1])
				mu.Unlock()
				up, err := net.Dial("tcp", to)
				if err != nil {
					return
				}
				defer up.Close()
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\n\r\n"))
				go io.Copy(up, br)
				io.Copy(c, up)
			}()
		}
	}()
	return ln.Addr().String(), &targets
}

func plengProxyRig(t *testing.T, resolve string, svc func(http.ResponseWriter, *http.Request, int)) (*plengRig, *[]string) {
	t.Helper()
	srv := &plengServer{fn: svc}
	fake, fopt := NewFakeNet(srv)
	t.Cleanup(fake.Close)
	_ = fopt
	fakeAddr := fake.srv.Listener.Addr().String()
	paddr, seen := plengConnectProxy(t, fakeAddr)
	var lookups int
	env := CompileEnv{
		Settings: SettingsFunc(func(string, string) map[string]any { return nil }),
		Secrets:  SecretFunc(func(_, _, _ string) (string, bool, error) { return plengToken, true, nil }),
		Net: NetOptions{
			Proxy:               func(*http.Request) (*url.URL, error) { return url.Parse("http://" + paddr) },
			Resolver:            func(context.Context, string) ([]net.IP, error) { lookups++; return []net.IP{net.ParseIP(resolve)}, nil },
			InsecureTLSForTests: true,
		},
	}
	acts, err := Compile(plengManifest(t), env)
	if err != nil {
		t.Fatal(err)
	}
	host := &recordHost{}
	return &plengRig{t: t, srv: srv, fake: fake, env: env, reg: actions.New(&actions.Env{Host: host}, acts...), host: host}, seen
}

func TestPlengThroughLoopbackProxy(t *testing.T) {
	// the proxy is on 127.0.0.1 (the user's own setting) and works; the target resolves to a public address
	r, seen := plengProxyRig(t, "93.184.216.34", plengDemoService)
	if _, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"}); err != nil {
		t.Fatalf("through the proxy: %v", err)
	}
	if len(*seen) == 0 || (*seen)[0] != "api.demo.test:443" {
		t.Errorf("the proxy was asked for %v", *seen)
	}
	// the target resolves to a private / metadata address: refused before anything reaches the proxy
	for _, ip := range []string{"10.0.0.7", "127.0.0.1", "169.254.169.254", "::1", "100.64.1.1"} {
		r, seen := plengProxyRig(t, ip, plengDemoService)
		_, err := r.call("demo.dns_list", map[string]any{"zone": "example.com"})
		if !errors.Is(err, ErrNetworkDenied) {
			t.Errorf("%s: want ErrNetworkDenied, got %v", ip, err)
		}
		if len(*seen) != 0 || r.srv.count() != 0 {
			t.Errorf("%s: nothing may be sent (proxy saw %v)", ip, *seen)
		}
	}
	// redirects stay on the same host through the proxy as well
	elsewhere := func(w http.ResponseWriter, r *http.Request, n int) {
		http.Redirect(w, r, "https://evil.demo.test/x", http.StatusFound)
	}
	r2, _ := plengProxyRig(t, "93.184.216.34", elsewhere)
	if _, err := r2.call("demo.dns_list", map[string]any{"zone": "example.com"}); !errors.Is(err, ErrNetworkDenied) {
		t.Errorf("redirect through the proxy: %v", err)
	}
	// IP literals and undeclared hosts stay refused with a proxy
	g := newGuard(NetOptions{Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}, []string{"api.demo.test"})
	for _, s := range []string{"https://127.0.0.1/x", "https://other.test/x", "https://[::1]/x"} {
		if err := g.checkURL(mustURL(t, s)); !errors.Is(err, ErrNetworkDenied) {
			t.Errorf("%s: %v", s, err)
		}
	}
}

// With a proxy configured, a request that the proxy function sends direct (nil) is still dial-checked, and only the
// proxy's own address may be dialled unchecked.
func TestPlengProxyDialException(t *testing.T) {
	var dialed []string
	g := newGuard(NetOptions{
		Proxy:    func(*http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:7890") },
		Resolver: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("10.0.0.1")}, nil },
		DialForTests: func(_ context.Context, _, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			return nil, errors.New("stop")
		},
	}, []string{"api.demo.test"})
	cl := g.client()
	tr := cl.Transport.(*http.Transport)
	req, _ := http.NewRequest("GET", "https://api.demo.test/", nil)
	if u, err := tr.Proxy(req); err != nil || u == nil {
		t.Fatal(err)
	}
	if _, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:7890"); err == nil || err.Error() != "stop" {
		t.Errorf("the proxy itself is dialled: %v", err)
	}
	if _, err := tr.DialContext(context.Background(), "tcp", "api.demo.test:443"); !errors.Is(err, ErrNetworkDenied) {
		t.Errorf("any other address is checked: %v", err)
	}
	if len(dialed) != 1 {
		t.Errorf("dialed %v", dialed)
	}
}
