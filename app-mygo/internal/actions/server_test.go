package actions

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
)

// call runs an action through the registry as an approving caller.
func call(t *testing.T, e *Env, name, args string) (Result, error) {
	t.Helper()
	var asked int
	return Default(e).Call(context.Background(), approveAll(&asked), name, json.RawMessage(args))
}

func mustCall(t *testing.T, e *Env, name, args string) Result {
	t.Helper()
	r, err := call(t, e, name, args)
	if err != nil {
		t.Fatalf("%s %s: %v", name, args, err)
	}
	return r
}

func TestServerAddStoresSecretOnlyInKeychain(t *testing.T) {
	e, h, sec := testEnv(t)
	const pw = "hunter2-very-secret"
	r := mustCall(t, e, "server.add", `{"alias":"new-1","host":"198.51.100.7","group":"生产","tags":["a"," a ","b"],"jump":"web-1","password":"`+pw+`","provider":"X"}`)
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), pw) {
		t.Fatalf("secret in result: %s", b)
	}
	s, _, err := findServer(context.Background(), e, "new-1")
	if err != nil {
		t.Fatal(err)
	}
	if s.Port != 22 || s.Username != "root" || s.AuthType != "password" || s.Group != "生产" || s.Provider != "X" {
		t.Fatalf("defaults: %+v", s)
	}
	if len(s.Tags) != 2 || s.JumpID != "web-1" {
		t.Fatalf("tags/jump: %+v", s)
	}
	if got, err := sec.Get(core.SecretKey(s.ID, "password")); err != nil || string(got) != pw {
		t.Fatalf("keychain: %q %v", got, err)
	}
	if h.Reloads == 0 {
		t.Fatal("host not reloaded")
	}
	for _, ev := range h.Events {
		if strings.Contains(ev.Args, pw) || strings.Contains(ev.Err, pw) {
			t.Fatalf("secret in audit: %+v", ev)
		}
	}
	// get shows that a password is stored, never the password
	g := mustCall(t, e, "server.get", `{"alias":"new-1"}`)
	gb, _ := json.Marshal(g)
	if strings.Contains(string(gb), pw) || !strings.Contains(string(gb), `"password_stored":true`) {
		t.Fatalf("get: %s", gb)
	}
	if !strings.Contains(string(gb), `"jump":"web-1"`) {
		t.Fatalf("jump alias missing: %s", gb)
	}
}

