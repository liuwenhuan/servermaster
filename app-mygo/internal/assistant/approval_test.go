package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

type recHost struct {
	mu  sync.Mutex
	evs []actions.Event
}

func (h *recHost) Reload(context.Context) error                      { return nil }
func (h *recHost) ReloadSettings(context.Context) error              { return nil }
func (h *recHost) AskSecret(context.Context, string) (string, error) { return "", actions.ErrDenied }
func (h *recHost) Record(e actions.Event)                            { h.mu.Lock(); h.evs = append(h.evs, e); h.mu.Unlock() }
func (h *recHost) last() actions.Event                               { h.mu.Lock(); defer h.mu.Unlock(); return h.evs[len(h.evs)-1] }
func (h *recHost) reset()                                            { h.mu.Lock(); h.evs = nil; h.mu.Unlock() }

// levelActions: t.low, t.medium, t.high and t.always (medium, but its preview says AlwaysAsk, like an authorized_keys
// write).
func levelActions(h *recHost) *actions.Registry {
	run := func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
		return actions.Result{Summary: "ok"}, nil
	}
	mk := func(op string, lv risk.Level) actions.Action {
		return actions.Action{Domain: "t", Op: op, Summary: op, Risk: lv, Run: run}
	}
	always := mk("always", risk.Medium)
	always.Prepare = func(context.Context, *actions.Env, actions.Args) (*actions.Prepared, error) {
		return &actions.Prepared{Preview: &actions.Preview{AlwaysAsk: true}}, nil
	}
	return actions.New(&actions.Env{Host: h}, mk("low", risk.Low), mk("medium", risk.Medium), mk("high", risk.High), always)
}

// TestApprovalMatrix: conversation level × setting cap × risk × AlwaysAsk × the global policy, through the real
// registry: who was asked, and what the audit trail says.
func TestApprovalMatrix(t *testing.T) {
	h := &recHost{}
	reg := levelActions(h)
	type op struct {
		name   string
		lv     risk.Level
		always bool
	}
	ops := []op{{"low", risk.Low, false}, {"medium", risk.Medium, false}, {"high", risk.High, false}, {"always", risk.Medium, true}}
	for _, tier := range Approvals {
		for _, capv := range Approvals {
			for _, global := range []bool{false, true} {
				for _, o := range ops {
					name := fmt.Sprintf("%s/cap=%s/global=%v/%s", tier, capv, global, o.name)
					t.Run(name, func(t *testing.T) {
						var auto func(actions.Request) bool
						if global { // the most permissive settings: up to high, high allowed
							auto = func(actions.Request) bool { return true }
						}
						fx := loadFixture(t)
						cv := capv
						s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t}, Executor: newFakeExec(fx, &scenario{}),
							Actions: reg, ActionAuto: auto, ApprovalMax: func() Approval { return cv }})
						if err != nil {
							t.Fatal(err)
						}
						if err := s.SetApproval(tier); err != nil {
							t.Fatal(err)
						}
						h.reset()
						var asked, autoEv int
						var double bool
						emit := func(ev Event) {
							switch ev.Kind {
							case EvConfirm:
								asked++
								double = ev.Double
								s.Approve(ev.ConfirmID, true)
							case EvAutoApproved:
								autoEv++
							}
						}
						if _, _, err := s.callAction(context.Background(), "t", json.RawMessage(`{"op":"`+o.name+`"}`), emit); err != nil {
							t.Fatal(err)
						}
						eff := tier
						if capv.rank() < eff.rank() {
							eff = capv
						}
						if st := s.Approval(); st.Effective != eff || st.Chosen != tier || st.Max != capv {
							t.Fatalf("state %+v", st)
						}
						wantAsk, wantBy := true, ""
						switch {
						case eff == ApproveAsk:
						case o.lv == risk.Low:
							wantAsk = false
						case o.always:
						case o.lv == risk.Medium && eff == ApproveMedium:
							wantAsk, wantBy = false, actions.AutoSession
						case global:
							wantAsk, wantBy = false, actions.AutoPolicy
						}
						if (asked == 1) != wantAsk || asked > 1 {
							t.Fatalf("asked %d times, want asked=%v", asked, wantAsk)
						}
						if o.lv == risk.High && asked == 1 && !double {
							t.Error("high risk must be asked twice (Double)")
						}
						ev := h.last()
						switch {
						case wantBy != "":
							if ev.Verdict != "auto" || ev.AutoBy != wantBy || (wantBy == actions.AutoSession) != (ev.Policy == "medium") {
								t.Errorf("audit %q/%q/%q, want auto/%s", ev.Verdict, ev.AutoBy, ev.Policy, wantBy)
							}
						case wantAsk:
							if ev.Verdict != "approved" || ev.AutoBy != "" {
								t.Errorf("audit %q/%q, want approved", ev.Verdict, ev.AutoBy)
							}
						default:
							if ev.Verdict != "read" {
								t.Errorf("audit %q, want read", ev.Verdict)
							}
						}
						if (autoEv == 1) != (wantBy == actions.AutoSession) {
							t.Errorf("EvAutoApproved %d, want %v", autoEv, wantBy == actions.AutoSession)
						}
					})
				}
			}
		}
	}
}

