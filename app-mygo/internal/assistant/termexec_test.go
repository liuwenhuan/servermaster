package assistant

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

// tpane is a terminal that answers a wrapped line like a shell would.
type tpane struct {
	mu     sync.Mutex
	m      *termexec.Manager
	typed  []string
	answer func(cmd string) (string, int)
}

var tnonce = regexp.MustCompile(`BEG_([0-9a-f]{16})`)

func (p *tpane) Write(b []byte) error {
	p.mu.Lock()
	p.typed = append(p.typed, string(b))
	m := p.m
	p.mu.Unlock()
	go m.FeedInput(b)
	s := string(b)
	if x := tnonce.FindStringSubmatch(s); x != nil {
		cmd := s[strings.Index(s, "{ ")+2 : strings.Index(s, "; }")]
		out, code := p.answer(cmd)
		n := x[1]
		go m.FeedOutput([]byte(strings.TrimSuffix(s, "\r") + "\r\n__VPSM_BEG_" + n + "\r\n" + strings.ReplaceAll(out, "\n", "\r\n") + "\r\n__VPSM_END_" + n + "_" + map[int]string{0: "0", 1: "1"}[code] + "__\r\n$ "))
	}
	return nil
}
func (p *tpane) Screen(n int) (string, error) { return "deploy@fra-db-01:~$ ", nil }
func (p *tpane) count() int                   { p.mu.Lock(); defer p.mu.Unlock(); return len(p.typed) }

type oneTerm struct{ m *termexec.Manager }

func (o oneTerm) Terminals() []actions.TerminalInfo {
	return []actions.TerminalInfo{{ID: "t1", Server: "fra-db-01", ServerID: "fra-db", OS: "linux"}}
}
func (o oneTerm) Terminal(id string) (*termexec.Manager, actions.TerminalInfo, bool) {
	return o.m, o.Terminals()[0], id == "t1"
}

// the assistant of a terminal tab runs commands in its terminal: read-only ones at once, others after the user said yes,
// what comes back is redacted, and a secret placeholder never reaches the terminal.
func TestAssistantRunsCommandsInTheTerminal(t *testing.T) {
	p := &tpane{answer: func(cmd string) (string, int) {
		if strings.Contains(cmd, "ip addr") {
			return "inet 203.0.113.41/24 brd", 0
		}
		return "", 0
	}}
	m := termexec.NewManager(p, termexec.Options{})
	p.m = m
	reg := actions.Default(&actions.Env{Terminals: oneTerm{m}})
	var cards []actions.TermRunEvent
	var cmu sync.Mutex
	fx := loadFixture(t)
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "terminal", `{"op":"run","command":"ip addr show"}`)}},
		{calls: []llm.ToolCall{toolCall("2", "terminal", `{"op":"run","command":"systemctl restart nginx","reason":"pick up the new config"}`)}},
		{calls: []llm.ToolCall{toolCall("3", "terminal", `{"op":"run","command":"mysql -p‹SECRET_1›"}`)}},
		{calls: []llm.ToolCall{toolCall("4", "terminal", `{"op":"run","command":"echo a\necho b"}`)}},
		{text: "done"},
	}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeServer, IDs: []string{"fra-db"}}, Model: &fakeModel{t: t, steps: steps},
		Executor: newFakeExec(fx, &scenario{}), Actions: reg, Terminal: nopTerm{}, TerminalID: "t1",
		TermRun: func(e actions.TermRunEvent) { cmu.Lock(); cards = append(cards, e); cmu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	// the tools: only `terminal` of the registry, bound to this tab; and the prompt says how to use it
	names := map[string]bool{}
	for _, tl := range s.tools {
		names[tl.Function.Name] = true
	}
	if !names["terminal"] || names["server"] || names["list_actions"] {
		t.Fatalf("tools: %v", names)
	}
	if !strings.Contains(s.system, "terminal_busy") || !strings.Contains(s.system, "op: run") {
		t.Fatal("the system prompt does not explain the terminal tool")
	}

	l := drive(t, s, "check the address and restart nginx", true, "")
	if l.confirm != 1 {
		t.Fatalf("confirmations: %d, want 1 (only the restart)", l.confirm)
	}
	var confirm Event
	for _, e := range l.events {
		if e.Kind == EvConfirm {
			confirm = e
		}
	}
	if !strings.Contains(confirm.Command, "将在你的终端里执行：systemctl restart nginx") || confirm.Risk.String() != "medium" {
		t.Fatalf("confirmation: %+v", confirm)
	}
	errs := toolErrors(l)
	if len(errs) != 2 || errs[0] != "terminal:secret_placeholder" || errs[1] != "terminal:bad_args" {
		t.Fatalf("tool errors: %v", errs)
	}
	if p.count() != 2 {
		t.Fatalf("%d lines typed, want 2 (the two good ones): %q", p.count(), p.typed)
	}
	for _, line := range p.typed {
		if strings.Contains(line, "SECRET") || strings.Contains(line, "mysql") {
			t.Fatalf("the secret command reached the terminal: %q", line)
		}
	}
	// the real address in the output never reached the model
	for _, sm := range s.Sent() {
		if strings.Contains(sm.Content, "203.0.113.41") {
			t.Fatalf("the model saw the address: %q", sm.Content)
		}
	}
	var sawOut bool
	for _, sm := range s.Sent() {
		if sm.Role == "tool" && strings.Contains(sm.Content, "inet ") && strings.Contains(sm.Content, "‹") {
			sawOut = true
		}
	}
	if !sawOut {
		t.Error("the model did not get the output (redacted)")
	}
	cmu.Lock()
	defer cmu.Unlock()
	states := map[string]bool{}
	for _, c := range cards {
		states[c.State] = true
		if c.Terminal != "t1" {
			t.Errorf("card of terminal %q", c.Terminal)
		}
	}
	if !states["running"] || !states["done"] {
		t.Errorf("card states: %v", states)
	}
}

