package transfer

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func ftrTree(t *testing.T) string {
	root := t.TempDir()
	ftrWrite(t, filepath.Join(root, "index.html"), "<h1>hi</h1>", 0o644)
	ftrWrite(t, filepath.Join(root, "css", "a.css"), "body{}", 0o644)
	ftrWrite(t, filepath.Join(root, "run.sh"), "#!/bin/sh\n", 0o755)
	ftrWrite(t, filepath.Join(root, ".git", "config"), "secret", 0o644)
	ftrWrite(t, filepath.Join(root, "node_modules", "x", "i.js"), "x", 0o644)
	ftrWrite(t, filepath.Join(root, "debug.log"), "log", 0o644)
	ftrWrite(t, filepath.Join(root, "css", "app.log"), "log", 0o644)
	os.Symlink("/etc/passwd", filepath.Join(root, "passwd-link"))
	os.Symlink(".", filepath.Join(root, "loop"))
	return root
}

func TestFtrPlanDir(t *testing.T) {
	root := ftrTree(t)
	p, err := PlanDir(root, DirOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Files != 3 || p.Dirs != 1 || p.SkippedLinks != 2 || p.Excluded != 4 {
		t.Errorf("%+v", p)
	}
	for _, n := range p.Names {
		if strings.Contains(n, ".git") || strings.Contains(n, "node_modules") || strings.HasSuffix(n, ".log") {
			t.Errorf("excluded name listed: %s", n)
		}
	}
	if _, err := PlanDir(root, DirOptions{MaxFiles: 2}); !errors.Is(err, ErrTooMany) {
		t.Errorf("want ErrTooMany, got %v", err)
	}
	if _, err := PlanDir(root, DirOptions{MaxBytes: 5}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("want ErrTooLarge, got %v", err)
	}
	p, _ = PlanDir(root, DirOptions{Exclude: []string{}})
	if p.Excluded != 0 || p.Files != 7 {
		t.Errorf("empty exclude list should exclude nothing: %+v", p)
	}
}

func TestFtrPutDir(t *testing.T) {
	root := ftrTree(t)
	rem := &ftrLocal{}
	dst := filepath.Join(t.TempDir(), "site")
	var last Progress
	plan, err := PutDir(context.Background(), rem, root, dst, DirOptions{Progress: func(p Progress) { last = p }})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Files != 3 || last.Sent != plan.Bytes {
		t.Errorf("%+v progress %+v", plan, last)
	}
	if ftrRead(t, filepath.Join(dst, "css", "a.css")) != "body{}" {
		t.Error("nested file")
	}
	if fi, _ := os.Stat(filepath.Join(dst, "run.sh")); fi.Mode().Perm() != 0o755 {
		t.Errorf("exec bit lost: %v", fi.Mode())
	}
	for _, gone := range []string{".git", "node_modules", "debug.log", "passwd-link", "loop", "css/app.log"} {
		if _, err := os.Lstat(filepath.Join(dst, gone)); err == nil {
			t.Errorf("%s was uploaded", gone)
		}
	}
	if _, err := PutDir(context.Background(), rem, root, dst, DirOptions{}); !errors.Is(err, ErrExists) {
		t.Errorf("non-empty target without Overwrite: %v", err)
	}
	if _, err := PutDir(context.Background(), rem, root, dst, DirOptions{Overwrite: true}); err != nil {
		t.Errorf("Overwrite: %v", err)
	}
	if _, err := PutDir(context.Background(), rem, root, "relative", DirOptions{}); err == nil {
		t.Error("relative target accepted")
	}
}

func TestFtrPutDirCancel(t *testing.T) {
	root := t.TempDir()
	ftrWrite(t, filepath.Join(root, "big"), strings.Repeat("x", 8<<20), 0o644)
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	_, err := PutDir(ctx, &ftrLocal{}, root, filepath.Join(t.TempDir(), "d"), DirOptions{Progress: func(p Progress) {
		if p.Sent > 0 {
			once.Do(func() { cancel(); sleepMs(100) })
		}
	}})
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Errorf("want Canceled, got %v", err)
	}
}