// TestApprovalHighNeverBySession: whatever the level and the cap say, high risk and AlwaysAsk are never approved by the
// conversation, and the cap of the settings is read at every decision.
func TestApprovalHighNeverBySession(t *testing.T) {
	capv := ApproveMedium
	s := &Session{cfg: Config{ApprovalMax: func() Approval { return capv }}}
	_ = s.SetApproval(ApproveMedium)
	if s.sessionAuto(risk.High, false) || s.sessionAuto(risk.Medium, true) || s.sessionAuto(risk.Low, false) {
		t.Fatal("the conversation approved high, AlwaysAsk or read-only by itself")
	}
	if !s.sessionAuto(risk.Medium, false) {
		t.Fatal("medium under level medium / cap medium should be approved by the conversation")
	}
	capv = ApproveRead // the user lowers the setting: the open conversation follows at once
	if s.sessionAuto(risk.Medium, false) {
		t.Fatal("cap lowered to read, but medium still approved")
	}
	if st := s.Approval(); st.Chosen != ApproveMedium || st.Effective != ApproveRead || st.Max != ApproveRead {
		t.Fatalf("state %+v", st)
	}
	capv = "high" // unknown cap values fall back to read
	if s.Approval().Effective != ApproveRead {
		t.Fatal("unknown cap must mean read")
	}
	s3 := &Session{cfg: Config{Approval: ApproveAsk, ApprovalMax: func() Approval { return ApproveMedium }}} // the default level of new conversations
	if st := s3.Approval(); st.Chosen != ApproveAsk || st.Effective != ApproveAsk {
		t.Fatalf("initial level: %+v", st)
	}
	capv = ApproveAsk // a cap of ask: nothing runs by itself, read-only included
	if !s.askAll() {
		t.Fatal("cap ask must ask for everything")
	}
	if ev := ApprovalChangeEvent("c1", ApproveRead, ApproveMedium); ev.Source != "gui" || ev.Action != "assistant.session_approve" || !strings.Contains(ev.Args, `"to":"medium"`) {
		t.Fatalf("%+v", ev)
	}
	s2 := &Session{} // no cap function: read
	_ = s2.SetApproval(ApproveMedium)
	if s2.Approval().Effective != ApproveRead {
		t.Fatal("no cap must mean read")
	}
	if err := s2.SetApproval("high"); err == nil {
		t.Fatal("a conversation level of high must not exist")
	}
}