// denying the approval types nothing.
func TestAssistantTerminalDenied(t *testing.T) {
	p := &tpane{answer: func(string) (string, int) { return "", 0 }}
	m := termexec.NewManager(p, termexec.Options{Timing: termexec.Timing{StartTimeout: time.Second, InterruptGrace: time.Second, Quiet: time.Second}})
	p.m = m
	reg := actions.Default(&actions.Env{Terminals: oneTerm{m}})
	fx := loadFixture(t)
	steps := []modelStep{{calls: []llm.ToolCall{toolCall("1", "terminal", `{"op":"run","command":"rm -rf /srv/old"}`)}}, {text: "ok"}}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeServer, IDs: []string{"fra-db"}}, Model: &fakeModel{t: t, steps: steps},
		Executor: newFakeExec(fx, &scenario{}), Actions: reg, Terminal: nopTerm{}, TerminalID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	l := drive(t, s, "clean up", false, "")
	var high bool
	for _, e := range l.events {
		if e.Kind == EvConfirm && e.Double {
			high = true
		}
	}
	if !high || p.count() != 0 || len(toolErrors(l)) != 1 || toolErrors(l)[0] != "terminal:denied" {
		t.Fatalf("high=%v typed=%d errors=%v", high, p.count(), toolErrors(l))
	}
}

// a session without a terminal (or of all servers without one open) gets a clear error, not a crash.
func TestTerminalDomainWithoutTerminals(t *testing.T) {
	reg := actions.Default(&actions.Env{})
	fx := loadFixture(t)
	steps := []modelStep{{calls: []llm.ToolCall{toolCall("1", "terminal", `{"op":"run","command":"uptime"}`)}}, {text: "ok"}}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t, steps: steps}, Executor: newFakeExec(fx, &scenario{}), Actions: reg})
	if err != nil {
		t.Fatal(err)
	}
	l := drive(t, s, "run uptime in my terminal", true, "")
	// a read-only command is not asked about, and the answer is the no_terminal error (exec_failed code for the engine)
	if l.confirm != 0 || len(toolErrors(l)) != 1 {
		t.Fatalf("confirm=%d errors=%v", l.confirm, toolErrors(l))
	}
	var body string
	for _, m := range s.Sent() {
		if m.Role == "tool" {
			body = m.Content
		}
	}
	if !strings.Contains(body, "no terminal is open") && !strings.Contains(body, "no terminal window") {
		t.Fatalf("the model was not told why: %q", body)
	}
}

type nopTerm struct{}

func (nopTerm) Type(string) error        { return nil }
func (nopTerm) Read(int) (string, error) { return "", nil }
