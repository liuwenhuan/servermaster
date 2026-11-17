package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// Tests of the redaction fixes: terminal_type approval, typed secrets as known values, tool results redacted after
// decoding, the plugin section / picture names / resumed text, and what the audit trail and job history keep.

func sentText(s *Session) string {
	var b strings.Builder
	for _, m := range s.Sent() {
		b.WriteString(m.Content + "\n" + m.Tools + "\n")
	}
	return b.String()
}

func withCommands(cmds ...[3]string) *scenario {
	sc := &scenario{}
	for _, c := range cmds {
		sc.Exec.Commands = append(sc.Exec.Commands, struct {
			Server   string `json:"server"`
			Contains string `json:"contains"`
			ExitCode int    `json:"exit_code"`
			Output   string `json:"output"`
		}{Server: c[0], Contains: c[1], Output: c[2]})
	}
	return sc
}

func termSession(t *testing.T, steps []modelStep) (*Session, *fakeTerm) {
	t.Helper()
	term := &fakeTerm{}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeServer, IDs: []string{"fra-db"}}, Model: &fakeModel{t: t, steps: steps},
		Executor: newFakeExec(loadFixture(t), &scenario{}), Terminal: term})
	if err != nil {
		t.Fatal(err)
	}
	return s, term
}

// terminal_type is rated like run_command: a changing input waits for the user, the card shows it with every value
// restored (the app's own window shows real values), and a denied input is not typed.
func TestTerminalTypeIsApproved(t *testing.T) {
	typeCall := func(text string) modelStep {
		return modelStep{calls: []llm.ToolCall{toolCall("t1", "terminal_type", `{"text":"`+text+`"}`)}}
	}
	for _, approve := range []bool{true, false} {
		s, term := termSession(t, []modelStep{typeCall("systemctl restart nginx; echo ‹fra-db-01.password›"), {text: "ok"}})
		var confirms []Event
		var errs []string
		for ev := range s.Turn(context.Background(), "重启 nginx") {
			switch ev.Kind {
			case EvConfirm:
				confirms = append(confirms, ev)
				s.Approve(ev.ConfirmID, approve)
			case EvToolResult:
				if ev.IsError {
					errs = append(errs, ev.ErrCode)
				}
			case EvError:
				t.Fatal(ev.Err)
			}
		}
		if len(confirms) != 1 {
			t.Fatalf("approve=%v: %d confirmations", approve, len(confirms))
		}
		c := confirms[0]
		if c.Command != "systemctl restart nginx; echo hunter2-Pr0d!" || c.Risk.String() == "low" || len(c.Targets) != 1 || c.Targets[0] != "fra-db-01" {
			t.Fatalf("card %+v", c)
		}
		if approve {
			if len(term.typed) != 1 || term.typed[0] != "systemctl restart nginx; echo hunter2-Pr0d!" {
				t.Fatalf("typed %q", term.typed)
			}
		} else if len(term.typed) != 0 || len(errs) != 1 || errs[0] != CodeDenied {
			t.Fatalf("denied but typed %q, errors %v", term.typed, errs)
		}
	}
	// a reading input goes in without a card, unless the conversation asks for everything
	s, term := termSession(t, []modelStep{typeCall("ls -la /etc"), {text: "ok"}})
	if l := drive(t, s, "看看 /etc", false, ""); l.confirm != 0 || len(term.typed) != 1 {
		t.Fatalf("read-only input: %d confirms, typed %q", l.confirm, term.typed)
	}
	s, term = termSession(t, []modelStep{typeCall("ls -la /etc"), {text: "ok"}})
	if err := s.SetApproval(ApproveAsk); err != nil {
		t.Fatal(err)
	}
	if l := drive(t, s, "看看 /etc", false, ""); l.confirm != 1 || len(term.typed) != 0 {
		t.Fatalf("ask-all: %d confirms, typed %q", l.confirm, term.typed)
	}
}