func ftrTar(t *testing.T, gz bool, hs ...tar.Header) []byte {
	var buf bytes.Buffer
	var w io.Writer = &buf
	var zw *gzip.Writer
	if gz {
		zw = gzip.NewWriter(&buf)
		w = zw
	}
	tw := tar.NewWriter(w)
	for _, h := range hs {
		h := h
		if h.Typeflag == tar.TypeReg {
			h.Size = 1
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("x"))
		}
	}
	tw.Close()
	if zw != nil {
		zw.Close()
	}
	return buf.Bytes()
}

func TestFtrCheckTarMembers(t *testing.T) {
	reg := func(n string) tar.Header { return tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o644} }
	ok := ftrTar(t, false, reg("a/b.txt"), tar.Header{Name: "a/", Typeflag: tar.TypeDir}, tar.Header{Name: "a/ln", Typeflag: tar.TypeSymlink, Linkname: "b.txt"})
	if names, err := CheckTarMembers(bytes.NewReader(ok)); err != nil || len(names) != 3 {
		t.Errorf("safe archive: %v %v", names, err)
	}
	bad := map[string][]byte{
		"absolute":        ftrTar(t, false, reg("/etc/passwd")),
		"dotdot":          ftrTar(t, false, reg("a/../../x")),
		"leading dotdot":  ftrTar(t, false, reg("../x")),
		"symlink abs":     ftrTar(t, false, tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}),
		"symlink escape":  ftrTar(t, false, tar.Header{Name: "d/l", Typeflag: tar.TypeSymlink, Linkname: "../../etc"}),
		"hardlink escape": ftrTar(t, false, tar.Header{Name: "h", Typeflag: tar.TypeLink, Linkname: "../x"}),
		"device":          ftrTar(t, false, tar.Header{Name: "dev", Typeflag: tar.TypeChar}),
		"fifo":            ftrTar(t, false, tar.Header{Name: "p", Typeflag: tar.TypeFifo}),
		"gzipped":         ftrTar(t, true, reg("ok"), reg("../evil")),
	}
	for name, data := range bad {
		if _, err := CheckTarMembers(bytes.NewReader(data)); !errors.Is(err, ErrUnsafeMember) {
			t.Errorf("%s: want ErrUnsafeMember, got %v", name, err)
		}
	}
	if _, err := CheckTarMembers(bytes.NewReader(ftrTar(t, true, reg("fine")))); err != nil {
		t.Errorf("gzip: %v", err)
	}
}

func TestFtrSafeMember(t *testing.T) {
	for _, n := range []string{"", "/abs", "a/../b", "..", "a\nb"} {
		if safeMember(n) == nil {
			t.Errorf("%q accepted", n)
		}
	}
	for _, n := range []string{"a", "a/b.txt", "..hidden", "a..b/c"} {
		if err := safeMember(n); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
}

func TestFtrPipe(t *testing.T) {
	rem := &ftrLocal{}
	out := filepath.Join(t.TempDir(), "got")
	src := BytesSource("dump.sql", []byte("select 1;\n"))
	res, err := Pipe(context.Background(), rem, src, "cat > "+out+"; echo done; echo oops >&2; exit 3", PipeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if ftrRead(t, out) != "select 1;\n" || string(res.Stdout) != "done\n" || res.ExitCode != 3 || !strings.Contains(string(res.Stderr), "oops") {
		t.Errorf("%+v", res)
	}
	want, _ := HashSource(src)
	if res.SHA256 != want || res.Bytes != 10 {
		t.Errorf("hash/bytes %+v", res)
	}
	if _, err := Pipe(context.Background(), rem, src, "cat >/dev/null", PipeOptions{WantSHA256: strings.Repeat("a", 64)}); err == nil {
		t.Error("changed content accepted")
	}
	res, _ = Pipe(context.Background(), rem, BytesSource("x", nil), "head -c 5000 /dev/zero | tr '\\0' a", PipeOptions{MaxOutput: 100})
	if len(res.Stdout) != 100 || !res.Truncated {
		t.Errorf("output cap: %d %v", len(res.Stdout), res.Truncated)
	}
	res, err = Pipe(context.Background(), rem, BytesSource("x", []byte("a b")), "sh -c 'cat | wc -w'", PipeOptions{Root: true})
	if err != nil || strings.TrimSpace(string(res.Stdout)) != "2" || rem.rootUsed.Load() == 0 {
		t.Errorf("%v %+v", err, res)
	}
}

func TestFtrPipeCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	_, err := Pipe(ctx, &ftrLocal{}, ftrSlowSource(500_000), "cat >/dev/null", PipeOptions{Progress: func(p Progress) {
		if p.Sent > 2000 {
			once.Do(cancel)
		}
	}})
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Errorf("want Canceled, got %v", err)
	}
}

