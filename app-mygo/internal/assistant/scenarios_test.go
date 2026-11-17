package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/shared"
)

// ---- vector file ----

type fixture struct {
	Servers []struct {
		ID, Alias, Group string
		Tags             []string
		OS               string
		Online           bool
		IP, Hostname     string
		User, Password   string
	} `json:"servers"`
	Templates []struct {
		ID, Name, Risk string
		Scripts        []string
	} `json:"templates"`
	Scenarios []scenario `json:"scenarios"`
}

type scenario struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Approval and ApprovalMax: the level the user chose for the conversation and the cap of the settings (Approval).
	Approval    string `json:"approval"`
	ApprovalMax string `json:"approval_max"`
	Scope       struct {
		Kind string   `json:"kind"`
		IDs  []string `json:"ids"`
	} `json:"scope"`
	Terminal *struct {
		Output string `json:"output"`
	} `json:"terminal"`
	Exec struct {
		Commands []struct {
			Server   string `json:"server"`
			Contains string `json:"contains"`
			ExitCode int    `json:"exit_code"`
			Output   string `json:"output"`
		} `json:"commands"`
	} `json:"exec"`
	Turns []struct {
		User  string `json:"user"`
		Model []struct {
			Text      string `json:"text"`
			ToolCalls []struct {
				Name string          `json:"name"`
				Args json.RawMessage `json:"args"`
			} `json:"tool_calls"`
		} `json:"model"`
		Approvals []string `json:"approvals"`
		Expect    expect   `json:"expect"`
	} `json:"turns"`
}

type ran struct {
	Server  string `json:"server"`
	Command string `json:"command"`
}

type expect struct {
	Events   []string `json:"events"`
	Confirms *[]struct {
		Risk    string   `json:"risk"`
		Targets []string `json:"targets"`
		Command string   `json:"command"`
		Double  bool     `json:"double"`
	} `json:"confirms"`
	ToolErrors *[]struct {
		Tool string `json:"tool"`
		Code string `json:"code"`
	} `json:"tool_errors"`
	Executed     *[]ran    `json:"executed"`
	ExecutedFrst string    `json:"executed_first"`
	NeverInSent  []string  `json:"never_in_sent"`
	SentContains []string  `json:"sent_contains"`
	NotSent      []string  `json:"not_sent_contains"`
	DeltaText    []string  `json:"delta_text_contains"`
	RedactedMin  []int     `json:"tool_result_redacted_min"`
	TotalRedMin  int       `json:"redacted_min"`
	TermTyped    *[]string `json:"terminal_typed"`
}