// A secret typed through ask_secret is replaced wherever it comes back (command output here).
func TestAskSecretValueIsRedactedInResults(t *testing.T) {
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "ask_secret", `{"prompt":"app password"}`)}},
		{calls: []llm.ToolCall{toolCall("2", "run_command", `{"servers":["fra-db-01"],"command":"cat /etc/app.conf","reason":"看配置"}`)}},
		{text: "done"},
	}
	fx := loadFixture(t)
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t, steps: steps},
		Executor: newFakeExec(fx, withCommands([3]string{"fra-db-01", "app.conf", "db_user=app\nsecret_line Typed-S3cret-77 end\n"})),
		Actions:  fakeActions(new([]actions.Args))})
	if err != nil {
		t.Fatal(err)
	}
	drive(t, s, "配置一下应用", true, "Typed-S3cret-77")
	sent := sentText(s)
	if strings.Contains(sent, "Typed-S3cret-77") {
		t.Fatalf("typed secret reached the model:\n%s", sent)
	}
	if !strings.Contains(sent, "secret_line ‹SECRET_1› end") {
		t.Fatalf("placeholder missing:\n%s", sent)
	}
}

// Tool results are redacted after decoding: a known value with JSON-escaped characters is still found, a key=value
// secret ends at the real line break, and the model reads "<" rather than <.
func TestToolResultRedactedAfterDecoding(t *testing.T) {
	fx := loadFixture(t)
	fx.Servers[0].Password = `pa"ss<w0rd&\x`
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "run_command", `{"servers":["fra-db-01"],"command":"cat /etc/db.conf","reason":"看配置"}`)}},
		{text: "done"},
	}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t, steps: steps},
		Executor: newFakeExec(fx, withCommands([3]string{"fra-db-01", "db.conf", "pass = pa\"ss<w0rd&\\x\nTOKEN=zz9Yq81LmX\nMODE=prod\nif a < b"}))})
	if err != nil {
		t.Fatal(err)
	}
	drive(t, s, "看看数据库配置", true, "")
	sent := sentText(s)
	for _, bad := range []string{`pa"ss`, `pa\"ss`, `w0rd&`, "w0rd\\u0026", `zz9Yq81LmX`, "\\u003c"} {
		if strings.Contains(sent, bad) {
			t.Errorf("%q in what was sent:\n%s", bad, sent)
		}
	}
	for _, want := range []string{"pass = ‹fra-db-01.password›", `TOKEN=‹SECRET_1›\nMODE=prod`, "if a < b"} {
		if !strings.Contains(sent, want) {
			t.Errorf("%q missing in what was sent:\n%s", want, sent)
		}
	}
}

func TestRedactJSONKeepsShape(t *testing.T) {
	up := func(_, v string) (string, int) { return strings.ToUpper(v), 1 }
	out, n, ok := redactJSON(`{"b":[1,"x",{"c":null,"d":true}],"a":"y\n<"}`, up)
	if !ok || n != 6 || out != `{"B":[1,"X",{"C":null,"D":true}],"A":"Y\n<"}` {
		t.Fatalf("%v %d %s", ok, n, out)
	}
	if _, _, ok := redactJSON(`{"a":`, up); ok {
		t.Fatal("broken JSON accepted")
	}
	// the name of the field decides for secret_keys
	s, _ := termSession(t, nil)
	if out, _ := s.redactResult(`{"password":"short","note":"pw short"}`); out != `{"password":"‹SECRET_1›","note":"pw short"}` {
		t.Fatalf("%s", out)
	}
}