func TestFtrRun(t *testing.T) {
	rem := &ftrLocal{}
	allowed := []string{"sh", "bash"}
	src := BytesSource("my script.sh", []byte("echo \"args: $1 $2\"; pwd; echo err >&2; exit 4\n"))
	if _, err := Run(context.Background(), rem, src, RunOptions{Interpreter: "perl", Allowed: allowed}); !errors.Is(err, ErrInterpreterNotAllowed) {
		t.Errorf("perl: %v", err)
	}
	if _, err := Run(context.Background(), rem, src, RunOptions{Interpreter: "sh; rm -rf /", Allowed: allowed}); !errors.Is(err, ErrInterpreterNotAllowed) {
		t.Errorf("injection: %v", err)
	}
	if _, err := Run(context.Background(), rem, src, RunOptions{Allowed: allowed}); !errors.Is(err, ErrInterpreterNotAllowed) {
		t.Errorf("empty: %v", err)
	}
	res, err := Run(context.Background(), rem, src, RunOptions{Interpreter: "sh", Allowed: allowed, Args: []string{"a b", "$(id)"}})
	if err != nil {
		t.Fatal(err)
	}
	out := string(res.Stdout)
	if res.ExitCode != 4 || !strings.HasPrefix(out, "args: a b $(id)\n") || !strings.Contains(string(res.Stderr), "err") {
		t.Errorf("%+v", res)
	}
	dir := strings.TrimSpace(strings.SplitN(out, "\n", 2)[1])
	if !strings.Contains(dir, "vpsm-run.") {
		t.Errorf("not run in the temp dir: %q", dir)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Errorf("temporary directory %s not removed", dir)
	}
	if _, err := Run(context.Background(), rem, src, RunOptions{Interpreter: "sh", Allowed: allowed, WantSHA256: strings.Repeat("1", 64)}); err == nil {
		t.Error("hash binding ignored")
	}
}

