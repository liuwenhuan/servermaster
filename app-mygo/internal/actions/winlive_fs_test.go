package actions

// Live test of the file window's operations against the real Windows server (see winlive_test.go for the environment
// variables): transfer.List / Mkdir / Rename / Remove / GetDir, the fs.* actions, and fs.copy streaming in both
// directions between Windows and an SSH server running in this process (actions/fs_test.go), and Windows to Windows.
// Everything is written below WIN_QA\fs; the links into C:\Windows are only listed, never deleted or written through.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// winFsEnv is an Env with the real Windows server "win" and an in-process SSH server "a".
func winFsEnv(t *testing.T) (*Env, *Registry, *fssServer) {
	t.Helper()
	host, pass := os.Getenv("WIN_HOST"), os.Getenv("WIN_PASS")
	if host == "" || pass == "" {
		t.Skip("WIN_HOST/WIN_PASS not set")
	}
	user := os.Getenv("WIN_USER")
	if user == "" {
		user = "test"
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	ctx := context.Background()
	win := store.Server{ID: "win", Alias: "win", Host: host, Port: 22, Username: user, AuthType: "password", OSFamily: "windows", HostKeyFP: os.Getenv("WIN_HOSTFP")}
	if win.HostKeyFP == "" {
		t.Skip("WIN_HOSTFP not set (the host key is pinned, nothing is trusted on first use here)")
	}
	if _, err := c.SaveServer(ctx, win, core.Credentials{Password: pass}); err != nil {
		t.Fatal(err)
	}
	a := fssStart(t)
	h, p, _ := net.SplitHostPort(a.addr)
	port, _ := strconv.Atoi(p)
	lu := os.Getenv("USER")
	if lu == "" {
		lu = "tester"
	}
	sv := store.Server{ID: "a", Alias: "a", Host: h, Port: port, Username: lu, AuthType: "password", Sort: 1}
	res, err := c.Probe(ctx, sv, core.Credentials{Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	sv.HostKeyFP = res.Fingerprint
	if _, err := c.SaveServer(ctx, sv, core.Credentials{Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	fsHomes.Range(func(k, _ any) bool { fsHomes.Delete(k); return true })
	env := &Env{Core: c, Host: &fakeHost{}}
	return env, Default(env), a
}

func winRem(t *testing.T, env *Env) transfer.Remote {
	t.Helper()
	tg, err := env.Core.Resolve(context.Background(), "win")
	if err != nil {
		t.Fatal(err)
	}
	return transfer.NewSSH(env.Core.Pool, tg)
}

func winSHA(t *testing.T, env *Env, p string) string {
	t.Helper()
	return strings.ToLower(winPS(t, env, "(Get-FileHash -Algorithm SHA256 -LiteralPath "+psQ(p)+").Hash"))
}

func shaOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// winFsClean removes base: links first (rmdir / File.Delete, never followed), then the rest.
func winFsClean(t *testing.T, env *Env, base string) {
	winPS(t, env, `$b=`+psQ(base)+`
function Links($p,$n){ if($n -gt 30){ return }; foreach($c in @(Get-ChildItem -LiteralPath $p -Force -ErrorAction SilentlyContinue)){ if($c.Attributes -band [IO.FileAttributes]::ReparsePoint){ $c } elseif($c.PSIsContainer){ Links $c.FullName ($n+1) } } }
if(Test-Path -LiteralPath $b){
  foreach($l in @(Links $b 0)){ if($l.PSIsContainer){ cmd /c rmdir "$($l.FullName)" } else { [IO.File]::Delete($l.FullName) } }
  if(@(Links $b 0).Count -eq 0){ Remove-Item -LiteralPath $b -Recurse -Force }
}`)
}

// winNoParts lists .vpsm-part leftovers below a Windows folder.
func winNoParts(t *testing.T, env *Env, dir string) {
	t.Helper()
	if out := winPS(t, env, "Get-ChildItem -LiteralPath "+psQ(dir)+" -Recurse -Force -ErrorAction SilentlyContinue | Where-Object { $_.Name -like '*.vpsm-part*' } | ForEach-Object { $_.FullName }"); out != "" {
		t.Errorf("left on Windows: %s", out)
	}
}

func TestWinLiveFsOps(t *testing.T) {
	env, _, _ := winFsEnv(t)
	rem := winRem(t, env)
	ctx := context.Background()
	base := winQA() + `\fs`
	winFsClean(t, env, base)
	t.Cleanup(func() { winFsClean(t, env, base) })
	t.Log(winPS(t, env, `$ErrorActionPreference='Stop';$b=`+psQ(base)+`
New-Item -ItemType Directory -Force -Path "$b\ops\real\sub","$b\ops\victim" | Out-Null
Set-Content -LiteralPath "$b\ops\real\f.txt" -Value x
Set-Content -LiteralPath "$b\ops\victim\keep.txt" -Value keep
Set-Content -LiteralPath "$b\ops\中文 文件.txt" -Value 内容 -Encoding UTF8
Set-Content -LiteralPath "$b\ops\hidden.txt" -Value h; (Get-Item -LiteralPath "$b\ops\hidden.txt").Attributes='Hidden'
Set-Content -LiteralPath "$b\ops\.dot" -Value d
cmd /c mklink /J "$b\ops\jwin" C:\Windows 2>&1
cmd /c mklink /D "$b\ops\dreal" real 2>&1
cmd /c mklink "$b\ops\freal.txt" real\f.txt 2>&1
cmd /c mklink "$b\ops\broken.txt" nothere.txt 2>&1
cmd /c mklink /J "$b\ops\jvictim" "$b\ops\victim" 2>&1
New-Item -ItemType Directory -Force -Path "$b\ops\holder" | Out-Null
cmd /c mklink /J "$b\ops\holder\jv" "$b\ops\victim" 2>&1
cmd /c mklink /D "$b\ops\holder\dv" "$b\ops\victim" 2>&1`))

	t.Log("== List")
	drives, err := transfer.List(ctx, rem, "/", transfer.ListOptions{Max: 100})
	t.Logf("drives: %+v %v", drives.Entries, err)
	if err != nil || len(drives.Entries) == 0 || drives.Entries[0].Name != "C:" && !strings.Contains(drivesNames(drives), "C:") {
		t.Errorf("drive list: %+v %v", drives, err)
	}
	home, err := transfer.List(ctx, rem, "", transfer.ListOptions{Max: 5})
	t.Logf("home: path=%q home=%q n=%d truncated=%v err=%v", home.Path, home.Home, len(home.Entries), home.Truncated, err)
	if err != nil || !strings.EqualFold(home.Path, home.Home) || !strings.Contains(strings.ToLower(home.Home), `c:\users\`) {
		t.Errorf("home listing")
	}
	l, err := transfer.List(ctx, rem, base+`\ops`, transfer.ListOptions{Max: 100})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]transfer.Entry{}
	for _, e := range l.Entries {
		by[e.Name] = e
		t.Logf("  %-14s kind=%-4s size=%-3d hidden=%-5v target=%q linkdir=%v broken=%v mtime=%s", e.Name, e.Kind, e.Size, e.Hidden, e.Target, e.LinkDir, e.Broken, e.MTime.Format("2006-01-02 15:04"))
	}
	check := func(name, kind string, ok func(transfer.Entry) bool) {
		e, found := by[name]
		if !found || e.Kind != kind || ok != nil && !ok(e) {
			t.Errorf("%s: %+v (found %v)", name, e, found)
		}
	}
	check("中文 文件.txt", "file", func(e transfer.Entry) bool { return e.Size > 0 && !e.Hidden && time.Since(e.MTime) < time.Hour })
	check("hidden.txt", "file", func(e transfer.Entry) bool { return e.Hidden })
	check(".dot", "file", func(e transfer.Entry) bool { return e.Hidden })
	check("real", "dir", nil)
	check("jwin", "link", func(e transfer.Entry) bool {
		return e.LinkDir && strings.EqualFold(e.Target, `C:\Windows`) && !e.Broken && e.IsDir()
	})
	check("dreal", "link", func(e transfer.Entry) bool { return e.LinkDir && e.Target == "real" && !e.Broken })
	check("freal.txt", "link", func(e transfer.Entry) bool { return !e.LinkDir && !e.Broken })
	check("broken.txt", "link", func(e transfer.Entry) bool { return e.Broken })
	for _, p := range []string{base + `\nope`, base + `\ops\real\f.txt`} {
		_, err := transfer.List(ctx, rem, p, transfer.ListOptions{Max: 10})
		t.Logf("list %s: %v", p, err)
		if err == nil {
			t.Errorf("list %s worked", p)
		}
	}
	if _, err := transfer.List(ctx, rem, base+`\ops\jwin\System32\drivers\etc`, transfer.ListOptions{Max: 50}); err != nil {
		t.Errorf("list through a junction: %v", err)
	}

	t.Log("== Mkdir / Rename / Remove")
	if err := transfer.Mkdir(ctx, rem, base+`\ops\新 文件夹`, false); err != nil {
		t.Error(err)
	}
	if err := transfer.Mkdir(ctx, rem, base+`\ops\新 文件夹`, false); !errors.Is(err, transfer.ErrExists) {
		t.Errorf("mkdir existing: %v", err)
	}
	if err := transfer.Mkdir(ctx, rem, base+`\ops\no\such`, false); !errors.Is(err, transfer.ErrNoDir) {
		t.Errorf("mkdir without parent: %v", err)
	}
	if err := transfer.Rename(ctx, rem, base+`\ops\新 文件夹`, base+`\ops\改名 ‘q’`, false); err != nil {
		t.Error(err)
	}
	if err := transfer.Rename(ctx, rem, base+`\ops\改名 ‘q’`, base+`\ops\real`, false); !errors.Is(err, transfer.ErrExists) {
		t.Errorf("rename onto an existing name: %v", err)
	}
	if err := transfer.Rename(ctx, rem, base+`\ops\gone`, base+`\ops\x`, false); !errors.Is(err, transfer.ErrNotFound) {
		t.Errorf("rename missing: %v", err)
	}
	for _, p := range []string{base + `\ops\改名 ‘q’`, base + `\ops\中文 文件.txt`, base + `\ops\freal.txt`, base + `\ops\dreal`, base + `\ops\jvictim`, base + `\ops\holder`} {
		if err := transfer.Remove(ctx, rem, p, false); err != nil {
			t.Errorf("remove %s: %v", p, err)
		}
	}
	if err := transfer.Remove(ctx, rem, base+`\ops\gone`, false); !errors.Is(err, transfer.ErrNotFound) {
		t.Errorf("remove missing: %v", err)
	}
	// removing a link (or a folder holding links) never touches what the links point to
	if got := winPS(t, env, `@(Test-Path -LiteralPath `+psQ(base+`\ops\real\f.txt`)+`; Test-Path -LiteralPath `+psQ(base+`\ops\victim\keep.txt`)+`; Test-Path -LiteralPath `+psQ(base+`\ops\holder`)+`) -join ','`); got != "True,True,False" {
		t.Errorf("link targets after remove (real\\f.txt, victim\\keep.txt, holder gone): %s", got)
	}
	// never removed or renamed, whoever asks: nothing is sent to the server
	for _, p := range []string{`C:\`, `C:\Windows`, `C:\Users`, `C:\Program Files`, `C:\ProgramData`, `C:\Windows\System32`, home.Home, home.Home + `\`} {
		// the home folder itself is only renamed here (refused by the server-side guard); its removal is checked in
		// the pwsh simulation and through fs.delete, never against the real home folder
		if !strings.EqualFold(strings.TrimRight(p, `\`), home.Home) {
			if err := transfer.Remove(ctx, rem, p, false); err == nil {
				t.Errorf("remove %s worked", p)
			} else {
				t.Logf("remove %s: %v", p, err)
			}
		}
		err := transfer.Rename(ctx, rem, p, `C:\vpsm-qa-renamed`, false)
		t.Logf("rename %s: %v", p, err)
		if err == nil {
			t.Errorf("rename %s worked", p)
		} else if p == home.Home && !errors.Is(err, transfer.ErrRefused) {
			t.Errorf("rename of the home folder not refused by the guard: %v", err)
		}
	}
	if got := winPS(t, env, `@(Test-Path C:\Windows\System32\cmd.exe; Test-Path C:\vpsm-qa-renamed; Test-Path $env:USERPROFILE) -join ','`); got != "True,False,True" {
		t.Errorf("after the refused calls: %s", got)
	}

	t.Log("== GetDir")
	winPS(t, env, `$b=`+psQ(base+`\get`)+`; New-Item -ItemType Directory -Force -Path "$b\网站\css","$b\空目录" | Out-Null
[IO.File]::WriteAllText("$b\网站\index.html","<h1>你好</h1>"); [IO.File]::WriteAllText("$b\网站\css\a b.css","body{}"); [IO.File]::WriteAllText("$b\empty.txt","")
cmd /c mklink /J "$b\jw" C:\Windows 2>&1 | Out-Null`)
	local := filepath.Join(t.TempDir(), "got")
	plan, err := transfer.GetDir(ctx, rem, base+`\get`, local, transfer.GetDirOptions{})
	t.Logf("getdir: %+v %v", plan, err)
	if err != nil || plan.Files != 3 || plan.SkippedLinks != 1 {
		t.Errorf("getdir plan")
	}
	if b, _ := os.ReadFile(filepath.Join(local, "网站", "index.html")); string(b) != "<h1>你好</h1>" {
		t.Errorf("getdir content %q", b)
	}
	if fi, err := os.Stat(filepath.Join(local, "空目录")); err != nil || !fi.IsDir() {
		t.Errorf("empty folder: %v", err)
	}
}

func drivesNames(l transfer.Listing) string {
	var n []string
	for _, e := range l.Entries {
		n = append(n, e.Name)
	}
	return strings.Join(n, ",")
}

func TestWinLiveFsActions(t *testing.T) {
	env, reg, _ := winFsEnv(t)
	base := winQA() + `\fsa`
	winFsClean(t, env, base)
	t.Cleanup(func() { winFsClean(t, env, base) })
	winPS(t, env, `$b=`+psQ(base)+`; New-Item -ItemType Directory -Force -Path "$b\d","$b\ssh" | Out-Null
Set-Content -LiteralPath "$b\d\a.txt" -Value a
cmd /c mklink /J "$b\jwin" C:\Windows 2>&1 | Out-Null`)
	fc := &fssCaller{}
	gui, asst := fc.caller("gui"), fc.caller("assistant")
	last := func() Request {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		if len(fc.asked) == 0 {
			return Request{}
		}
		return fc.asked[len(fc.asked)-1]
	}
	n := func() int { fc.mu.Lock(); defer fc.mu.Unlock(); return len(fc.asked) }

	out, err := fssCall(t, reg, asst, "fs.list", map[string]any{"server": "win", "path": base, "hidden": true})
	t.Logf("fs.list: %v %v", out["entries"], err)
	if err != nil || out["windows"] != true {
		t.Errorf("fs.list: %v", err)
	}
	if out, err := fssCall(t, reg, asst, "fs.list", map[string]any{"server": "win", "path": "/"}); err != nil || !strings.Contains(strings.ToLower(jsonOf(out)), `"c:"`) {
		t.Errorf("fs.list drives: %v %v", out, err)
	}
	if _, err := fssCall(t, reg, gui, "fs.mkdir", map[string]any{"server": "win", "path": base + `\新建`}); err != nil {
		t.Error(err)
	}
	if q := last(); q.Level != risk.Medium {
		t.Errorf("mkdir level %v", q.Level)
	}
	if _, err := fssCall(t, reg, gui, "fs.rename", map[string]any{"server": "win", "path": base + `\新建`, "new_name": "改名"}); err != nil {
		t.Error(err)
	}
	// a delete is always asked, high, also from the window
	before := n()
	if _, err := fssCall(t, reg, gui, "fs.delete", map[string]any{"server": "win", "paths": []string{base + `\改名`}}); err != nil || n() != before+1 || last().Level != risk.High {
		t.Errorf("delete: %v asked %d level %v", err, n()-before, last().Level)
	}
	// refused before anyone is asked
	before = n()
	for _, c := range []struct {
		op   string
		args map[string]any
	}{
		{"fs.delete", map[string]any{"server": "win", "paths": []string{`C:\Windows`}}},
		{"fs.delete", map[string]any{"server": "win", "paths": []string{`C:\`}}},
		{"fs.delete", map[string]any{"server": "win", "paths": []string{`C:\Users`}}},
		{"fs.delete", map[string]any{"server": "win", "paths": []string{winPS(t, env, "$env:USERPROFILE")}}},
		{"fs.rename", map[string]any{"server": "win", "path": `C:\Program Files`, "new_name": "x"}},
		{"fs.delete", map[string]any{"server": "win", "paths": []string{base + `\jwin\System32`}}},
	} {
		_, err := fssCall(t, reg, gui, c.op, c.args)
		t.Logf("%s %v: %v", c.op, c.args, err)
		if err == nil {
			t.Errorf("%s %v was done", c.op, c.args)
		}
	}
	if n() != before {
		t.Errorf("a refused call was shown for approval")
	}
	// writes through the junction into C:\Windows are high; the window's user says no
	fc.answer = ErrDenied
	local := filepath.Join(t.TempDir(), "up.txt")
	os.WriteFile(local, []byte("上传 内容\r\n"), 0o644)
	_, err = fssCall(t, reg, gui, "fs.upload", map[string]any{"server": "win", "local": local, "remote_dir": base + `\jwin`})
	if q := last(); err == nil || q.Level != risk.High || !strings.Contains(q.Describe+q.Preview.RemotePath+strings.Join(q.Preview.Notes, " "), `C:\Windows`) {
		t.Errorf("upload through the junction: %v level %v", err, q.Level)
	}
	_, err = fssCall(t, reg, gui, "fs.mkdir", map[string]any{"server": "win", "path": base + `\jwin\vpsm-qa-dir`})
	if q := last(); err == nil || q.Level != risk.High {
		t.Errorf("mkdir through the junction: %v level %v", err, q.Level)
	}
	// authorized_keys: always asked, even when everything is approved automatically
	auto := gui
	auto.Auto = func(Request) bool { return true }
	before = n()
	_, err = fssCall(t, reg, auto, "fs.upload", map[string]any{"server": "win", "local": local, "remote_dir": base + `\ssh`, "name": "administrators_authorized_keys"})
	if n() != before+1 || !last().Preview.AlwaysAsk || err == nil {
		t.Errorf("authorized_keys upload: asked %d always_ask %v err %v", n()-before, last().Preview.AlwaysAsk, err)
	}
	if got := winPS(t, env, `@(Test-Path C:\Windows\up.txt; Test-Path C:\Windows\vpsm-qa-dir; Test-Path `+psQ(base+`\ssh\administrators_authorized_keys`)+`) -join ','`); got != "False,False,False" {
		t.Errorf("something was written: %s", got)
	}
	fc.answer = nil
	// upload and download round trip, a key file: the assistant may not move it, the window may (asked, high)
	if _, err := fssCall(t, reg, gui, "fs.upload", map[string]any{"server": "win", "local": local, "remote_dir": base + `\d`}); err != nil || winSHA(t, env, base+`\d\up.txt`) != shaOf([]byte("上传 内容\r\n")) {
		t.Errorf("upload: %v", err)
	}
	dl := filepath.Join(t.TempDir(), "dl")
	if _, err := fssCall(t, reg, gui, "fs.download", map[string]any{"server": "win", "remote_path": base + `\d`, "save_to": dl}); err != nil {
		t.Errorf("download folder: %v", err)
	} else if b, _ := os.ReadFile(filepath.Join(dl, "up.txt")); string(b) != "上传 内容\r\n" {
		t.Errorf("downloaded %q", b)
	}
	winPS(t, env, "Set-Content -LiteralPath "+psQ(base+`\d\id_ed25519`)+" -Value '-----BEGIN OPENSSH PRIVATE KEY-----'")
	if _, err := fssCall(t, reg, asst, "fs.download", map[string]any{"server": "win", "remote_path": base + `\d\id_ed25519`, "save_to": filepath.Join(t.TempDir(), "k")}); err == nil {
		t.Errorf("the assistant fetched a private key")
	}
	if _, err := fssCall(t, reg, gui, "fs.download", map[string]any{"server": "win", "remote_path": base + `\d\id_ed25519`, "save_to": filepath.Join(t.TempDir(), "k")}); err != nil || last().Level != risk.High {
		t.Errorf("the window's key download: %v level %v", err, last().Level)
	}
	if got := winPS(t, env, `@(Get-ChildItem C:\Windows,C:\ProgramData\ssh -Filter 'vpsm*' -Force -ErrorAction SilentlyContinue).Count`); got != "0" {
		t.Errorf("vpsm* in system folders: %s", got)
	}
}

// Streamed copies with Windows on either side, and Windows to Windows.
func TestWinLiveFsCopy(t *testing.T) {
	env, reg, a := winFsEnv(t)
	base := winQA() + `\fsc`
	winFsClean(t, env, base)
	t.Cleanup(func() { winFsClean(t, env, base) })
	// the source tree on Windows
	big := strings.Repeat("0123456789abcdef", 3<<16) // 3 MB
	winPS(t, env, `$b=`+psQ(base)+`; New-Item -ItemType Directory -Force -Path "$b\src\网站\站点\css","$b\src\网站\空目录","$b\dst","$b\dst2" | Out-Null
$u=New-Object Text.UTF8Encoding $false
[IO.File]::WriteAllText("$b\src\网站\站点\index.html","<h1>你好</h1>",$u); [IO.File]::WriteAllText("$b\src\网站\站点\css\a b.css","body{}",$u); [IO.File]::WriteAllText("$b\src\网站\empty.txt","",$u)
[IO.File]::WriteAllText("$b\src\网站\big.bin",('0123456789abcdef'*(3*65536)),$u)
[IO.File]::WriteAllText("$b\src\数据.txt","数据 data",$u); [IO.File]::WriteAllText("$b\src\空","",$u)
cmd /c mklink /J "$b\src\网站\jw" C:\Windows 2>&1 | Out-Null`)
	gui := (&fssCaller{}).caller("gui")
	copyTo := func(from, path, to, dir string, extra map[string]any) (map[string]any, error) {
		args := map[string]any{"server": from, "path": path, "to_server": to, "to_dir": dir}
		for k, v := range extra {
			args[k] = v
		}
		return fssCall(t, reg, gui, "fs.copy", args)
	}

	t.Log("== Windows -> a")
	dstA := filepath.Join(a.home, "dst")
	os.MkdirAll(dstA, 0o755)
	for _, nme := range []string{"数据.txt", "空"} {
		out, err := copyTo("win", base+`\src\`+nme, "a", dstA, nil)
		t.Logf("%s: %v %v", nme, out, err)
		if err != nil || out["sha256"] != fsdSHA(t, filepath.Join(dstA, nme)) || out["sha256"] != winSHA(t, env, base+`\src\`+nme) {
			t.Errorf("%s: %v", nme, err)
		}
	}
	out, err := copyTo("win", base+`\src\网站`, "a", dstA, nil)
	t.Logf("folder: %v %v", out, err)
	if err != nil || out["files"] != float64(4) {
		t.Errorf("folder: %v", err)
	}
	for f, want := range map[string]string{"站点/index.html": "<h1>你好</h1>", "站点/css/a b.css": "body{}", "empty.txt": "", "big.bin": big} {
		if b, err := os.ReadFile(filepath.Join(dstA, "网站", f)); err != nil || string(b) != want {
			t.Errorf("a: %s: %v (%d bytes)", f, err, len(b))
		}
	}
	if fi, err := os.Stat(filepath.Join(dstA, "网站", "空目录")); err != nil || !fi.IsDir() {
		t.Errorf("a: empty folder: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dstA, "网站", "jw")); err == nil {
		t.Errorf("a junction was copied")
	}
	// the three answers to a conflict
	if _, err := copyTo("win", base+`\src\数据.txt`, "a", dstA, nil); Code(err) != "exists" {
		t.Errorf("existing: %v", err)
	}
	if _, err := copyTo("win", base+`\src\数据.txt`, "a", dstA, map[string]any{"name": "数据 (1).txt"}); err != nil || fssRead(t, filepath.Join(dstA, "数据 (1).txt")) != "数据 data" {
		t.Errorf("keep both: %v", err)
	}
	winPS(t, env, "[IO.File]::WriteAllText("+psQ(base+`\src\数据.txt`)+",'changed')")
	if _, err := copyTo("win", base+`\src\数据.txt`, "a", dstA, map[string]any{"overwrite": true}); err != nil || fssRead(t, filepath.Join(dstA, "数据.txt")) != "changed" {
		t.Errorf("overwrite: %v", err)
	}

	t.Log("== a -> Windows")
	fsdTree(t, filepath.Join(a.home, "src", "树"))
	fssWrite(t, filepath.Join(a.home, "src", "文.bin"), big)
	fssWrite(t, filepath.Join(a.home, "src", "零"), "")
	for _, nme := range []string{"文.bin", "零"} {
		out, err := copyTo("a", filepath.Join(a.home, "src", nme), "win", base+`\dst`, nil)
		if err != nil || out["sha256"] != winSHA(t, env, base+`\dst\`+nme) {
			t.Errorf("%s: %v %v", nme, out, err)
		}
	}
	out, err = copyTo("a", filepath.Join(a.home, "src", "树"), "win", base+`\dst`, nil)
	t.Logf("folder: %v %v", out, err)
	if err != nil {
		t.Errorf("folder: %v", err)
	}
	for _, f := range []string{"站点/index.html", "站点/css/a b.css", "empty.txt", "big.bin"} {
		if winSHA(t, env, base+`\dst\树\`+strings.ReplaceAll(f, "/", `\`)) != fsdSHA(t, filepath.Join(a.home, "src", "树", f)) {
			t.Errorf("win: %s differs", f)
		}
	}
	if winPS(t, env, "Test-Path -PathType Container -LiteralPath "+psQ(base+`\dst\树\空目录`)) != "True" {
		t.Errorf("win: empty folder missing")
	}
	// folder again: refused; merged with overwrite
	if _, err := copyTo("a", filepath.Join(a.home, "src", "树"), "win", base+`\dst`, nil); Code(err) != "exists" {
		t.Errorf("existing folder: %v", err)
	}
	fssWrite(t, filepath.Join(a.home, "src", "树", "new.txt"), "new")
	if _, err := copyTo("a", filepath.Join(a.home, "src", "树"), "win", base+`\dst`, map[string]any{"overwrite": true}); err != nil || winSHA(t, env, base+`\dst\树\new.txt`) != shaOf([]byte("new")) {
		t.Errorf("merge: %v", err)
	}
	if _, err := copyTo("a", filepath.Join(a.home, "src", "文.bin"), "win", base+`\dst`, map[string]any{"name": "文 (1).bin"}); err != nil {
		t.Errorf("keep both: %v", err)
	}

	t.Log("== Windows -> Windows")
	out, err = copyTo("win", base+`\src\网站`, "win", base+`\dst2`, nil)
	t.Logf("folder: %v %v", out, err)
	if err != nil || winSHA(t, env, base+`\dst2\网站\big.bin`) != shaOf([]byte(big)) {
		t.Errorf("win->win folder: %v", err)
	}
	if out, err := copyTo("win", base+`\src\空`, "win", base+`\dst2`, nil); err != nil {
		t.Errorf("win->win empty file: %v %v", out, err)
	}

	t.Log("== cancel")
	for _, c := range []struct{ from, path, to, dir string }{
		{"win", base + `\src\网站\big.bin`, "a", dstA},
		{"a", filepath.Join(a.home, "src", "文.bin"), "win", base + `\dst2`},
		{"a", filepath.Join(a.home, "src", "树"), "win", base + `\dst2`},
		{"win", base + `\src\网站`, "a", filepath.Join(a.home, "dst3")},
	} {
		os.MkdirAll(filepath.Join(a.home, "dst3"), 0o755)
		a.slow.Store(c.from == "a")
		var once sync.Once
		cl := Caller{Source: "gui", Approve: func(context.Context, Request) error { return nil }, Progress: func(p Progress) {
			if p.Done > 0 && p.Cancel != nil {
				once.Do(p.Cancel)
			}
		}}
		raw, _ := json.Marshal(map[string]any{"server": c.from, "path": c.path, "to_server": c.to, "to_dir": c.dir, "overwrite": true, "name": "cancelled"})
		_, err := reg.Call(context.Background(), cl, "fs.copy", raw)
		t.Logf("cancel %s -> %s: %v", c.from, c.to, err)
		if Code(err) != "cancelled" {
			t.Errorf("cancel %s %s: %v (%s)", c.from, c.path, err, Code(err))
		}
	}
	a.slow.Store(false)
	time.Sleep(2 * time.Second)
	if got := winPS(t, env, "Test-Path -LiteralPath "+psQ(base+`\dst2\cancelled`)); got != "False" {
		t.Errorf("a cancelled copy left its target on Windows")
	}
	for _, d := range []string{dstA, filepath.Join(a.home, "dst3")} {
		if _, err := os.Lstat(filepath.Join(d, "cancelled")); err == nil {
			t.Errorf("a cancelled copy left its target in %s", d)
		}
	}
	winNoParts(t, env, base)
	fsdNoLeft(t, a.home)
}

// fs.direct_check says why Windows cannot copy directly.
func TestWinLiveFsDirectCheck(t *testing.T) {
	_, reg, _ := winFsEnv(t)
	for _, pair := range [][2]string{{"win", "a"}, {"a", "win"}, {"win", "win"}} {
		out, err := fssCall(t, reg, (&fssCaller{}).caller("gui"), "fs.direct_check", map[string]any{"server": pair[0], "to_server": pair[1]})
		t.Logf("%s -> %s: %v %v", pair[0], pair[1], out, err)
		if err != nil || out["available"] != false || !strings.Contains(strings.ToLower(jsonOf(out["reason"])), "windows") {
			t.Errorf("%s -> %s: %v %v", pair[0], pair[1], out, err)
		}
	}
}
