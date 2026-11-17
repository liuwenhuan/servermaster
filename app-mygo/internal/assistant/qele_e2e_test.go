package assistant

// End to end, root elevation through the assistant with the real action registry, the real Core and the dev fleet:
// non-root key users with passwordless sudo on all four containers (user qelenopw) and, on the ubuntu container's extra
// sshd (<container ip>:2222), a password user qelepw whose sudo needs the password. The password is typed in the chat
// (ask_secret), the server is added during the conversation (ScopeAll), and the built-in "install" template (root:
// true) installs tree on each distro. Skipped when the fleet or the users are not there (see sshx/qele_fleet_test.go).

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/store"
)

const qelePW = `Qe1e-Pw'S3cret "$x`

// qeleExec is an Executor over the real Core: it knows the servers (what the session needs to resolve aliases and hide
// credentials); the actions do the work.
type qeleExec struct {
	Executor
	c *core.Core
}

func (e qeleExec) Servers(ctx context.Context) ([]ServerInfo, error) {
	list, err := e.c.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	var out []ServerInfo
	for _, s := range list {
		r := redact.Server{Alias: s.Alias, User: s.Username, IP: s.Host}
		if t, err := e.c.Resolve(ctx, s.ID); err == nil {
			r.Password = t.Password
		}
		out = append(out, ServerInfo{ID: s.ID, Alias: s.Alias, OS: "linux", Online: true, Redact: r})
	}
	return out, nil
}

// qeleHost is the app's side of the actions: a changed server list is loaded into the Core (and its monitor).
type qeleHost struct {
	e2eHost
	c *core.Core
}

func (h *qeleHost) Reload(ctx context.Context) error { _, err := h.c.Reload(ctx); return err }

type qeleRig struct {
	t    *testing.T
	c    *core.Core
	st   *store.Store
	db   string
	host *qeleHost
	reg  *actions.Registry
	ip   string
	key  string
}

