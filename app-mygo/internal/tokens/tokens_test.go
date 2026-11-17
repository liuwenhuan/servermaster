package tokens

import (
	"context"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

type memKV map[string]string

func (m memKV) Setting(_ context.Context, k, def string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return def
}
func (m memKV) SetSetting(_ context.Context, k, v string) error { m[k] = v; return nil }

func TestCreateVerifyRevoke(t *testing.T) {
	kv := memKV{}
	s := New(kv)
	secret, err := s.Create("claude", Options{Write: true, Actions: []string{"server.*"}, Servers: []string{"web-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(secret, "vpsm_") || len(secret) < 40 {
		t.Fatalf("secret %q", secret)
	}
	if strings.Contains(kv[SettingKey], secret) {
		t.Fatal("the secret is stored in clear")
	}
	tok, ok := s.Verify(secret)
	if !ok || tok.Name != "claude" || !tok.Write || tok.Servers[0] != "web-1" {
		t.Fatalf("verify: %+v %v", tok, ok)
	}
	if _, ok := s.Verify(secret + "x"); ok {
		t.Fatal("a wrong secret verified")
	}
	if _, ok := s.Verify(""); ok {
		t.Fatal("empty secret verified")
	}
	if _, err := s.Create("claude", Options{}); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, err := s.Create(" ", Options{}); err == nil {
		t.Fatal("empty name accepted")
	}
	if got := s.List(); len(got) != 1 {
		t.Fatalf("list %+v", got)
	}
	if err := s.Update("claude", Options{Actions: []string{"billing.*"}}); err != nil {
		t.Fatal(err)
	}
	if tok, _ := s.Verify(secret); tok.Write || tok.Actions[0] != "billing.*" {
		t.Fatalf("update: %+v", tok)
	}
	if err := s.Revoke("claude"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Verify(secret); ok {
		t.Fatal("revoked token still verifies")
	}
	if err := s.Revoke("claude"); err == nil {
		t.Fatal("revoking twice should fail")
	}
}

func TestSecretsAreUnique(t *testing.T) {
	s := New(memKV{})
	a, _ := s.Create("a", Options{})
	b, _ := s.Create("b", Options{})
	if a == b {
		t.Fatal("same secret twice")
	}
	if tok, _ := s.Verify(b); tok.Name != "b" {
		t.Fatalf("verify b: %+v", tok)
	}
}

func req(name string, lvl risk.Level, args actions.Args, params ...actions.Param) actions.Request {
	dom, op, _ := strings.Cut(name, ".")
	return actions.Request{Action: actions.Action{Domain: dom, Op: op, Params: params}, Args: args, Level: lvl}
}

func TestAllowScopes(t *testing.T) {
	srv := actions.Param{Name: "server", Type: actions.String}
	ro := Token{Name: "ro"}
	if err := ro.Allow(req("server.list", risk.Low, nil)); err != nil {
		t.Errorf("read denied: %v", err)
	}
	if err := ro.Allow(req("server.add", risk.Medium, nil)); err == nil {
		t.Error("a read-only token may write")
	}
	rw := Token{Name: "rw", Write: true, Actions: []string{"server.*", "billing.get"}}
	for name, want := range map[string]bool{"server.add": true, "billing.get": true, "billing.set": false, "settings.set": false} {
		lvl := risk.Medium
		if err := rw.Allow(req(name, lvl, nil)); (err == nil) != want {
			t.Errorf("%s: err %v want allowed %v", name, err, want)
		}
	}
	scoped := Token{Name: "sc", Write: true, Servers: []string{"web-1"}}
	if err := scoped.Allow(req("server.update", risk.Medium, actions.Args{"server": "web-1"}, srv)); err != nil {
		t.Errorf("in scope: %v", err)
	}
	if err := scoped.Allow(req("server.update", risk.Medium, actions.Args{"server": "db-1"}, srv)); err == nil {
		t.Error("out of scope server allowed")
	}
	if err := scoped.Allow(req("server.update", risk.Medium, actions.Args{}, srv)); err == nil {
		t.Error("a scoped token changed 'all servers'")
	}
	if err := scoped.Allow(req("settings.set", risk.Medium, actions.Args{})); err != nil {
		t.Errorf("an action without a server parameter: %v", err)
	}
	if err := scoped.Allow(req("exec.run", risk.Medium, actions.Args{"servers": []any{"web-1", "db-1"}},
		actions.Param{Name: "servers", Type: actions.Strings})); err == nil {
		t.Error("one of two servers out of scope was allowed")
	}
	if err := scoped.Allow(req("server.list", risk.Low, actions.Args{})); err != nil {
		t.Errorf("read of all with scoped token: %v", err)
	}
}