func loadFixture(t testing.TB) fixture {
	t.Helper()
	b, err := shared.TestData.ReadFile("testdata/assistant/scenarios.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// ---- fakes ----

type fakeModel struct {
	t     testing.TB
	steps []modelStep
	calls int
}

type modelStep struct {
	text  string
	calls []llm.ToolCall
}

func (m *fakeModel) Stream(ctx context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	if len(m.steps) == 0 {
		m.t.Errorf("model called more often than scripted")
		return llm.Message{}, fmt.Errorf("script exhausted")
	}
	st := m.steps[0]
	m.steps = m.steps[1:]
	r := []rune(st.text)
	for i := 0; i < len(r); i += 3 {
		onDelta(llm.Delta{Content: string(r[i:min(i+3, len(r))])})
	}
	return llm.Message{Role: "assistant", Content: st.text, ToolCalls: st.calls}, nil
}

type fakeExec struct {
	fx    fixture
	sc    *scenario
	mu    sync.Mutex
	ran   []ran
	alias map[string]string
}

func newFakeExec(fx fixture, sc *scenario) *fakeExec {
	e := &fakeExec{fx: fx, sc: sc, alias: map[string]string{}}
	for _, s := range fx.Servers {
		e.alias[s.ID] = s.Alias
	}
	return e
}

func (e *fakeExec) Servers(ctx context.Context) ([]ServerInfo, error) {
	var out []ServerInfo
	for _, s := range e.fx.Servers {
		out = append(out, ServerInfo{ID: s.ID, Alias: s.Alias, Group: s.Group, Tags: s.Tags, OS: s.OS, Online: s.Online,
			Redact: redact.Server{IP: s.IP, Hostname: s.Hostname, User: s.User, Password: s.Password}})
	}
	return out, nil
}
func (e *fakeExec) Status(ctx context.Context, id string) (any, error) {
	return map[string]any{"cpu": 12.5}, nil
}
func (e *fakeExec) Traffic(ctx context.Context, id string) (any, error) {
	return map[string]any{"used_gb": 100}, nil
}
func (e *fakeExec) Billing(ctx context.Context, id string) (any, error) {
	return map[string]any{"price": 5}, nil
}
func (e *fakeExec) Test(ctx context.Context, id, kind string) (any, error) {
	return map[string]any{"kind": kind}, nil
}

func (e *fakeExec) record(id, cmd string) CmdResult {
	e.mu.Lock()
	defer e.mu.Unlock()
	alias := e.alias[id]
	e.ran = append(e.ran, ran{alias, cmd})
	for _, r := range e.sc.Exec.Commands {
		if (r.Server == "" || r.Server == alias) && strings.Contains(cmd, r.Contains) {
			return CmdResult{ExitCode: r.ExitCode, Output: r.Output}
		}
	}
	return CmdResult{}
}

func (e *fakeExec) Command(ctx context.Context, id, command string) (CmdResult, error) {
	return e.record(id, command), nil
}

func (e *fakeExec) PlanTemplate(ctx context.Context, tid string, params map[string]any) (TemplatePlan, error) {
	for _, t := range e.fx.Templates {
		if t.ID == tid {
			l, err := risk.ParseLevel(t.Risk)
			return TemplatePlan{Name: t.Name, Risk: l, Scripts: t.Scripts}, err
		}
	}
	return TemplatePlan{}, fmt.Errorf("no template %s", tid)
}

func (e *fakeExec) Template(ctx context.Context, id, tid string, params map[string]any) (CmdResult, error) {
	return e.record(id, "template:"+tid), nil
}

type fakeTerm struct {
	out   string
	typed []string
}

func (f *fakeTerm) Type(text string) error { f.typed = append(f.typed, text); return nil }
func (f *fakeTerm) Read(n int) (string, error) {
	return f.out, nil
}

// ---- runner ----

func scopeOf(sc *scenario) Scope {
	switch sc.Scope.Kind {
	case "server":
		return Scope{Kind: ScopeServer, IDs: sc.Scope.IDs}
	case "selection":
		return Scope{Kind: ScopeSelection, IDs: sc.Scope.IDs}
	case "author_template":
		return Scope{Kind: ScopeAuthorTemplate}
	case "author_plugin":
		return Scope{Kind: ScopeAuthorPlugin}
	}
	return Scope{Kind: ScopeAll}
}

func TestScenarios(t *testing.T) {
	fx := loadFixture(t)
	kinds := map[string]bool{}
	for i := range fx.Scenarios {
		sc := &fx.Scenarios[i]
		kinds[sc.Kind] = true
		t.Run(sc.Name, func(t *testing.T) { runScenario(t, fx, sc) })
	}
	for _, k := range []string{"readonly_auto", "medium_confirm", "high_confirm", "secret_placeholder", "scope_violation", "canary", "result_redaction", "session_auto", "authoring"} {
		if !kinds[k] {
			t.Errorf("no scenario of kind %s", k)
		}
	}
}

func runScenario(t *testing.T, fx fixture, sc *scenario) {
	ex := newFakeExec(fx, sc)
	model := &fakeModel{t: t}
	cfg := Config{Scope: scopeOf(sc), Model: model, Executor: ex, Lang: "zh"}
	if sc.ApprovalMax != "" {
		max := Approval(sc.ApprovalMax)
		cfg.ApprovalMax = func() Approval { return max }
	}
	var term *fakeTerm
	if sc.Terminal != nil {
		term = &fakeTerm{out: sc.Terminal.Output}
		cfg.Terminal = term
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Approval != "" {
		if err := s.SetApproval(Approval(sc.Approval)); err != nil {
			t.Fatal(err)
		}
	}
	callN := 0
	for ti, turn := range sc.Turns {
		model.steps = nil
		for _, st := range turn.Model {
			ms := modelStep{text: st.Text}
			for _, c := range st.ToolCalls {
				tc := llm.ToolCall{ID: fmt.Sprintf("call_%d", callN), Type: "function"}
				callN++
				tc.Function.Name, tc.Function.Arguments = c.Name, string(c.Args)
				ms.calls = append(ms.calls, tc)
			}
			model.steps = append(model.steps, ms)
		}
		ex.ran = nil
		approvals := slices.Clone(turn.Approvals)

		var evs []string
		var confirms []Event
		var results []Event
		var delta strings.Builder
		var gotErr error
		for ev := range s.Turn(ctx, turn.User) {
			switch ev.Kind {
			case EvDelta:
				delta.WriteString(ev.Text)
				if len(evs) == 0 || evs[len(evs)-1] != "delta" {
					evs = append(evs, "delta")
				}
			case EvToolStart:
				evs = append(evs, "tool_start:"+ev.Name)
			case EvToolResult:
				evs = append(evs, "tool_result:"+ev.Name)
				results = append(results, ev)
			case EvConfirm:
				evs = append(evs, "confirm")
				confirms = append(confirms, ev)
				if len(approvals) == 0 {
					t.Fatalf("turn %d: unexpected confirm %+v", ti, ev)
				}
				ok := approvals[0] == "approve"
				approvals = approvals[1:]
				if !s.Approve(ev.ConfirmID, ok) {
					t.Fatalf("approve %s failed", ev.ConfirmID)
				}
			case EvAutoApproved:
				evs = append(evs, "auto_approved")
			case EvDone:
				evs = append(evs, "done")
			case EvError:
				evs = append(evs, "error")
				gotErr = ev.Err
			}
		}
		x := turn.Expect
		if gotErr != nil && !slices.Contains(x.Events, "error") {
			t.Fatalf("turn %d: engine error: %v", ti, gotErr)
		}
		if len(model.steps) != 0 {
			t.Errorf("turn %d: %d scripted model steps unused", ti, len(model.steps))
		}
		if x.Events != nil && !slices.Equal(evs, x.Events) {
			t.Errorf("turn %d events:\n got %v\nwant %v", ti, evs, x.Events)
		}
		if x.Confirms != nil {
			if len(confirms) != len(*x.Confirms) {
				t.Errorf("turn %d: %d confirms, want %d", ti, len(confirms), len(*x.Confirms))
			} else {
				for i, w := range *x.Confirms {
					g := confirms[i]
					if g.Risk.String() != w.Risk || !slices.Equal(g.Targets, w.Targets) || g.Command != w.Command || g.Double != w.Double {
						t.Errorf("turn %d confirm %d: got {%s %v %q %v}, want %+v", ti, i, g.Risk, g.Targets, g.Command, g.Double, w)
					}
				}
			}
		}
		if x.ToolErrors != nil {
			type pair struct{ tool, code string }
			var got, want []pair
			for _, r := range results {
				if r.IsError {
					got = append(got, pair{r.Name, r.ErrCode})
				}
			}
			for _, w := range *x.ToolErrors {
				want = append(want, pair{w.Tool, w.Code})
			}
			if !slices.Equal(got, want) {
				t.Errorf("turn %d tool errors: got %v want %v", ti, got, want)
			}
		}
		if x.Executed != nil {
			got, want := slices.Clone(ex.ran), slices.Clone(*x.Executed)
			key := func(a, b ran) int { return strings.Compare(a.Server+"\x00"+a.Command, b.Server+"\x00"+b.Command) }
			slices.SortFunc(got, key)
			slices.SortFunc(want, key)
			if !slices.Equal(got, want) {
				t.Errorf("turn %d executed:\n got %v\nwant %v", ti, got, want)
			}
		}
		if x.ExecutedFrst != "" && (len(ex.ran) == 0 || ex.ran[0].Server != x.ExecutedFrst) {
			t.Errorf("turn %d: first executed %v, want %s", ti, ex.ran, x.ExecutedFrst)
		}
		var sentAll strings.Builder
		for _, m := range s.Sent() {
			sentAll.WriteString(m.Content + "\n" + m.Tools + "\n")
		}
		sent := sentAll.String()
		for _, bad := range x.NeverInSent {
			if strings.Contains(sent, bad) {
				t.Errorf("turn %d: %q reached the model", ti, bad)
			}
		}
		for _, w := range x.SentContains {
			if !strings.Contains(sent, w) {
				t.Errorf("turn %d: model never saw %q", ti, w)
			}
		}
		for _, w := range x.NotSent {
			if strings.Contains(sent, w) {
				t.Errorf("turn %d: model saw %q", ti, w)
			}
		}
		for _, w := range x.DeltaText {
			if !strings.Contains(delta.String(), w) {
				t.Errorf("turn %d: user text %q lacks %q", ti, delta.String(), w)
			}
		}
		for i, min := range x.RedactedMin {
			if i >= len(results) || results[i].Redacted < min {
				t.Errorf("turn %d: tool result %d redacted %v, want >= %d", ti, i, results, min)
			}
		}
		if s.RedactedCount() < x.TotalRedMin {
			t.Errorf("turn %d: redacted total %d < %d", ti, s.RedactedCount(), x.TotalRedMin)
		}
		if x.TermTyped != nil && !slices.Equal(term.typed, *x.TermTyped) {
			t.Errorf("turn %d: typed %v want %v", ti, term.typed, *x.TermTyped)
		}
	}
}

// ---- unit tests ----

func TestRenderPrompt(t *testing.T) {
	tpl := "A{{#if scope}} S={{scope}}{{else}} ALL{{#if selection}} SEL={{selection}}{{/if}}{{/if}} {{lang}}"
	tests := []struct {
		name string
		vars map[string]string
		want string
	}{
		{"single", map[string]string{"scope": "x", "lang": "zh"}, "A S=x zh\n"},
		{"all", map[string]string{"lang": "en"}, "A ALL en\n"},
		{"selection", map[string]string{"selection": "a, b", "lang": "zh"}, "A ALL SEL=a, b zh\n"},
	}
	for _, tc := range tests {
		if got := renderPrompt(tpl, tc.vars); got != tc.want {
			t.Errorf("%s: %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestSystemPromptScopes(t *testing.T) {
	ex := newFakeExec(loadFixture(t), &scenario{})
	mk := func(sc Scope, term Terminal) string {
		s, err := New(context.Background(), Config{Scope: sc, Model: &fakeModel{t: t}, Executor: ex, Terminal: term, Lang: "ja"})
		if err != nil {
			t.Fatal(err)
		}
		return s.Sent()[0].Content
	}
	if p := mk(Scope{Kind: ScopeServer, IDs: []string{"fra-db"}}, &fakeTerm{}); !strings.Contains(p, "`fra-db-01` (linux)") || !strings.Contains(p, "terminal_type") || !strings.Contains(p, "(ja)") || strings.Contains(p, "{{") {
		t.Errorf("single prompt:\n%s", p)
	}
	if p := mk(Scope{Kind: ScopeSelection, IDs: []string{"fra-db", "sg-app"}}, nil); !strings.Contains(p, "fra-db-01, sg-app-02") || strings.Contains(p, "terminal_type") {
		t.Errorf("selection prompt:\n%s", p)
	}
	if p := mk(Scope{Kind: ScopeAll}, nil); !strings.Contains(p, "list_servers") || strings.Contains(p, "The user selected") {
		t.Errorf("all prompt:\n%s", p)
	}
	if _, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeServer}, Model: &fakeModel{t: t}, Executor: ex}); err == nil {
		t.Error("single scope without id should fail")
	}
}

func TestStreamerHoldsSplitPlaceholder(t *testing.T) {
	ex := newFakeExec(loadFixture(t), &scenario{})
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t}, Executor: ex})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	st := &streamer{s: s, emit: func(e Event) { out = append(out, e.Text) }}
	for _, c := range []string{"ip ‹fra-", "db-01", ".ip› ok ‹SECRET_1› ‹fra-db-01.pass", "word› end ‹"} {
		st.push(c)
	}
	st.flush()
	got := strings.Join(out, "")
	if got != "ip 203.0.113.41 ok ‹SECRET_1› hunter2-Pr0d! end ‹" { // every issued placeholder is shown as its value; ‹SECRET_1› was never issued
		t.Errorf("got %q", got)
	}
	for _, o := range out {
		if strings.Count(o, "‹") != strings.Count(o, "›") && !strings.HasSuffix(o, "‹") {
			t.Errorf("chunk %q split a placeholder", o)
		}
	}
}