func qeleNew(t *testing.T) *qeleRig {
	t.Helper()
	key, err := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(key); err != nil {
		t.Skip("dev fleet key not found; run dev/fleet/up.sh")
	}
	out, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "vpsm-fleet-ubuntu-1").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		t.Skip("fleet not running")
	}
	db := filepath.Join(t.TempDir(), "qele.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	ctx := context.Background()
	for _, s := range []struct {
		id   string
		port int
	}{{"q-debian", 2201}, {"q-ubuntu", 2202}, {"q-rocky", 2203}, {"q-alpine", 2204}} {
		if err := st.SaveServer(ctx, store.Server{ID: s.id, Alias: s.id, Host: "127.0.0.1", Port: s.port, Username: "qelenopw", AuthType: "key", KeyPath: key}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	r := &qeleRig{t: t, c: c, st: st, db: db, host: &qeleHost{c: c}, ip: strings.TrimSpace(string(out)), key: key}
	if _, err := r.sh("q-alpine", "id -un", false); err != nil {
		t.Skipf("fleet user qelenopw not reachable: %v", err)
	}
	r.reg = actions.Default(&actions.Env{Core: c, Host: r.host})
	return r
}

// sh runs a command on a server (as root through Elevate when asked) and returns the combined output.
func (r *qeleRig) sh(id, cmd string, root bool) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tg, err := r.c.Resolve(ctx, id)
	if err != nil {
		return "", err
	}
	res, err := r.c.Pool.Exec(ctx, tg, "sh -c "+qeleQuote(cmd), nil, nil)
	if root {
		// plain sudo -n: only used for passwordless users in the cleanup
		res, err = r.c.Pool.Exec(ctx, tg, "sudo -n sh -c "+qeleQuote(cmd), nil, nil)
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(res.Stdout) + string(res.Stderr)), nil
}

func qeleQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// waitFamily waits until the monitor knows the package family of the servers (run_template picks the script by it).
func (r *qeleRig) waitFamily(ids ...string) {
	r.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for _, id := range ids {
		if list, err := r.st.Servers(context.Background()); err == nil {
			for _, sv := range list {
				if sv.Alias == id {
					id = sv.ID
				}
			}
		}
		for {
			if sn, ok := r.c.Monitor.Snapshot(id); ok && sn.Sysinfo != nil && sn.Sysinfo.PkgFamily() != "" {
				break
			}
			if time.Now().After(deadline) {
				sn, _ := r.c.Monitor.Snapshot(id)
				r.t.Skipf("the monitor did not identify %s in time: status %v reasons %v", id, sn.Status, sn.Reasons)
			}
			r.c.Monitor.Refresh(id)
			time.Sleep(500 * time.Millisecond)
		}
	}
}

type qeleTurn struct {
	events  []Event
	confirm []Event
	secrets []string
}

// drive runs one turn; secret answers every ask_secret, approve every confirmation (called before approving).
func (r *qeleRig) drive(s *Session, text, secret string, approve func(Event) bool) qeleTurn {
	r.t.Helper()
	var tr qeleTurn
	for ev := range s.Turn(context.Background(), text) {
		tr.events = append(tr.events, ev)
		switch ev.Kind {
		case EvConfirm:
			tr.confirm = append(tr.confirm, ev)
			s.Approve(ev.ConfirmID, approve == nil || approve(ev))
		case EvSecret:
			tr.secrets = append(tr.secrets, ev.Text)
			s.ProvideSecret(ev.ConfirmID, secret, secret != "")
		case EvError:
			r.t.Fatalf("turn failed: %v", ev.Err)
		}
	}
	return tr
}

func (r *qeleRig) session(steps ...modelStep) (*Session, *fakeModel) {
	r.t.Helper()
	m := &fakeModel{t: r.t, steps: steps}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: m, Executor: qeleExec{c: r.c}, Actions: r.reg, Store: r.st})
	if err != nil {
		r.t.Fatal(err)
	}
	return s, m
}

func qeleCall(id, name string, args map[string]any) llm.ToolCall {
	b, _ := json.Marshal(args)
	return toolCall(id, name, string(b))
}

