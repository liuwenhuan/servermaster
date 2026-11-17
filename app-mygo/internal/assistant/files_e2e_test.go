package assistant

// End to end: a scripted model, the real action registry, the real transfer code and the dev fleet (dev/fleet/up.sh:
// ubuntu on 2202, alpine on 2204). Skipped when the fleet is not there. Everything is made under /tmp/e2e-<random> on
// the servers and removed afterwards.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

type e2eHost struct {
	mu     sync.Mutex
	events []actions.Event
}

func (h *e2eHost) Reload(context.Context) error         { return nil }
func (h *e2eHost) ReloadSettings(context.Context) error { return nil }
func (h *e2eHost) AskSecret(context.Context, string) (string, error) {
	return "", fmt.Errorf("no secrets here")
}
func (h *e2eHost) Record(e actions.Event) { h.mu.Lock(); h.events = append(h.events, e); h.mu.Unlock() }
func (h *e2eHost) last() actions.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.events) == 0 {
		return actions.Event{}
	}
	return h.events[len(h.events)-1]
}

// e2eExec knows the two fleet servers; the engine needs it to resolve aliases.
type e2eExec struct{ Executor }

func (e2eExec) Servers(context.Context) ([]ServerInfo, error) {
	return []ServerInfo{
		{ID: "alpine", Alias: "alpine", OS: "linux", Online: true, Redact: redact.Server{Alias: "alpine"}},
		{ID: "ubuntu", Alias: "ubuntu", OS: "linux", Online: true, Redact: redact.Server{Alias: "ubuntu"}},
	}, nil
}

type e2eRig struct {
	t        *testing.T
	c        *core.Core
	set      *files.Set
	local    string
	host     *e2eHost
	reg      *actions.Registry
	mu       sync.Mutex
	progress []actions.Progress
	onProg   func(actions.Progress)
}

func newE2E(t *testing.T) *e2eRig {
	t.Helper()
	key, err := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(key); err != nil {
		t.Skip("dev fleet key not found; run dev/fleet/up.sh")
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "e2e.db"))
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	ctx := context.Background()
	for _, s := range []struct {
		id   string
		port int
	}{{"alpine", 2204}, {"ubuntu", 2202}} {
		if err := st.SaveServer(ctx, store.Server{ID: s.id, Alias: s.id, Host: "127.0.0.1", Port: s.port, Username: "root", AuthType: "key", KeyPath: key}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	r := &e2eRig{t: t, c: c, set: files.NewSet(files.DefaultLimits()), local: t.TempDir(), host: &e2eHost{}}
	if _, _, err := r.sh("alpine", "true"); err != nil {
		t.Skipf("fleet not reachable: %v", err)
	}
	transfer.RegisterConfigType(transfer.ConfigType{Name: "e2e-sshd", Validate: "sshd -t -f {file}"})
	r.reg = actions.Default(&actions.Env{Core: c, Host: r.host})
	return r
}

// sh runs a command on a fleet server.
func (r *e2eRig) sh(id, cmd string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tg, err := r.c.Resolve(ctx, id)
	if err != nil {
		return "", 0, err
	}
	res, err := r.c.Pool.Exec(ctx, tg, cmd, nil, nil)
	if err != nil {
		return "", 0, err
	}
	return strings.TrimSpace(string(res.Stdout) + string(res.Stderr)), res.ExitCode, nil
}

// workdir makes /tmp/e2e-<random> on a server and removes it afterwards.
func (r *e2eRig) workdir(id string) string {
	b := make([]byte, 4)
	rand.Read(b)
	dir := "/tmp/e2e-" + hex.EncodeToString(b)
	if _, _, err := r.sh(id, "mkdir -p "+dir); err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { r.sh(id, "rm -rf "+dir) })
	return dir
}

func (r *e2eRig) attach(name string, content []byte) files.Attachment {
	r.t.Helper()
	p := filepath.Join(r.local, name)
	if err := os.WriteFile(p, content, 0o644); err != nil {
		r.t.Fatal(err)
	}
	added, errs := r.set.Add(p)
	if len(errs) > 0 {
		r.t.Fatal(errs[0])
	}
	return added[0]
}

