package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// opsFake replaces the SSH seam for one test and records what ran.
type opsFake struct {
	mu    sync.Mutex
	Calls []string // "id|command|stdin"
	Out   func(id, command string, stdin []byte) (sshx.ExecResult, error)
}

func useOpsFake(t *testing.T) *opsFake {
	t.Helper()
	f := &opsFake{}
	oldExec, oldTest := opsRunner.Exec, opsRunner.Test
	opsRunner.Exec = func(ctx context.Context, _ *Env, id, command string, stdin []byte) (sshx.ExecResult, error) {
		if root, _ := ctx.Value(rootKey{}).(bool); root {
			command = "root:" + command // the real runner wraps it in sudo here
		}
		f.mu.Lock()
		f.Calls = append(f.Calls, id+"|"+command+"|"+string(stdin))
		f.mu.Unlock()
		if f.Out != nil {
			return f.Out(id, command, stdin)
		}
		return sshx.ExecResult{Stdout: []byte("ok " + id)}, nil
	}
	opsRunner.Test = func(_ context.Context, _ *Env, id, kind string) (any, error) {
		f.mu.Lock()
		f.Calls = append(f.Calls, id+"|test:"+kind)
		f.mu.Unlock()
		if id == "db-1" {
			return nil, errors.New("boom")
		}
		return map[string]any{"kind": kind}, nil
	}
	t.Cleanup(func() { opsRunner.Exec, opsRunner.Test = oldExec, oldTest })
	return f
}

func opsTestServer(id string) store.Server {
	return store.Server{ID: id, Alias: id, Host: "203.0.113.50", Port: 22, Username: "root", AuthType: "password"}
}

func opsTestReg(t *testing.T) (*Registry, *fakeHost) {
	env, h, _ := testEnv(t)
	return Default(env), h
}