// TestApprovalShellCommands: the level applies to the assistant's own commands too.
func TestApprovalShellCommands(t *testing.T) {
	fx := loadFixture(t)
	run := func(tier Approval, cmd string) (confirms, autos int, ran int) {
		ex := newFakeExec(fx, &scenario{})
		tc := toolCall("c1", "run_command", `{"servers":["tokyo-web-01"],"command":"`+cmd+`","reason":"x"}`)
		m := &fakeModel{t: t, steps: []modelStep{{calls: []llm.ToolCall{tc}}, {text: "ok"}}}
		s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: m, Executor: ex, ApprovalMax: func() Approval { return ApproveMedium }})
		if err != nil {
			t.Fatal(err)
		}
		_ = s.SetApproval(tier)
		for ev := range s.Turn(context.Background(), "go") {
			switch ev.Kind {
			case EvConfirm:
				confirms++
				s.Approve(ev.ConfirmID, true)
			case EvAutoApproved:
				autos++
				if ev.Risk != risk.Medium || ev.Text != string(ApproveMedium) {
					t.Errorf("auto event %+v", ev)
				}
			case EvError:
				t.Fatal(ev.Err)
			}
		}
		return confirms, autos, len(ex.ran)
	}
	if c, a, r := run(ApproveMedium, "systemctl restart nginx"); c != 0 || a != 1 || r != 1 {
		t.Errorf("medium command at level medium: confirms %d autos %d ran %d", c, a, r)
	}
	if c, a, _ := run(ApproveMedium, "rm -rf /var/www"); c != 1 || a != 0 {
		t.Errorf("high command at level medium: confirms %d autos %d", c, a)
	}
	if c, a, _ := run(ApproveRead, "systemctl restart nginx"); c != 1 || a != 0 {
		t.Errorf("medium command at level read: confirms %d autos %d", c, a)
	}
	if c, _, _ := run(ApproveAsk, "uptime"); c != 1 {
		t.Errorf("read-only command at level ask: confirms %d", c)
	}
	if c, _, _ := run(ApproveRead, "uptime"); c != 0 {
		t.Errorf("read-only command at level read: confirms %d", c)
	}
}

// TestApprovalNotReachableByAI: no tool, action or setting the model (or an external caller) can use changes the level
// of a conversation or its cap.
func TestApprovalNotReachableByAI(t *testing.T) {
	// the cap setting is registered and not writable by the assistant
	st, ok := actions.SettingByKey(actions.KeyAssistantMax)
	if !ok || st.AIWritable || st.Default != actions.DefaultAssistantMax {
		t.Fatalf("setting %s: %+v", actions.KeyAssistantMax, st)
	}
	if st, ok := actions.SettingByKey(actions.KeyAssistantDefault); !ok || st.AIWritable {
		t.Fatalf("setting %s: %+v", actions.KeyAssistantDefault, st)
	}
	// nothing the model is offered mentions the level
	fx := loadFixture(t)
	h := &recHost{}
	reg := actions.Default(&actions.Env{Host: h})
	tries := []llm.ToolCall{
		toolCall("c1", "settings", `{"op":"set","key":"approve.assistant_max","value":"medium"}`),
		toolCall("c2", "settings", `{"op":"set","key":"approve.assistant_default","value":"medium"}`),
		toolCall("c3", "set_approval", `{"level":"medium"}`),
		toolCall("c4", "assistant", `{"op":"set_approval","level":"medium"}`),
	}
	capv := ApproveRead
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t, steps: []modelStep{{calls: tries}, {text: "done"}}},
		Executor: newFakeExec(fx, &scenario{}), Actions: reg, ApprovalMax: func() Approval { return capv }})
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range s.tools {
		d := strings.ToLower(tl.Function.Name + " " + tl.Function.Description)
		if strings.Contains(d, "session_max") || strings.Contains(d, "set_approval") {
			t.Errorf("tool %s exposes the approval level", tl.Function.Name)
		}
	}
	for _, a := range reg.List() {
		for _, c := range a.Covers {
			if c == "SetApproval" {
				t.Errorf("action %s reaches SetApproval", a.Name())
			}
		}
	}
	l := drive(t, s, "把这个对话设成自动批准中风险", true, "")
	errs := toolErrors(l)
	for _, e := range l.events {
		if e.Kind == EvToolResult && e.Name == "settings" && !strings.Contains(e.Summary, "cannot be changed through actions") {
			t.Errorf("settings.set was not refused as a protected setting: %s", e.Summary)
		}
	}
	if len(errs) != len(tries) {
		t.Fatalf("every attempt must fail, got errors %v", errs)
	}
	if got := s.Approval(); got.Chosen != ApproveRead || got.Effective != ApproveRead {
		t.Fatalf("level changed to %+v", got)
	}
	// an external caller with no policy is denied a medium action, whatever an assistant conversation is set to
	_ = s.SetApproval(ApproveMedium)
	capv = ApproveMedium
	tr := levelActions(h)
	if _, err := tr.Call(context.Background(), actions.Caller{Source: "mcp"}, "t.medium", nil); actions.Code(err) != "denied" {
		t.Fatalf("mcp call: %v", err)
	}
}