func (r *e2eRig) session(steps ...modelStep) *Session {
	r.t.Helper()
	m := &fakeModel{t: r.t, steps: steps}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: m, Executor: e2eExec{}, Actions: r.reg, Files: r.set,
		Progress: func(p actions.Progress) {
			r.mu.Lock()
			r.progress = append(r.progress, p)
			f := r.onProg
			r.mu.Unlock()
			if f != nil {
				f(p)
			}
		}})
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// run drives a turn; onConfirm sees every confirmation and says whether to approve.
func (r *e2eRig) run(s *Session, text string, onConfirm func(Event) bool) (events []Event) {
	r.t.Helper()
	for ev := range s.Turn(context.Background(), text) {
		events = append(events, ev)
		switch ev.Kind {
		case EvConfirm:
			s.Approve(ev.ConfirmID, onConfirm == nil || onConfirm(ev))
		case EvError:
			r.t.Fatalf("turn failed: %v", ev.Err)
		}
	}
	return events
}

func (r *e2eRig) lastProgress(op string) (actions.Progress, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.progress) - 1; i >= 0; i-- {
		if r.progress[i].Op == op && r.progress[i].Note == "" {
			return r.progress[i], true
		}
	}
	return actions.Progress{}, false
}

func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func fileCall(id string, args map[string]any) llm.ToolCall {
	b, _ := json.Marshal(args)
	return toolCall(id, "file", string(b))
}

func confirmOf(events []Event) (Event, bool) {
	for _, e := range events {
		if e.Kind == EvConfirm {
			return e, true
		}
	}
	return Event{}, false
}

func resultOf(events []Event) Event {
	var out Event
	for _, e := range events {
		if e.Kind == EvToolResult {
			out = e
		}
	}
	return out
}

// Upload: the card shows the real SHA-256 and target; after approval the file is on the server with the same hash.
func TestE2EUploadApproveVerifyAndAudit(t *testing.T) {
	r := newE2E(t)
	dir := r.workdir("alpine")
	content := make([]byte, 300<<10)
	rand.Read(content)
	att := r.attach("payload.bin", content)
	dst := dir + "/sub/payload.bin"
	s := r.session(modelStep{calls: []llm.ToolCall{fileCall("1", map[string]any{"op": "upload", "file": att.ID, "servers": []string{"alpine"}, "remote_path": dst, "make_dirs": true})}}, modelStep{text: "done"})
	var card Event
	events := r.run(s, "upload it", func(ev Event) bool { card = ev; return true })
	if card.Preview == nil || len(card.Preview.Files) != 1 {
		t.Fatalf("the card must carry the preview: %+v", card)
	}
	pf := card.Preview.Files[0]
	if pf.SHA256 != sha(content) || pf.Size != int64(len(content)) || pf.Name != "payload.bin" {
		t.Fatalf("preview file %+v, want sha %s", pf, sha(content))
	}
	if card.Preview.Kind != "upload" || card.Preview.RemotePath != dst || len(card.Preview.Targets) != 1 || card.Preview.Targets[0] != "alpine" || card.Double {
		t.Fatalf("preview %+v double %v", card.Preview, card.Double)
	}
	if res := resultOf(events); res.IsError {
		t.Fatalf("upload failed: %+v", res)
	}
	out, code, err := r.sh("alpine", "sha256sum "+dst)
	if err != nil || code != 0 || !strings.HasPrefix(out, sha(content)) {
		t.Fatalf("on the server: %q %d %v", out, code, err)
	}
	if o, _, _ := r.sh("alpine", "ls -A "+dir+"/sub"); strings.Contains(o, "vpsm-part") {
		t.Fatalf("temporary file left: %s", o)
	}
	// the transfer line went to the conversation, ending done
	pr, ok := r.lastProgress("upload")
	if !ok || pr.State != "done" || pr.Name != "payload.bin" || pr.Target != "alpine" || pr.Total != int64(len(content)) || pr.Done != pr.Total {
		t.Fatalf("progress %+v %v", pr, ok)
	}
	// the audit trail: hash and target, no content
	ev := r.host.last()
	if ev.Action != "file.upload" || ev.Verdict != "approved" || !strings.Contains(ev.Detail, sha(content)) || !strings.Contains(ev.Detail, dst) || !strings.Contains(ev.Detail, "alpine") {
		t.Fatalf("audit %+v", ev)
	}
}