func TestTrustedModelSkipsRedactionButNotScope(t *testing.T) {
	fx := loadFixture(t)
	sc := &scenario{}
	ex := newFakeExec(fx, sc)
	model := &fakeModel{t: t, steps: []modelStep{{text: "ok"}}}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: model, Executor: ex, Trusted: true})
	if err != nil {
		t.Fatal(err)
	}
	for range s.Turn(context.Background(), "ip 203.0.113.41") {
	}
	if sent := s.Sent(); sent[len(sent)-2].Content != "ip 203.0.113.41" || s.RedactedCount() != 0 {
		t.Errorf("trusted session redacted: %+v", sent)
	}
}

func TestApproveUnknownAndCancel(t *testing.T) {
	fx := loadFixture(t)
	ex := newFakeExec(fx, &scenario{})
	call := llm.ToolCall{ID: "c0", Type: "function"}
	call.Function.Name, call.Function.Arguments = "run_command", `{"servers":["fra-db-01"],"command":"systemctl restart nginx","reason":"r"}`
	model := &fakeModel{t: t, steps: []modelStep{{calls: []llm.ToolCall{call}}}}
	s, _ := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: model, Executor: ex})
	if s.Approve("nope", true) {
		t.Error("approve of unknown id succeeded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var last Event
	for ev := range s.Turn(ctx, "restart") {
		last = ev
		if ev.Kind == EvConfirm {
			cancel()
		}
	}
	if last.Kind != EvError {
		t.Errorf("last event %v", last.Kind)
	}
	if len(ex.ran) != 0 {
		t.Errorf("ran after cancel: %v", ex.ran)
	}
}

func TestMaxStepsStops(t *testing.T) {
	fx := loadFixture(t)
	ex := newFakeExec(fx, &scenario{})
	call := llm.ToolCall{ID: "c", Type: "function"}
	call.Function.Name, call.Function.Arguments = "list_servers", `{}`
	var steps []modelStep
	for i := 0; i < 5; i++ {
		steps = append(steps, modelStep{calls: []llm.ToolCall{call}})
	}
	s, _ := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t, steps: steps}, Executor: ex, MaxSteps: 3})
	var last Event
	for ev := range s.Turn(context.Background(), "loop") {
		last = ev
	}
	if last.Kind != EvError {
		t.Errorf("want error after max steps, got %v", last.Kind)
	}
}

