package actions

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

// tpane is a fake terminal: a typed wrapped line is answered like a shell would, by a function the test sets.
type tpane struct {
	mu     sync.Mutex
	m      *termexec.Manager
	screen string
	typed  []string
	answer func(cmd string) (out string, code int, ok bool) // ok false: the shell never answers
}

var tnonce = regexp.MustCompile(`BEG_([0-9a-f]{16})`)

func (p *tpane) Write(b []byte) error {
	p.mu.Lock()
	p.typed = append(p.typed, string(b))
	m, ans := p.m, p.answer
	p.mu.Unlock()
	go m.FeedInput(b)
	s := string(b)
	if x := tnonce.FindStringSubmatch(s); x != nil && ans != nil {
		cmd := s[strings.Index(s, "{ ")+2 : strings.Index(s, "; }")]
		out, code, ok := ans(cmd)
		if !ok {
			return nil
		}
		go func() {
			n := x[1]
			m.FeedOutput([]byte(strings.TrimSuffix(s, "\r") + "\r\n__VPSM_BEG_" + n + "\r\n" + strings.ReplaceAll(out, "\n", "\r\n") + "\r\n__VPSM_END_" + n + "_" + itoa(code) + "__\r\n$ "))
		}()
	}
	return nil
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func (p *tpane) Screen(n int) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return termexec.LastLines(p.screen, n), nil
}

type tsvc struct {
	terms map[string]*termexec.Manager
	infos []TerminalInfo
}

func (s *tsvc) Terminals() []TerminalInfo { return s.infos }
func (s *tsvc) Terminal(id string) (*termexec.Manager, TerminalInfo, bool) {
	for _, i := range s.infos {
		if i.ID == id {
			return s.terms[id], i, true
		}
	}
	return nil, TerminalInfo{}, false
}

func termSetup(t *testing.T, ids ...string) (*Registry, *tsvc, map[string]*tpane) {
	t.Helper()
	env, _, _ := testEnv(t)
	svc := &tsvc{terms: map[string]*termexec.Manager{}}
	panes := map[string]*tpane{}
	for _, id := range ids {
		p := &tpane{screen: "root@web-1:~$ "}
		m := termexec.NewManager(p, termexec.Options{Timing: termexec.Timing{StartTimeout: 150 * time.Millisecond, InterruptGrace: 100 * time.Millisecond, Quiet: 50 * time.Millisecond}})
		p.m = m
		svc.terms[id] = m
		alias := map[string]string{"t1": "web-1", "t2": "db-1", "t3": "web-1"}[id]
		svc.infos = append(svc.infos, TerminalInfo{ID: id, Server: alias, ServerID: alias, OS: "linux"})
		panes[id] = p
	}
	env.Terminals = svc
	return Default(env), svc, panes
}

