package transfer

// Tests against a real Windows server. Skipped unless WIN_HOST and WIN_PASS (and optionally WIN_USER, default "test")
// are set in the environment; the password is never stored anywhere. Everything happens under QADIR.

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

var wrQA = func() string {
	if v := os.Getenv("WIN_QA"); v != "" {
		return v
	}
	return `C:\Users\test\vpsm-qa-files`
}()

// wrTrust pins the host key to WIN_HOSTFP (SHA256:… as ssh-keygen -l prints it) when set; otherwise any key is
// accepted (a throwaway test machine).
type wrTrust struct{}

func (wrTrust) Known(string) string       { return os.Getenv("WIN_HOSTFP") }
func (wrTrust) Trust(_, _, _ string) bool { return os.Getenv("WIN_HOSTFP") == "" }

// wrRemote is the production Remote, optionally with SFTP switched off.
type wrRemote struct {
	Remote
	noSFTP bool
}

func (r wrRemote) OpenSFTP(ctx context.Context) (SFTP, error) {
	if r.noSFTP {
		return nil, ErrNoSFTP
	}
	return r.Remote.OpenSFTP(ctx)
}

func wrServer(t *testing.T) Remote {
	t.Helper()
	host, pass := os.Getenv("WIN_HOST"), os.Getenv("WIN_PASS")
	if host == "" || pass == "" {
		t.Skip("WIN_HOST / WIN_PASS not set")
	}
	user := os.Getenv("WIN_USER")
	if user == "" {
		user = "test"
	}
	port := 22
	if v := os.Getenv("WIN_PORT"); v != "" {
		port = 0
		for _, c := range v {
			port = port*10 + int(c-'0')
		}
	}
	pool := sshx.NewPool(wrTrust{})
	t.Cleanup(pool.Close)
	rem := NewSSH(pool, sshx.Target{ID: "winqa", Host: host, Port: port, User: user, Auth: sshx.AuthPassword, Password: pass, Windows: true})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := wfiExec(ctx, rem, "New-Item -ItemType Directory -Force -Path "+psq(wrQA)+" | Out-Null; Write-Output ok"); err != nil {
		t.Fatal(err)
	}
	return rem
}

// wrPS runs a script on the server and returns its stdout.
func wrPS(t *testing.T, rem Remote, script string) string {
	t.Helper()
	res, err := wfiExec(context.Background(), rem, script)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(res.Stdout))
}

func wrHash(t *testing.T, rem Remote, p string) string {
	t.Helper()
	return strings.ToLower(wrPS(t, rem, "(Get-FileHash -Algorithm SHA256 -LiteralPath "+psq(p)+").Hash"))
}

func wrLeft(t *testing.T, rem Remote, dir string) {
	t.Helper()
	if out := wrPS(t, rem, "Get-ChildItem -Force -Recurse -LiteralPath "+psq(dir)+" -ErrorAction SilentlyContinue | Where-Object { $_.Name -like '*.vpsm-part' -or $_.Name -like 'vpsm-*.tar' } | ForEach-Object { $_.FullName }"); out != "" {
		t.Errorf("leftovers: %s", out)
	}
}

