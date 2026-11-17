package actions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// dlcResolver is a FileResolver whose save dialog answers with a fixed place (or a refusal).
type dlcResolver struct {
	set     *files.Set
	out     string
	outErr  error
	mu      sync.Mutex
	suggest []string
}

func (r *dlcResolver) Input(_ context.Context, id string) (string, error) { return r.set.PathFor(id) }
func (r *dlcResolver) Output(_ context.Context, suggest string) (string, error) {
	r.mu.Lock()
	r.suggest = append(r.suggest, suggest)
	r.mu.Unlock()
	return r.out, r.outErr
}
func (r *dlcResolver) FileSet() *files.Set { return r.set }

type dlcRig struct {
	*factRig
	res      *dlcResolver
	progress []Progress
	downs    []string // "server:remote->local"
	probe    func(p string) (int64, []byte, error)
	down     func(ctx context.Context, remotePath, local string) (transfer.DownloadResult, error)
}

func newDlcRig(t *testing.T) *dlcRig {
	t.Helper()
	d := &dlcRig{factRig: newFactRig(t)}
	d.res = &dlcResolver{set: d.set, out: filepath.Join(t.TempDir(), "chosen.conf")}
	d.probe = func(string) (int64, []byte, error) { return 11, []byte("hello world"), nil }
	d.down = func(_ context.Context, _, local string) (transfer.DownloadResult, error) {
		if err := os.WriteFile(local, []byte("hello world"), 0o644); err != nil {
			return transfer.DownloadResult{}, err
		}
		return transfer.DownloadResult{LocalPath: local, SHA256: "ab", Bytes: 11}, nil
	}
	oldProbe := dlcProbe
	t.Cleanup(func() { dlcProbe = oldProbe })
	dlcProbe = func(_ context.Context, _ transfer.Remote, p string, _ bool) (int64, []byte, error) { return d.probe(p) }
	factOps.Download = func(ctx context.Context, rem transfer.Remote, remotePath, local string, o transfer.DownloadOptions) (transfer.DownloadResult, error) {
		d.mu.Lock()
		d.downs = append(d.downs, rem.(fakeRemote).id+":"+remotePath+"->"+local)
		d.mu.Unlock()
		if o.Progress != nil {
			o.Progress(transfer.Progress{Sent: 5, Total: 11})
		}
		return d.down(ctx, remotePath, local)
	}
	if err := d.env.Core.Store.SetSetting(context.Background(), DownloadDirSetting, filepath.Join(t.TempDir(), "dl")); err != nil {
		t.Fatal(err)
	}
	return d
}

func (d *dlcRig) callAs(source, name string, args map[string]any) (Result, error) {
	d.t.Helper()
	raw, _ := json.Marshal(args)
	c := Caller{Source: source, Files: d.res,
		Progress: func(p Progress) { d.mu.Lock(); d.progress = append(d.progress, p); d.mu.Unlock() },
		Approve:  func(_ context.Context, q Request) error { d.asked = append(d.asked, q); return nil }}
	return d.reg.Call(context.Background(), c, name, raw)
}

func (d *dlcRig) genOf() *GenFile {
	for _, p := range d.progress {
		if p.Gen != nil {
			return p.Gen
		}
	}
	return nil
}

const dlcNginx = "events {}\nhttp {\n  server {\n    listen 80;\n    location / { return 200 'ok'; }\n  }\n}\n"

