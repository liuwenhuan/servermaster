package transfer

// Tests of the Windows side. The command text is checked directly; the PowerShell scripts are also run for real with
// PowerShell 7 (pwsh, from $VPSM_PWSH or PATH; skipped without it) on this Linux machine through a fake Remote that
// maps C:\... paths into a temporary directory. That proves the logic (hashing, atomic replace, rollback, tar
// extraction, base64 chunks, quoting) but NOT Windows PowerShell 5.1, NTFS/ACL behaviour, OpenSSH, the default shell
// being cmd, or tar.exe/bsdtar: those are in the "Windows 验证清单" of spec/design/assistant-files-contract.md.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// ---------------- text-level tests (no pwsh needed) ----------------

func TestWfiQuoting(t *testing.T) {
	cases := map[string]string{
		`C:\a b\it's`:         `'C:\a b\it''s'`,
		"C:\\中文\\‘x’":         "'C:\\中文\\‘‘x’’'",
		`C:\dir with $v\x`:    `'C:\dir with $v\x'`,
		"C:\\a`b\\\"q\"":      "'C:\\a`b\\\"q\"'",
		"C:\\a\u201ab\u201bc": "'C:\\a\u201a\u201ab\u201b\u201bc'",
	}
	for in, want := range cases {
		if got := psq(in); got != want {
			t.Errorf("psq(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestWfiSafeMember(t *testing.T) {
	for _, ok := range []string{"a.txt", "dir/sub/中文 文件.txt", "a b/c", ".hidden", "v1.2/x"} {
		if err := wfiSafeMember(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "/abs", "../x", "a/../b", "a\\b", "C:x", "a:b", "x:stream", "con", "dir/NUL.txt", "aux.", "name ", "a/b.", "a?b", "a*b", "a|b", "a\"b", "a<b", "x\ty"} {
		err := wfiSafeMember(bad)
		if !errors.Is(err, ErrUnsafeMember) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestWfiPathsAndDetect(t *testing.T) {
	if got := wfiSFTPPath(`C:\Users\a b\f.txt`); got != `/C:/Users/a b/f.txt` {
		t.Error(got)
	}
	if got := wfiJoin(`C:\x\`, "a/b.txt"); got != `C:\x\a\b.txt` {
		t.Error(got)
	}
	for p, want := range map[string]string{
		`C:\ProgramData\ssh\sshd_config`:                            "sshd",
		`c:/programdata/ssh/SSHD_CONFIG`:                            "sshd",
		`C:\Windows\System32\inetsrv\config\applicationHost.config`: "iis",
		`D:\sites\app\Web.config`:                                   "iis",
		`C:\other\file.txt`:                                         "",
		`/etc/ssh/sshd_config`:                                      "sshd",
		`/etc/nginx/nginx.conf`:                                     "nginx",
	} {
		if got := DetectConfigType(p); got != want {
			t.Errorf("DetectConfigType(%s) = %q, want %q", p, got, want)
		}
	}
	if len(WindowsConfigTypes()) != 2 || len(WindowsInterpreters()) != 3 {
		t.Error("listing")
	}
}

func TestWfiFinalizeText(t *testing.T) {
	s := winFinalize(finalizeSpec{Tmp: `C:\d\.f.vpsm-part`, Dst: `C:\d\f`, Want: "abc", Overwrite: true, Backup: true, Stamp: "S",
		PreCheck: "& x -t -f {file}", Reload: "Restart-Service sshd", Admin: true})
	for _, want := range []string{"Get-FileHash -Algorithm SHA256", "[IO.File]::Replace($tmp,$dst,$null)", "Move-Item -Force", "$pre={ param($file) & x -t -f $file }",
		"IsInRole", "exit 7", "'reloadfail'", "$rl={ param($file) Restart-Service sshd }", `'C:\d\f.vpsm-bak-S'`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(winFinalize(finalizeSpec{Tmp: "t", Dst: "d", Want: "w"}), "IsInRole") {
		t.Error("admin check without Admin")
	}
}

func TestWfiBase64Writer(t *testing.T) {
	data := make([]byte, 5000)
	rand.Read(data)
	enc, _ := io.ReadAll(newBase64Lines(bytes.NewReader(data)))
	// CRLF line ends and a missing final newline must not matter
	text := strings.ReplaceAll(strings.TrimRight(strings.TrimSuffix(string(enc), wfiEndMarker+"\n"), "\n"), "\n", "\r\n")
	var out bytes.Buffer
	w := &wfiBase64Writer{w: &out}
	for i := 0; i < len(text); i += 7 {
		w.Write([]byte(text[i:min(i+7, len(text))]))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), data) {
		t.Error("round trip differs")
	}
	if _, err := (&wfiBase64Writer{w: io.Discard}).Write([]byte("!!!not base64\n")); err == nil {
		t.Error("bad base64 accepted")
	}
}

func TestWfiRunRefusals(t *testing.T) {
	ctx := context.Background()
	w := ftrWin{}
	ok := func(name, interp string, args ...string) error {
		_, err := wfiRun(ctx, w, BytesSource(name, []byte("x")), RunOptions{Interpreter: interp, Allowed: []string{"powershell", "cmd"}, Args: args})
		return err
	}
	for _, c := range [][2]string{{"a.exe", "powershell"}, {"a.msi", "cmd"}, {"a.ps1", "python"}, {"a.ps1", "pwsh"}, {"a.ps1", "cmd"}, {"a.bat", "powershell"}, {"a.txt", "powershell"}} {
		if err := ok(c[0], c[1]); !errors.Is(err, ErrInterpreterNotAllowed) {
			t.Errorf("%v: %v", c, err)
		}
	}
	if err := ok("a.bat", "cmd", "x&calc"); err == nil || errors.Is(err, ErrInterpreterNotAllowed) {
		t.Errorf("cmd argument with & accepted: %v", err)
	}
}

func TestWfiDeployUnknownType(t *testing.T) {
	_, err := Deploy(context.Background(), ftrWin{}, BytesSource("a", []byte("x")), `C:\x\a.conf`, DeployOptions{Type: "nginx"})
	if err == nil || !strings.Contains(err.Error(), "unknown configuration type") {
		t.Errorf("%v", err)
	}
}

// ---------------- running the scripts with pwsh ----------------

func wfiPwsh(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("VPSM_PWSH"); p != "" {
		return p
	}
	p, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh not found (set VPSM_PWSH): Windows script tests skipped")
	}
	return p
}

// wfiSim is a Windows server made of a directory: C:\x\y is <root>/x/y, %TEMP% is <root>/Temp, and System32\tar.exe,
// System32\OpenSSH\sshd.exe are small shell scripts (files whose names really contain a backslash, which is what
// Join-Path 'dir' 'System32\tar.exe' makes of them on Linux).
type wfiSim struct {
	t        *testing.T
	pw       string
	root     string
	sftp     bool
	admin    bool
	sftpFail bool
	cmds     int
	last     string
	sftpFS   wfiSimFS
}

type wfiSimFS struct{ s *wfiSim }

func (f wfiSimFS) Create(p string) (io.WriteCloser, error) {
	if f.s.sftpFail {
		return nil, errors.New("sftp: permission denied")
	}
	if !strings.HasPrefix(p, "/C:/") {
		return nil, errors.New("sftp path must look like /C:/...")
	}
	return os.OpenFile(f.s.hostPath(`C:\`+strings.ReplaceAll(p[len("/C:/"):], "/", `\`)), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
}
func (wfiSimFS) Close() error { return nil }

func newWfiSim(t *testing.T) *wfiSim {
	t.Helper()
	t.Parallel() // every sim has its own directory; most of the time goes to starting pwsh
	s := &wfiSim{t: t, pw: wfiPwsh(t), root: t.TempDir(), admin: true}
	s.sftpFS = wfiSimFS{s}
	os.MkdirAll(filepath.Join(s.root, "Temp"), 0o755)
	win := filepath.Join(s.root, "Windows")
	os.MkdirAll(filepath.Join(win, "System32", "OpenSSH"), 0o755)
	os.WriteFile(filepath.Join(win, "System32", "tar.exe"), []byte("#!/bin/sh\nexec tar \"$@\"\n"), 0o755)
	os.WriteFile(filepath.Join(win, "System32", "OpenSSH", "sshd.exe"), []byte("#!/bin/sh\n# sshd -t -f FILE\nif grep -q BADOPTION \"$3\"; then echo \"$3: line 1: Bad configuration option: BADOPTION\" >&2; exit 255; fi\n"), 0o755)
	return s
}

func (s *wfiSim) hostPath(p string) string {
	return filepath.Join(s.root, strings.ReplaceAll(p[3:], `\`, "/"))
}
func (s *wfiSim) win(p string) string { return `C:\` + strings.ReplaceAll(p, "/", `\`) }

var wfiPathLit = regexp.MustCompile(`C:\\(?:[^']|'')*`)

func (s *wfiSim) mapIn(script string) string {
	script = wfiPathLit.ReplaceAllStringFunc(script, func(m string) string {
		return wfiPsBody(s.hostPath(wfiUnquote(m)))
	})
	admin := "$false"
	if s.admin {
		admin = "$true"
	}
	script = strings.ReplaceAll(script, `([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)`, admin)
	return script
}

func (s *wfiSim) mapOut(b []byte) []byte {
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		for _, k := range []string{"__VPSM_T__ dir ", "__VPSM_T__ backup "} {
			if strings.HasPrefix(l, k) && strings.HasPrefix(l[len(k):], s.root) {
				lines[i] = k + `C:\` + strings.ReplaceAll(strings.TrimPrefix(l[len(k):], s.root+"/"), "/", `\`)
			}
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

func (s *wfiSim) Windows() bool { return true }

func (s *wfiSim) Exec(ctx context.Context, c string, stdin []byte, root bool) (ExecResult, error) {
	var out bytes.Buffer
	var in io.Reader
	if stdin != nil {
		in = bytes.NewReader(stdin)
	}
	r, err := s.ExecIO(ctx, c, in, &out, root)
	r.Stdout = out.Bytes()
	return r, err
}

var wfiEnc = regexp.MustCompile(`-EncodedCommand (\S+)$`)

func (s *wfiSim) decode(c string) string {
	m := wfiEnc.FindStringSubmatch(c)
	if m == nil {
		s.t.Fatalf("not an -EncodedCommand line: %.80s", c)
	}
	raw, err := base64.StdEncoding.DecodeString(m[1])
	if err != nil {
		s.t.Fatal(err)
	}
	u := make([]uint16, len(raw)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	return string(utf16.Decode(u))
}

func (s *wfiSim) ExecIO(ctx context.Context, c string, stdin io.Reader, stdout io.Writer, root bool) (ExecResult, error) {
	s.cmds++
	if !strings.HasPrefix(c, "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand ") {
		s.t.Fatalf("not the standard PowerShell command line: %.100s", c)
	}
	if len(c) > 8000 {
		s.t.Errorf("command line of %d characters; cmd.exe allows 8191", len(c))
	}
	script := s.decode(c)
	if strings.Contains(script, "foreach($l in $input){if($l -eq '#END')") {
		// remote.PowerShellAuto: stdin is the script as base64 lines up to "#END" (remote.PSStdin)
		b, _ := io.ReadAll(stdin)
		var enc strings.Builder
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); l == "#END" {
				break
			}
			enc.WriteString(l)
		}
		body, err := base64.StdEncoding.DecodeString(enc.String())
		if err != nil {
			s.t.Fatal(err)
		}
		stdin = bytes.NewReader(remote.PSStdin(s.mapIn(string(body))))
	} else {
		script = s.mapIn(script)
	}
	s.last = script
	cmd := exec.CommandContext(ctx, s.pw, "-NoProfile", "-NonInteractive", "-EncodedCommand", wfiEncode(script))
	cmd.Env = append(os.Environ(), "TMPDIR="+filepath.Join(s.root, "Temp"), "WINDIR="+filepath.Join(s.root, "Windows"), "USERPROFILE="+s.hostPath(`C:\Users\me`),
		"PATH="+filepath.Dir(s.pw)+":"+os.Getenv("PATH"))
	cmd.Stdin = stdin
	var eb bytes.Buffer
	mw := &wfiSimOut{s: s, w: stdout}
	cmd.Stdout = mw
	cmd.Stderr = &eb
	err := cmd.Run()
	res := ExecResult{Stderr: eb.Bytes()}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return res, ctx.Err()
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitCode()
	default:
		return res, err
	}
	mw.flush()
	return res, nil
}

func wfiEncode(src string) string {
	c := remote.PowerShell(src)
	return c[strings.LastIndex(c, " ")+1:]
}

func (s *wfiSim) OpenSFTP(ctx context.Context) (SFTP, error) {
	if !s.sftp {
		return nil, ErrNoSFTP
	}
	return s.sftpFS, nil
}

func (s *wfiSim) read(p string) string {
	s.t.Helper()
	b, err := os.ReadFile(s.hostPath(p))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

func (s *wfiSim) write(p, content string) {
	s.t.Helper()
	hp := s.hostPath(p)
	os.MkdirAll(filepath.Dir(hp), 0o755)
	if err := os.WriteFile(hp, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *wfiSim) noLeftovers() {
	s.t.Helper()
	var left []string
	filepath.WalkDir(s.root, func(p string, d os.DirEntry, err error) error {
		if err == nil && (strings.Contains(d.Name(), ".vpsm-part") || strings.HasPrefix(d.Name(), "vpsm-")) {
			left = append(left, p)
		}
		return nil
	})
	if len(left) > 0 {
		s.t.Errorf("temporary files left behind: %v", left)
	}
}

func wfiSum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func TestWfiPutBothTransports(t *testing.T) {
	for _, sftp := range []bool{false, true} {
		name := map[bool]string{false: "stream", true: "sftp"}[sftp]
		t.Run(name, func(t *testing.T) {
			s := newWfiSim(t)
			s.sftp = sftp
			data := make([]byte, 3<<20+17) // many chunks, not a multiple of the line size
			rand.Read(data)
			dst := `C:\Data\中文 dir\it's ‘q’ [1].bin`
			os.MkdirAll(s.hostPath(`C:\Data\中文 dir`), 0o755)
			res, err := Put(context.Background(), s, BytesSource("f.bin", data), dst, PutOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if res.Method != name || res.SHA256 != wfiSum(data) || res.Overwrote || res.BackupPath != "" {
				t.Errorf("%+v", res)
			}
			if got := s.read(dst); got != string(data) {
				t.Error("content differs")
			}
			// overwrite: backed up, replaced, nothing left over
			data2 := []byte("second version")
			res, err = Put(context.Background(), s, BytesSource("f.bin", data2), dst, PutOptions{Overwrite: true})
			if err != nil {
				t.Fatal(err)
			}
			if !res.Overwrote || res.BackupPath == "" || !strings.HasPrefix(res.BackupPath, dst+".vpsm-bak-") {
				t.Errorf("%+v", res)
			}
			if s.read(dst) != string(data2) || s.read(res.BackupPath) != string(data) {
				t.Error("replace or backup content wrong")
			}
			// without overwrite nothing is touched
			if _, err := Put(context.Background(), s, BytesSource("f.bin", []byte("third")), dst, PutOptions{}); !errors.Is(err, ErrExists) {
				t.Errorf("want ErrExists, got %v", err)
			}
			if s.read(dst) != string(data2) {
				t.Error("target changed")
			}
			s.noLeftovers()
		})
	}
}

func TestWfiPutDirsAndHash(t *testing.T) {
	s := newWfiSim(t)
	if _, err := Put(context.Background(), s, BytesSource("f", []byte("x")), `C:\none\f.txt`, PutOptions{}); !errors.Is(err, ErrNoDir) {
		t.Errorf("want ErrNoDir, got %v", err)
	}
	if _, err := Put(context.Background(), s, BytesSource("f", []byte("x")), `C:\a\b c\f.txt`, PutOptions{MakeParents: true}); err != nil {
		t.Fatal(err)
	}
	if s.read(`C:\a\b c\f.txt`) != "x" {
		t.Error("content")
	}
	// the server sees different bytes than were sent: refused, target and temp file untouched
	s.write(`C:\a\keep.txt`, "old")
	_, err := Put(context.Background(), s, BytesSource("f", []byte("new content")), `C:\a\keep.txt`, PutOptions{Overwrite: true, Uploader: wfiBadUploader{s}})
	var hm *HashMismatchError
	if !errors.As(err, &hm) {
		t.Fatalf("want HashMismatchError, got %v", err)
	}
	if s.read(`C:\a\keep.txt`) != "old" {
		t.Error("target modified")
	}
	s.noLeftovers()
}

type wfiBadUploader struct{ s *wfiSim }

func (wfiBadUploader) Method() string { return "bad" }
func (u wfiBadUploader) Upload(ctx context.Context, dst string, r io.Reader, size int64) error {
	b, _ := io.ReadAll(r)
	b[0] ^= 0xff
	return os.WriteFile(u.s.hostPath(dst), b, 0o600)
}

func TestWfiDeploySshd(t *testing.T) {
	ctx := context.Background()
	s := newWfiSim(t)
	cfg := `C:\ProgramData\ssh\sshd_config`
	s.write(cfg, "Port 22\n")
	// invalid: rejected before the target is touched
	res, err := Deploy(ctx, s, BytesSource("c", []byte("BADOPTION yes\n")), cfg, DeployOptions{Type: "sshd"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "validate_failed" || res.Replaced || !strings.Contains(res.ValidateOutput, "Bad configuration option") || s.read(cfg) != "Port 22\n" {
		t.Errorf("%+v", res)
	}
	// valid: replaced, backed up, no restart unless asked
	res, err = Deploy(ctx, s, BytesSource("c", []byte("Port 2222\n")), cfg, DeployOptions{Type: "sshd"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "ok" || !res.Validated || !res.Replaced || res.Reloaded || res.BackupPath == "" || s.read(cfg) != "Port 2222\n" || s.read(res.BackupPath) != "Port 22\n" {
		t.Errorf("%+v", res)
	}
	// restart requested but it fails (no Restart-Service on Linux): the old file comes back
	res, err = Deploy(ctx, s, BytesSource("c", []byte("Port 3333\n")), cfg, DeployOptions{Type: "sshd", Restart: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "reload_failed" || !res.RolledBack || s.read(cfg) != "Port 2222\n" {
		t.Errorf("%+v content %q", res, s.read(cfg))
	}
	// not an administrator
	s.admin = false
	if _, err := Deploy(ctx, s, BytesSource("c", []byte("Port 1\n")), cfg, DeployOptions{Type: "sshd"}); !errors.Is(err, ErrNotAdmin) {
		t.Errorf("want ErrNotAdmin, got %v", err)
	}
	if s.read(cfg) != "Port 2222\n" {
		t.Error("changed without admin")
	}
	s.noLeftovers()
}

func TestWfiDeployIIS(t *testing.T) {
	s := newWfiSim(t)
	cfg := `C:\inetpub\app\web.config`
	s.write(cfg, "<configuration/>")
	res, err := Deploy(context.Background(), s, BytesSource("w", []byte("<configuration><x></configuration>")), cfg, DeployOptions{Type: "iis"})
	if err != nil || res.Status != "validate_failed" || s.read(cfg) != "<configuration/>" {
		t.Errorf("%+v %v", res, err)
	}
	res, err = Deploy(context.Background(), s, BytesSource("w", []byte("<?xml version=\"1.0\"?><other/>")), cfg, DeployOptions{Type: "iis"})
	if err != nil || res.Status != "validate_failed" {
		t.Errorf("wrong root: %+v %v", res, err)
	}
	res, err = Deploy(context.Background(), s, BytesSource("w", []byte("<configuration><system.webServer/></configuration>")), cfg, DeployOptions{Type: "iis"})
	if err != nil || res.Status != "ok" || !strings.Contains(s.read(cfg), "system.webServer") {
		t.Errorf("%+v %v", res, err)
	}
}

func TestWfiPutDir(t *testing.T) {
	for _, tar := range []bool{true, false} {
		name := map[bool]string{true: "tar", false: "files"}[tar]
		t.Run(name, func(t *testing.T) {
			s := newWfiSim(t)
			if !tar {
				os.Remove(filepath.Join(s.root, "Windows", "System32", "tar.exe"))
			}
			src := t.TempDir()
			os.MkdirAll(filepath.Join(src, "sub", "深 层"), 0o755)
			os.MkdirAll(filepath.Join(src, "empty"), 0o755)
			os.WriteFile(filepath.Join(src, "a.txt"), []byte("A"), 0o644)
			os.WriteFile(filepath.Join(src, "sub", "深 层", "it's b.txt"), []byte("B"), 0o644)
			big := make([]byte, 600<<10)
			rand.Read(big)
			os.WriteFile(filepath.Join(src, "sub", "big.bin"), big, 0o644)
			os.WriteFile(filepath.Join(src, "skip.log"), []byte("log"), 0o644)
			dst := `C:\site\my app`
			plan, err := PutDir(context.Background(), s, src, dst, DirOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if plan.Files != 3 || plan.Excluded != 1 {
				t.Errorf("%+v", plan)
			}
			if s.read(dst+`\a.txt`) != "A" || s.read(dst+`\sub\深 层\it's b.txt`) != "B" || s.read(dst+`\sub\big.bin`) != string(big) {
				t.Error("content")
			}
			if st, err := os.Stat(s.hostPath(dst + `\empty`)); err != nil || !st.IsDir() {
				t.Errorf("empty directory missing: %v", err)
			}
			if _, err := os.Stat(s.hostPath(dst + `\skip.log`)); err == nil {
				t.Error("excluded file sent")
			}
			s.noLeftovers()
			// a second upload into the now non-empty directory needs Overwrite
			if _, err := PutDir(context.Background(), s, src, dst, DirOptions{}); !errors.Is(err, ErrExists) {
				t.Errorf("want ErrExists, got %v", err)
			}
			if _, err := PutDir(context.Background(), s, src, dst, DirOptions{Overwrite: true}); err != nil {
				t.Errorf("overwrite: %v", err)
			}
		})
	}
}

func TestWfiPutDirRefusesWindowsHostileNames(t *testing.T) {
	s := newWfiSim(t)
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "ok.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(src, "bad:stream.txt"), []byte("x"), 0o644)
	_, err := PutDir(context.Background(), s, src, `C:\out`, DirOptions{})
	if !errors.Is(err, ErrUnsafeMember) {
		t.Errorf("want ErrUnsafeMember, got %v", err)
	}
	if _, serr := os.Stat(s.hostPath(`C:\out`)); serr == nil {
		t.Error("target created before the names were checked")
	}
}

func TestWfiExtractRefusesEscapingArchive(t *testing.T) {
	// the server-side member check on its own: a tar with ../evil is not extracted
	s := newWfiSim(t)
	work := t.TempDir()
	os.WriteFile(filepath.Join(work, "evil"), []byte("evil"), 0o644)
	tarPath := filepath.Join(work, "x.tar")
	if out, err := exec.Command("tar", "-cf", tarPath, "-C", work, "--transform=s,^evil,../evil,", "evil").CombinedOutput(); err != nil {
		t.Skipf("cannot build the test archive: %v %s", err, out)
	}
	raw, _ := os.ReadFile(tarPath)
	os.MkdirAll(s.hostPath(`C:\dst`), 0o755)
	r, err := wfiStdinCommand(context.Background(), s, wfiExtractCommand(`C:\dst`), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if r.ExitCode != 4 {
		t.Errorf("exit %d, stderr %s", r.ExitCode, r.Stderr)
	}
	if _, err := os.Stat(filepath.Join(s.root, "evil")); err == nil {
		t.Error("escaped the target directory")
	}
	s.noLeftovers()
}

func TestWfiRun(t *testing.T) {
	s := newWfiSim(t)
	ctx := context.Background()
	script := "param($a,$b)\nWrite-Output \"args:$a|$b\"\n[Console]::Error.WriteLine('to stderr')\nWrite-Output (Split-Path -Leaf (Get-Location).Path)\nexit 7\n"
	res, err := Run(ctx, s, BytesSource("my script.ps1", []byte(script)), RunOptions{Interpreter: "pwsh", Allowed: []string{"pwsh"}, Args: []string{"it's", "two words"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 7 || !strings.Contains(string(res.Stdout), "args:it's|two words") || !strings.Contains(string(res.Stderr), "to stderr") || res.SHA256 != wfiSum([]byte(script)) {
		t.Errorf("%+v stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	// the random directory is gone, nothing else left
	entries, _ := os.ReadDir(filepath.Join(s.root, "Temp", "servermaster-upload"))
	if len(entries) != 0 {
		t.Errorf("upload directory not cleaned: %v", entries)
	}
	// a failing interpreter start still cleans up
	res, err = Run(ctx, s, BytesSource("ok.ps1", []byte("throw 'boom'")), RunOptions{Interpreter: "pwsh", Allowed: []string{"pwsh"}})
	if err != nil || res.ExitCode == 0 {
		t.Errorf("%+v %v", res, err)
	}
	entries, _ = os.ReadDir(filepath.Join(s.root, "Temp", "servermaster-upload"))
	if len(entries) != 0 {
		t.Errorf("not cleaned after failure: %v", entries)
	}
	// approved-hash binding
	if _, err := Run(ctx, s, BytesSource("a.ps1", []byte("1")), RunOptions{Interpreter: "pwsh", Allowed: []string{"pwsh"}, WantSHA256: wfiSum([]byte("2"))}); err == nil {
		t.Error("hash binding ignored")
	}
}

func TestWfiDownload(t *testing.T) {
	s := newWfiSim(t)
	data := make([]byte, 300<<10+5)
	rand.Read(data)
	s.write(`C:\logs\a b\x.bin`, string(data))
	out := filepath.Join(t.TempDir(), "x.bin")
	res, err := Download(context.Background(), s, `C:\logs\a b\x.bin`, out, DownloadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	if !bytes.Equal(got, data) || res.SHA256 != wfiSum(data) || res.Bytes != int64(len(data)) {
		t.Errorf("%+v", res)
	}
	if _, err := os.Stat(out + ".vpsm-part"); err == nil {
		t.Error("part file left")
	}
	if _, err := Download(context.Background(), s, `C:\logs\a b\x.bin`, out+"2", DownloadOptions{MaxBytes: 1000}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("want ErrTooLarge, got %v", err)
	}
	if _, err := os.Stat(out + "2"); err == nil {
		t.Error("file created despite the limit")
	}
	if _, err := Download(context.Background(), s, `C:\logs\a b\x.bin`, out+"3", DownloadOptions{WantSHA256: wfiSum([]byte("other"))}); err == nil {
		t.Error("hash binding ignored")
	}
	if _, err := Download(context.Background(), s, `C:\logs\none.txt`, out+"4", DownloadOptions{}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("%v", err)
	}
	if _, err := Download(context.Background(), s, `/etc/passwd`, out+"5", DownloadOptions{}); err == nil {
		t.Error("posix path accepted for Windows")
	}
}

// wfiUnquote undoes the doubling psq applies to quote characters inside a literal; wfiPsBody applies it again.
func wfiUnquote(m string) string {
	for _, q := range []string{"'", "\u2018", "\u2019", "\u201a", "\u201b"} {
		m = strings.ReplaceAll(m, q+q, q)
	}
	return m
}

func wfiPsBody(s string) string { q := psq(s); return q[1 : len(q)-1] }

func TestWfiSFTPFailureFallsBackToStream(t *testing.T) {
	s := newWfiSim(t)
	s.sftp, s.sftpFail = true, true
	os.MkdirAll(s.hostPath(`C:\d`), 0o755)
	res, err := Put(context.Background(), s, BytesSource("f", []byte("payload")), `C:\d\f.txt`, PutOptions{})
	if err != nil || res.Method != "stream" || s.read(`C:\d\f.txt`) != "payload" {
		t.Errorf("%+v %v", res, err)
	}
}

func TestWfiCleanStderr(t *testing.T) {
	in := "#< CLIXML\r\n<Objs Version=\"1.1.0.1\" xmlns=\"http://schemas.microsoft.com/powershell/2004/04\"><S S=\"Error\">Access to the path is denied._x000D__x000A_</S><S S=\"Error\">at &lt;ScriptBlock&gt;</S></Objs>"
	got := string(wfiCleanStderr([]byte(in)))
	if got != "Access to the path is denied.\nat <ScriptBlock>" {
		t.Errorf("%q", got)
	}
	if string(wfiCleanStderr([]byte("plain"))) != "plain" {
		t.Error("plain text changed")
	}
	err := wfiExecError("upload", ExecResult{ExitCode: 1, Stderr: []byte(in)})
	if !strings.Contains(err.Error(), "denied") || !strings.Contains(err.Error(), "管理员") {
		t.Errorf("%v", err)
	}
}

// wfiSimOut passes the script's stdout through as it is written (the flow-control bytes must arrive while the script
// runs) and maps the lines that carry paths once they are complete.
type wfiSimOut struct {
	s   *wfiSim
	w   io.Writer
	buf []byte
}

func (o *wfiSimOut) Write(p []byte) (int, error) {
	o.buf = append(o.buf, p...)
	for {
		i := bytes.IndexByte(o.buf, '\n')
		if i < 0 {
			break
		}
		o.w.Write(o.s.mapOut(o.buf[:i+1]))
		o.buf = o.buf[i+1:]
	}
	// an incomplete line that cannot be a __VPSM_ line (the protocol's R and + bytes) goes out at once
	if len(o.buf) > 0 && o.buf[0] != '_' {
		o.w.Write(o.buf)
		o.buf = nil
	}
	return len(p), nil
}

func (o *wfiSimOut) flush() {
	if len(o.buf) > 0 {
		o.w.Write(o.s.mapOut(o.buf))
		o.buf = nil
	}
}

// wfiFlowRemote is a Windows server whose stdin command behaves as scripted: calls before okAt stall (the script
// never says it has read everything), later calls follow the protocol.
type wfiFlowRemote struct {
	ftrWin
	calls  *int
	okAt   int
	silent bool // never even says R
}

func (w wfiFlowRemote) ExecIO(ctx context.Context, c string, stdin io.Reader, out io.Writer, root bool) (ExecResult, error) {
	*w.calls++
	if w.silent {
		go io.Copy(io.Discard, stdin) // the SSH session reads stdin whatever the script does
		<-ctx.Done()
		return ExecResult{ExitCode: -1}, ctx.Err()
	}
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
	if *w.calls >= w.okAt {
		out.Write([]byte("D"))
		return ExecResult{}, nil
	}
	<-ctx.Done()
	return ExecResult{ExitCode: -1}, ctx.Err()
}

func wfiFastTimeouts(t *testing.T) {
	r, a, d := wfiReadyTimeout, wfiAckTimeout, wfiDoneTimeout
	wfiReadyTimeout, wfiAckTimeout, wfiDoneTimeout = 300*time.Millisecond, 300*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { wfiReadyTimeout, wfiAckTimeout, wfiDoneTimeout = r, a, d })
}

func TestWfiStdinStallIsRetried(t *testing.T) {
	wfiFastTimeouts(t)
	calls := 0
	rem := wfiFlowRemote{ftrWin: ftrWin{}, calls: &calls, okAt: 3}
	res, err := Put(context.Background(), rem, BytesSource("f", bytes.Repeat([]byte("x"), 200_000)), `C:\t\f.bin`, PutOptions{Overwrite: true})
	if err != nil || res.Method != "stream" || calls != 3 {
		t.Errorf("res %+v err %v calls %d", res, err, calls)
	}
	// a stream that never recovers gives up after three attempts with the stall error
	calls = 0
	rem.okAt = 99
	if _, err := Put(context.Background(), rem, BytesSource("f", []byte("x")), `C:\t\f.bin`, PutOptions{Overwrite: true}); !errors.Is(err, errWfiStall) || calls != 3 {
		t.Errorf("err %v calls %d", err, calls)
	}
	// no ready signal at all
	calls = 0
	rem.silent = true
	if _, err := Put(context.Background(), rem, BytesSource("f", []byte("x")), `C:\t\f.bin`, PutOptions{Overwrite: true}); !errors.Is(err, errWfiStall) {
		t.Errorf("silent: %v", err)
	}
}

func TestWfiGateWindow(t *testing.T) {
	// with nobody acknowledging, the gate releases exactly wfiWindowBlocks full blocks and then stalls
	wfiFastTimeouts(t)
	flow := newWfiFlow()
	flow.Write([]byte("R"))
	data := bytes.Repeat([]byte("y"), 57*wfiBlockLines*(wfiWindowBlocks+2))
	g := newWfiGate(context.Background(), newBase64Lines(bytes.NewReader(data)), flow)
	var got int
	buf := make([]byte, 4096)
	var err error
	for err == nil {
		var n int
		n, err = g.Read(buf)
		got += n
	}
	if !errors.Is(err, errWfiStall) || got != wfiWindowBlocks*wfiBlockLines*77 {
		t.Errorf("got %d bytes, err %v", got, err)
	}
}

// A receiving script that fails before it reads anything (here: the target directory does not exist) must end the
// upload at once with its own error, not leave the sender waiting for the ready signal (seen on a real server when an
// orphaned process still held the temporary file open).
func TestWfiStreamScriptFailureEndsUpload(t *testing.T) {
	s := newWfiSim(t)
	done := make(chan error, 1)
	go func() {
		done <- streamUpload(context.Background(), s, `C:\no\such\dir\f.bin`, bytes.NewReader(make([]byte, 10_000)), false)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("upload into a missing directory succeeded")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("upload hangs although the script failed")
	}
}

func TestWfiGateStopsOnFailureSignal(t *testing.T) {
	flow := newWfiFlow()
	flow.Write([]byte("F"))
	g := newWfiGate(context.Background(), newBase64Lines(strings.NewReader("data")), flow)
	if _, err := g.Read(make([]byte, 10)); !errors.Is(err, errWfiRemote) {
		t.Errorf("%v", err)
	}
}

func TestWfiArgQuote(t *testing.T) {
	for in, want := range map[string]string{"a": "a", "": `""`, "two words": `"two words"`, `it's`: `it's`,
		`say "hi"`: `"say \"hi\""`, `C:\dir\`: `C:\dir\`, `C:\my dir\`: `"C:\my dir\\"`, `a\"b`: `"a\\\"b"`} {
		if got := wfiArgQuote(in); got != want {
			t.Errorf("%q: %s want %s", in, got, want)
		}
	}
}

// The actions give Put the resolved path of a link (the approval names the link's target); writing there must leave
// the link a link and change the file it points to.
func TestWfiPutToResolvedLinkTarget(t *testing.T) {
	s := newWfiSim(t)
	os.MkdirAll(s.hostPath(`C:\qa\data`), 0o755)
	os.WriteFile(s.hostPath(`C:\qa\data\app.conf`), []byte("old"), 0o644)
	if err := os.Symlink("data/app.conf", s.hostPath(`C:\qa\innocent.txt`)); err != nil {
		t.Fatal(err)
	}
	if _, err := Put(context.Background(), s, BytesSource("app.conf", []byte("new")), `C:\qa\data\app.conf`, PutOptions{Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(s.hostPath(`C:\qa\innocent.txt`)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is gone: %v", err)
	}
	if got := s.read(`C:\qa\innocent.txt`); got != "new" {
		t.Errorf("through the link: %q", got)
	}
}

// The file window's operations through the pwsh simulation: a folder link with a relative target used to end the
// listing early (a folder has no DirectoryName), and the home folder and the folders above it are refused by the
// server-side script even when the caller does not know the home folder.
func TestWfiFsOpsSim(t *testing.T) {
	s := newWfiSim(t)
	ctx := context.Background()
	os.MkdirAll(s.hostPath(`C:\Users\me\docs`), 0o755)
	os.MkdirAll(s.hostPath(`C:\qa\real`), 0o755)
	os.WriteFile(s.hostPath(`C:\qa\real\f.txt`), []byte("x"), 0o644)
	os.Symlink("real", s.hostPath(`C:\qa\dlink`))
	os.WriteFile(s.hostPath(`C:\qa\z.txt`), []byte("zz"), 0o644)
	l, err := List(ctx, s, `C:\qa`, ListOptions{Max: 50})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]Entry{}
	for _, e := range l.Entries {
		names[e.Name] = e
	}
	if len(l.Entries) != 3 || names["dlink"].Kind != "link" || !names["dlink"].LinkDir || names["dlink"].Broken || names["z.txt"].Size != 2 {
		t.Errorf("listing %+v", l.Entries)
	}
	if err := Mkdir(ctx, s, `C:\qa\new`, false); err != nil {
		t.Error(err)
	}
	if err := Mkdir(ctx, s, `C:\qa\no\new`, false); !errors.Is(err, ErrNoDir) {
		t.Errorf("mkdir without parent: %v", err)
	}
	for _, p := range []string{`C:\Users\me`, `C:\Users\me\.`} {
		if err := Remove(ctx, s, p, false); !errors.Is(err, ErrRefused) {
			t.Errorf("remove %s: %v", p, err)
		}
		if err := Rename(ctx, s, p, `C:\qa\moved`, false); !errors.Is(err, ErrRefused) {
			t.Errorf("rename %s: %v", p, err)
		}
	}
	if _, err := os.Stat(s.hostPath(`C:\Users\me\docs`)); err != nil {
		t.Errorf("home changed: %v", err)
	}
	if err := Remove(ctx, s, `C:\Users\me\docs`, false); err != nil {
		t.Errorf("a folder inside home: %v", err)
	}
}
