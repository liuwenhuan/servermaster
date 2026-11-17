package actions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

func levelOf(t *testing.T, e *Env, name, args string) risk.Level {
	t.Helper()
	reg := Default(e)
	a, ok := reg.Get(name)
	if !ok {
		t.Fatalf("no action %s", name)
	}
	parsed, err := ParseArgs(a, json.RawMessage(args))
	if err != nil {
		t.Fatal(err)
	}
	return a.LevelIn(e, parsed)
}

func TestModelAddKeepsKeyInKeychain(t *testing.T) {
	e, h, sec := testEnv(t)
	const key = "sk-super-secret-key"
	r := mustCall(t, e, "model.add", `{"name":"DeepSeek","base_url":"https://api.example.com/v1","model":"m1","api_key":"`+key+`"}`)
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), key) {
		t.Fatalf("key in result: %s", b)
	}
	p, err := findProvider(context.Background(), e, "DeepSeek")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := sec.Get(core.ProviderKey(p.ID)); err != nil || string(got) != key {
		t.Fatalf("keychain: %q %v", got, err)
	}
	if p.Kind != "openai" || p.Trusted {
		t.Fatalf("defaults: %+v", p)
	}
	for _, ev := range h.Events {
		if strings.Contains(ev.Args, key) || strings.Contains(ev.Err, key) {
			t.Fatalf("key in audit: %+v", ev)
		}
	}
	if h.Settings == 0 {
		t.Fatal("settings not reloaded")
	}
	l := mustCall(t, e, "model.list", `{}`)
	lb, _ := json.Marshal(l)
	if strings.Contains(string(lb), key) || !strings.Contains(string(lb), `"has_key":true`) || !strings.Contains(string(lb), `"default":true`) {
		t.Fatalf("list: %s", lb)
	}
	if _, err := call(t, e, "model.add", `{"name":"deepseek","base_url":"https://x/v1","model":"m"}`); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, err := call(t, e, "model.add", `{"name":"Bad","base_url":"https://x/v1","model":"m","kind":"anthropic2"}`); err == nil {
		t.Fatal("bad kind accepted")
	}
}

func TestModelUpdateDeleteDefault(t *testing.T) {
	e, _, sec := testEnv(t)
	mustCall(t, e, "model.add", `{"name":"A","base_url":"https://a/v1","model":"m1","api_key":"ka"}`)
	mustCall(t, e, "model.add", `{"name":"B","base_url":"https://b/v1","model":"m2"}`)
	mustCall(t, e, "model.update", `{"provider":"A","model":"m9","new_name":"A2"}`)
	p, err := findProvider(context.Background(), e, "A2")
	if err != nil || p.Model != "m9" || p.BaseURL != "https://a/v1" || p.SecretRef == "" {
		t.Fatalf("partial update: %+v %v", p, err)
	}
	if got, _ := sec.Get(core.ProviderKey(p.ID)); string(got) != "ka" {
		t.Fatalf("key lost: %q", got)
	}
	mustCall(t, e, "model.set_default", `{"provider":"B"}`)
	if id := e.Core.Store.DefaultProviderID(context.Background()); !strings.HasPrefix(id, "b-") {
		t.Fatalf("default: %s", id)
	}
	mustCall(t, e, "model.delete", `{"provider":"A2"}`)
	if _, err := sec.Get(core.ProviderKey(p.ID)); err == nil {
		t.Fatal("key not removed from keychain")
	}
	if _, err := call(t, e, "model.delete", `{"provider":"A2"}`); err == nil {
		t.Fatal("deleted twice")
	}
}

func TestModelRiskRules(t *testing.T) {
	e, _, _ := testEnv(t)
	mustCall(t, e, "model.add", `{"name":"K","base_url":"https://k/v1","model":"m","api_key":"kk"}`)
	mustCall(t, e, "model.add", `{"name":"N","base_url":"http://localhost:11434/v1","model":"m"}`)
	cases := []struct {
		name, args string
		want       risk.Level
	}{
		{"model.list", `{}`, risk.Low},
		{"model.add", `{"name":"Z","base_url":"https://z/v1","model":"m"}`, risk.Medium},
		{"model.add", `{"name":"Z","base_url":"https://z/v1","model":"m","trusted":true}`, risk.High},
		{"model.add", `{"name":"Z","base_url":"https://z/v1","model":"m","trusted":false}`, risk.Medium},
		{"model.update", `{"provider":"K","model":"m2"}`, risk.Medium},
		{"model.update", `{"provider":"K","trusted":true}`, risk.High},
		{"model.update", `{"provider":"K","trusted":false}`, risk.Medium},
		{"model.update", `{"provider":"K","base_url":"https://evil/v1"}`, risk.High},
		{"model.update", `{"provider":"K","base_url":"https://k/v1/"}`, risk.Medium}, // same address
		{"model.update", `{"provider":"K","base_url":"https://evil/v1","api_key":"new"}`, risk.Medium},
		{"model.update", `{"provider":"N","base_url":"http://other/v1"}`, risk.Medium}, // no key stored
		{"model.update", `{"provider":"missing","base_url":"http://other/v1"}`, risk.High},
		{"model.delete", `{"provider":"K"}`, risk.High},
		{"model.set_default", `{"provider":"K"}`, risk.Medium},
		{"model.probe", `{"provider":"K"}`, risk.Low},
		{"model.probe", `{"base_url":"http://x/v1","model":"m"}`, risk.Low},
		{"model.probe", `{"provider":"K","base_url":"https://evil/v1"}`, risk.Low}, // the stored key is not sent there
		{"model.probe", `{"base_url":"http://x/v1","model":"m","api_key":"k"}`, risk.Medium},
		{"model.probe", `{"provider":"K","api_key":"k"}`, risk.Low},
		{"model.probe", `{"provider":"K","base_url":"https://k/v1","api_key":"k"}`, risk.Low},
		{"model.probe", `{"provider":"K","base_url":"https://evil/v1","api_key":"k"}`, risk.Medium},
	}
	for _, c := range cases {
		if got := levelOf(t, e, c.name, c.args); got != c.want {
			t.Errorf("%s %s: %v, want %v", c.name, c.args, got, c.want)
		}
	}
	// no Env at all: still safe
	a, _ := Default(e).Get("model.update")
	args, _ := ParseArgs(a, json.RawMessage(`{"provider":"K","base_url":"https://evil/v1"}`))
	if a.LevelIn(nil, args) != risk.High {
		t.Error("nil Env must be High for a base_url change")
	}
}