// The plugin section of the system prompt, the names of pictures and resumed text are redacted too.
func TestPromptPicturesAndResumeRedacted(t *testing.T) {
	fx := loadFixture(t)
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t}, Executor: newFakeExec(fx, &scenario{}),
		Actions:      fakeActions(new([]actions.Args)),
		PluginPrompt: func() string { return "Plugin cdn-sync pushes to 203.0.113.41 and assets.mycorp.io." }})
	if err != nil {
		t.Fatal(err)
	}
	sys := s.Sent()[0].Content
	if strings.Contains(sys, "203.0.113.41") || strings.Contains(sys, "mycorp.io") || !strings.Contains(sys, "‹fra-db-01.ip›") || !strings.Contains(sys, "‹HOST_1›") {
		t.Fatalf("plugin section not redacted:\n%s", sys)
	}
	if !strings.Contains(sys, "fra-db-01") {
		t.Fatal("aliases stay in the prompt")
	}

	// picture names
	r := newImlRig(t, llm.VisionYes, nil)
	a := r.attachPicture("assets.mycorp.io-198.51.100.77.png", imlPicture(t))
	if err := r.set.SetLevel(a.ID, files.L4); err != nil {
		t.Fatal(err)
	}
	r.model.steps = []modelStep{viewCall("1", a.ID), {text: "ok"}}
	drive(t, r.sess, "看图", true, "")
	for _, m := range r.model.reqs[len(r.model.reqs)-1] {
		if strings.Contains(m.Content, "mycorp.io") || strings.Contains(m.Content, "198.51.100.77") {
			t.Fatalf("picture name sent as is: %q", m.Content)
		}
	}

	// resumed text: the folders of the attachments are hidden as in a new message
	fr := newFileRig(t)
	fr.attach("notes.txt", "hi")
	rs, _ := fr.session(nil, fileReg(), Scope{Kind: ScopeAll}, nil)
	rs.Resume([]Past{{Role: "user", Text: "look at " + fr.dir + "/notes.txt on 203.0.113.41"}})
	if got := sentText(rs); strings.Contains(got, fr.dir) || strings.Contains(got, "203.0.113.41") || !strings.Contains(got, "‹local-folder›/notes.txt") {
		t.Fatalf("resume:\n%s", got)
	}
}

// secretPlanExec is a template whose secret parameter is masked in Shown, as the app's executor does.
type secretPlanExec struct{ *fakeExec }

func (e secretPlanExec) PlanTemplate(ctx context.Context, tid string, params map[string]any) (TemplatePlan, error) {
	pw, _ := params["口令"].(string)
	return TemplatePlan{Name: "建用户", Risk: risk.Medium, Scripts: []string{"useradd bob && echo bob:" + pw + " | chpasswd"},
		Shown: []string{"useradd bob && echo bob:*** | chpasswd"}, Secret: []string{"口令"}}, nil
}

// The approval card shows the real values (this computer only); the audit trail and the job history keep no password:
// the template's secret parameter is masked, a server password in a parameter becomes its placeholder.
func TestTemplateAndAuditKeepNoPassword(t *testing.T) {
	ctx := context.Background()
	fx := loadFixture(t)
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, sv := range fx.Servers {
		if err := st.SaveServer(ctx, store.Server{ID: sv.ID, Alias: sv.Alias, Host: sv.IP, Username: "u", AuthType: "agent"}); err != nil {
			t.Fatal(err)
		}
	}
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "run_template", `{"servers":["fra-db-01"],"template":"mkuser","params":{"口令":"Plain-S3cret-9","note":"hunter2-Pr0d! again"},"reason":"建用户"}`)}},
		{calls: []llm.ToolCall{toolCall("2", "server", `{"op":"add","alias":"web-9","note":"pw hunter2-Pr0d!"}`)}},
		{text: "done"},
	}
	var added []actions.Args
	reg := actions.New(&actions.Env{}, actions.Action{Domain: "server", Op: "add", Summary: "Add", Risk: risk.Medium,
		Params:   []actions.Param{{Name: "alias", Type: actions.String}, {Name: "note", Type: actions.String}},
		Describe: func(a actions.Args) string { return "add " + a.Str("alias") + " (" + a.Str("note") + ")" },
		Run: func(_ context.Context, _ *actions.Env, a actions.Args) (actions.Result, error) {
			added = append(added, a)
			return actions.Result{}, nil
		}})
	for _, trusted := range []bool{false, true} {
		model := &fakeModel{t: t, steps: append([]modelStep(nil), steps...)}
		s, err := New(ctx, Config{Scope: Scope{Kind: ScopeAll}, Model: model, Executor: secretPlanExec{newFakeExec(fx, &scenario{})}, Store: st,
			Actions: reg, Trusted: trusted})
		if err != nil {
			t.Fatal(err)
		}
		var cards []string
		for ev := range s.Turn(ctx, "建个用户") {
			switch ev.Kind {
			case EvConfirm:
				cards = append(cards, ev.Command)
				s.Approve(ev.ConfirmID, true)
			case EvError:
				t.Fatal(ev.Err)
			}
		}
		if len(cards) != 2 || cards[0] != "useradd bob && echo bob:Plain-S3cret-9 | chpasswd" {
			t.Fatalf("trusted=%v cards %q", trusted, cards)
		}
		msgs, _ := st.ChatMessages(ctx, s.ID())
		var audit strings.Builder
		for _, m := range msgs {
			if m.Role == "tool" {
				audit.WriteString(m.Content + "\n")
			}
		}
		if strings.Contains(audit.String(), "hunter2-Pr0d!") || strings.Contains(audit.String(), "Plain-S3cret-9") || !strings.Contains(audit.String(), "approved") {
			t.Errorf("trusted=%v audit keeps a password:\n%s", trusted, audit.String())
		}
		jobs, _ := st.ListJobs(ctx, 10, 0)
		for _, js := range jobs {
			j, _, _ := st.GetJob(ctx, js.ID)
			if j.Kind != "template" {
				continue
			}
			if j.Params["口令"] != "***" || j.Params["note"] != "‹fra-db-01.password› again" || strings.Contains(j.Command, "Plain-S3cret-9") {
				t.Errorf("trusted=%v job keeps a password: %+v", trusted, j)
			}
		}
	}
}