func tcall(t *testing.T, reg *Registry, c Caller, name, args string) (map[string]any, error) {
	t.Helper()
	res, err := reg.Call(context.Background(), c, name, json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res.Data)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func TestTerminalRunReadOnlyNeedsNoApproval(t *testing.T) {
	reg, _, panes := termSetup(t, "t1")
	panes["t1"].answer = func(cmd string) (string, int, bool) { return "up 3 days", 0, true }
	asked := 0
	c := approveAll(&asked)
	d, err := tcall(t, reg, c, "terminal.run", `{"command":"uptime"}`)
	if err != nil {
		t.Fatal(err)
	}
	if d["status"] != "done" || d["exit_code"] != float64(0) || d["output"] != "up 3 days" || asked != 0 {
		t.Fatalf("%v asked=%d", d, asked)
	}
}

func TestTerminalRunRiskAndApprovalText(t *testing.T) {
	reg, _, panes := termSetup(t, "t1")
	panes["t1"].answer = func(cmd string) (string, int, bool) { return "", 0, true }
	var got []Request
	c := Caller{Source: "test", Approve: func(_ context.Context, r Request) error { got = append(got, r); return nil }}
	for _, tc := range []struct {
		args string
		want risk.Level
	}{
		{`{"command":"systemctl restart nginx"}`, risk.Medium},
		{`{"command":"rm -rf /var/lib/app"}`, risk.High},
		{`{"command":"uptime","force":true}`, risk.Medium},
	} {
		got = nil
		if _, err := tcall(t, reg, c, "terminal.run", tc.args); err != nil {
			t.Fatalf("%s: %v", tc.args, err)
		}
		if len(got) != 1 || got[0].Level != tc.want {
			t.Fatalf("%s: %+v", tc.args, got)
		}
		if !strings.Contains(got[0].Describe, "将在你的终端里执行") {
			t.Errorf("approval text: %q", got[0].Describe)
		}
	}
	if !strings.Contains(got[0].Describe, "不在命令提示符处") {
		t.Errorf("force is not warned about: %q", got[0].Describe)
	}
	// denied: nothing typed
	panes["t1"].typed = nil
	_, err := reg.Call(context.Background(), Caller{Source: "test", Approve: func(context.Context, Request) error { return ErrDenied }}, "terminal.run", json.RawMessage(`{"command":"reboot"}`))
	if err == nil || Code(err) != "denied" || len(panes["t1"].typed) != 0 {
		t.Fatalf("%v %v", err, panes["t1"].typed)
	}
}

func TestTerminalRunTimeoutThenWaitThenInterrupt(t *testing.T) {
	reg, svc, panes := termSetup(t, "t1")
	var fire func()
	panes["t1"].answer = func(cmd string) (string, int, bool) { return "", 0, false }
	c := approveAll(new(int))
	var events []TermRunEvent
	var mu sync.Mutex
	ctx := WithTermRun(context.Background(), func(e TermRunEvent) { mu.Lock(); events = append(events, e); mu.Unlock() })
	res, err := reg.Call(ctx, c, "terminal.run", json.RawMessage(`{"command":"make -j4","timeout":1}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	var d map[string]any
	_ = json.Unmarshal(b, &d)
	// the fake shell never printed the begin marker: nothing has started
	if d["status"] != "not_started" && d["status"] != "running" {
		t.Fatalf("%v", d)
	}
	_ = fire
	// begin now, with some output
	m := svc.terms["t1"]
	run := m.Last()
	n := tnonce.FindStringSubmatch(panes["t1"].typed[0])[1]
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\nbuilding 1\r\n"))
	ccall := func(name, args string) (map[string]any, error) {
		res, err := reg.Call(ctx, c, name, json.RawMessage(args))
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(res.Data)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m, nil
	}
	d, err = ccall("terminal.wait", `{"timeout":1}`)
	if err != nil || d["status"] != "running" || d["output"] != "building 1\n" || d["note"] == nil {
		t.Fatalf("%v %v", d, err)
	}
	// the next command is refused while this one runs
	if _, err := tcall(t, reg, c, "terminal.run", `{"command":"ls"}`); err == nil || Code(err) != "terminal_busy" {
		t.Fatalf("%v", err)
	}
	// read shows the screen without disturbing the run
	if _, err := tcall(t, reg, c, "terminal.read", `{"lines":5}`); err != nil {
		t.Fatal(err)
	}
	// the user's Ctrl+C: interrupt returns how it ended
	go func() {
		time.Sleep(80 * time.Millisecond)
		m.FeedOutput([]byte("^C\r\n"))
	}()
	d, err = ccall("terminal.interrupt", `{}`)
	if err != nil || (d["status"] != "interrupted") {
		t.Fatalf("%v %v", d, err)
	}
	if panes["t1"].typed[len(panes["t1"].typed)-1] != "\x03" {
		t.Fatalf("typed %q", panes["t1"].typed)
	}
	if m.Active() != nil {
		t.Fatal("still active")
	}
	_ = run
	// the card was told about every stage
	mu.Lock()
	defer mu.Unlock()
	states := map[string]bool{}
	for _, e := range events {
		states[e.State] = true
		if e.RunID != "r1" || e.Command != "make -j4" || e.Server != "web-1" {
			t.Errorf("event %+v", e)
		}
	}
	if !states["running"] || !(states["timeout"] || states["not_started"]) || !states["interrupted"] {
		t.Fatalf("states %v", states)
	}
}

func TestTerminalBusyAndNoTerminal(t *testing.T) {
	reg, svc, panes := termSetup(t, "t1")
	panes["t1"].answer = func(string) (string, int, bool) { return "", 0, true }
	c := approveAll(new(int))
	// the user is typing
	svc.terms["t1"].FeedInput([]byte("git sta"))
	_, err := tcall(t, reg, c, "terminal.run", `{"command":"ls"}`)
	if err == nil || Code(err) != "terminal_busy" || !strings.Contains(err.Error(), "user_input") || len(panes["t1"].typed) != 0 {
		t.Fatalf("%v %v", err, panes["t1"].typed)
	}
	// no terminal service, or an unknown one
	env, _, _ := testEnv(t)
	noReg := Default(env)
	if _, err := tcall(t, noReg, c, "terminal.run", `{"command":"ls"}`); err == nil || Code(err) != "no_terminal" {
		t.Fatalf("%v", err)
	}
	if _, err := tcall(t, reg, c, "terminal.run", `{"command":"ls","terminal":"nope"}`); err == nil || Code(err) != "no_terminal" {
		t.Fatalf("%v", err)
	}
	if d, err := tcall(t, noReg, c, "terminal.list", `{}`); err != nil || d["terminals"] == nil {
		t.Fatalf("%v %v", d, err)
	}
	// a command that cannot be sent as one line is refused before any approval
	asked := 0
	ca := approveAll(&asked)
	svc.terms["t1"].FeedInput([]byte("\r"))
	if _, err := tcall(t, reg, ca, "terminal.run", `{"command":"echo a\necho b"}`); err == nil || Code(err) != "bad_args" || asked != 0 {
		t.Fatalf("%v asked=%d", err, asked)
	}
}

func TestTerminalWhichOne(t *testing.T) {
	reg, _, panes := termSetup(t, "t1", "t2", "t3")
	for _, p := range panes {
		p.answer = func(string) (string, int, bool) { return "ok", 0, true }
	}
	c := approveAll(new(int))
	// several terminals: the caller must say which
	if _, err := tcall(t, reg, c, "terminal.run", `{"command":"uptime"}`); err == nil || Code(err) != "bad_args" {
		t.Fatalf("%v", err)
	}
	// by alias: two terminals of web-1 are still ambiguous, db-1 has one
	if _, err := tcall(t, reg, c, "terminal.run", `{"command":"uptime","server":"web-1"}`); err == nil || Code(err) != "bad_args" {
		t.Fatalf("%v", err)
	}
	if d, err := tcall(t, reg, c, "terminal.run", `{"command":"uptime","server":"db-1"}`); err != nil || d["status"] != "done" {
		t.Fatalf("%v %v", d, err)
	}
	if len(panes["t2"].typed) != 1 || len(panes["t1"].typed) != 0 {
		t.Fatal("typed in the wrong terminal")
	}
	// the assistant of a terminal tab works in its own terminal only
	ctx := WithTerminal(context.Background(), "t1")
	if _, err := reg.Call(ctx, c, "terminal.run", json.RawMessage(`{"command":"uptime","terminal":"t2"}`)); err == nil || Code(err) != "bad_args" {
		t.Fatalf("%v", err)
	}
	res, err := reg.Call(ctx, c, "terminal.run", json.RawMessage(`{"command":"uptime"}`))
	if err != nil || res.Data.(map[string]any)["status"] != "done" || len(panes["t1"].typed) != 1 {
		t.Fatalf("%v %v", res, err)
	}
	// list shows only the bound terminal to it
	res, _ = reg.Call(ctx, c, "terminal.list", nil)
	if rows := res.Data.(map[string]any)["terminals"].([]map[string]any); len(rows) != 1 || rows[0]["id"] != "t1" {
		t.Fatalf("%v", rows)
	}
}

func TestTerminalExternalCallers(t *testing.T) {
	reg, _, panes := termSetup(t, "t1")
	panes["t1"].answer = func(string) (string, int, bool) { return "x", 0, true }
	var lvl risk.Level = -1
	c := Caller{Source: "mcp", Token: "tk",
		Allow: func(r Request) error {
			if s := r.Args.Str("server"); s != "" && s != "db-1" { // a token limited to db-1
				return errors.New("token may not touch server " + s)
			}
			return nil
		},
		Approve: func(_ context.Context, r Request) error { lvl = r.Level; return nil }}
	// the terminal belongs to web-1: the token's limit applies although the call named only the terminal
	if _, err := reg.Call(context.Background(), c, "terminal.run", json.RawMessage(`{"command":"uptime","terminal":"t1"}`)); err == nil || Code(err) != "not_allowed" {
		t.Fatalf("%v", err)
	}
	if len(panes["t1"].typed) != 0 {
		t.Fatal("typed although not allowed")
	}
	// an allowed external call is at least Medium even for a read-only command
	c.Allow = nil
	if _, err := reg.Call(context.Background(), c, "terminal.run", json.RawMessage(`{"command":"uptime"}`)); err != nil || lvl != risk.Medium {
		t.Fatalf("%v level=%v", err, lvl)
	}
}

func TestTerminalActionsDocumented(t *testing.T) {
	reg, _, _ := termSetup(t, "t1")
	for _, op := range []string{"list", "run", "wait", "interrupt", "read"} {
		a, ok := reg.Get("terminal." + op)
		if !ok {
			t.Fatalf("terminal.%s is not registered", op)
		}
		if a.Summary == "" || a.Describe == nil {
			t.Errorf("terminal.%s: no summary or description", op)
		}
	}
	run, _ := reg.Get("terminal.run")
	var timeout Param
	for _, p := range run.Params {
		if p.Name == "timeout" {
			timeout = p
		}
	}
	if timeout.Type != Int || timeout.Default != termDefaultTimeout || !strings.Contains(timeout.Desc, "1800") {
		t.Errorf("timeout param: %+v", timeout)
	}
	if got := waitSeconds(Args{"timeout": float64(99999)}); got != termMaxTimeout*time.Second {
		t.Errorf("the timeout is not capped: %v", got)
	}
	if got := waitSeconds(Args{}); got != termDefaultTimeout*time.Second {
		t.Errorf("default: %v", got)
	}
	found := false
	for _, d := range reg.DomainTools() {
		if d.Name == "terminal" {
			found = true
		}
	}
	if !found {
		t.Fatal("no terminal tool for the assistant")
	}
}