func TestModelProbe(t *testing.T) {
	e, _, _ := testEnv(t)
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Header.Get("Authorization"))
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer srv.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, "other:"+r.Header.Get("Authorization"))
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer other.Close()
	mustCall(t, e, "model.add", `{"name":"P","base_url":"`+srv.URL+`/v1","model":"m","api_key":"stored-key"}`)

	r := mustCall(t, e, "model.probe", `{"provider":"P"}`)
	if d := r.Data.(map[string]any); d["ok"] != true {
		t.Fatalf("probe: %+v", d)
	}
	if auths[len(auths)-1] != "Bearer stored-key" {
		t.Fatalf("stored key not used: %v", auths)
	}
	// to another address the stored key must not follow
	mustCall(t, e, "model.probe", `{"provider":"P","base_url":"`+other.URL+`/v1"}`)
	if got := auths[len(auths)-1]; got != "other:" {
		t.Fatalf("stored key leaked to another host: %q", got)
	}
	// a key given in the call is used for it
	mustCall(t, e, "model.probe", `{"base_url":"`+other.URL+`/v1","model":"m","api_key":"given"}`)
	if got := auths[len(auths)-1]; got != "other:Bearer given" {
		t.Fatalf("given key: %q", got)
	}
	if _, err := call(t, e, "model.probe", `{}`); err == nil {
		t.Fatal("empty probe accepted")
	}
	// nothing changed
	l, _ := e.Core.Providers(context.Background())
	if len(l) != 1 || l[0].BaseURL != srv.URL+"/v1" {
		t.Fatalf("probe changed providers: %+v", l)
	}
}

const sampleSSH = `Host web
  HostName 192.0.2.1
  User deploy
  Port 2222
  IdentityFile ~/.ssh/id_web

Host db
  HostName 192.0.2.2

Host web-1
  HostName 192.0.2.3

Host *
  ServerAliveInterval 30
`

func TestSSHConfigListAndImport(t *testing.T) {
	e, h, _ := testEnv(t)
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(sampleSSH), 0o600); err != nil {
		t.Fatal(err)
	}
	args := `{"path":"` + path + `"}`
	if levelOf(t, e, "server.list_ssh_config", `{}`) != risk.Low {
		t.Error("default list must be Low")
	}
	r := mustCall(t, e, "server.list_ssh_config", args)
	b, _ := json.Marshal(r.Data)
	if !strings.Contains(string(b), `"alias":"web"`) || strings.Contains(string(b), `"alias":"*"`) {
		t.Fatalf("list: %s", b)
	}
	if !strings.Contains(string(b), `"exists":true`) { // web-1 is already a server
		t.Fatalf("exists flag: %s", b)
	}
	if n, _ := e.Core.Store.Servers(context.Background()); len(n) != 2 {
		t.Fatal("list imported something")
	}
	if levelOf(t, e, "server.import_ssh_config", args) != risk.Medium {
		t.Error("import must be Medium")
	}
	r = mustCall(t, e, "server.import_ssh_config", `{"path":"`+path+`","group":"导入","hosts":["web","web-1"]}`)
	d := r.Data.(map[string]any)
	if d["created"] != 1 || d["skipped"] != 1 {
		t.Fatalf("counts: %+v", d)
	}
	s, _, err := findServer(context.Background(), e, "web")
	if err != nil || s.Group != "导入" || s.Port != 2222 || s.Username != "deploy" || s.AuthType != "key" {
		t.Fatalf("web: %+v %v", s, err)
	}
	if _, _, err := findServer(context.Background(), e, "db"); err == nil {
		t.Fatal("db imported despite the filter")
	}
	if h.Reloads == 0 {
		t.Fatal("host not reloaded")
	}
	r = mustCall(t, e, "server.import_ssh_config", args) // rest: db only, others skipped
	if d := r.Data.(map[string]any); d["created"] != 1 || d["skipped"] != 2 {
		t.Fatalf("second import: %+v", d)
	}
	if _, err := call(t, e, "server.import_ssh_config", `{"path":"`+path+`","hosts":["nope"]}`); err == nil {
		t.Fatal("unknown alias accepted")
	}
	if _, err := call(t, e, "server.import_ssh_config", `{"path":"`+path+`.missing"}`); err == nil {
		t.Fatal("missing file accepted")
	}
}
