package assistant

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

type fileRig struct {
	t   *testing.T
	set *files.Set
	dir string
	st  *store.Store
}

func newFileRig(t *testing.T) *fileRig {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &fileRig{t: t, set: files.NewSet(files.DefaultLimits()), dir: filepath.Join(t.TempDir(), "alice-home", "work"), st: st}
}

func (r *fileRig) attach(name, content string) files.Attachment {
	r.t.Helper()
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		r.t.Fatal(err)
	}
	p := filepath.Join(r.dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
	added, errs := r.set.Add(p)
	if len(errs) > 0 {
		r.t.Fatal(errs[0])
	}
	return added[0]
}

func (r *fileRig) session(steps []modelStep, reg *actions.Registry, scope Scope, save func(context.Context, string) (string, error)) (*Session, *fakeModel) {
	r.t.Helper()
	fx := loadFixture(r.t)
	m := &fakeModel{t: r.t, steps: steps}
	s, err := New(context.Background(), Config{Scope: scope, Model: m, Executor: newFakeExec(fx, &scenario{}), Actions: reg,
		Files: r.set, SaveDialog: save, Store: r.st})
	if err != nil {
		r.t.Fatal(err)
	}
	return s, m
}

func fileReg() *actions.Registry { return actions.Default(&actions.Env{}) }

func toolContent(s *Session, call string) string {
	for _, m := range s.Sent() {
		if m.Role == "tool" {
			return m.Content
		}
	}
	return ""
}

func TestAssistantFileManifestAndLocalFolders(t *testing.T) {
	r := newFileRig(t)
	a := r.attach("app.log", "x\n")
	s, _ := r.session([]modelStep{{text: "ok"}, {text: "ok"}, {text: "ok"}}, fileReg(), Scope{Kind: ScopeAll}, nil)
	drive(t, s, "look at "+filepath.Join(r.dir, "app.log")+" please", true, "")
	sent := s.Sent()
	user := sent[1].Content
	if !strings.Contains(user, a.ID+": app.log") || !strings.Contains(user, "read level L1") {
		t.Fatalf("the model must be told what is attached: %q", user)
	}
	if strings.Contains(user, r.dir) || strings.Contains(user, "alice-home") || !strings.Contains(user, "‹local-folder›") {
		t.Fatalf("the local folder must be hidden: %q", user)
	}
	drive(t, s, "again", true, "")
	if strings.Contains(s.Sent()[len(s.Sent())-2].Content, "attached to this conversation") {
		t.Fatal("an unchanged list is not repeated")
	}
	if err := r.set.SetLevel(a.ID, files.L2); err != nil {
		t.Fatal(err)
	}
	drive(t, s, "third", true, "")
	if !strings.Contains(s.Sent()[len(s.Sent())-2].Content, "read level L2") {
		t.Fatal("a changed read level is announced")
	}
	if !strings.Contains(s.system, "attach") {
		t.Fatal("the system prompt must explain attachments")
	}
	for _, m := range s.Sent() {
		if strings.Contains(m.Content+m.Tools, "alice-home") {
			t.Fatalf("local folder leaked: %+v", m)
		}
	}
}