// run_command: the card shows the real password, the job history and the audit trail keep the placeholder.
func TestRunCommandCardRealJobHidden(t *testing.T) {
	ctx := context.Background()
	fx := loadFixture(t)
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, sv := range fx.Servers {
		if err := st.SaveServer(ctx, store.Server{ID: sv.ID, Alias: sv.Alias, Host: sv.IP, Username: "u", AuthType: "agent"}); err != nil {
			t.Fatal(err)
		}
	}
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "run_command", `{"servers":["fra-db-01"],"command":"systemctl restart app && mysql -p‹fra-db-01.password› -h ‹fra-db-01.ip›","reason":"重启"}`)}},
		{text: "done ‹fra-db-01.password›"},
	}
	s, err := New(ctx, Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t, steps: steps}, Executor: newFakeExec(fx, &scenario{}), Store: st})
	if err != nil {
		t.Fatal(err)
	}
	var card, delta, args string
	for ev := range s.Turn(ctx, "重启") {
		switch ev.Kind {
		case EvConfirm:
			card = ev.Command
			s.Approve(ev.ConfirmID, true)
		case EvDelta:
			delta += ev.Text
		case EvToolStart:
			args = ev.Args
		case EvError:
			t.Fatal(ev.Err)
		}
	}
	if card != "systemctl restart app && mysql -phunter2-Pr0d! -h 203.0.113.41" || !strings.Contains(delta, "hunter2-Pr0d!") || !strings.Contains(args, "hunter2-Pr0d!") {
		t.Fatalf("shown: card %q, text %q, args %q", card, delta, args)
	}
	jobs, _ := st.ListJobs(ctx, 10, 0)
	if len(jobs) != 1 {
		t.Fatalf("%d jobs", len(jobs))
	}
	j, _, _ := st.GetJob(ctx, jobs[0].ID)
	if j.Command != "systemctl restart app && mysql -p‹fra-db-01.password› -h 203.0.113.41" {
		t.Fatalf("job command %q", j.Command)
	}
	msgs, _ := st.ChatMessages(ctx, s.ID())
	for _, m := range msgs {
		if strings.Contains(m.Content, "hunter2-Pr0d!") || strings.Contains(m.Content, "203.0.113.41") {
			t.Fatalf("audit keeps a real value: %q", m.Content)
		}
	}
	if strings.Contains(sentText(s), "hunter2-Pr0d!") {
		t.Fatal("password sent to the model")
	}
}

// Revealed: a password the model wrote as a placeholder counts too (an address that carries it asks first).
func TestRevealedIncludesSecrets(t *testing.T) {
	s, _ := termSession(t, []modelStep{{text: "see http://‹fra-db-01.ip›/x?pw=‹fra-db-01.password›"}})
	drive(t, s, "链接", true, "")
	rv := s.Revealed("http://203.0.113.41/x?pw=hunter2-Pr0d!")
	if len(rv) != 2 {
		t.Fatalf("revealed %+v", rv)
	}
	if len(s.Revealed("http://198.51.100.1/x")) != 0 {
		t.Fatal("an address without hidden values asks")
	}
}