func TestDlcCreateThenDeploy(t *testing.T) {
	d := newDlcRig(t)
	res, err := d.callAs("assistant", "file.create", map[string]any{"name": "nginx.conf", "content": dlcNginx})
	if err != nil {
		t.Fatal(err)
	}
	g := d.genOf()
	if g == nil || g.ID != "f1" || g.Name != "nginx.conf" || g.Size != int64(len(dlcNginx)) || !strings.Contains(g.Preview, "listen 80") {
		t.Fatalf("the interface was not told about the card: %+v", g)
	}
	att, ok := d.set.Get("f1")
	if !ok || !att.Generated || att.Path != "" {
		t.Fatalf("it must be a generated attachment without a path: %+v", att)
	}
	if c, _ := d.set.Content("f1"); string(c) != dlcNginx {
		t.Fatal("content lost")
	}
	b, _ := json.Marshal(res.Data)
	if strings.Contains(string(b), "listen") || !strings.Contains(string(b), `"id":"f1"`) {
		t.Fatalf("the result is the id and the facts, not the text: %s", b)
	}
	if _, ok := res.Data.(map[string]any)["warning"]; ok {
		t.Fatal("no warning for a plain config")
	}
	// the audit trail has the size, not the text
	for _, ev := range d.host.Events {
		if strings.Contains(ev.Args, "listen") {
			t.Fatalf("the audit args hold the file text: %s", ev.Args)
		}
	}
	if last := d.host.Events[len(d.host.Events)-1]; !strings.Contains(last.Args, "bytes") {
		t.Fatalf("audit args: %s", last.Args)
	}

	// it goes straight into file.deploy_config and file.upload
	if _, err := d.callAs("assistant", "file.deploy_config", map[string]any{"file": "f1", "servers": []any{"web-1"}, "remote_path": "/etc/nginx/nginx.conf"}); err != nil {
		t.Fatal(err)
	}
	if len(d.deploy) != 1 || d.deploy[0] != "web-1:/etc/nginx/nginx.conf:nginx" {
		t.Fatalf("deploy: %v", d.deploy)
	}
	pv := d.lastAsked().Preview
	if pv == nil || len(pv.Files) != 1 || !pv.Files[0].Generated || pv.Files[0].Name != "nginx.conf" {
		t.Fatalf("the approval must show the generated file: %+v", pv)
	}
	if _, err := d.callAs("assistant", "file.upload", map[string]any{"file": "f1", "servers": []any{"web-1"}, "remote_path": "/tmp/x/"}); err != nil {
		t.Fatal(err)
	}
	if len(d.puts) != 1 {
		t.Fatalf("puts: %v", d.puts)
	}
}

func TestDlcCreateRefusalsAndWarning(t *testing.T) {
	d := newDlcRig(t)
	bad := []map[string]any{
		{"name": "", "content": "x"},
		{"name": "a.txt", "content": ""},
		{"name": "big.txt", "content": strings.Repeat("x", dlcMaxCreate+1)},
		{"name": "bin", "content": "a\x00b"},
	}
	for i, args := range bad {
		if _, err := d.callAs("assistant", "file.create", args); Code(err) != "bad_args" {
			t.Errorf("case %d: %v", i, err)
		}
	}
	if len(d.set.List()) != 0 {
		t.Fatal("a refused file was kept")
	}
	// a private key in the text: still created, with a warning to the model and a note for the user
	res, err := d.callAs("assistant", "file.create", map[string]any{"name": "deploy.sh", "content": "echo hi\n-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.Data.(map[string]any)["warning"]; !ok {
		t.Fatalf("expected a warning: %+v", res.Data)
	}
	found := false
	for _, p := range d.progress {
		found = found || strings.Contains(p.Note, "deploy.sh")
	}
	if !found {
		t.Fatal("the user got no note")
	}
	// a name with a folder is only a name
	if _, err := d.callAs("assistant", "file.create", map[string]any{"name": "../../etc/passwd", "content": "x"}); err != nil {
		t.Fatal(err)
	}
	if att, _ := d.set.Get("f2"); strings.Contains(att.Name, "/") {
		t.Fatalf("name %q", att.Name)
	}
}

func TestDlcDownloadWithSaveDialog(t *testing.T) {
	d := newDlcRig(t)
	res, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/etc/nginx/nginx.conf", "save_to": "@save"})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.res.suggest; len(got) != 1 || got[0] != "nginx.conf" {
		t.Fatalf("the dialog should suggest the remote file name: %v", got)
	}
	if len(d.downs) != 1 || d.downs[0] != "web-1:/etc/nginx/nginx.conf->"+d.res.out {
		t.Fatalf("downloads: %v", d.downs)
	}
	if b, err := os.ReadFile(d.res.out); err != nil || string(b) != "hello world" {
		t.Fatalf("the file: %v %q", err, b)
	}
	q := d.lastAsked()
	if q.Level != risk.High || q.Preview == nil || q.Preview.Kind != "download" || q.Preview.PathRisk != "high" {
		t.Fatalf("a system folder is high risk and has a preview: %v %+v", q.Level, q.Preview)
	}
	b, _ := json.Marshal(res.Data)
	if strings.Contains(string(b), filepath.Dir(d.res.out)) || !strings.Contains(string(b), `"path":"chosen.conf"`) {
		t.Fatalf("the model must not learn the local folder: %s", b)
	}
	// progress lines exist for the interface
	running := false
	for _, p := range d.progress {
		running = running || p.Op == "download" && p.Name == "nginx.conf" && p.Cancel != nil
	}
	if !running {
		t.Fatal("no progress line")
	}
	// the user cancelling the dialog stops everything
	d.res.outErr = errors.New("cancelled")
	d.downs = nil
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/var/log/a.log", "save_to": "@save"}); Code(err) != "denied" || len(d.downs) != 0 {
		t.Fatalf("cancelled dialog: %v downs=%v", err, d.downs)
	}
}