func TestServerAddValidation(t *testing.T) {
	e, _, _ := testEnv(t)
	for name, args := range map[string]string{
		"duplicate alias": `{"alias":"web-1","host":"h"}`,
		"bad port":        `{"alias":"x","host":"h","port":70000}`,
		"key w/o path":    `{"alias":"x","host":"h","auth_type":"key"}`,
		"bad auth":        `{"alias":"x","host":"h","auth_type":"telnet"}`,
		"no host":         `{"alias":"x"}`,
		"unknown jump":    `{"alias":"x","host":"h","jump":"nope"}`,
	} {
		if _, err := call(t, e, "server.add", args); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if list := mustCall(t, e, "server.list", `{}`).Data.([]map[string]any); len(list) != 2 {
		t.Fatalf("servers: %d", len(list))
	}
}

func TestServerUpdateIsPartial(t *testing.T) {
	e, _, sec := testEnv(t)
	mustCall(t, e, "server.add", `{"alias":"u1","host":"198.51.100.8","password":"pw-one","note":"keep","city":"Paris"}`)
	s, _, _ := findServer(context.Background(), e, "u1")
	mustCall(t, e, "server.update", `{"alias":"u1","city":"Lyon","group":"备份","new_alias":"u2"}`)
	n, _, err := findServer(context.Background(), e, "u2")
	if err != nil {
		t.Fatal(err)
	}
	if n.ID != s.ID || n.City != "Lyon" || n.Note != "keep" || n.Host != "198.51.100.8" || n.Group != "备份" {
		t.Fatalf("after update: %+v", n)
	}
	if got, _ := sec.Get(core.SecretKey(s.ID, "password")); string(got) != "pw-one" {
		t.Fatalf("password changed: %q", got)
	}
	mustCall(t, e, "server.update", `{"alias":"u2","password":"pw-two","group":""}`)
	if got, _ := sec.Get(core.SecretKey(s.ID, "password")); string(got) != "pw-two" {
		t.Fatalf("password not replaced: %q", got)
	}
	n, _, _ = findServer(context.Background(), e, "u2")
	if n.Group != "" {
		t.Fatalf("group not cleared: %q", n.Group)
	}
	if _, err := call(t, e, "server.update", `{"alias":"u2","new_alias":"web-1"}`); err == nil {
		t.Fatal("renamed onto an existing alias")
	}
	if _, err := call(t, e, "server.update", `{"alias":"u2","jump":"u2"}`); err == nil {
		t.Fatal("own jump host accepted")
	}
	if _, err := call(t, e, "server.update", `{"alias":"ghost","note":"x"}`); err == nil {
		t.Fatal("unknown server accepted")
	}
}

func TestServerDeleteNeedsConfirmAlias(t *testing.T) {
	e, _, sec := testEnv(t)
	mustCall(t, e, "server.add", `{"alias":"gone","host":"198.51.100.9","password":"pw"}`)
	s, _, _ := findServer(context.Background(), e, "gone")
	if _, err := call(t, e, "server.delete", `{"alias":"gone","confirm_alias":"other"}`); err == nil {
		t.Fatal("wrong confirmation accepted")
	}
	if _, err := call(t, e, "server.delete", `{"alias":"gone"}`); err == nil {
		t.Fatal("missing confirmation accepted")
	}
	if _, _, err := findServer(context.Background(), e, "gone"); err != nil {
		t.Fatal("deleted by a failed call")
	}
	mustCall(t, e, "server.delete", `{"alias":"gone","confirm_alias":"gone"}`)
	if _, _, err := findServer(context.Background(), e, "gone"); err == nil {
		t.Fatal("still there")
	}
	if _, err := sec.Get(core.SecretKey(s.ID, "password")); err == nil {
		t.Fatal("credential left in keychain")
	}
	// a jump host in use is not deleted
	mustCall(t, e, "server.add", `{"alias":"via","host":"198.51.100.10","jump":"web-1"}`)
	if _, err := call(t, e, "server.delete", `{"alias":"web-1","confirm_alias":"web-1"}`); err == nil {
		t.Fatal("jump host in use deleted")
	}
}

func TestServerMoveWithinGroup(t *testing.T) {
	e, _, _ := testEnv(t)
	mustCall(t, e, "server.add", `{"alias":"p2","host":"198.51.100.21","group":"生产"}`)
	mustCall(t, e, "server.add", `{"alias":"p3","host":"198.51.100.22","group":"生产"}`)
	order := func() []string {
		var out []string
		for _, m := range mustCall(t, e, "server.list", `{"group":"生产"}`).Data.([]map[string]any) {
			out = append(out, m["alias"].(string))
		}
		return out
	}
	if got := strings.Join(order(), ","); got != "web-1,p2,p3" {
		t.Fatalf("start %s", got)
	}
	mustCall(t, e, "server.move", `{"alias":"p3","position":1}`)
	if got := strings.Join(order(), ","); got != "p3,web-1,p2" {
		t.Fatalf("moved %s", got)
	}
	mustCall(t, e, "server.move", `{"alias":"p3","position":99}`)
	if got := strings.Join(order(), ","); got != "web-1,p2,p3" {
		t.Fatalf("moved last %s", got)
	}
}

func TestServerListHasNoCredentialFields(t *testing.T) {
	e, _, _ := testEnv(t)
	b, _ := json.Marshal(mustCall(t, e, "server.list", `{}`))
	for _, bad := range []string{`"password":`, "passphrase", "secret", "key_path"} {
		if strings.Contains(string(b), bad) {
			t.Fatalf("list mentions %q: %s", bad, b)
		}
	}
	if !strings.Contains(string(b), `"status":"unknown"`) {
		t.Fatalf("status: %s", b)
	}
}

func TestServerProbeUnreachable(t *testing.T) {
	e, _, _ := testEnv(t)
	// a closed local port: no network is used
	r := mustCall(t, e, "server.probe", `{"host":"127.0.0.1","port":1,"password":"x"}`)
	d := r.Data.(map[string]any)
	if d["reachable"] != false || d["error"] == "" {
		t.Fatalf("probe: %+v", d)
	}
	if _, err := call(t, e, "server.probe", `{}`); err == nil {
		t.Fatal("probe without target accepted")
	}
	if _, err := call(t, e, "server.probe", `{"alias":"ghost"}`); err == nil {
		t.Fatal("probe of unknown alias accepted")
	}
	d = mustCall(t, e, "server.probe", `{"alias":"web-1","host":"127.0.0.1","port":1}`).Data.(map[string]any)
	if d["reachable"] != false {
		t.Fatalf("stored probe: %+v", d)
	}
}

func TestServerApprovalCounting(t *testing.T) {
	e, _, _ := testEnv(t)
	reg := Default(e)
	var asked int
	c := approveAll(&asked)
	run := func(name, args string) {
		t.Helper()
		if _, err := reg.Call(context.Background(), c, name, json.RawMessage(args)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	run("server.list", `{}`)
	run("server.get", `{"alias":"web-1"}`)
	run("server.probe", `{"host":"127.0.0.1","port":1}`)
	if asked != 0 {
		t.Fatalf("read-only asked %d times", asked)
	}
	run("server.add", `{"alias":"n","host":"198.51.100.30"}`)
	run("server.update", `{"alias":"n","note":"x"}`)
	run("server.move", `{"alias":"n","position":1}`)
	if asked != 3 {
		t.Fatalf("asked %d, want 3", asked)
	}
	run("server.update", `{"alias":"n","password":"p"}`) // credentials: high
	run("server.delete", `{"alias":"n","confirm_alias":"n"}`)
	if asked != 5 {
		t.Fatalf("asked %d, want 5", asked)
	}
	for _, name := range []string{"server.add", "server.update", "server.delete", "server.list"} {
		a, _ := reg.Get(name)
		if a.Describe == nil {
			t.Fatalf("%s has no Describe", name)
		}
	}
	// with no one to ask, a change is refused
	if _, err := reg.Call(context.Background(), Caller{Source: "test"}, "server.add", json.RawMessage(`{"alias":"z","host":"h"}`)); Code(err) != "denied" {
		t.Fatalf("unapproved add: %v", err)
	}
}

func TestServerApprovalTextAndAuditHideSecrets(t *testing.T) {
	e, h, _ := testEnv(t)
	var req Request
	c := Caller{Source: "test", Approve: func(_ context.Context, r Request) error { req = r; return nil }}
	_, err := Default(e).Call(context.Background(), c, "server.add", json.RawMessage(`{"alias":"s","host":"198.51.100.40","password":"topsecret"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(req.Describe, "topsecret") || req.Describe == "" {
		t.Fatalf("describe: %q", req.Describe)
	}
	for _, ev := range h.Events {
		if strings.Contains(ev.Args, "topsecret") || !strings.Contains(ev.Args, "***") {
			t.Fatalf("audit args: %s", ev.Args)
		}
	}
}
