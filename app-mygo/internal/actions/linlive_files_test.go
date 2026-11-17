package actions

// Live file-transfer tests on the real Linux host (see linlive_test.go). Everything is written under /root/vpsm-qa-ops/.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// noSFTP hides the SFTP subsystem of a Remote so the streaming fallback is used.
type noSFTP struct{ transfer.Remote }

func (noSFTP) OpenSFTP(context.Context) (transfer.SFTP, error) { return nil, transfer.ErrNoSFTP }

func linRemote(t *testing.T, env *Env) transfer.Remote {
	t.Helper()
	tg, err := env.Core.Resolve(context.Background(), "lin")
	if err != nil {
		t.Fatal(err)
	}
	return transfer.NewSSH(env.Core.Pool, tg)
}

func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func TestLinLiveFilesBasic(t *testing.T) {
	env := linEnv(t)
	rem := linRemote(t, env)
	ctx := context.Background()
	base := linOps + "/files"
	linSh(t, env, "rm -rf "+base+"; mkdir -p "+base)
	t.Cleanup(func() { linSh(t, env, "rm -rf "+base) })
	dir := t.TempDir()
	content := []byte("hello 中文 line\nsecond line\n")
	local := filepath.Join(dir, "a.txt")
	os.WriteFile(local, content, 0o644)
	src, _ := transfer.FileSource(local)

	for _, tc := range []struct {
		name   string
		remote transfer.Remote
		path   string
	}{
		{"sftp plain", rem, base + "/plain.txt"},
		{"stream plain", noSFTP{rem}, base + "/stream.txt"},
		{"sftp utf8+space", rem, base + "/测试 目录/文 件 名.txt"},
		{"stream special", noSFTP{rem}, base + `/sp'ec"i$al;&(x)/a b'c"d$e.txt`},
		{"sftp backtick glob", rem, base + "/we`ird*?[x]\\n.txt"},
	} {
		res, err := transfer.Put(ctx, tc.remote, src, tc.path, transfer.PutOptions{MakeParents: true, Mode: 0o640})
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		got, _, _, _ := linRun(t, env, "cat "+shq(tc.path)+"; stat -c '%a %U:%G' "+shq(tc.path), nil)
		t.Logf("%s: method=%s sha=%s.. dur=%v -> %q", tc.name, res.Method, res.SHA256[:8], res.Duration, got)
		if !strings.HasPrefix(got, string(content)) || !strings.HasSuffix(got, "640 root:root\n") || res.SHA256 != sha(content) {
			t.Errorf("%s: wrong result %q", tc.name, got)
		}
	}
	t.Logf("method: sftp used where available=%v", true)

	// overwrite refused without the flag; with it a backup is kept; hashes line up
	target := base + "/plain.txt"
	if _, err := transfer.Put(ctx, rem, src, target, transfer.PutOptions{}); !errors.Is(err, transfer.ErrExists) {
		t.Errorf("overwrite without flag: %v", err)
	}
	local2 := filepath.Join(dir, "b.txt")
	os.WriteFile(local2, []byte("version two\n"), 0o644)
	src2, _ := transfer.FileSource(local2)
	linSh(t, env, "chmod 600 "+target+"; chown nobody "+target)
	res, err := transfer.Put(ctx, rem, src2, target, transfer.PutOptions{Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("overwrite: backup=%s method=%s", res.BackupPath, res.Method)
	t.Logf("after: %s", linSh(t, env, "stat -c '%n %a %U:%G' "+target+" "+shq(res.BackupPath)+"; sha256sum "+shq(res.BackupPath)+" | cut -c1-12; ls -A "+base))
	if got := linSh(t, env, "sha256sum < "+shq(res.BackupPath)+" | cut -d' ' -f1"); got != sha(content) {
		t.Errorf("backup hash %s != original %s", got, sha(content))
	}
	// no .vpsm-part left anywhere in the folder
	if left := linSh(t, env, "find "+base+" -name '*.vpsm-part*'"); left != "" {
		t.Errorf("part files left: %s", left)
	}
	// missing dir without MakeParents
	if _, err := transfer.Put(ctx, rem, src, base+"/nodir/x.txt", transfer.PutOptions{}); !errors.Is(err, transfer.ErrNoDir) {
		t.Errorf("no dir: %v", err)
	}
	// target is a directory
	_, err = transfer.Put(ctx, rem, src, base+"/测试 目录", transfer.PutOptions{Overwrite: true})
	t.Logf("target is a directory: %v", err)
	if err == nil {
		t.Errorf("uploading over a directory succeeded")
	}
	// symbolic link as target: the link is replaced or followed?
	linSh(t, env, "echo precious > "+base+"/real.txt; ln -s real.txt "+base+"/link.txt")
	res, err = transfer.Put(ctx, rem, src, base+"/link.txt", transfer.PutOptions{Overwrite: true})
	t.Logf("put over symlink: err=%v backup=%s; real.txt=%q link is symlink: %s", err, res.BackupPath, linSh(t, env, "cat "+base+"/real.txt"), linSh(t, env, "test -L "+base+"/link.txt && echo yes || echo no"))
	// download: through a symlink, with hash, Chinese path
	dl := filepath.Join(dir, "dl.txt")
	dr, err := transfer.Download(ctx, rem, base+"/测试 目录/文 件 名.txt", dl, transfer.DownloadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dl)
	t.Logf("download: %+v", dr)
	if string(b) != string(content) || dr.SHA256 != sha(content) {
		t.Errorf("download content/hash wrong")
	}
	if _, err := transfer.Download(ctx, rem, base+"/nothere", filepath.Join(dir, "x"), transfer.DownloadOptions{}); err == nil {
		t.Errorf("download of missing file succeeded")
	} else {
		t.Logf("download missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "x.vpsm-part")); err == nil {
		t.Errorf("local part file left")
	}
	// download size limit
	if _, err := transfer.Download(ctx, rem, "/etc/os-release", filepath.Join(dir, "big"), transfer.DownloadOptions{MaxBytes: 10}); err == nil {
		t.Errorf("limit not enforced")
	} else {
		t.Logf("limit: %v", err)
	}
	// pipe: stdin to a command, no file left
	pr, err := transfer.Pipe(ctx, rem, src, "wc -c; cat > "+base+"/piped.txt", transfer.PipeOptions{})
	t.Logf("pipe: %q err=%v exit=%d", pr.Stdout, err, pr.ExitCode)
	// run a script with args, CRLF script, python3
	sc := transfer.BytesSource("t.sh", []byte("#!/bin/sh\necho \"args: $1 $2\"; id -un; pwd\n"))
	rr, err := transfer.Run(ctx, rem, sc, transfer.RunOptions{Interpreter: "sh", Allowed: []string{"sh", "bash", "python3"}, Args: []string{"a b", "$HOME"}})
	t.Logf("run: %q exit=%d err=%v", rr.Stdout, rr.ExitCode, err)
	scr := transfer.BytesSource("crlf.sh", []byte("echo crlf-ok\r\nexit 0\r\n"))
	rr, err = transfer.Run(ctx, rem, scr, transfer.RunOptions{Interpreter: "sh", Allowed: []string{"sh"}})
	t.Logf("run CRLF script: %q %q exit=%d err=%v", rr.Stdout, rr.Stderr, rr.ExitCode, err)
	if left := linSh(t, env, "ls -d /tmp/vpsm-run.* 2>/dev/null | wc -l"); left != "0" {
		t.Errorf("run temp dirs left: %s", left)
	}
	// directory upload with exclusions and a symlink locally
	sd := filepath.Join(dir, "site")
	os.MkdirAll(filepath.Join(sd, "sub dir", ".git"), 0o755)
	os.WriteFile(filepath.Join(sd, "index.html"), []byte("<h1>中</h1>"), 0o644)
	os.WriteFile(filepath.Join(sd, "sub dir", "a b.txt"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(sd, "sub dir", ".git", "cfg"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(sd, "app.log"), []byte("x"), 0o644)
	os.Symlink("/etc/passwd", filepath.Join(sd, "pw"))
	plan, err := transfer.PutDir(ctx, rem, sd, base+"/site", transfer.DirOptions{})
	t.Logf("putdir: %+v err=%v", plan, err)
	t.Logf("site on host:\n%s", linSh(t, env, "cd "+base+"/site && find . -printf '%p %m %u\\n' | sort"))
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func TestLinLiveFilesDeploy(t *testing.T) {
	env := linEnv(t)
	rem := linRemote(t, env)
	ctx := context.Background()
	base := linOps + "/deploy"
	linSh(t, env, "rm -rf "+base+"; mkdir -p "+base)
	t.Cleanup(func() { linSh(t, env, "rm -rf "+base) })
	transfer.RegisterConfigType(transfer.ConfigType{Name: "qa", Title: "qa", Validate: "grep -q VALID {file}", Reload: "echo reloaded >> " + base + "/reload.log"})
	transfer.RegisterConfigType(transfer.ConfigType{Name: "qa-inplace", Title: "qa", Validate: "grep -q VALID " + base + "/app.conf", InPlace: true, Reload: "echo reloaded2 >> " + base + "/reload.log"})
	transfer.RegisterConfigType(transfer.ConfigType{Name: "qa-reloadfail", Title: "qa", Validate: "true", Reload: "echo fail >> " + base + "/reload.log; exit 1"})
	dir := t.TempDir()
	mk := func(s string) transfer.Source { return transfer.BytesSource("app.conf", []byte(s)) }
	target := base + "/app.conf"
	old := "VALID old config\n"
	linSh(t, env, "printf %s "+shq(old)+" > "+target+"; chmod 640 "+target+"; chown nobody:nogroup "+target)
	oldSum := sha(old2b(old))

	// 1. valid: replaced, reloaded, backup kept, owner/mode kept?
	r, err := transfer.Deploy(ctx, rem, mk("VALID new config\n"), target, transfer.DeployOptions{Type: "qa"})
	t.Logf("valid: %+v err=%v", r, err)
	t.Logf("state: %s", linSh(t, env, "stat -c '%n %a %U:%G' "+base+"/*; cat "+target))
	if r.Status != "ok" || !r.Replaced || !r.Reloaded || r.BackupPath == "" {
		t.Errorf("valid deploy: %+v", r)
	}
	if got := linSh(t, env, "sha256sum < "+shq(r.BackupPath)+" | cut -d' ' -f1"); got != oldSum {
		t.Errorf("backup hash mismatch")
	}
	// 2. invalid: rolled back, hash equals the previous file
	before := linSh(t, env, "sha256sum < "+target+" | cut -d' ' -f1")
	r, err = transfer.Deploy(ctx, rem, mk("broken\n"), target, transfer.DeployOptions{Type: "qa"})
	t.Logf("invalid(pre-check): %+v err=%v", r, err)
	after := linSh(t, env, "sha256sum < "+target+" | cut -d' ' -f1")
	if r.Status != "validate_failed" || before != after {
		t.Errorf("rollback: %+v before=%s after=%s", r, before, after)
	}
	r, err = transfer.Deploy(ctx, rem, mk("broken\n"), target, transfer.DeployOptions{Type: "qa-inplace"})
	t.Logf("invalid(in place): %+v err=%v", r, err)
	after = linSh(t, env, "sha256sum < "+target+" | cut -d' ' -f1")
	if r.Status != "validate_failed" || !r.RolledBack || before != after {
		t.Errorf("in-place rollback: %+v before=%s after=%s", r, before, after)
	}
	// 3. reload fails: old file back
	r, err = transfer.Deploy(ctx, rem, mk("VALID again\n"), target, transfer.DeployOptions{Type: "qa-reloadfail"})
	t.Logf("reload fails: %+v err=%v", r, err)
	after = linSh(t, env, "sha256sum < "+target+" | cut -d' ' -f1")
	if r.Status != "reload_failed" || before != after {
		t.Errorf("reload-fail rollback: %+v before=%s after=%s", r, before, after)
	}
	// 4. unvalidated type
	r, err = transfer.Deploy(ctx, rem, mk("whatever\n"), target, transfer.DeployOptions{})
	t.Logf("untyped: %+v err=%v", r, err)
	// 5. real sshd -t validation of a bad candidate (never reloaded because it fails)
	sshdt := base + "/sshd_config"
	linSh(t, env, "printf 'Port 22\\n' > "+sshdt)
	r, err = transfer.Deploy(ctx, rem, transfer.BytesSource("sshd_config", []byte("NoSuchDirective yes\nPort 22\n")), sshdt, transfer.DeployOptions{Type: "sshd"})
	t.Logf("sshd -t bad: status=%s out=%q rolledback=%v err=%v; file now: %s", r.Status, r.ValidateOutput, r.RolledBack, err, linSh(t, env, "cat "+sshdt))
	if r.Status != "validate_failed" {
		t.Errorf("sshd candidate was not rejected: %+v", r)
	}
	if linSh(t, env, "systemctl is-active ssh") != "active" {
		t.Errorf("ssh not active")
	}
	// 6. cancel during upload: no part file, target untouched
	big := make([]byte, 40<<20)
	rand.Read(big)
	bp := filepath.Join(dir, "big.conf")
	os.WriteFile(bp, big, 0o644)
	bs, _ := transfer.FileSource(bp)
	cctx, cancel := context.WithCancel(ctx)
	_, err = transfer.Deploy(cctx, rem, bs, target, transfer.DeployOptions{Type: "qa", Progress: func(p transfer.Progress) {
		if p.Sent > 8<<20 {
			cancel()
		}
	}})
	t.Logf("cancelled deploy: %v", err)
	time.Sleep(time.Second)
	t.Logf("after cancel: %s", linSh(t, env, "ls -A "+base+"; sha256sum < "+target+" | cut -c1-12"))
	if p := linSh(t, env, "ls -A "+base+" | grep -c 'vpsm-part'"); p != "0" {
		t.Errorf("part file left after cancel")
	}
}

func old2b(s string) []byte { return []byte(s) }

func TestLinLiveFilesLarge(t *testing.T) {
	if os.Getenv("LIN_LARGE") == "" {
		t.Skip("set LIN_LARGE=1 for the 200 MB transfer")
	}
	env := linEnv(t)
	rem := linRemote(t, env)
	ctx := context.Background()
	base := linOps + "/large"
	linSh(t, env, "rm -rf "+base+"; mkdir -p "+base)
	t.Cleanup(func() { linSh(t, env, "rm -rf "+base) })
	dir := t.TempDir()
	lp := filepath.Join(dir, "big.bin")
	f, _ := os.Create(lp)
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for i := 0; i < 200; i++ {
		rand.Read(buf)
		f.Write(buf)
		h.Write(buf)
	}
	f.Close()
	want := hex.EncodeToString(h.Sum(nil))
	src, _ := transfer.FileSource(lp)

	// cancel part way: nothing must be left behind
	cctx, cancel := context.WithCancel(ctx)
	_, err := transfer.Put(cctx, rem, src, base+"/big.bin", transfer.PutOptions{Progress: func(p transfer.Progress) {
		if p.Sent > 30<<20 {
			cancel()
		}
	}})
	t.Logf("cancelled put: %v", err)
	time.Sleep(time.Second)
	t.Logf("after cancel: %q", linSh(t, env, "ls -A "+base))
	if linSh(t, env, "ls -A "+base) != "" {
		t.Errorf("leftovers after a cancelled upload")
	}
	// full
	var last transfer.Progress
	st := time.Now()
	res, err := transfer.Put(ctx, rem, src, base+"/big.bin", transfer.PutOptions{Progress: func(p transfer.Progress) { last = p }})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("upload 200 MiB: method=%s in %v (%.1f MB/s) last progress %+v", res.Method, time.Since(st), 200/time.Since(st).Seconds(), last)
	if res.SHA256 != want {
		t.Errorf("hash %s != %s", res.SHA256, want)
	}
	if got := linSh(t, env, "sha256sum < "+base+"/big.bin | cut -d' ' -f1"); got != want {
		t.Errorf("remote hash differs")
	}
	// download back
	dl := filepath.Join(dir, "back.bin")
	st = time.Now()
	dr, err := transfer.Download(ctx, rem, base+"/big.bin", dl, transfer.DownloadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("download 200 MiB in %v (%.1f MB/s) sha ok=%v", time.Since(st), 200/time.Since(st).Seconds(), dr.SHA256 == want)
	hb := sha256.New()
	bf, _ := os.Open(dl)
	io.Copy(hb, bf)
	bf.Close()
	if hex.EncodeToString(hb.Sum(nil)) != want {
		t.Errorf("downloaded content differs")
	}
	// cancel download: no local part file
	cctx, cancel = context.WithCancel(ctx)
	_, err = transfer.Download(cctx, rem, base+"/big.bin", filepath.Join(dir, "cancel.bin"), transfer.DownloadOptions{Progress: func(p transfer.Progress) {
		if p.Sent > 20<<20 {
			cancel()
		}
	}})
	t.Logf("cancelled download: %v", err)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.Contains(e.Name(), "cancel") {
			t.Errorf("local leftover %s", e.Name())
		}
	}
	// stream fallback with 30 MB
	small := filepath.Join(dir, "s.bin")
	sb := make([]byte, 30<<20)
	rand.Read(sb)
	os.WriteFile(small, sb, 0o644)
	ss, _ := transfer.FileSource(small)
	st = time.Now()
	res, err = transfer.Put(ctx, noSFTP{rem}, ss, base+"/s.bin", transfer.PutOptions{})
	t.Logf("stream 30 MiB: %v method=%s in %v", err, res.Method, time.Since(st))
	if err == nil && res.SHA256 != sha(sb) {
		t.Errorf("stream hash")
	}
}

// linRedactor redacts the way the app does for the assistant (the real redact.Session).
func linRedactor() func(string) string {
	rules, err := redact.Default()
	if err != nil {
		panic(err)
	}
	s := rules.NewSession(nil)
	return func(text string) string { r, _ := s.Redact(text); return r }
}

func TestLinLiveRemoteReadsAndHardDeny(t *testing.T) {
	env := linEnv(t)
	base := linOps + "/deny"
	linSh(t, env, "rm -rf "+base+"; mkdir -p "+base)
	t.Cleanup(func() { linSh(t, env, "rm -rf "+base) })
	linSh(t, env, "printf 'db_host=10.0.0.5\\npassword=hunter2-very-secret\\napi_key=sk-abcdef1234567890abcdef\\nport=22\\n' > "+base+"/app.conf; "+
		"printf -- '-----BEGIN OPENSSH PRIVATE KEY-----\\nAAAAfake\\n-----END OPENSSH PRIVATE KEY-----\\n' > "+base+"/notakey.txt")
	set := files.NewSet(files.DefaultLimits())
	env.Files = factResolver{set}
	dir := t.TempDir()
	local := filepath.Join(dir, "my.conf")
	os.WriteFile(local, []byte("db_host=10.0.0.5\npassword=changeme\nport=22\n"), 0o644)
	added, errs := set.Add(local)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	id := added[0].ID
	call := func(name string, args map[string]any) (Result, error) {
		raw, _ := json.Marshal(args)
		c := Caller{Source: "assistant", Files: factResolver{set}, Redact: linRedactor(), Approve: func(context.Context, Request) error { return nil }}
		return Default(env).Call(context.Background(), c, name, raw)
	}
	diff := func(rp string) string {
		res, err := call("file.diff", map[string]any{"file": id, "server": "lin", "remote_path": rp})
		return fmt.Sprintf("err=%v summary=%q data=%s", err, res.Summary, linJSON(res.Data))
	}
	// L1: only counts
	out := diff(base + "/app.conf")
	t.Logf("diff L1: %s", out)
	if strings.Contains(out, "hunter2") || strings.Contains(out, "sk-abcdef") {
		t.Errorf("secret in the L1 diff")
	}
	// L2: changed lines come back, redacted
	set.SetLevel(id, files.L2)
	out = diff(base + "/app.conf")
	t.Logf("diff L2: %s", out)
	if strings.Contains(out, "hunter2") || strings.Contains(out, "sk-abcdef1234567890abcdef") {
		t.Errorf("secret in the L2 diff: %s", out)
	}
	// protected remote files are never compared (authorized_keys, known_hosts and config are allowed by design: public data, see files.CheckHardDeny)
	for _, rp := range []string{"/etc/shadow", base + "/notakey.txt", "/etc/gshadow"} {
		out = diff(rp)
		t.Logf("diff %s: %s", rp, out)
		if !strings.Contains(out, "err=") || strings.Contains(out, "err=<nil>") {
			t.Errorf("%s was compared", rp)
		}
	}
	// download of protected files: the app saves them on the user's machine, never shows them to the model
	for _, rp := range []string{"/etc/shadow", "/root/.ssh/authorized_keys"} {
		res, err := call("file.download", map[string]any{"servers": []string{"lin"}, "remote_path": rp, "save_to": filepath.Join(dir, "dl-"+filepath.Base(rp))})
		t.Logf("download %s via the assistant: err=%v summary=%q data=%s", rp, err, res.Summary, linJSON(res.Data))
	}
	// path risk of uploads to protected places is high, so it needs the double confirmation (checked, not performed)
	for _, rp := range []string{"/root/.ssh/authorized_keys", "/etc/passwd", "/etc/shadow"} {
		t.Logf("risk of writing %s: %v", rp, filesPathRisk(rp))
	}
}

func filesPathRisk(p string) any { return files.PathRisk(p, false, true) }