func TestAssistantPeekRules(t *testing.T) {
	r := newFileRig(t)
	key := r.attach(".env", "DB_PASSWORD=abc\n")
	log := r.attach("db.log", "connect to 203.0.113.41 as deploy password hunter2-Pr0d!\nsecond line\n")
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "file", `{"op":"peek","file":"`+key.ID+`"}`)}},
		{calls: []llm.ToolCall{toolCall("2", "file", `{"op":"peek","file":"`+log.ID+`"}`)}},
		{calls: []llm.ToolCall{toolCall("3", "file", `{"op":"peek","file":"`+filepath.Join(r.dir, "db.log")+`"}`)}},
		{text: "ok"},
	}
	s, _ := r.session(steps, fileReg(), Scope{Kind: ScopeAll}, nil)
	l := drive(t, s, "read them", true, "")
	es := toolErrors(l)
	if len(es) != 3 || es[0] != "file:"+CodeNotPermitted || es[1] != "file:"+CodeNotPermitted || es[2] != "file:"+CodeBadArgs {
		t.Fatalf("errors %v", es)
	}

	// now allowed at L2: the text reaches the model redacted, the user is told how many lines
	if err := r.set.SetLevel(log.ID, files.L2); err != nil {
		t.Fatal(err)
	}
	s, _ = r.session([]modelStep{{calls: []llm.ToolCall{toolCall("1", "file", `{"op":"peek","file":"`+log.ID+`"}`)}}, {text: "ok"}}, fileReg(), Scope{Kind: ScopeAll}, nil)
	l = drive(t, s, "read it", true, "")
	if es := toolErrors(l); len(es) != 0 {
		t.Fatalf("errors %v", es)
	}
	var summary string
	for _, ev := range l.events {
		if ev.Kind == EvToolResult {
			summary = ev.Summary
		}
	}
	if !strings.Contains(summary, "db.log") || !strings.Contains(summary, "2") {
		t.Fatalf("the chat must say what was sent: %q", summary)
	}
	got := toolContent(s, "1")
	if strings.Contains(got, "203.0.113.41") || strings.Contains(got, "hunter2-Pr0d!") || !strings.Contains(got, "connect to") {
		t.Fatalf("the model got %q", got)
	}
	// the audit trail has no file content
	rows, err := r.st.ChatMessages(context.Background(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	var sawNote bool
	for _, m := range rows {
		if strings.Contains(m.Content, "connect to") || strings.Contains(m.Content, "second line") || strings.Contains(m.Content, "hunter2") {
			t.Fatalf("file content in the audit trail: %+v", m)
		}
		if m.Role == "tool" && strings.Contains(m.Content, "db.log") {
			sawNote = true
		}
	}
	if !sawNote {
		t.Fatal("the audit trail should keep the summary line of the read")
	}
}

func TestAssistantFileToolInServerScope(t *testing.T) {
	r := newFileRig(t)
	id := r.attach("a.txt", "x\n").ID
	steps := []modelStep{
		{calls: []llm.ToolCall{toolCall("1", "file", `{"op":"diff","file":"`+id+`","server":"tokyo-web-01","remote_path":"/etc/x"}`)}},
		{calls: []llm.ToolCall{toolCall("2", "list_actions", `{}`)}},
		{text: "ok"},
	}
	s, m := r.session(steps, fileReg(), Scope{Kind: ScopeServer, IDs: []string{"fra-db"}}, nil)
	var names []string
	for _, tl := range s.tools {
		names = append(names, tl.Function.Name)
	}
	if !contains(names, "file") || contains(names, "server") || contains(names, "ask_secret") {
		t.Fatalf("a one-server session has the file tool and nothing else of the registry: %v", names)
	}
	_ = m
	l := drive(t, s, "compare", true, "")
	es := toolErrors(l)
	if len(es) != 2 || es[0] != "file:"+CodeOutOfScope || es[1] != "list_actions:"+CodeUnknownTool {
		t.Fatalf("errors %v", es)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// The confirmation carries the preview of the real content and the targets of a file action.
func TestAssistantConfirmCarriesPreview(t *testing.T) {
	r := newFileRig(t)
	att := r.attach("site.conf", "listen 80;\n")
	var ran bool
	reg := actions.New(&actions.Env{}, actions.Action{Domain: "file", Op: "upload", Summary: "upload", Risk: risk.Medium,
		Params: []actions.Param{{Name: "file", Type: actions.FileRef, Keep: true, Required: true}, {Name: "servers", Type: actions.Strings, Required: true}},
		Prepare: func(ctx context.Context, e *actions.Env, a actions.Args) (*actions.Prepared, error) {
			return &actions.Prepared{Level: risk.High, Preview: &actions.Preview{Kind: "upload", Describe: "upload " + att.Name, Targets: a.Strings("servers"),
				Files: []actions.PreviewFile{{ID: att.ID, Name: att.Name, SHA256: att.SHA256}}}}, nil
		},
		Run: func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
			ran = true
			return actions.Result{Summary: "sent"}, nil
		}})
	s, _ := r.session([]modelStep{{calls: []llm.ToolCall{toolCall("1", "file", `{"op":"upload","file":"`+att.ID+`","servers":["fra-db-01"]}`)}}, {text: "done"}}, reg, Scope{Kind: ScopeAll}, nil)
	l := drive(t, s, "send it", true, "")
	var ev Event
	for _, e := range l.events {
		if e.Kind == EvConfirm {
			ev = e
		}
	}
	if ev.Preview == nil || ev.Preview.Files[0].Name != "site.conf" || !ev.Double || ev.Risk != risk.High || len(ev.Targets) != 1 || ev.Command != "upload site.conf" {
		t.Fatalf("confirm event %+v", ev)
	}
	if !ran {
		t.Fatal("approved action did not run")
	}
	// declined: it does not run
	ran = false
	s, _ = r.session([]modelStep{{calls: []llm.ToolCall{toolCall("1", "file", `{"op":"upload","file":"`+att.ID+`","servers":["fra-db-01"]}`)}}, {text: "ok"}}, reg, Scope{Kind: ScopeAll}, nil)
	l = drive(t, s, "send it", false, "")
	if ran || len(toolErrors(l)) != 1 {
		t.Fatalf("declined must not run: %v", toolErrors(l))
	}
}

func TestAssistantSaveDialogAndAttachmentIDs(t *testing.T) {
	r := newFileRig(t)
	out := filepath.Join(r.dir, "export.json")
	os.MkdirAll(r.dir, 0o755)
	var suggested string
	var got actions.Args
	reg := actions.New(&actions.Env{}, actions.Action{Domain: "data", Op: "export", Summary: "export", Risk: risk.Medium,
		Params: []actions.Param{{Name: "path", Type: actions.FileRef, FileOut: true, Suggest: "vpsmaster.json"}, {Name: "overwrite", Type: actions.Bool}},
		Run: func(_ context.Context, _ *actions.Env, a actions.Args) (actions.Result, error) {
			got = a
			return actions.Result{Summary: "exported"}, nil
		}})
	save := func(_ context.Context, suggest string) (string, error) { suggested = suggest; return out, nil }
	s, _ := r.session([]modelStep{
		{calls: []llm.ToolCall{toolCall("1", "data", `{"op":"export","path":"/tmp/evil.json"}`)}},
		{calls: []llm.ToolCall{toolCall("2", "data", `{"op":"export","path":"@save"}`)}},
		{text: "ok"}}, reg, Scope{Kind: ScopeAll}, save)
	l := drive(t, s, "export", true, "")
	if es := toolErrors(l); len(es) != 1 || es[0] != "data:"+CodeBadArgs {
		t.Fatalf("a path must be refused: %v", es)
	}
	if suggested != "vpsmaster.json" || got.Str("path") != out || !got.Bool("overwrite") {
		t.Fatalf("save dialog: suggest %q args %v", suggested, got)
	}
}

func TestAssistantFileChangedAfterApproval(t *testing.T) {
	r := newFileRig(t)
	att := r.attach("a.sh", "#!/bin/sh\necho hi\n")
	reg := actions.New(&actions.Env{}, actions.Action{Domain: "file", Op: "run", Summary: "run", Risk: risk.Medium,
		Params: []actions.Param{{Name: "file", Type: actions.FileRef, Keep: true, Required: true}},
		Prepare: func(ctx context.Context, e *actions.Env, a actions.Args) (*actions.Prepared, error) {
			b, err := r.set.Bind(att.ID)
			if err != nil {
				return nil, err
			}
			return &actions.Prepared{Verify: func() error { return r.set.Verify(att.ID, b) }}, nil
		},
		Run: func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
			t.Error("ran although the file changed")
			return actions.Result{}, nil
		}})
	s, _ := r.session([]modelStep{{calls: []llm.ToolCall{toolCall("1", "file", `{"op":"run","file":"`+att.ID+`"}`)}}, {text: "ok"}}, reg, Scope{Kind: ScopeAll}, nil)
	var l turnLog
	for ev := range s.Turn(context.Background(), "run it") {
		l.events = append(l.events, ev)
		if ev.Kind == EvConfirm {
			_ = os.WriteFile(filepath.Join(r.dir, "a.sh"), []byte("#!/bin/sh\nrm -rf /\n"), 0o644)
			s.Approve(ev.ConfirmID, true)
		}
	}
	if es := toolErrors(l); len(es) != 1 || es[0] != "file:"+CodeFileChanged {
		t.Fatalf("errors %v", es)
	}
}

func TestAssistantFileToolsAbsentWithoutAttachments(t *testing.T) {
	fx := loadFixture(t)
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t}, Executor: newFakeExec(fx, &scenario{}), Actions: fileReg()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range s.tools {
		if tl.Function.Name == "file" {
			t.Fatal("the file tool is offered without attachments")
		}
	}
	if strings.Contains(s.system, "attach local files") {
		t.Fatal("no attachment text in the prompt")
	}
}
