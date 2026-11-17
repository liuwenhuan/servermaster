package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// factResolver is a FileResolver on a real files.Set.
type factResolver struct{ set *files.Set }

func (r factResolver) Input(_ context.Context, id string) (string, error) { return r.set.PathFor(id) }
func (r factResolver) Output(context.Context, string) (string, error) {
	return "", errors.New("no dialog")
}
func (r factResolver) FileSet() *files.Set { return r.set }

// factRig is an environment with attachments and fake transfers.
type factRig struct {
	t        *testing.T
	env      *Env
	host     *fakeHost
	set      *files.Set
	dir      string
	reg      *Registry
	mu       sync.Mutex
	puts     []string // "server:dst"
	runs     []string
	pipes    []string
	deploy   []string
	dirs     []string
	asked    []Request
	failOn   map[string]bool   // server alias whose transfer fails
	links    map[string]string // symbolic links of the fake servers: literal path -> real path
	loops    map[string]bool   // paths that loop
	noRsv    map[string]bool   // paths that cannot be resolved
	nResolve int
}

func newFactRig(t *testing.T) *factRig {
	t.Helper()
	env, host, _ := testEnv(t)
	r := &factRig{t: t, env: env, host: host, set: files.NewSet(files.DefaultLimits()), dir: t.TempDir(), failOn: map[string]bool{}}
	r.reg = Default(env)
	r.links, r.loops, r.noRsv = map[string]string{}, map[string]bool{}, map[string]bool{}
	oldRemote, oldOps, oldResolve := factRemote, factOps, factResolve
	t.Cleanup(func() { factRemote, factOps, factResolve = oldRemote, oldOps, oldResolve })
	factResolve = func(_ context.Context, _ transfer.Remote, p string, _ bool) (transfer.Resolved, error) {
		r.mu.Lock()
		r.nResolve++
		r.mu.Unlock()
		switch {
		case r.loops[p]:
			return transfer.Resolved{}, transfer.ErrLinkLoop
		case r.noRsv[p]:
			return transfer.Resolved{}, fmt.Errorf("%w: boom", transfer.ErrResolve)
		}
		if real, ok := r.links[p]; ok {
			return transfer.Resolved{Path: real, Linked: true, Hops: 1}, nil
		}
		return transfer.Resolved{Path: path.Clean(p)}, nil
	}
	factRemote = func(_ context.Context, e *Env, id string) (transfer.Remote, error) { return fakeRemote{id}, nil }
	factOps.Put = func(_ context.Context, rem transfer.Remote, src transfer.Source, dst string, o transfer.PutOptions) (transfer.PutResult, error) {
		id := rem.(fakeRemote).id
		r.mu.Lock()
		r.puts = append(r.puts, id+":"+dst)
		r.mu.Unlock()
		if r.failOn[id] {
			return transfer.PutResult{}, errors.New("connection refused")
		}
		return transfer.PutResult{Path: dst, SHA256: o.WantSHA256, Bytes: src.Size, Method: "sftp"}, nil
	}
	factOps.PutDir = func(_ context.Context, rem transfer.Remote, local, dst string, o transfer.DirOptions) (transfer.DirPlan, error) {
		r.mu.Lock()
		r.dirs = append(r.dirs, rem.(fakeRemote).id+":"+dst)
		r.mu.Unlock()
		return transfer.DirPlan{Files: 2, Bytes: 10}, nil
	}
	factOps.Run = func(_ context.Context, rem transfer.Remote, src transfer.Source, o transfer.RunOptions) (transfer.RunResult, error) {
		r.mu.Lock()
		r.runs = append(r.runs, rem.(fakeRemote).id+":"+o.Interpreter)
		r.mu.Unlock()
		return transfer.RunResult{Stdout: []byte("done\n"), SHA256: o.WantSHA256}, nil
	}
	factOps.Pipe = func(_ context.Context, rem transfer.Remote, src transfer.Source, cmd string, o transfer.PipeOptions) (transfer.RunResult, error) {
		r.mu.Lock()
		r.pipes = append(r.pipes, rem.(fakeRemote).id+":"+cmd)
		r.mu.Unlock()
		return transfer.RunResult{Stdout: []byte("ok")}, nil
	}
	factOps.Deploy = func(_ context.Context, rem transfer.Remote, src transfer.Source, dst string, o transfer.DeployOptions) (transfer.DeployResult, error) {
		r.mu.Lock()
		r.deploy = append(r.deploy, rem.(fakeRemote).id+":"+dst+":"+o.Type)
		r.mu.Unlock()
		return transfer.DeployResult{Path: dst, Type: o.Type, Validated: o.Type != "", Status: "ok", Replaced: true, Reloaded: true}, nil
	}
	return r
}