func TestDlcAssistantCannotNameALocalPath(t *testing.T) {
	d := newDlcRig(t)
	for _, p := range []string{"/home/alice/x.conf", "~/x", "../x", "f1"} {
		_, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/var/log/a.log", "save_to": p})
		if Code(err) != "bad_args" {
			t.Errorf("save_to %q: %v", p, err)
		}
	}
	if len(d.downs) != 0 || len(d.asked) != 0 {
		t.Fatal("nothing may be asked or fetched")
	}
	// an external caller (CLI) may name a path, and that is high risk
	local := filepath.Join(t.TempDir(), "o.log")
	if _, err := d.callAs("cli", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/var/log/a.log", "save_to": local}); err != nil {
		t.Fatal(err)
	}
	if q := d.lastAsked(); q.Level != risk.High {
		t.Fatalf("a local path from outside is high risk: %v", q.Level)
	}
	// ... and an existing file is not replaced unless overwrite
	if _, err := d.callAs("cli", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/var/log/a.log", "save_to": local}); err == nil {
		// the entry fails inside the result, not the call
		t.Log("entry level failure expected")
	}
	if b, _ := os.ReadFile(local); string(b) != "hello world" {
		t.Fatal("file changed")
	}
}

func TestDlcDownloadRefusesKeysAndCredentials(t *testing.T) {
	d := newDlcRig(t)
	for _, p := range []string{"/root/.ssh/id_ed25519", "/home/u/.ssh/id_rsa", "/srv/app/.env", "/etc/shadow", "/home/u/.aws/credentials"} {
		if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": p, "save_to": "@save"}); Code(err) != "not_permitted" {
			t.Errorf("%s: %v", p, err)
		}
	}
	// by content: an innocent name with a private key inside
	d.probe = func(string) (int64, []byte, error) {
		return 400, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nxx\n"), nil
	}
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/srv/backup/notes.txt", "save_to": "@save"}); Code(err) != "not_permitted" {
		t.Fatalf("content check: %v", err)
	}
	if len(d.downs) != 0 || len(d.asked) != 0 {
		t.Fatal("a refused file must not even be asked about")
	}
}

func TestDlcDownloadSizeLimitAndMissingFile(t *testing.T) {
	d := newDlcRig(t)
	d.probe = func(string) (int64, []byte, error) { return 300 << 20, []byte("x"), nil }
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/srv/big.bin", "save_to": "@save"}); Code(err) != "bad_args" {
		t.Fatalf("over the default 200 MB: %v", err)
	}
	if err := d.env.Core.Store.SetSetting(context.Background(), "files.max_file_mb", "500"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/srv/big.bin", "save_to": "@save"}); err != nil {
		t.Fatalf("with the limit raised: %v", err)
	}
	if q := d.lastAsked(); q.Level != risk.High {
		t.Fatalf("a big file is high risk: %v", q.Level)
	}
	d.probe = func(string) (int64, []byte, error) { return 0, nil, errors.New("not a regular file on the server") }
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/srv/none", "save_to": "@save"}); Code(err) != "bad_args" {
		t.Fatalf("missing: %v", err)
	}
}