func opsCall(t *testing.T, r *Registry, c Caller, name, args string) (map[string]any, error) {
	t.Helper()
	res, err := r.Call(context.Background(), c, name, json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res.Data)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func TestOpsRegistered(t *testing.T) {
	r, _ := opsTestReg(t)
	want := map[string]risk.Level{"ops.status": risk.Low, "ops.test_history": risk.Low, "ops.run_command": risk.Medium, "ops.run_template": risk.Medium, "ops.test": risk.Medium}
	for n, lvl := range want {
		a, ok := r.Get(n)
		if !ok {
			t.Fatalf("%s missing", n)
		}
		if a.Risk != lvl {
			t.Errorf("%s base risk %v want %v", n, a.Risk, lvl)
		}
	}
	covers := map[string]bool{}
	for _, a := range r.List() {
		for _, m := range a.Covers {
			covers[m] = true
		}
	}
	for _, m := range []string{"RunTest", "TestLatency", "TestRoute", "TestSpeed", "TestBench", "TestHistory", "TestCompare", "TestReport"} {
		if !covers[m] {
			t.Errorf("%s not covered", m)
		}
	}
}

func TestOpsRunCommandRiskAndApproval(t *testing.T) {
	f := useOpsFake(t)
	r, _ := opsTestReg(t)
	a, _ := r.Get("ops.run_command")
	for cmd, want := range map[string]risk.Level{
		"df -h":                risk.Low,
		"ps aux | head":        risk.Low,
		"systemctl stop nginx": risk.Medium,
		"rm -rf /var/www":      risk.High,
	} {
		got := a.Level(Args{"command": cmd})
		if cmd == "systemctl stop nginx" {
			if got < risk.Medium {
				t.Errorf("%q = %v", cmd, got)
			}
			continue
		}
		if got != want {
			t.Errorf("%q = %v want %v", cmd, got, want)
		}
	}

	var asked int
	c := approveAll(&asked)
	m, err := opsCall(t, r, c, "ops.run_command", `{"servers":["web-1","db-1"],"command":"df -h"}`)
	if err != nil || asked != 0 {
		t.Fatalf("read-only: err=%v asked=%d", err, asked)
	}
	res := m["results"].([]any)
	if len(res) != 2 || res[0].(map[string]any)["server"] != "web-1" || res[0].(map[string]any)["exit_code"].(float64) != 0 {
		t.Errorf("results %v", res)
	}
	if !strings.Contains(res[1].(map[string]any)["output"].(string), "ok db-1") {
		t.Errorf("output %v", res[1])
	}
	if len(f.Calls) != 2 || !strings.Contains(f.Calls[0], "|sh -s|df -h\n") && !strings.Contains(f.Calls[1], "|sh -s|df -h\n") {
		t.Errorf("calls %v", f.Calls)
	}

	if _, err := opsCall(t, r, c, "ops.run_command", `{"servers":["web-1"],"command":"systemctl restart nginx"}`); err != nil || asked != 1 {
		t.Fatalf("changing: err=%v asked=%d", err, asked)
	}
	// without anyone to ask, a changing command is denied and nothing runs
	n := len(f.Calls)
	if _, err := opsCall(t, r, Caller{Source: "test"}, "ops.run_command", `{"servers":["web-1"],"command":"reboot"}`); Code(err) != "denied" || len(f.Calls) != n {
		t.Errorf("want denied, got %v (calls %d->%d)", err, n, len(f.Calls))
	}
}

func TestOpsArgumentChecks(t *testing.T) {
	useOpsFake(t)
	r, _ := opsTestReg(t)
	var asked int
	c := approveAll(&asked)
	_, err := opsCall(t, r, c, "ops.run_command", `{"servers":["nope"],"command":"df"}`)
	if Code(err) != "bad_args" || !strings.Contains(err.Error(), "web-1") || !strings.Contains(err.Error(), "db-1") {
		t.Errorf("unknown alias: %v", err)
	}
	for _, args := range []string{`{"command":"df"}`, `{"servers":[],"command":"df"}`, `{"servers":["web-1"]}`, `{"servers":["web-1"],"command":"  "}`} {
		if _, err := opsCall(t, r, c, "ops.run_command", args); Code(err) != "bad_args" {
			t.Errorf("%s: %v", args, err)
		}
	}
	if _, err := opsCall(t, r, c, "ops.test", `{"kind":"nonsense","servers":["web-1"]}`); Code(err) != "bad_args" {
		t.Errorf("bad kind: %v", err)
	}
	if _, err := opsCall(t, r, c, "ops.run_template", `{"template":"disk","servers":["x"]}`); Code(err) != "bad_args" {
		t.Errorf("template bad alias: %v", err)
	}
	if _, err := opsCall(t, r, c, "ops.run_template", `{"template":"nope","servers":["web-1"]}`); Code(err) != "bad_args" {
		t.Errorf("template unknown: %v", err)
	}
}

func TestOpsCanary(t *testing.T) {
	f := useOpsFake(t)
	env, _, _ := testEnv(t)
	r := Default(env)
	// four more servers so that five servers are addressed
	for _, id := range []string{"s3", "s4", "s5"} {
		if err := env.Core.Store.SaveServer(context.Background(), opsTestServer(id)); err != nil {
			t.Fatal(err)
		}
	}
	all := `["web-1","db-1","s3","s4","s5"]`
	f.Out = func(id string, _ string, _ []byte) (sshx.ExecResult, error) {
		if id == "web-1" {
			return sshx.ExecResult{ExitCode: 1, Stdout: []byte("bad")}, nil
		}
		return sshx.ExecResult{Stdout: []byte("ok")}, nil
	}
	var asked int
	m, err := opsCall(t, r, approveAll(&asked), "ops.run_command", fmt.Sprintf(`{"servers":%s,"command":"systemctl restart nginx"}`, all))
	if err != nil {
		t.Fatal(err)
	}
	if m["canary"] != "web-1" || m["note"] == nil || len(f.Calls) != 1 {
		t.Errorf("failed canary must stop the rest: %v calls=%v", m, f.Calls)
	}
	// read-only commands are not canaried
	f.Calls = nil
	f.Out = nil
	m, _ = opsCall(t, r, approveAll(&asked), "ops.run_command", fmt.Sprintf(`{"servers":%s,"command":"uptime"}`, all))
	if m["canary"] != nil || len(f.Calls) != 5 {
		t.Errorf("read-only: %v calls=%d", m, len(f.Calls))
	}
}

func TestOpsRunTemplate(t *testing.T) {
	f := useOpsFake(t)
	r, _ := opsTestReg(t)
	a, _ := r.Get("ops.run_template")
	if got := a.Level(Args{"template": "disk"}); got != risk.Low {
		t.Errorf("disk = %v", got)
	}
	if got := a.Level(Args{"template": "reboot"}); got != risk.High {
		t.Errorf("reboot = %v", got)
	}
	if got := a.Level(Args{"template": "no-such-template"}); got != risk.High {
		t.Errorf("unknown = %v", got)
	}
	var asked int
	c := approveAll(&asked)
	m, err := opsCall(t, r, c, "ops.run_template", `{"template":"disk","servers":["web-1"]}`)
	if err != nil || asked != 0 {
		t.Fatalf("err=%v asked=%d", err, asked)
	}
	if len(f.Calls) != 1 || !strings.Contains(f.Calls[0], "|sh -s|df -h") {
		t.Errorf("calls %v", f.Calls)
	}
	_ = m
	// a root template goes through AsRoot
	f.Calls = nil
	if _, err := opsCall(t, r, c, "ops.run_template", `{"template":"ports","servers":["web-1"]}`); err != nil {
		t.Fatal(err)
	}
	if len(f.Calls) != 1 || strings.SplitN(f.Calls[0], "|", 3)[1] != "root:sh -s" {
		t.Errorf("root marker missing: %v", f.Calls)
	}
	// a high template asks
	if _, err := opsCall(t, r, c, "ops.run_template", `{"template":"reboot","servers":["web-1"]}`); err != nil || asked != 1 {
		t.Errorf("reboot err=%v asked=%d", err, asked)
	}
	// a missing required parameter is reported
	// install has no script for an unidentified Linux family: skipped, nothing runs
	f.Calls = nil
	sk, err := opsCall(t, r, c, "ops.run_template", `{"template":"install","servers":["web-1"],"params":{"包名":"htop"}}`)
	if err != nil || len(f.Calls) != 0 || sk["results"].([]any)[0].(map[string]any)["status"] != "skipped" {
		t.Errorf("install: %v %v calls=%v", sk, err, f.Calls)
	}
}

func TestOpsTemplateMarkersSurvive(t *testing.T) {
	f := useOpsFake(t)
	r, _ := opsTestReg(t)
	marker := `__VPSM_RESULT__{"ok":true,"blocks":[{"kind":"kv","v":"` + strings.Repeat("x", 20<<10) + `"}]}`
	f.Out = func(string, string, []byte) (sshx.ExecResult, error) {
		return sshx.ExecResult{Stdout: []byte(strings.Repeat("noise line\n", 20<<10) + marker + "\n")}, nil
	}
	m, err := opsCall(t, r, approveAll(new(int)), "ops.run_template", `{"template":"disk","servers":["web-1"]}`)
	if err != nil {
		t.Fatal(err)
	}
	out := m["results"].([]any)[0].(map[string]any)["output"].(string)
	if !strings.Contains(out, marker) {
		t.Errorf("marker line cut (output %d bytes)", len(out))
	}
	if len(out) > opsTplLimit+len(marker)+200 {
		t.Errorf("output not clipped: %d", len(out))
	}
}

func TestClipOutputCommand(t *testing.T) {
	m := clipOutput(strings.Repeat("a", 30<<10), opsOutputLimit)
	if len(m) > opsOutputLimit+100 || len(m) < opsOutputLimit {
		t.Errorf("len %d", len(m))
	}
	if clipOutput("short", opsOutputLimit) != "short" {
		t.Error("short changed")
	}
}

func TestOpsTestKinds(t *testing.T) {
	f := useOpsFake(t)
	r, _ := opsTestReg(t)
	a, _ := r.Get("ops.test")
	for kind, want := range map[string]risk.Level{"latency": risk.Low, "route": risk.Low, "speed": risk.Medium, "bench": risk.Medium} {
		if got := a.Level(Args{"kind": kind}); got != want {
			t.Errorf("%s = %v want %v", kind, got, want)
		}
	}
	var asked int
	c := approveAll(&asked)
	m, err := opsCall(t, r, c, "ops.test", `{"kind":"latency","servers":["web-1","db-1"]}`)
	if err != nil || asked != 0 {
		t.Fatalf("latency err=%v asked=%d", err, asked)
	}
	if m["web-1"].(map[string]any)["kind"] != "latency" || m["db-1"].(map[string]any)["error"] != "boom" {
		t.Errorf("%v", m)
	}
	if _, err := opsCall(t, r, c, "ops.test", `{"kind":"bench","servers":["web-1"]}`); err != nil || asked != 1 {
		t.Errorf("bench err=%v asked=%d", err, asked)
	}
	if _, err := opsCall(t, r, Caller{Source: "t"}, "ops.test", `{"kind":"speed","servers":["web-1"]}`); Code(err) != "denied" {
		t.Errorf("speed without approver: %v", err)
	}
	if len(f.Calls) != 3 {
		t.Errorf("calls %v", f.Calls)
	}
}

func TestOpsStatus(t *testing.T) {
	r, _ := opsTestReg(t)
	m, err := opsCall(t, r, Caller{Source: "t"}, "ops.status", `{}`)
	if err != nil || len(m) != 2 || m["web-1"] == nil || m["db-1"] == nil {
		t.Fatalf("all: %v %v", m, err)
	}
	m, err = opsCall(t, r, Caller{Source: "t"}, "ops.status", `{"servers":["db-1"]}`)
	if err != nil || len(m) != 1 {
		t.Errorf("one: %v %v", m, err)
	}
	if _, err = opsCall(t, r, Caller{Source: "t"}, "ops.status", `{"servers":["zzz"]}`); Code(err) != "bad_args" {
		t.Errorf("unknown: %v", err)
	}
}

func TestOpsTestHistory(t *testing.T) {
	env, _, _ := testEnv(t)
	r := Default(env)
	ctx := context.Background()
	c := Caller{Source: "t"}
	m, err := r.Call(ctx, c, "ops.test_history", json.RawMessage(`{"server":"web-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(m.Data); string(b) != "[]" {
		t.Errorf("empty history: %s", b)
	}
	for _, id := range []int{1, 2} {
		if _, err := env.Core.Store.AddTestResult(ctx, "web-1", "latency", int64(1000+id), []byte(fmt.Sprintf(`{"sent":20,"lost":0,"min":1,"avg":%d,"max":9,"jitter":1}`, 10*id))); err != nil {
			t.Fatal(err)
		}
	}
	got, err := opsCall(t, r, c, "ops.test_history", `{"server":"web-1","what":"compare","kind":"latency"}`)
	if err != nil || got["comparable"] != true {
		t.Errorf("compare: %v %v", got, err)
	}
	if _, err := opsCall(t, r, c, "ops.test_history", `{"server":"web-1","what":"compare"}`); Code(err) != "bad_args" {
		t.Errorf("compare without kind: %v", err)
	}
	res, err := r.Call(ctx, c, "ops.test_history", json.RawMessage(`{"server":"web-1","kind":"latency","limit":1}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if !strings.Contains(string(b), `"avg":20`) || strings.Contains(string(b), `"avg":10`) {
		t.Errorf("history: %s", b)
	}
	if _, err := opsCall(t, r, c, "ops.test_history", `{"server":"web-1","what":"report"}`); err != nil {
		t.Errorf("report: %v", err)
	}
	if _, err := opsCall(t, r, c, "ops.test_history", `{"server":"nope"}`); Code(err) != "bad_args" {
		t.Errorf("unknown: %v", err)
	}
}

func TestOpsDescribeIsReadable(t *testing.T) {
	r, _ := opsTestReg(t)
	a, _ := r.Get("ops.run_command")
	d := a.Describe(Args{"servers": []any{"web-1"}, "command": "systemctl restart nginx", "reason": "config changed"})
	for _, s := range []string{"web-1", "systemctl restart nginx", "config changed"} {
		if !strings.Contains(d, s) {
			t.Errorf("%q not in %q", s, d)
		}
	}
}

func TestOpsUserTemplateRisk(t *testing.T) {
	f := useOpsFake(t)
	env, _, _ := testEnv(t)
	r := Default(env)
	a, _ := r.Get("ops.run_template")
	ctx := context.Background()
	for id, rk := range map[string]string{"my-read": "low", "my-change": "medium"} {
		script := "uptime"
		if rk == "medium" {
			script = "systemctl restart nginx"
		}
		if err := templates.Save(ctx, env.Core.Store, templates.Template{ID: id, Name: id, Risk: rk, Scripts: map[string]string{"linux": script}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := a.LevelIn(env, Args{"template": "my-read"}); got != risk.Low {
		t.Errorf("my-read = %v", got)
	}
	if got := a.LevelIn(env, Args{"template": "my-change"}); got != risk.Medium {
		t.Errorf("my-change = %v", got)
	}
	if got := a.LevelIn(env, Args{"template": "nope"}); got != risk.High {
		t.Errorf("unknown = %v", got)
	}
	if got := a.LevelIn(nil, Args{"template": "disk"}); got != risk.Low {
		t.Errorf("nil env builtin = %v", got)
	}
	var asked int
	if _, err := opsCall(t, r, approveAll(&asked), "ops.run_template", `{"template":"my-read","servers":["web-1"]}`); err != nil || asked != 0 || len(f.Calls) != 1 {
		t.Errorf("my-read: err=%v asked=%d calls=%v", err, asked, f.Calls)
	}
	if _, err := opsCall(t, r, approveAll(&asked), "ops.run_template", `{"template":"my-change","servers":["web-1"]}`); err != nil || asked != 1 {
		t.Errorf("my-change: err=%v asked=%d", err, asked)
	}
}

// Found with the real xray install: the assistant's ops.run_template ignored a cancelled call (the commands kept
// running on the server) and the template's own `timeout`.
func TestOpsRunTemplateCancelAndTemplateTimeout(t *testing.T) {
	f := useOpsFake(t)
	reg, _ := opsTestReg(t)
	var gotLeft []time.Duration
	var mu sync.Mutex
	f.Out = nil
	old := opsRunner.Exec
	opsRunner.Exec = func(ctx context.Context, e *Env, id, command string, stdin []byte) (sshx.ExecResult, error) {
		if dl, ok := ctx.Deadline(); ok {
			mu.Lock()
			gotLeft = append(gotLeft, time.Until(dl))
			mu.Unlock()
		}
		if strings.Contains(command, "hang") || strings.Contains(string(stdin), "sleep 999") {
			<-ctx.Done()
			return sshx.ExecResult{ExitCode: -1}, ctx.Err()
		}
		return old(ctx, e, id, command, stdin)
	}
	// 1. the template's timeout (xray declares 1200 s) is the deadline of its job
	if _, err := reg.Call(context.Background(), approveNone(), "ops.run_template", mustJSON(map[string]any{"template": "xray", "servers": []string{"web-1"}})); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(gotLeft) == 0 || gotLeft[0] < 1100*time.Second || gotLeft[0] > 1201*time.Second {
		t.Errorf("deadline of the xray job: %v, want about 1200s", gotLeft)
	}
	mu.Unlock()
	// 2. a cancelled call stops its jobs and returns at once
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := reg.Call(ctx, approveNone(), "ops.run_command", mustJSON(map[string]any{"command": "sleep 999 # hang", "servers": []string{"web-1"}}))
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled ops.run_command kept running")
	}
}