// A system directory is a high risk and asks twice; declined, nothing is sent.
func TestE2ESystemDirNeedsDoubleConfirmation(t *testing.T) {
	r := newE2E(t)
	att := r.attach("sys.conf", []byte("x=1\n"))
	dst := "/etc/vpsm-e2e-sys.conf"
	t.Cleanup(func() { r.sh("alpine", "rm -f "+dst) })
	s := r.session(modelStep{calls: []llm.ToolCall{fileCall("1", map[string]any{"op": "upload", "file": att.ID, "servers": []string{"alpine"}, "remote_path": dst})}}, modelStep{text: "ok"})
	var card Event
	events := r.run(s, "put it in /etc", func(ev Event) bool { card = ev; return false })
	if !card.Double || card.Risk.String() != "high" || card.Preview == nil || card.Preview.PathRisk != "high" {
		t.Fatalf("a system directory must be a high risk with a second confirmation: double %v risk %v preview %+v", card.Double, card.Risk, card.Preview)
	}
	if res := resultOf(events); !res.IsError || res.ErrCode != CodeDenied {
		t.Fatalf("result %+v", res)
	}
	if _, code, _ := r.sh("alpine", "test -e "+dst); code == 0 {
		t.Fatal("declined, yet the file is on the server")
	}
}

// The local file is changed after the user approved: nothing is sent.
func TestE2EFileChangedAfterApproval(t *testing.T) {
	r := newE2E(t)
	dir := r.workdir("alpine")
	att := r.attach("a.txt", []byte("approved content\n"))
	dst := dir + "/a.txt"
	s := r.session(modelStep{calls: []llm.ToolCall{fileCall("1", map[string]any{"op": "upload", "file": att.ID, "servers": []string{"alpine"}, "remote_path": dst})}}, modelStep{text: "ok"})
	events := r.run(s, "upload", func(Event) bool {
		if err := os.WriteFile(filepath.Join(r.local, "a.txt"), []byte("changed after approval\n"), 0o644); err != nil {
			t.Error(err)
		}
		return true
	})
	if res := resultOf(events); !res.IsError || res.ErrCode != CodeFileChanged {
		t.Fatalf("result %+v", res)
	}
	if _, code, _ := r.sh("alpine", "test -e "+dst); code == 0 {
		t.Fatal("the changed file was sent")
	}
	if _, ok := r.lastProgress("upload"); ok {
		t.Fatal("no transfer should have started")
	}
}

// file.peek: refused at the default level, allowed at L2 with redacted text and a line for the conversation; a
// protected file is refused at every level.
func TestE2EPeekLevelsRedactionAndHardDeny(t *testing.T) {
	r := newE2E(t)
	logAtt := r.attach("db.log", []byte("connect to 203.0.113.41 as deploy\nsecond line\n"))
	env := r.attach(".env", []byte("DB_PASSWORD=abc\n"))
	call := func(id string) modelStep {
		return modelStep{calls: []llm.ToolCall{fileCall("1", map[string]any{"op": "peek", "file": id})}}
	}

	events := r.run(r.session(call(logAtt.ID), modelStep{text: "ok"}), "read it", nil)
	if res := resultOf(events); !res.IsError || res.ErrCode != CodeNotPermitted {
		t.Fatalf("level L1 must be refused: %+v", res)
	}
	if err := r.set.SetLevel(logAtt.ID, files.L2); err != nil {
		t.Fatal(err)
	}
	s := r.session(call(logAtt.ID), modelStep{text: "ok"})
	events = r.run(s, "read it", nil)
	res := resultOf(events)
	if res.IsError || !strings.Contains(res.Summary, "db.log") {
		t.Fatalf("result %+v", res)
	}
	var note string
	r.mu.Lock()
	for _, p := range r.progress {
		if p.Note != "" {
			note = p.Note
		}
	}
	r.mu.Unlock()
	if !strings.Contains(note, "db.log") || !strings.Contains(note, "2") {
		t.Fatalf("the conversation must be told how many lines went to the model: %q", note)
	}
	got := toolContent(s, "1")
	if strings.Contains(got, "203.0.113.41") || !strings.Contains(got, "connect to") {
		t.Fatalf("the model got %q", got)
	}

	if err := r.set.SetLevel(env.ID, files.L2); err == nil {
		t.Fatal("a protected file must not be openable")
	}
	events = r.run(r.session(call(env.ID), modelStep{text: "ok"}), "read .env", nil)
	if res := resultOf(events); !res.IsError || res.ErrCode != CodeNotPermitted {
		t.Fatalf("a protected file must be refused: %+v", res)
	}
}