func TestDlcDownloadFolderOneSubfolderPerServer(t *testing.T) {
	d := newDlcRig(t)
	dir := d.env.Core.Store.Setting(context.Background(), DownloadDirSetting, "")
	args := map[string]any{"servers": []any{"web-1", "db-1"}, "remote_path": "/var/log/app.log"}
	res, err := d.callAs("assistant", "file.download", args)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"web-1", "db-1"} {
		if _, err := os.Stat(filepath.Join(dir, s, "app.log")); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	b, _ := json.Marshal(res.Data)
	if strings.Contains(string(b), `"status":"failed"`) {
		t.Fatalf("%s", b)
	}
	// a second time never replaces the first
	if _, err := d.callAs("assistant", "file.download", args); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "web-1", "app (1).log")); err != nil {
		t.Fatalf("second copy: %v", err)
	}
	// with the save dialog and two servers: a sub-folder per server next to the chosen file
	d.downs = nil
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1", "db-1"}, "remote_path": "/var/log/app.log", "save_to": "@save"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"web-1", "db-1"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(d.res.out), s, "chosen.conf")); err != nil {
			t.Errorf("dialog, %s: %v", s, err)
		}
	}
}

func TestDlcDownloadHashMismatchAndCancel(t *testing.T) {
	d := newDlcRig(t)
	d.down = func(context.Context, string, string) (transfer.DownloadResult, error) {
		return transfer.DownloadResult{}, &transfer.HashMismatchError{Want: strings.Repeat("a", 64), Got: strings.Repeat("b", 64)}
	}
	res, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/var/log/a.log"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if !strings.Contains(string(b), `"status":"failed"`) || !strings.Contains(string(b), "differs") {
		t.Fatalf("a hash mismatch must be reported as a failure: %s", b)
	}
	failed := false
	for _, p := range d.progress {
		failed = failed || p.Op == "download" && p.State == "failed"
	}
	if !failed {
		t.Fatal("the progress line must end failed")
	}

	// cancel from the progress line
	d.progress = nil
	started := make(chan struct{})
	d.down = func(ctx context.Context, _, _ string) (transfer.DownloadResult, error) {
		close(started)
		<-ctx.Done()
		return transfer.DownloadResult{}, ctx.Err()
	}
	done := make(chan Result, 1)
	go func() {
		r, _ := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/var/log/a.log"})
		done <- r
	}()
	<-started
	d.mu.Lock()
	var cancel context.CancelFunc
	for _, p := range d.progress {
		if p.Cancel != nil {
			cancel = p.Cancel
		}
	}
	d.mu.Unlock()
	if cancel == nil {
		t.Fatal("no cancel handle")
	}
	cancel()
	select {
	case r := <-done:
		bb, _ := json.Marshal(r.Data)
		if !strings.Contains(string(bb), `"status":"cancelled"`) {
			t.Fatalf("%s", bb)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not stop the download")
	}
}

func TestDlcDataExportUsesTheSaveDialog(t *testing.T) {
	d := newDlcRig(t)
	d.res.out = filepath.Join(t.TempDir(), "backup.json")
	if _, err := d.callAs("assistant", "data.export", map[string]any{"path": "@save"}); err != nil {
		t.Fatal(err)
	}
	if got := d.res.suggest; len(got) != 1 || got[0] != "servermaster-export.json" {
		t.Fatalf("suggest: %v", got)
	}
	if b, err := os.ReadFile(d.res.out); err != nil || !strings.Contains(string(b), "servers") {
		t.Fatalf("export: %v %.80s", err, b)
	}
	// the user picks an existing file in the dialog: replaced (the dialog asked), and the path never reaches the model
	res, err := d.callAs("assistant", "data.export", map[string]any{"path": "@save"})
	if err != nil {
		t.Fatalf("overwrite after the dialog: %v", err)
	}
	_ = res
	// the assistant may not choose the place
	if _, err := d.callAs("assistant", "data.export", map[string]any{"path": filepath.Join(t.TempDir(), "x.json")}); Code(err) != "bad_args" {
		t.Fatalf("a path from the assistant: %v", err)
	}
}