// The install template needs root: a non-root login with passwordless sudo installs tree on all four distros through
// the assistant's ops.run_template, after the user approved; nothing but the root-owned package is left to check.
func TestQeleAssistantInstallAsNonRootOnEveryDistro(t *testing.T) {
	r := qeleNew(t)
	ids := []string{"q-debian", "q-ubuntu", "q-rocky", "q-alpine"}
	r.waitFamily(ids...)
	cleanup := func() {
		for _, id := range ids {
			r.sh(id, "(apt-get remove -y -qq tree || dnf remove -y -q tree || apk del tree) >/dev/null 2>&1; true", true)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	s, _ := r.session(
		modelStep{calls: []llm.ToolCall{qeleCall("1", "ops", map[string]any{"op": "run_template", "template": "install", "servers": ids, "params": map[string]any{"包名": "tree"}})}},
		modelStep{text: "done"})
	var card Event
	tr := r.drive(s, "install tree everywhere", "", func(ev Event) bool { card = ev; return true })
	if card.ConfirmID == "" {
		t.Fatalf("installing needed no approval: %+v", tr.events)
	}
	res := resultOf(tr.events)
	if res.IsError {
		t.Fatalf("tool error: %+v", res)
	}
	for _, id := range ids {
		out, _ := r.sh(id, "dpkg -s tree 2>/dev/null | grep -q 'Status: install ok' && echo pkg-ok || rpm -q tree 2>/dev/null || apk info -e tree", false)
		if !strings.Contains(out, "pkg-ok") && !strings.Contains(out, "tree") {
			t.Errorf("%s: tree was not installed (the template ran without root?): %q\ntool result: %.800s", id, out, res.Summary)
		}
	}
}

// ScopeAll: the password is typed in the chat, a server is added in the middle of the conversation, and a root template
// runs on it through sudo with that password; the password reaches neither the model, the audit, the stored history nor
// any text the user sees.
func TestQeleAssistantAddServerThenElevateWithPassword(t *testing.T) {
	r := qeleNew(t)
	// the account's password is set by the test (the fleet setup uses another one)
	if out, err := exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "sh", "-c", "id qelepw >/dev/null && echo 'qelepw:'"+qeleQuote(qelePW)+" | chpasswd").CombinedOutput(); err != nil {
		t.Skipf("qelepw is not set up: %v %s", err, out)
	}
	t.Cleanup(func() {
		exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "sh", "-c", "(apt-get remove -y -qq tree >/dev/null 2>&1; true)").Run()
	})
	exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "sh", "-c", "apt-get remove -y -qq tree >/dev/null 2>&1; true").Run()

	s, m := r.session(
		modelStep{calls: []llm.ToolCall{qeleCall("1", "ask_secret", map[string]any{"prompt": "password of qelepw"})}},
		modelStep{calls: []llm.ToolCall{qeleCall("2", "server", map[string]any{"op": "add", "alias": "q-pw", "host": r.ip, "port": 2222, "username": "qelepw", "auth_type": "password", "password": "‹SECRET_1›"})}},
		modelStep{calls: []llm.ToolCall{qeleCall("3", "ops", map[string]any{"op": "run_template", "template": "install", "servers": []string{"q-pw"}, "params": map[string]any{"包名": "tree"}})}},
		modelStep{text: "installed"})
	var approvals []string
	tr := r.drive(s, "add qelepw and install tree", qelePW, func(ev Event) bool {
		approvals = append(approvals, ev.Command+" | "+ev.Reason)
		t.Logf("card %d: %s", len(approvals), ev.Command)
		if strings.Contains(ev.Command, "install") || strings.Contains(ev.Command, "安装") || strings.Contains(ev.Command, "apt") {
			// the family of the new server is learned by the monitor; the template picks its script by it
			r.waitFamily("q-pw")
		}
		return true
	})
	if len(tr.secrets) != 1 {
		t.Fatalf("secret prompts: %v", tr.secrets)
	}
	for _, ev := range tr.events {
		if ev.Kind == EvToolResult && ev.IsError {
			t.Fatalf("tool %s failed: %s (%s)", ev.Name, ev.Summary, ev.ErrCode)
		}
	}
	// the scope grew: no "outside this session's scope" and the root script really ran as root with sudo
	out, err := exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "sh", "-c", "dpkg -s tree | grep 'Status: install ok'").CombinedOutput()
	if err != nil {
		t.Fatalf("tree not installed on the ubuntu container (root template did not run as root): %s\nevents: %+v\napprovals: %v", out, tr.events, approvals)
	}

	// the password must not be in: anything sent to the model, any event text, the actions' audit, the database file
	var all strings.Builder
	for _, sm := range s.Sent() {
		all.WriteString(sm.Content + sm.Tools)
	}
	for _, ev := range tr.events {
		all.WriteString(ev.Text + ev.Command + ev.Reason + ev.Summary)
	}
	r.host.mu.Lock()
	for _, e := range r.host.events {
		b, _ := json.Marshal(e)
		all.Write(b)
	}
	r.host.mu.Unlock()
	_ = m
	if strings.Contains(all.String(), qelePW) || strings.Contains(all.String(), "S3cret") {
		t.Fatalf("the password is in the conversation, an event or the audit")
	}
	r.st.Close()
	for _, f := range []string{r.db, r.db + "-wal", r.db + "-shm"} {
		if b, err := os.ReadFile(f); err == nil && (strings.Contains(string(b), "S3cret") || strings.Contains(string(b), qelePW)) {
			t.Errorf("the password is on disk in %s", filepath.Base(f))
		}
	}
}

var _ sync.Mutex