// A local path is not an attachment: refused, nothing is sent.
func TestE2ELocalPathRefused(t *testing.T) {
	r := newE2E(t)
	r.attach("x.txt", []byte("x\n"))
	dir := r.workdir("alpine")
	s := r.session(modelStep{calls: []llm.ToolCall{fileCall("1", map[string]any{"op": "upload", "file": "/etc/hostname", "servers": []string{"alpine"}, "remote_path": dir + "/h"})}}, modelStep{text: "ok"})
	events := r.run(s, "upload /etc/hostname", nil)
	if _, asked := confirmOf(events); asked {
		t.Fatal("a local path must not even be offered for approval")
	}
	if res := resultOf(events); !res.IsError || res.ErrCode != CodeBadArgs {
		t.Fatalf("result %+v", res)
	}
	if _, code, _ := r.sh("alpine", "test -e "+dir+"/h"); code == 0 {
		t.Fatal("sent anyway")
	}
}

// deploy_config: a configuration that does not pass the check is not put in place.
func TestE2EDeployConfigValidationFailureKeepsOldFile(t *testing.T) {
	r := newE2E(t)
	dir := r.workdir("ubuntu")
	dst := dir + "/sshd_config"
	if _, code, err := r.sh("ubuntu", "cp /etc/ssh/sshd_config "+dst); err != nil || code != 0 {
		t.Skipf("no sshd_config on ubuntu: %v", err)
	}
	before, _, _ := r.sh("ubuntu", "sha256sum "+dst)
	good, _, _ := r.sh("ubuntu", "cat "+dst)
	att := r.attach("sshd_config", []byte(good+"\nNoSuchDirective yes\n"))
	s := r.session(modelStep{calls: []llm.ToolCall{fileCall("1", map[string]any{"op": "deploy_config", "file": att.ID, "servers": []string{"ubuntu"}, "remote_path": dst, "config_type": "e2e-sshd"})}}, modelStep{text: "ok"})
	var card Event
	events := r.run(s, "deploy it", func(ev Event) bool { card = ev; return true })
	if card.Preview == nil || card.Preview.Kind != "deploy" || card.Preview.Validate == "" || card.Preview.Rollback == "" || !card.Double {
		t.Fatalf("the deploy card must show the check and the rollback and ask twice: %+v double %v", card.Preview, card.Double)
	}
	if res := resultOf(events); res.IsError {
		t.Fatalf("a failed check is a result, not a crash: %+v", res)
	}
	if !strings.Contains(toolContent(s, "1"), "validate_failed") {
		t.Fatalf("the model must hear the check failed: %q", toolContent(s, "1"))
	}
	after, _, _ := r.sh("ubuntu", "sha256sum "+dst)
	if before != after {
		t.Fatalf("the file on the server changed:\n%s\n%s", before, after)
	}
	if pr, ok := r.lastProgress("deploy"); !ok || pr.State != "failed" {
		t.Fatalf("progress %+v %v", pr, ok)
	}
}

// Cancelling a transfer (what the cancel button of the progress line does) stops it and leaves nothing behind.
func TestE2ECancelTransfer(t *testing.T) {
	r := newE2E(t)
	dir := r.workdir("alpine")
	big := make([]byte, 120<<20)
	rand.Read(big)
	att := r.attach("big.bin", big)
	dst := dir + "/big.bin"
	var once sync.Once
	r.onProg = func(p actions.Progress) {
		if p.Op == "upload" && p.State == "running" && p.Done > 0 && p.Cancel != nil {
			once.Do(p.Cancel)
		}
	}
	s := r.session(modelStep{calls: []llm.ToolCall{fileCall("1", map[string]any{"op": "upload", "file": att.ID, "servers": []string{"alpine"}, "remote_path": dst})}}, modelStep{text: "ok"})
	r.run(s, "upload", nil)
	pr, ok := r.lastProgress("upload")
	if !ok || pr.State != "cancelled" {
		t.Fatalf("progress %+v %v", pr, ok)
	}
	if o, _, _ := r.sh("alpine", "ls -A "+dir); strings.TrimSpace(o) != "" {
		t.Fatalf("the cancelled transfer left %q", o)
	}
}