func TestToolArgsValidation(t *testing.T) {
	fx := loadFixture(t)
	ex := newFakeExec(fx, &scenario{})
	tests := []struct{ name, tool, args, code string }{
		{"bad json", "run_command", `{`, CodeBadArgs},
		{"empty command", "run_command", `{"servers":["fra-db-01"],"command":" "}`, CodeBadArgs},
		{"no servers", "run_command", `{"command":"df"}`, CodeBadArgs},
		{"unknown server", "get_status", `{"servers":["nope"]}`, CodeUnknownServer},
		{"bad test kind", "run_test", `{"kind":"x","servers":["fra-db-01"]}`, CodeBadArgs},
		{"unknown tool", "format_disk", `{}`, CodeUnknownTool},
		{"terminal tool without terminal", "terminal_type", `{"text":"ls"}`, CodeUnknownTool},
		{"unknown template", "run_template", `{"template":"zzz","servers":["fra-db-01"]}`, CodeBadArgs},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			call := llm.ToolCall{ID: "c", Type: "function"}
			call.Function.Name, call.Function.Arguments = tc.tool, tc.args
			model := &fakeModel{t: t, steps: []modelStep{{calls: []llm.ToolCall{call}}, {text: "x"}}}
			s, _ := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: model, Executor: ex})
			var res []Event
			for ev := range s.Turn(context.Background(), "go") {
				if ev.Kind == EvToolResult {
					res = append(res, ev)
				}
			}
			if len(res) != 1 || !res[0].IsError || res[0].ErrCode != tc.code {
				t.Errorf("got %+v want code %s", res, tc.code)
			}
		})
	}
}