func TestWrPutVariants(t *testing.T) {
	rem := wrServer(t)
	type tc struct {
		name, file string
		data       []byte
	}
	bin := make([]byte, 100_000)
	rand.Read(bin)
	cases := []tc{
		{"empty", "empty.txt", nil},
		{"small", "small.txt", []byte("hello\n")},
		{"binary", "bin.dat", bin},
		{"crlf", "crlf.txt", []byte("a\r\nb\r\n")},
		{"lf", "lf.txt", []byte("a\nb\n")},
		{"bom", "bom.txt", append([]byte{0xEF, 0xBB, 0xBF}, "bom\n"...)},
		{"cjk", "中文 文件 it's ‘q’ [1] $v &x %t% #.txt", []byte("内容")},
		{"dotspace", "a b.c.txt", []byte("x")},
	}
	for _, sftp := range []bool{true, false} {
		mode := map[bool]string{true: "sftp", false: "stream"}[sftp]
		dir := wrQA + `\put-` + mode
		for _, c := range cases {
			t.Run(mode+"/"+c.name, func(t *testing.T) {
				dst := dir + `\` + c.file
				res, err := Put(context.Background(), wrRemote{rem, !sftp}, BytesSource(c.file, c.data), dst, PutOptions{Overwrite: true, MakeParents: true})
				if err != nil {
					t.Fatal(err)
				}
				if res.Method != mode {
					t.Errorf("method %s", res.Method)
				}
				if got, want := wrHash(t, rem, dst), wfiSum(c.data); got != want {
					t.Errorf("hash %s want %s", got, want)
				}
				if size := wrPS(t, rem, "(Get-Item -LiteralPath "+psq(dst)+").Length"); size != itoa(len(c.data)) {
					t.Errorf("size %s want %d", size, len(c.data))
				}
			})
		}
		wrLeft(t, rem, dir)
	}
}

func itoa(n int) string { return strings.TrimSpace(strings.Repeat(" ", 0) + intStr(n)) }
func intStr(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func TestWrOverwriteBackupReadonly(t *testing.T) {
	rem := wrServer(t)
	ctx := context.Background()
	dir := wrQA + `\over`
	dst := dir + `\f.txt`
	if _, err := Put(ctx, rem, BytesSource("f", []byte("v1")), dst, PutOptions{MakeParents: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := Put(ctx, rem, BytesSource("f", []byte("v2")), dst, PutOptions{}); !errors.Is(err, ErrExists) {
		t.Errorf("want ErrExists: %v", err)
	}
	// ACL before/after
	acl0 := wrPS(t, rem, "icacls "+psq(dst)+" | Select-Object -SkipLast 2")
	wrPS(t, rem, "icacls "+psq(dst)+` /grant "Everyone:(R)" | Out-Null`)
	acl1 := wrPS(t, rem, "icacls "+psq(dst)+" | Select-Object -SkipLast 2")
	res, err := Put(ctx, rem, BytesSource("f", []byte("v2")), dst, PutOptions{Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.BackupPath == "" || wrPS(t, rem, "Get-Content -Raw -LiteralPath "+psq(res.BackupPath)) != "v1" {
		t.Errorf("backup %+v", res)
	}
	if acl2 := wrPS(t, rem, "icacls "+psq(dst)+" | Select-Object -SkipLast 2"); acl2 != acl1 {
		t.Errorf("ACL changed:\nbefore (default) %s\nbefore %s\nafter %s", acl0, acl1, acl2)
	}
	// read-only target
	wrPS(t, rem, "Set-ItemProperty -LiteralPath "+psq(dst)+" -Name IsReadOnly -Value $true")
	_, err = Put(ctx, rem, BytesSource("f", []byte("v3")), dst, PutOptions{Overwrite: true})
	t.Logf("read-only overwrite: err=%v content=%s", err, wrPS(t, rem, "Get-Content -Raw -LiteralPath "+psq(dst)))
	wrPS(t, rem, "Set-ItemProperty -LiteralPath "+psq(dst)+" -Name IsReadOnly -Value $false")
	wrLeft(t, rem, dir)
}

func TestWrLockedFile(t *testing.T) {
	rem := wrServer(t)
	ctx := context.Background()
	dst := wrQA + `\locked\f.txt`
	if _, err := Put(ctx, rem, BytesSource("f", []byte("v1")), dst, PutOptions{MakeParents: true}); err != nil {
		t.Fatal(err)
	}
	// hold the file open exclusively for 20 s in a background PowerShell on the server
	lctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		wfiExec(lctx, rem, "$s=[IO.File]::Open("+psq(dst)+",'Open','ReadWrite','None'); Start-Sleep 20; $s.Close()")
	}()
	time.Sleep(3 * time.Second)
	_, err := Put(ctx, rem, BytesSource("f", []byte("v2")), dst, PutOptions{Overwrite: true})
	t.Logf("locked overwrite: %v", err)
	if err == nil {
		t.Error("overwrite of an exclusively-open file succeeded")
	}
	cancel()
	<-done
	time.Sleep(2 * time.Second)
	if got := wrPS(t, rem, "Get-Content -Raw -LiteralPath "+psq(dst)); got != "v1" {
		t.Errorf("target changed: %q", got)
	}
	wrLeft(t, rem, wrQA+`\locked`)
}

func TestWrPutPathForms(t *testing.T) {
	rem := wrServer(t)
	ctx := context.Background()
	wrPS(t, rem, "New-Item -ItemType Directory -Force -Path "+psq(wrQA+`\forms`)+" | Out-Null")
	for _, p := range []string{wrQA + `\forms\back.txt`, strings.ReplaceAll(wrQA, `\`, "/") + "/forms/fwd.txt"} {
		_, err := Put(ctx, rem, BytesSource("f", []byte("x")), p, PutOptions{Overwrite: true})
		t.Logf("%s: %v", p, err)
		if err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, p := range []string{`\\localhost\` + strings.Replace(wrQA, ":", "$", 1) + `\forms\unc.txt`, "/" + strings.ReplaceAll(wrQA, `\`, "/") + "/forms/slashC.txt", wrQA + `\forms\CON`, wrQA + `\forms\NUL.txt`, wrQA + `\forms\trail.`} {
		_, err := Put(ctx, rem, BytesSource("f", []byte("x")), p, PutOptions{Overwrite: true})
		t.Logf("%s: %v", p, err)
	}
	// long path (> 260; LongPathsEnabled=0 on this host)
	long := wrQA + `\forms\` + strings.Repeat(`d`+strings.Repeat("x", 30)+`\`, 9) + "f.txt"
	_, err := Put(ctx, rem, BytesSource("f", []byte("x")), long, PutOptions{Overwrite: true, MakeParents: true})
	t.Logf("long path (%d chars): %v", len(long), err)
}

func TestWrDownload(t *testing.T) {
	rem := wrServer(t)
	ctx := context.Background()
	data := make([]byte, 5<<20+3)
	rand.Read(data)
	src := wrQA + `\dl\中文 f.bin`
	if _, err := Put(ctx, rem, BytesSource("f", data), src, PutOptions{MakeParents: true, Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "o.bin")
	start := time.Now()
	res, err := Download(ctx, rem, src, out, DownloadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	if !bytes.Equal(got, data) || res.SHA256 != wfiSum(data) {
		t.Error("content differs")
	}
	t.Logf("download 5 MB in %v", time.Since(start))
	if _, err := Download(ctx, rem, src, out+"2", DownloadOptions{MaxBytes: 100}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("%v", err)
	}
	if _, err := Download(ctx, rem, wrQA+`\dl\nope`, out+"3", DownloadOptions{}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("missing file: %v", err)
	}
	if _, err := Download(ctx, rem, wrQA+`\dl`, out+"4", DownloadOptions{}); err == nil || !strings.Contains(err.Error(), "is a folder") {
		t.Errorf("folder: %v", err)
	}
	// a file the login account may not read (a deny entry, removed again afterwards)
	nr := wrQA + `\dl\noread.txt`
	wrPS(t, rem, "Set-Content -LiteralPath "+psq(nr)+" -Value x; icacls "+psq(nr)+" /deny ($env:USERNAME+':(R)') | Out-Null")
	_, err = Download(ctx, rem, nr, out+"5", DownloadOptions{})
	wrPS(t, rem, "icacls "+psq(nr)+" /remove:d $env:USERNAME | Out-Null")
	if err == nil || !strings.Contains(err.Error(), "not readable") {
		t.Errorf("unreadable file: %v", err)
	}
	if _, err := os.Stat(out + ".vpsm-part"); err == nil {
		t.Error("part file left")
	}
}

func TestWrPutDir(t *testing.T) {
	rem := wrServer(t)
	ctx := context.Background()
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "sub", "深 层"), 0o755)
	os.MkdirAll(filepath.Join(src, "empty"), 0o755)
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("A"), 0o644)
	os.WriteFile(filepath.Join(src, "sub", "深 层", "it's b.txt"), []byte("B"), 0o644)
	big := make([]byte, 2<<20)
	rand.Read(big)
	os.WriteFile(filepath.Join(src, "sub", "big.bin"), big, 0o644)
	dst := wrQA + `\dir 中文`
	wrPS(t, rem, "Remove-Item -Recurse -Force -LiteralPath "+psq(dst)+" -ErrorAction SilentlyContinue")
	plan, err := PutDir(ctx, rem, src, dst, DirOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("plan %+v", plan)
	if got := wrHash(t, rem, dst+`\sub\big.bin`); got != wfiSum(big) {
		t.Errorf("big hash %s", got)
	}
	if got := wrPS(t, rem, "Get-Content -Raw -LiteralPath "+psq(dst+`\sub\深 层\it's b.txt`)); got != "B" {
		t.Errorf("content %q", got)
	}
	if got := wrPS(t, rem, "Test-Path -PathType Container -LiteralPath "+psq(dst+`\empty`)); got != "True" {
		t.Errorf("empty dir: %s", got)
	}
	if _, err := PutDir(ctx, rem, src, dst, DirOptions{}); !errors.Is(err, ErrExists) {
		t.Errorf("want ErrExists: %v", err)
	}
	wrLeft(t, rem, wrQA)
	wrLeft(t, rem, os.TempDir())
	if out := wrPS(t, rem, "Get-ChildItem $env:TEMP -Filter 'vpsm-*' -ErrorAction SilentlyContinue | % Name"); out != "" {
		t.Errorf("TEMP leftovers: %s", out)
	}
}

func TestWrRun(t *testing.T) {
	rem := wrServer(t)
	ctx := context.Background()
	ps1 := "param($a,$b)\r\nWrite-Output \"args:$a|$b\"\r\n[Console]::Error.WriteLine('to stderr 中文')\r\nWrite-Output (Get-Location).Path\r\nexit 5\r\n"
	res, err := Run(ctx, rem, BytesSource("my script.ps1", []byte(ps1)), RunOptions{Interpreter: "powershell", Allowed: []string{"powershell"}, Args: []string{"it's", "two words"}})
	t.Logf("ps1: exit=%d err=%v stdout=%q stderr=%q", res.ExitCode, err, res.Stdout, res.Stderr)
	if err != nil || res.ExitCode != 5 || !strings.Contains(string(res.Stdout), "args:it's|two words") || !strings.Contains(string(res.Stderr), "to stderr 中文") {
		t.Errorf("ps1 run failed")
	}
	bat := "@echo off\r\necho bat %1 %2\r\nexit /b 3\r\n"
	res, err = Run(ctx, rem, BytesSource("t.bat", []byte(bat)), RunOptions{Interpreter: "cmd", Allowed: []string{"cmd"}, Args: []string{"one", "two words"}})
	t.Logf("bat: exit=%d err=%v stdout=%q stderr=%q", res.ExitCode, err, res.Stdout, res.Stderr)
	if err != nil || res.ExitCode != 3 {
		t.Errorf("bat run failed")
	}
	if out := wrPS(t, rem, "Get-ChildItem (Join-Path $env:TEMP 'servermaster-upload') -ErrorAction SilentlyContinue | % Name"); out != "" {
		t.Errorf("upload dir not cleaned: %s", out)
	}
	// timeout/cancel cleans up too
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	_, err = Run(cctx, rem, BytesSource("slow.ps1", []byte("Start-Sleep 60")), RunOptions{Interpreter: "powershell", Allowed: []string{"powershell"}})
	t.Logf("cancelled run: %v", err)
	time.Sleep(2 * time.Second)
	if out := wrPS(t, rem, "Get-ChildItem (Join-Path $env:TEMP 'servermaster-upload') -ErrorAction SilentlyContinue | % Name"); out != "" {
		t.Errorf("upload dir not cleaned after cancel: %s", out)
	}
}

func TestWrDeploy(t *testing.T) {
	rem := wrServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	dir := wrQA + `\deploy`
	cfg := dir + `\sshd_config`
	if _, err := Put(ctx, rem, BytesSource("c", []byte("Port 22\r\n")), cfg, PutOptions{MakeParents: true, Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	h0 := wrHash(t, rem, cfg)
	res, err := Deploy(ctx, rem, BytesSource("c", []byte("BADOPTION yes\r\n")), cfg, DeployOptions{Type: "sshd"})
	t.Logf("bad: %+v %v", res, err)
	if err != nil || res.Status != "validate_failed" || wrHash(t, rem, cfg) != h0 {
		t.Errorf("bad config not rejected cleanly")
	}
	res, err = Deploy(ctx, rem, BytesSource("c", []byte("Port 2222\r\n")), cfg, DeployOptions{Type: "sshd"})
	t.Logf("good: %+v %v", res, err)
	if err != nil || res.Status != "ok" || !res.Replaced || res.BackupPath == "" || wrHash(t, rem, res.BackupPath) != h0 {
		t.Errorf("good deploy failed")
	}
	// restart fails (type reload on a nonexistent service) -> rolled back; use iis-like type with a custom failing reload
	RegisterWfiTestType()
	h1 := wrHash(t, rem, cfg)
	res, err = Deploy(ctx, rem, BytesSource("c", []byte("Port 3333\r\n")), cfg, DeployOptions{Type: "wfitest", Restart: true})
	t.Logf("reload fail: %+v %v", res, err)
	if res.Status != "reload_failed" || !res.RolledBack || wrHash(t, rem, cfg) != h1 {
		t.Errorf("reload failure not rolled back")
	}
	xml := dir + `\web.config`
	res, err = Deploy(ctx, rem, BytesSource("w", []byte("<configuration><x></configuration>")), xml, DeployOptions{Type: "iis"})
	t.Logf("iis bad: %+v %v", res, err)
	res, err = Deploy(ctx, rem, BytesSource("w", []byte("<?xml version=\"1.0\" encoding=\"utf-8\"?>\r\n<configuration/>\r\n")), xml, DeployOptions{Type: "iis"})
	t.Logf("iis good: %+v %v", res, err)
	wrLeft(t, rem, dir)
}

// RegisterWfiTestType adds a Windows config type whose restart always fails (test only).
func RegisterWfiTestType() {
	for _, t := range wfiConfigTypes {
		if t.Name == "wfitest" {
			return
		}
	}
	wfiConfigTypes = append(wfiConfigTypes, wfiConfigType{Name: "wfitest", Validate: "$true", Restart: "throw 'restart failed'"})
}

func TestWrBigFile(t *testing.T) {
	rem := wrServer(t)
	mb := 0
	if v := os.Getenv("WIN_BIG_MB"); v != "" {
		for _, c := range v {
			mb = mb*10 + int(c-'0')
		}
	}
	if mb == 0 {
		t.Skip("WIN_BIG_MB not set")
	}
	f := filepath.Join(t.TempDir(), "big.bin")
	fh, _ := os.Create(f)
	buf := make([]byte, 1<<20)
	for i := 0; i < mb; i++ {
		rand.Read(buf)
		fh.Write(buf)
	}
	fh.Close()
	src, _ := FileSource(f)
	for _, sftp := range []bool{true, false} {
		dst := wrQA + `\big\big.bin`
		start := time.Now()
		res, err := Put(context.Background(), wrRemote{rem, !sftp}, src, dst, PutOptions{MakeParents: true, Overwrite: true, NoBackup: true})
		if err != nil {
			t.Fatal(err)
		}
		el := time.Since(start)
		t.Logf("%s: %d MB in %v (%.1f MB/s) method=%s", map[bool]string{true: "sftp", false: "stream"}[sftp], mb, el.Round(time.Millisecond), float64(mb)/el.Seconds(), res.Method)
		if wrHash(t, rem, dst) != res.SHA256 {
			t.Error("hash mismatch")
		}
	}
	start := time.Now()
	out := filepath.Join(t.TempDir(), "back.bin")
	if _, err := Download(context.Background(), rem, wrQA+`\big\big.bin`, out, DownloadOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Logf("download %d MB in %v", mb, time.Since(start).Round(time.Millisecond))
	wrPS(t, rem, "Remove-Item -Recurse -Force -LiteralPath "+psq(wrQA+`\big`))
}

func TestWrCancelMidUpload(t *testing.T) {
	rem := wrServer(t)
	for _, sftp := range []bool{true, false} {
		dir := wrQA + `\cancel`
		ctx, cancel := context.WithCancel(context.Background())
		go func() { time.Sleep(1500 * time.Millisecond); cancel() }()
		_, err := Put(ctx, wrRemote{rem, !sftp}, ftrSlowSource(8<<20), dir+`\f.bin`, PutOptions{MakeParents: true, Overwrite: true})
		t.Logf("sftp=%v cancelled: %v", sftp, err)
		if err == nil {
			t.Error("not cancelled")
		}
		time.Sleep(2 * time.Second)
		wrLeft(t, rem, dir)
		if out := wrPS(t, rem, "Test-Path -LiteralPath "+psq(dir+`\f.bin`)); out != "False" {
			t.Errorf("target exists after cancel")
		}
	}
}

var _ = remote.PowerShell

// TestWrStreamSizes uploads random data of growing size over the stdin fallback, each bounded by a timeout, and
// compares length and hash on the server (the stall seen at 100 KB on the previous machine).
func TestWrStreamSizes(t *testing.T) {
	rem := wrServer(t)
	for _, kb := range []int{1, 20, 40, 64, 100, 300, 1024} {
		data := make([]byte, kb*1024)
		rand.Read(data)
		dst := wrQA + `\sizes\r` + itoa(kb) + `-` + itoa(int(time.Now().Unix()%100000)) + `.bin`
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		start := time.Now()
		res, err := Put(ctx, wrRemote{rem, true}, BytesSource("r", data), dst, PutOptions{MakeParents: true, Overwrite: true, NoBackup: true})
		cancel()
		t.Logf("%d KB: %v err=%v", kb, time.Since(start).Round(time.Millisecond), err)
		if err != nil {
			t.Errorf("%d KB: %v", kb, err)
			continue
		}
		if res.Method != "stream" || wrHash(t, rem, dst) != wfiSum(data) {
			t.Errorf("%d KB: method %s or hash differs", kb, res.Method)
		}
		if n := wrPS(t, rem, "(Get-Item -LiteralPath "+psq(dst)+").Length"); n != itoa(len(data)) {
			t.Errorf("%d KB: length %s", kb, n)
		}
	}
	wrLeft(t, rem, wrQA)
}

// TestWrManySessions runs many short commands on the one pooled connection.
func TestWrManySessions(t *testing.T) {
	rem := wrServer(t)
	for i := 0; i < 40; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		res, err := wfiExec(ctx, rem, "Write-Output 'n"+itoa(i)+"'")
		cancel()
		if err != nil || !strings.Contains(string(res.Stdout), "n"+itoa(i)) {
			t.Fatalf("session %d: %v %q", i, err, res.Stdout)
		}
	}
}

// TestWrResolve checks ResolvePath's Windows script against real junctions and directory symlinks created inside the
// QA directory (they are removed with rmdir, which removes the link and never its target).
func TestWrResolve(t *testing.T) {
	rem := wrServer(t)
	ctx := context.Background()
	dir := wrQA + `\links`
	wrPS(t, rem, "New-Item -ItemType Directory -Force -Path "+psq(dir+`\real`)+" | Out-Null; Set-Content -LiteralPath "+psq(dir+`\real\f.txt`)+" -Value x")
	mk := func(kind, link, target string) {
		out := wrPS(t, rem, "cmd /c rmdir "+psq(link)+" 2>$null; cmd /c mklink "+kind+" "+psq(link)+" "+psq(target)+" 2>&1")
		t.Logf("mklink %s %s -> %s: %s", kind, link, target, out)
	}
	t.Cleanup(func() {
		for _, l := range []string{"jwin", "swin", "sssh", "jreal", "chain1", "chain2", "loopa", "loopb", "relr", "relup"} {
			wrPS(t, rem, "if(Test-Path -LiteralPath "+psq(dir+`\`+l)+"){ cmd /c rmdir "+psq(dir+`\`+l)+" }")
		}
	})
	mk("/J", dir+`\jwin`, `C:\Windows`)
	mk("/D", dir+`\swin`, `C:\Windows`)
	mk("/D", dir+`\sssh`, `C:\ProgramData\ssh`)
	mk("/J", dir+`\jreal`, dir+`\real`)
	mk("/D", dir+`\chain2`, dir+`\jreal`)
	mk("/D", dir+`\chain1`, dir+`\chain2`)
	mk("/D", dir+`\loopa`, dir+`\loopb`)
	mk("/D", dir+`\loopb`, dir+`\loopa`)
	mk("/D", dir+`\relr`, `real`)           // relative directory link
	mk("/D", dir+`\relup`, `..\links\jwin`) // relative, through a junction
	wrPS(t, rem, "if(Test-Path -LiteralPath "+psq(dir+`\fl.txt`)+"){ [IO.File]::Delete("+psq(dir+`\fl.txt`)+") }; cmd /c mklink "+psq(dir+`\fl.txt`)+" "+psq(`real\f.txt`)+" 2>&1")
	t.Cleanup(func() {
		wrPS(t, rem, "if(Test-Path -LiteralPath "+psq(dir+`\fl.txt`)+"){ [IO.File]::Delete("+psq(dir+`\fl.txt`)+") }")
	})
	cases := []struct {
		in, want string
		linked   bool
	}{
		{dir + `\real\f.txt`, strings.ToLower(dir + `\real\f.txt`), false},
		{dir + `\jwin\System32\x.txt`, `c:\windows\system32\x.txt`, true},
		{dir + `\swin\notyet\x.txt`, `c:\windows\notyet\x.txt`, true},
		{dir + `\sssh\administrators_authorized_keys`, `c:\programdata\ssh\administrators_authorized_keys`, true},
		{dir + `\chain1\f.txt`, strings.ToLower(dir + `\real\f.txt`), true},
		{dir + `\real\..\jwin\x`, `c:\windows\x`, true},
		{dir + `\jreal\f.txt`, strings.ToLower(dir + `\real\f.txt`), true},
		{dir + `\relr\f.txt`, strings.ToLower(dir + `\real\f.txt`), true},
		{dir + `\relup\System32\drivers\etc\hosts`, `c:\windows\system32\drivers\etc\hosts`, true},
		{dir + `\fl.txt`, strings.ToLower(dir + `\real\f.txt`), true},
		{strings.ReplaceAll(dir, `\`, "/") + "/jwin/win.ini", `c:\windows\win.ini`, true},
	}
	for _, c := range cases {
		r, err := ResolvePath(ctx, rem, c.in, false)
		t.Logf("%s -> %+v err=%v", c.in, r, err)
		if err != nil || !strings.EqualFold(r.Path, c.want) || r.Linked != c.linked {
			t.Errorf("ResolvePath(%s) = %+v, %v; want %s linked=%v", c.in, r, err, c.want, c.linked)
		}
	}
	if _, err := ResolvePath(ctx, rem, dir+`\loopa\x`, false); !errors.Is(err, ErrLinkLoop) {
		t.Errorf("loop: %v", err)
	}
	// the real windows directory must be intact
	if out := wrPS(t, rem, "Test-Path 'C:\\Windows\\System32\\cmd.exe'"); out != "True" {
		t.Errorf("C:\\Windows damaged?! %s", out)
	}
}

// TestWrCleanup removes what the tests created: orphaned powershell processes started by this suite (recognised by
// the QA path inside their decoded -EncodedCommand), links (rmdir, never recursive), then the QA directory content.
func TestWrCleanup(t *testing.T) {
	rem := wrServer(t)
	t.Log("before:\n" + wrPS(t, rem, `$q=`+psq(wrQA)+`
Get-ChildItem -LiteralPath $q -Force -ErrorAction SilentlyContinue | ForEach-Object { $_.Mode+' '+$_.Name+$(if($_.Attributes -band [IO.FileAttributes]::ReparsePoint){' -> '+@($_.Target)[0]}) }
Get-CimInstance Win32_Process -Filter "Name='powershell.exe' or Name='pwsh.exe'" | ForEach-Object { 'ps '+$_.ProcessId+' parent='+$_.ParentProcessId+' session='+$_.SessionId+' start='+$_.CreationDate.ToString('MM-dd HH:mm')+' '+$(if($_.CommandLine){$_.CommandLine.Substring(0,[Math]::Min(90,$_.CommandLine.Length))}) }`))
	if os.Getenv("WIN_CLEAN_DRY") != "" {
		return
	}
	t.Log(wrPS(t, rem, `$mine=@()
Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" | ForEach-Object {
  if($_.CommandLine -match '-EncodedCommand (\S+)$'){
    try{ $s=[Text.Encoding]::Unicode.GetString([Convert]::FromBase64String($Matches[1])) }catch{ $s='' }
    if($s -like '*vpsm-qa-files*' -and $_.ProcessId -ne $PID){ $mine+=$_.ProcessId }
  }
}
'orphans: '+($mine -join ',')
foreach($p in $mine){ Stop-Process -Id $p -Force -ErrorAction SilentlyContinue }`))
	t.Log(wrPS(t, rem, `$q=`+psq(wrQA)+`
if(Test-Path -LiteralPath $q){
  # Windows PowerShell 5.1 follows junctions in Get-ChildItem -Recurse and Remove-Item -Recurse deletes through them,
  # so walk by hand without entering reparse points, unlink those first, and only then delete recursively.
  function Links($p,$n){ if($n -gt 30){ return }; foreach($c in @(Get-ChildItem -LiteralPath $p -Force -ErrorAction SilentlyContinue)){ if($c.Attributes -band [IO.FileAttributes]::ReparsePoint){ $c } elseif($c.PSIsContainer){ Links $c.FullName ($n+1) } } }
  foreach($l in @(Links $q 0)){ if($l.PSIsContainer){ cmd /c rmdir "$($l.FullName)" } else { [IO.File]::Delete($l.FullName) }; 'unlinked '+$l.FullName }
  $still=@(Links $q 0)
  if($still.Count -gt 0){ 'links remain, not deleting: '+(($still|% FullName) -join ', ') } else {
    Get-ChildItem -LiteralPath $q -Force | ForEach-Object { Remove-Item -LiteralPath $_.FullName -Recurse -Force -ErrorAction Continue }
  }
  'left: ' + @(Get-ChildItem -LiteralPath $q -Recurse -Force -ErrorAction SilentlyContinue).Count
}
foreach($n in 'vpsm-chk-*','vpsm-sshdt-*','vpsm-*.tar'){ Get-ChildItem -Path $env:TEMP -Filter $n -Force -ErrorAction SilentlyContinue | ForEach-Object { Remove-Item -LiteralPath $_.FullName -Recurse -Force -ErrorAction SilentlyContinue; if(Test-Path -LiteralPath $_.FullName){ 'TEMP busy: '+$_.Name } else { 'TEMP removed: '+$_.Name } } }
'system32 vpsm*: ' + @(Get-ChildItem 'C:\Windows\System32' -Filter 'vpsm*' -ErrorAction SilentlyContinue).Count
'cmd.exe: ' + (Test-Path 'C:\Windows\System32\cmd.exe')
'ssh dir: ' + (Test-Path 'C:\ProgramData\ssh\sshd_config')`))
}

// TestWrShell runs the PowerShell in WIN_PS on the server and logs its output (ad-hoc inspection during QA).
func TestWrShell(t *testing.T) {
	if os.Getenv("WIN_PS") == "" {
		t.Skip("WIN_PS not set")
	}
	rem := wrServer(t)
	res, err := wfiExec(context.Background(), rem, os.Getenv("WIN_PS"))
	t.Logf("exit=%d err=%v\nstdout:\n%s\nstderr:\n%s", res.ExitCode, err, wfiText(res.Stdout), wfiCleanStderr(res.Stderr))
	if os.Getenv("WIN_RAW") != "" {
		t.Logf("raw stderr: %q", res.Stderr)
	}
}

// TestWrChannelRate measures the bare SSH channel: the server writes 8 MB to stdout, nothing else (a baseline for the
// transfer numbers).
func TestWrChannelRate(t *testing.T) {
	rem := wrServer(t)
	start := time.Now()
	res, err := rem.Exec(context.Background(), remote.PowerShell(`$o=[Console]::OpenStandardOutput(); $b=New-Object byte[] 65536; (New-Object Random).NextBytes($b); for($i=0;$i -lt 128;$i++){ $o.Write($b,0,$b.Length) }; $o.Flush()`), nil, false)
	el := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("stdout: %d bytes in %v (%.2f MB/s)", len(res.Stdout), el.Round(time.Millisecond), float64(len(res.Stdout))/el.Seconds()/1e6)
}