func TestFtrRunCancelStillCleans(t *testing.T) {
	rem := &ftrLocal{}
	src := BytesSource("s.sh", []byte("pwd > \"$0.dir\"; sleep 30\n"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := Run(ctx, rem, src, RunOptions{Interpreter: "sh", Allowed: []string{"sh"}})
		done <- err
	}()
	// wait for the script to start, then cancel
	var dir string
	for i := 0; i < 100 && dir == ""; i++ {
		m, _ := filepath.Glob(os.TempDir() + "/vpsm-run.*/s.sh.dir")
		if len(m) > 0 {
			dir = filepath.Dir(m[0])
		}
		sleepMs(30)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("want Canceled, got %v", err)
	}
	if dir == "" {
		t.Skip("script never started")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Errorf("%s left behind after cancel", dir)
	}
}

func TestFtrDownload(t *testing.T) {
	rem := &ftrLocal{}
	remoteFile := filepath.Join(t.TempDir(), "r.bin")
	content := strings.Repeat("abc", 100000)
	ftrWrite(t, remoteFile, content, 0o600)
	dir := t.TempDir()
	local := filepath.Join(dir, "saved.bin")
	var last Progress
	res, err := Download(context.Background(), rem, remoteFile, local, DownloadOptions{Progress: func(p Progress) { last = p }})
	if err != nil {
		t.Fatal(err)
	}
	if ftrRead(t, local) != content || res.Bytes != int64(len(content)) || last.Sent != last.Total {
		t.Errorf("%+v %+v", res, last)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*.vpsm-part")); len(m) != 0 {
		t.Errorf("leftover %v", m)
	}
	want, _ := HashSource(BytesSource("", []byte(content)))
	if res.SHA256 != want {
		t.Error("hash")
	}
	if _, err := Download(context.Background(), rem, remoteFile, filepath.Join(dir, "small"), DownloadOptions{MaxBytes: 1000}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("limit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "small.vpsm-part")); err == nil {
		t.Error("part file created despite the size limit")
	}
	if _, err := Download(context.Background(), rem, remoteFile+".nope", filepath.Join(dir, "n"), DownloadOptions{}); err == nil {
		t.Error("missing file")
	}
	if _, err := Download(context.Background(), rem, remoteFile, filepath.Join(dir, "w"), DownloadOptions{WantSHA256: strings.Repeat("0", 64)}); err == nil {
		t.Error("wrong expected hash accepted")
	}
	// the destination is replaced only on success
	ftrWrite(t, filepath.Join(dir, "keep"), "mine", 0o644)
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	_, err = Download(ctx, rem, remoteFile, filepath.Join(dir, "keep"), DownloadOptions{Progress: func(p Progress) { once.Do(cancel) }})
	cancel()
	if err == nil {
		t.Skip("download finished before the cancel took effect")
	}
	if ftrRead(t, filepath.Join(dir, "keep")) != "mine" {
		t.Error("destination damaged by a cancelled download")
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.vpsm-part")); err == nil {
		t.Error("part file left after cancel")
	}
}

func TestFtrDetectConfigType(t *testing.T) {
	cases := map[string]string{
		"/etc/nginx/nginx.conf": "nginx", "/etc/nginx/conf.d/a.conf": "nginx", "/etc/ssh/sshd_config": "sshd",
		"/etc/ssh/sshd_config.d/10.conf": "sshd", "/etc/sudoers": "sudoers", "/etc/sudoers.d/dev": "sudoers",
		"/etc/haproxy/haproxy.cfg": "haproxy", "/etc/bind/named.conf.local": "named", "/etc/caddy/Caddyfile": "caddy",
		"/srv/Caddyfile": "caddy", "/etc/systemd/system/x.service": "systemd", "/etc/apache2/sites-enabled/a.conf": "apache",
		"/tmp/x.conf": "", "/etc/ssh/ssh_config": "",
	}
	for p, want := range cases {
		if got := DetectConfigType(p); got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
	names := map[string]bool{}
	for _, c := range ConfigTypes() {
		names[c.Name] = true
		if c.Validate == "" {
			t.Errorf("%s has no validator", c.Name)
		}
	}
	for _, n := range []string{"nginx", "sshd", "sudoers", "apache", "haproxy", "named", "caddy", "systemd"} {
		if !names[n] {
			t.Errorf("type %s missing", n)
		}
	}
}

// ---- Windows: generated text only (no Windows server available) ----

func TestFtrWindowsCommands(t *testing.T) {
	if got := psq("C:\\a b\\it's"); got != `'C:\a b\it''s'` {
		t.Errorf("psq: %s", got)
	}
	fin := winFinalize(finalizeSpec{Tmp: `C:\d\.f.vpsm-part`, Dst: `C:\d\f`, Want: "abc", Overwrite: true, Backup: true, Stamp: "S"})
	for _, want := range []string{"Get-FileHash -Algorithm SHA256 -LiteralPath $tmp", `'C:\d\f.vpsm-bak-S'`, "Move-Item -Force", "T 'done'", "$over=$true"} {
		if !strings.Contains(fin, want) {
			t.Errorf("finalize script lacks %q:\n%s", want, fin)
		}
	}
	if !strings.Contains(winFinalize(finalizeSpec{Tmp: "t", Dst: "d", Want: "w"}), "$over=$false") {
		t.Error("overwrite flag")
	}
	cmd := psStreamCommand(`C:\x\y`)
	if !strings.HasPrefix(cmd, "powershell -NoProfile") {
		t.Errorf("%s", cmd)
	}
	for _, p := range []string{`C:\Users\a\f.txt`, `D:/x/y`} {
		if validRemotePath(p, true) != nil {
			t.Errorf("%s rejected", p)
		}
	}
	for _, p := range []string{`/etc/x`, `C:\dir\`, `rel\f`, "C:\\a\nb"} {
		if validRemotePath(p, true) == nil {
			t.Errorf("%q accepted", p)
		}
	}
	if d, b := splitRemote(`C:\Users\a\f.txt`, true); d != `C:\Users\a` || b != "f.txt" {
		t.Errorf("%s %s", d, b)
	}
	if joinRemote(`C:\Users\a\`, ".f.vpsm-part", true) != `C:\Users\a\.f.vpsm-part` {
		t.Error("join")
	}
}

func TestFtrBase64Lines(t *testing.T) {
	for _, n := range []int{0, 1, 56, 57, 58, 4000, 57*64 + 5} {
		data := bytes.Repeat([]byte{0, 1, 2, 250, '\r', '\n'}, n/6+1)[:n]
		enc, err := io.ReadAll(newBase64Lines(bytes.NewReader(data)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(string(enc), wfiEndMarker+"\n") {
			t.Fatalf("n=%d: no end marker", n)
		}
		var dec []byte
		for _, l := range strings.Split(strings.TrimSpace(strings.TrimSuffix(string(enc), wfiEndMarker+"\n")), "\n") {
			if len(l) > 76 {
				t.Fatalf("line of %d columns", len(l))
			}
			b, err := base64.StdEncoding.DecodeString(l)
			if err != nil {
				t.Fatal(err)
			}
			dec = append(dec, b...)
		}
		if !bytes.Equal(dec, data) {
			t.Errorf("n=%d: round trip differs", n)
		}
	}
}

// ftrWin is a Windows server that records the commands sent to it and answers like a successful one.
type ftrWin struct{ cmds *[]string }

func (w ftrWin) Windows() bool { return true }
func (w ftrWin) Exec(ctx context.Context, c string, stdin []byte, root bool) (ExecResult, error) {
	if w.cmds != nil {
		*w.cmds = append(*w.cmds, c)
	}
	return ExecResult{Stdout: []byte("__VPSM_T__ ready\n__VPSM_T__ hashok\n__VPSM_T__ replaced\n__VPSM_T__ done\n")}, nil
}
func (w ftrWin) ExecIO(ctx context.Context, c string, stdin io.Reader, out io.Writer, root bool) (ExecResult, error) {
	if w.cmds != nil {
		*w.cmds = append(*w.cmds, c)
	}
	// answer like the receiving script does: R, one + per block of lines, D at the end
	out.Write([]byte("R"))
	br := bufio.NewReader(stdin)
	for lines := 1; ; lines++ {
		if _, err := br.ReadBytes('\n'); err != nil {
			break
		}
		if lines%wfiBlockLines == 0 {
			out.Write([]byte("+"))
		}
	}
	out.Write([]byte("D"))
	return ExecResult{}, nil
}
func (w ftrWin) OpenSFTP(context.Context) (SFTP, error) { return nil, ErrNoSFTP }

func TestFtrWindowsPutUsesPowerShellStream(t *testing.T) {
	var cmds []string
	res, err := Put(context.Background(), ftrWin{&cmds}, BytesSource("f", []byte("data")), `C:\t\f.txt`, PutOptions{Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Method != "stream" || len(cmds) != 3 {
		t.Errorf("%+v %d commands", res, len(cmds))
	}
	for _, c := range cmds {
		if !strings.HasPrefix(c, "powershell ") {
			t.Errorf("not PowerShell: %.60s", c)
		}
	}
}