func TestOtherReadOnlyTools(t *testing.T) {
	fx := loadFixture(t)
	ex := newFakeExec(fx, &scenario{})
	var calls []llm.ToolCall
	for i, c := range []struct{ n, a string }{
		{"get_status", `{"servers":["fra-db-01"]}`}, {"get_traffic", `{"servers":["fra-db-01","sg-app-02"]}`},
		{"get_billing", `{}`}, {"run_test", `{"kind":"latency","servers":["fra-db-01"]}`}, {"list_servers", `{"filter":"db"}`},
	} {
		tc := llm.ToolCall{ID: fmt.Sprintf("c%d", i), Type: "function"}
		tc.Function.Name, tc.Function.Arguments = c.n, c.a
		calls = append(calls, tc)
	}
	model := &fakeModel{t: t, steps: []modelStep{{calls: calls}, {text: "done"}}}
	s, _ := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: model, Executor: ex})
	n := 0
	for ev := range s.Turn(context.Background(), "go") {
		if ev.Kind == EvConfirm || ev.Kind == EvError {
			t.Fatalf("unexpected %v", ev)
		}
		if ev.Kind == EvToolResult {
			n++
			if ev.IsError {
				t.Errorf("%s failed: %s", ev.Name, ev.Summary)
			}
		}
	}
	if n != 5 {
		t.Errorf("%d tool results", n)
	}
	sent := s.Sent()
	var list string
	for _, m := range sent {
		if m.Role == "tool" && strings.Contains(m.Content, `"alias"`) {
			list = m.Content
		}
	}
	if !strings.Contains(list, "fra-db-01") || strings.Contains(list, "tokyo") {
		t.Errorf("filtered list_servers: %s", list)
	}
}