type fakeRemote struct{ id string }

func (fakeRemote) Exec(context.Context, string, []byte, bool) (transfer.ExecResult, error) {
	return transfer.ExecResult{}, nil
}
func (fakeRemote) ExecIO(context.Context, string, io.Reader, io.Writer, bool) (transfer.ExecResult, error) {
	return transfer.ExecResult{}, nil
}
func (fakeRemote) OpenSFTP(context.Context) (transfer.SFTP, error) { return nil, transfer.ErrNoSFTP }
func (fakeRemote) Windows() bool                                   { return false }

func (r *factRig) write(name, content string) string {
	r.t.Helper()
	p := filepath.Join(r.dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
	return p
}

// attach adds a file and returns its id.
func (r *factRig) attach(name, content string) string {
	r.t.Helper()
	added, errs := r.set.Add(r.write(name, content))
	if len(errs) > 0 {
		r.t.Fatal(errs[0])
	}
	return added[0].ID
}

func (r *factRig) call(source, name string, args map[string]any) (Result, error) {
	r.t.Helper()
	raw, _ := json.Marshal(args)
	c := Caller{Source: source, Files: factResolver{r.set},
		Redact:  func(s string) string { return strings.ReplaceAll(s, "hunter2", "‹SECRET_1›") },
		Approve: func(_ context.Context, q Request) error { r.asked = append(r.asked, q); return nil }}
	return r.reg.Call(context.Background(), c, name, raw)
}

func (r *factRig) lastAsked() Request {
	r.t.Helper()
	if len(r.asked) == 0 {
		r.t.Fatal("nothing was asked")
	}
	return r.asked[len(r.asked)-1]
}

func TestFactListInspectPeek(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("app.log", "2026-01-01 10:00:00 INFO start\n2026-01-01 10:00:01 ERROR password=hunter2 failed\n2026-01-01 10:00:02 INFO end\n")

	res, err := r.call("assistant", "file.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if !strings.Contains(string(b), `"name":"app.log"`) || strings.Contains(string(b), r.dir) {
		t.Fatalf("list should name the file and not its folder: %s", b)
	}
	if _, err := r.call("assistant", "file.inspect", map[string]any{"file": id}); err != nil {
		t.Fatal(err)
	}
	// L1 only: peek is refused
	_, err = r.call("assistant", "file.peek", map[string]any{"file": id})
	if Code(err) != "not_permitted" {
		t.Fatalf("peek at L1 must be refused, got %v", err)
	}
	if err := r.set.SetLevel(id, files.L2); err != nil {
		t.Fatal(err)
	}
	res, err = r.call("assistant", "file.peek", map[string]any{"file": id, "grep": []any{"error"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(res.Data)
	if strings.Contains(string(b), "hunter2") || !strings.Contains(string(b), "SECRET_1") {
		t.Fatalf("the text must be redacted before it is returned: %s", b)
	}
	if !res.Content || !strings.Contains(res.Summary, "app.log") {
		t.Fatalf("summary %q content=%v", res.Summary, res.Content)
	}
}

func TestFactPeekRefusals(t *testing.T) {
	r := newFactRig(t)
	key := r.attach(".env", "TOKEN=abcdef123456\n")
	if _, err := r.call("assistant", "file.peek", map[string]any{"file": key}); Code(err) != "not_permitted" {
		t.Fatalf("a protected file must be refused: %v", err)
	}
	if err := r.set.SetLevel(key, files.L3); err == nil {
		t.Fatal("a protected file cannot be opened to L3")
	}
	// a path instead of an id
	if _, err := r.call("assistant", "file.peek", map[string]any{"file": "/etc/passwd"}); Code(err) != "bad_args" {
		t.Fatalf("a local path must be refused for the assistant: %v", err)
	}
	// no redaction available: an assistant call is refused
	id := r.attach("a.txt", "hello\n")
	_ = r.set.SetLevel(id, files.L2)
	raw, _ := json.Marshal(map[string]any{"file": id})
	c := Caller{Source: "assistant", Files: factResolver{r.set}}
	if _, err := r.reg.Call(context.Background(), c, "file.peek", raw); Code(err) != "not_permitted" {
		t.Fatalf("no redactor: %v", err)
	}
}

func TestFactUploadApprovalAndHashBinding(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("site.conf", "server { listen 80; }\n")
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/srv/www/"}); err != nil {
		t.Fatal(err)
	}
	q := r.lastAsked()
	if q.Level != risk.Medium || q.Preview == nil || q.Preview.Kind != "upload" {
		t.Fatalf("level %v preview %+v", q.Level, q.Preview)
	}
	pf := q.Preview.Files[0]
	if pf.Name != "site.conf" || len(pf.SHA256) != 64 || pf.Lines != 1 || len(pf.Head) == 0 || q.Preview.RemotePath != "/srv/www/site.conf" {
		t.Fatalf("preview file %+v path %q", pf, q.Preview.RemotePath)
	}
	if !strings.Contains(q.Describe, "site.conf") || !strings.Contains(q.Describe, pf.SHA256[:12]) {
		t.Fatalf("describe %q", q.Describe)
	}
	if len(r.puts) != 1 || r.puts[0] != "web-1:/srv/www/site.conf" {
		t.Fatalf("puts %v", r.puts)
	}
	if strings.Contains(r.dir, "x") && strings.Contains(q.Describe, r.dir) {
		t.Fatal("the approval text must not carry the local folder")
	}

	// a system folder is high; so is overwriting
	r.asked = nil
	r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/etc/app/site.conf"})
	if r.lastAsked().Level != risk.High || r.lastAsked().Preview.PathRisk != "high" {
		t.Fatalf("a system folder must be high: %v", r.lastAsked().Level)
	}
	r.asked = nil
	r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/srv/x.conf", "overwrite": true})
	if q := r.lastAsked(); q.Level != risk.High || !q.Preview.Overwrite {
		t.Fatalf("overwrite must be high: %v", q.Level)
	}

	// the file changes between the question and the answer: the call stops before anything is sent
	r.puts, r.asked = nil, nil
	raw, _ := json.Marshal(map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/srv/y.conf"})
	c := Caller{Source: "assistant", Files: factResolver{r.set}, Approve: func(context.Context, Request) error {
		return os.WriteFile(filepath.Join(r.dir, "site.conf"), []byte("server { listen 8080; }\n"), 0o644)
	}}
	_, err := r.reg.Call(context.Background(), c, "file.upload", raw)
	if Code(err) != "changed" || len(r.puts) != 0 {
		t.Fatalf("a changed file must stop the call (err %v, puts %v)", err, r.puts)
	}
}

func TestFactUploadDefaultsAndRefusals(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("a.bin", "x")
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}}); err != nil {
		t.Fatal(err)
	}
	if r.puts[0] != "web-1:/tmp/servermaster-upload/a.bin" {
		t.Fatalf("default folder: %v", r.puts)
	}
	for name, args := range map[string]map[string]any{
		"relative": {"file": id, "servers": []any{"web-1"}, "remote_path": "x/y"},
		"mode":     {"file": id, "servers": []any{"web-1"}, "remote_path": "/tmp/q", "mode": "4755"},
		"server":   {"file": id, "servers": []any{"nope"}},
		"noid":     {"file": "f99", "servers": []any{"web-1"}},
	} {
		if _, err := r.call("assistant", "file.upload", args); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestFactDirectoryUpload(t *testing.T) {
	r := newFactRig(t)
	d := filepath.Join(r.dir, "site")
	os.MkdirAll(filepath.Join(d, ".git"), 0o755)
	os.WriteFile(filepath.Join(d, "index.html"), []byte("hi"), 0o644)
	os.WriteFile(filepath.Join(d, ".git", "config"), []byte("x"), 0o644)
	added, errs := r.set.Add(d)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	// PlanDir is real; PutDir is the fake
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": added[0].ID, "servers": []any{"web-1"}, "remote_path": "/srv/site"}); err != nil {
		t.Fatal(err)
	}
	q := r.lastAsked()
	if q.Preview.Kind != "upload_dir" || q.Preview.Dir == nil || q.Preview.Dir.Files != 1 || q.Preview.Dir.Excluded < 1 {
		t.Fatalf("dir preview %+v", q.Preview.Dir)
	}
	if len(r.dirs) != 1 {
		t.Fatalf("dirs %v", r.dirs)
	}
}

func TestFactRunRatesTheScript(t *testing.T) {
	r := newFactRig(t)
	ok := r.attach("hello.sh", "#!/bin/sh\necho hi\n")
	bad := r.attach("wipe.sh", "#!/bin/bash\nrm -rf /var/lib/app\n")
	crlf := r.attach("win.sh", "#!/bin/sh\r\necho hi\r\n")
	odd := r.attach("tool.rb", "puts 1\n")

	if _, err := r.call("assistant", "file.run", map[string]any{"file": ok, "servers": []any{"web-1"}}); err != nil {
		t.Fatal(err)
	}
	q := r.lastAsked()
	if q.Level < risk.Medium || q.Preview.Script == nil || q.Preview.Script.Interpreter != "sh" || q.Preview.Script.Lines != 2 {
		t.Fatalf("run preview %+v level %v", q.Preview.Script, q.Level)
	}
	if r.runs[0] != "web-1:sh" {
		t.Fatalf("runs %v", r.runs)
	}

	r.asked = nil
	r.call("assistant", "file.run", map[string]any{"file": bad, "servers": []any{"web-1"}})
	if q := r.lastAsked(); q.Level != risk.High || len(q.Preview.Script.Hits) == 0 {
		t.Fatalf("a script that deletes must be high with a hit: %v %+v", q.Level, q.Preview.Script)
	}

	r.asked = nil
	r.call("assistant", "file.run", map[string]any{"file": crlf, "servers": []any{"web-1"}})
	if q := r.lastAsked(); !q.Preview.Script.CRLF || len(q.Preview.Notes) == 0 {
		t.Fatalf("CRLF must be noted: %+v", q.Preview)
	}

	// an interpreter outside the list is refused, and a script whose interpreter cannot be told needs one
	if _, err := r.call("assistant", "file.run", map[string]any{"file": ok, "servers": []any{"web-1"}, "interpreter": "ruby"}); Code(err) != "bad_args" {
		t.Fatalf("ruby: %v", err)
	}
	if _, err := r.call("assistant", "file.run", map[string]any{"file": odd, "servers": []any{"web-1"}}); Code(err) != "bad_args" {
		t.Fatalf("unknown interpreter: %v", err)
	}
	if _, err := r.call("assistant", "file.run", map[string]any{"file": ok, "servers": []any{"web-1"}, "interpreter": "bash -c 'id'"}); Code(err) != "bad_args" {
		t.Fatalf("injected interpreter: %v", err)
	}

	// root is high
	r.asked = nil
	r.call("assistant", "file.run", map[string]any{"file": ok, "servers": []any{"web-1"}, "root": true})
	if r.lastAsked().Level != risk.High {
		t.Fatal("root must be high")
	}
}

func TestFactPipeAndDeploy(t *testing.T) {
	r := newFactRig(t)
	dump := r.attach("dump.sql", "INSERT INTO t VALUES (1);\n")
	if _, err := r.call("assistant", "file.pipe", map[string]any{"file": dump, "servers": []any{"db-1"}, "command": "mysql mydb"}); err != nil {
		t.Fatal(err)
	}
	if q := r.lastAsked(); q.Level < risk.Medium || q.Preview.Command != "mysql mydb" || q.Preview.Kind != "pipe" {
		t.Fatalf("pipe %+v", q.Preview)
	}
	if r.pipes[0] != "db-1:mysql mydb" {
		t.Fatalf("pipes %v", r.pipes)
	}
	// a file fed to a shell is rated as a script
	sh := r.attach("x.sh", "rm -rf /data\n")
	r.asked = nil
	r.call("assistant", "file.pipe", map[string]any{"file": sh, "servers": []any{"db-1"}, "command": "sh"})
	if q := r.lastAsked(); q.Level != risk.High || q.Preview.Script == nil {
		t.Fatalf("a script piped to sh: %v %+v", q.Level, q.Preview)
	}

	conf := r.attach("nginx.conf", "events {}\n")
	r.asked = nil
	if _, err := r.call("assistant", "file.deploy_config", map[string]any{"file": conf, "servers": []any{"web-1"}, "remote_path": "/etc/nginx/nginx.conf", "root": true}); err != nil {
		t.Fatal(err)
	}
	q := r.lastAsked()
	if q.Level != risk.High || q.Preview.ConfigType != "nginx" || q.Preview.Validate != "nginx -t" || q.Preview.Rollback == "" || q.Preview.Backup == "" {
		t.Fatalf("deploy preview %+v", q.Preview)
	}
	if r.deploy[0] != "web-1:/etc/nginx/nginx.conf:nginx" {
		t.Fatalf("deploy %v", r.deploy)
	}
	// unknown type: allowed but flagged
	r.asked = nil
	r.call("assistant", "file.deploy_config", map[string]any{"file": conf, "servers": []any{"web-1"}, "remote_path": "/opt/app/app.conf"})
	if q := r.lastAsked(); q.Preview.ConfigType != "" || len(q.Preview.Notes) == 0 {
		t.Fatalf("unknown type must be flagged: %+v", q.Preview)
	}
	// the assistant cannot make up a type
	if _, err := r.call("assistant", "file.deploy_config", map[string]any{"file": conf, "servers": []any{"web-1"}, "remote_path": "/etc/x", "config_type": "rm -rf"}); Code(err) != "bad_args" {
		t.Fatalf("made-up type: %v", err)
	}
}

func TestFactCanaryAndPartialFailure(t *testing.T) {
	r := newFactRig(t)
	for i := 0; i < 4; i++ {
		id := "w" + string(rune('a'+i))
		if err := r.env.Core.Store.SaveServer(context.Background(), store.Server{ID: id, Alias: id, Host: "203.0.113.5", Port: 22, Username: "root", AuthType: "password", Sort: 10 + i}); err != nil {
			t.Fatal(err)
		}
	}
	id := r.attach("c.pem", "cert\n")
	all := []any{"web-1", "db-1", "wa", "wb", "wc"}
	r.failOn["web-1"] = true
	res, err := r.call("assistant", "file.upload", map[string]any{"file": id, "servers": all, "remote_path": "/srv/c.pem"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.puts) != 1 {
		t.Fatalf("the first server failed, the others must not run: %v", r.puts)
	}
	b, _ := json.Marshal(res.Data)
	if !strings.Contains(string(b), `"canary":"web-1"`) || !strings.Contains(string(b), "cancelled") {
		t.Fatalf("%s", b)
	}
	r.puts, r.failOn = nil, map[string]bool{}
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": id, "servers": all, "remote_path": "/srv/c.pem"}); err != nil {
		t.Fatal(err)
	}
	if len(r.puts) != 5 {
		t.Fatalf("all five: %v", r.puts)
	}
}

func TestFactExternalPathIsHigh(t *testing.T) {
	r := newFactRig(t)
	p := r.write("e.txt", "data\n")
	raw, _ := json.Marshal(map[string]any{"file": p, "servers": []any{"web-1"}, "remote_path": "/srv/e.txt"})
	var asked []Request
	c := Caller{Source: "mcp", Approve: func(_ context.Context, q Request) error { asked = append(asked, q); return nil }}
	if _, err := r.reg.Call(context.Background(), c, "file.upload", raw); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Level != risk.High || !asked[0].Preview.External {
		t.Fatalf("a path from MCP must be high: %+v", asked)
	}
	if len(r.puts) != 1 {
		t.Fatalf("puts %v", r.puts)
	}
	// the same call from the assistant with a path never reaches Prepare
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": p, "servers": []any{"web-1"}}); Code(err) != "bad_args" {
		t.Fatalf("assistant path: %v", err)
	}
}

func TestFactDiff(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("my.conf", "a=1\nb=2\npassword=hunter2\nd=4\n")
	factOps.Download = func(_ context.Context, rem transfer.Remote, remote, local string, o transfer.DownloadOptions) (transfer.DownloadResult, error) {
		os.WriteFile(local, []byte("a=1\nb=3\npassword=hunter2\nd=4\ne=5\n"), 0o600)
		return transfer.DownloadResult{LocalPath: local, SHA256: strings.Repeat("ab", 32), Bytes: 10}, nil
	}
	res, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/etc/my.conf"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	s := string(b)
	if strings.Contains(s, "differences") || strings.Contains(s, "b=2") {
		t.Fatalf("at L1 only counts are returned: %s", s)
	}
	if !strings.Contains(s, `"lines_only_local":1`) || !strings.Contains(s, `"lines_only_remote":2`) {
		t.Fatalf("counts: %s", s)
	}
	_ = r.set.SetLevel(id, files.L2)
	res, _ = r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/etc/my.conf"})
	b, _ = json.Marshal(res.Data)
	if !strings.Contains(string(b), "b=2") || !strings.Contains(string(b), "b=3") || !res.Content {
		t.Fatalf("at L2 the differing lines are returned: %s", b)
	}
	// a protected file on the server is never compared
	factOps.Download = func(_ context.Context, rem transfer.Remote, remote, local string, o transfer.DownloadOptions) (transfer.DownloadResult, error) {
		os.WriteFile(local, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"), 0o600)
		return transfer.DownloadResult{LocalPath: local, SHA256: strings.Repeat("cd", 32)}, nil
	}
	if _, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/root/k"}); Code(err) != "not_permitted" {
		t.Fatalf("a key on the server: %v", err)
	}
}

func TestFactLineDiff(t *testing.T) {
	d := factLineDiff([]string{"a", "b", "c", "d"}, []string{"a", "x", "c", "d", "e"})
	if d.removed != 1 || d.added != 2 || len(d.hunks) != 2 || d.hunks[0].local != 2 {
		t.Fatalf("%+v", d)
	}
	if d := factLineDiff(nil, []string{"a"}); d.added != 1 || d.removed != 0 {
		t.Fatalf("%+v", d)
	}
}

func TestFactAuditHasNoContent(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("secret.txt", "the launch code is ZXCV-9981\n")
	_ = r.set.SetLevel(id, files.L3)
	if _, err := r.call("assistant", "file.peek", map[string]any{"file": id}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/srv/s.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.call("assistant", "file.pipe", map[string]any{"file": id, "servers": []any{"web-1"}, "command": "wc -l"}); err != nil {
		t.Fatal(err)
	}
	if len(r.host.Events) == 0 {
		t.Fatal("no audit events")
	}
	for _, ev := range r.host.Events {
		all := ev.Args + ev.Detail + ev.Err
		if strings.Contains(all, "ZXCV") || strings.Contains(all, r.dir) {
			t.Fatalf("the audit trail has content or a local folder: %+v", ev)
		}
	}
	var withDetail int
	for _, ev := range r.host.Events {
		if strings.Contains(ev.Detail, `"name":"secret.txt"`) && strings.Contains(ev.Detail, `"sha256"`) {
			withDetail++
		}
	}
	if withDetail < 3 {
		t.Fatalf("name, size and hash must be audited: %d of %d events", withDetail, len(r.host.Events))
	}
}

func TestFactGeneratedAttachmentUploads(t *testing.T) {
	r := newFactRig(t)
	g, err := r.set.AddGenerated("new.conf", []byte("listen 81;\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": g.ID, "servers": []any{"web-1"}, "remote_path": "/srv/new.conf"}); err != nil {
		t.Fatal(err)
	}
	if q := r.lastAsked(); !q.Preview.Files[0].Generated || q.Preview.Files[0].Head[0] != "listen 81;" {
		t.Fatalf("%+v", q.Preview.Files[0])
	}
}
