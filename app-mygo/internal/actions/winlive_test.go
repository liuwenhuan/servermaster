package actions

// Live test of the file actions against a real Windows server (OpenSSH, Windows PowerShell 5.1): read levels and
// redaction of file.diff, reads and writes through junctions and directory/file symbolic links, the key-list rule for
// administrators_authorized_keys, and file.run / file.deploy_config end to end. Runs only with WIN_HOST and WIN_PASS
// (WIN_USER, WIN_HOSTFP "SHA256:…" to pin the host key, WIN_QA the scratch folder). The password is never written
// anywhere. Everything is written below WIN_QA\act; links into C:\Windows and C:\ProgramData\ssh are only read through,
// and the writes through them are taken only as far as the approval, which says no.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func winQA() string {
	if v := os.Getenv("WIN_QA"); v != "" {
		return v
	}
	return `C:\Users\test\vpsm-qa-files`
}

func winEnv(t *testing.T) *Env {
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
	sv := store.Server{ID: "win", Alias: "win", Host: host, Port: 22, Username: user, AuthType: "password", OSFamily: "windows", HostKeyFP: os.Getenv("WIN_HOSTFP")}
	if sv.HostKeyFP == "" {
		res, err := c.Probe(ctx, sv, core.Credentials{Password: pass})
		if err != nil {
			t.Fatal(err)
		}
		sv.HostKeyFP = res.Fingerprint
	}
	if _, err := c.SaveServer(ctx, sv, core.Credentials{Password: pass}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	return &Env{Core: c, Host: &fakeHost{}}
}

// winPS runs a PowerShell script on the server through the pooled connection and returns its stdout.
func winPS(t *testing.T, env *Env, script string) string {
	t.Helper()
	tg, err := env.Core.Resolve(context.Background(), "win")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd, in := remote.PowerShellAuto(script)
	r, err := env.Core.Pool.Exec(ctx, tg, cmd, in, nil)
	if err != nil {
		t.Fatalf("%.80s: %v", script, err)
	}
	return strings.TrimSpace(string(r.Stdout))
}

func psQ(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func TestWinLiveFileActions(t *testing.T) {
	env := winEnv(t)
	base := winQA() + `\act`
	// links are removed with rmdir / File.Delete first (never followed), then the folder
	cleanup := func() {
		winPS(t, env, `$b=`+psQ(base)+`
if(Test-Path -LiteralPath $b){
  foreach($c in @(Get-ChildItem -LiteralPath $b -Force)){ if($c.Attributes -band [IO.FileAttributes]::ReparsePoint){ if($c.PSIsContainer){ cmd /c rmdir "$($c.FullName)" } else { [IO.File]::Delete($c.FullName) } } }
  if(@(Get-ChildItem -LiteralPath $b -Force | Where-Object { $_.Attributes -band [IO.FileAttributes]::ReparsePoint }).Count -eq 0){ Remove-Item -LiteralPath $b -Recurse -Force }
}`)
	}
	cleanup()
	t.Cleanup(cleanup)

	// key lists with real keys, comments and options (made here, never the keys of the host)
	kd := t.TempDir()
	var lines []string
	for i, c := range []string{"SECRETCOMMENT@laptop", "OPTCOMMENT"} {
		kf := filepath.Join(kd, "k"+string(rune('a'+i)))
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", c, "-f", kf).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		pub, _ := os.ReadFile(kf + ".pub")
		l := strings.TrimSpace(string(pub))
		if i == 1 {
			l = `command="C:\x.bat",from="1.2.3.4" ` + l
		}
		lines = append(lines, l)
	}
	keys := strings.Join(lines, "\r\n") + "\r\n"
	t.Log(winPS(t, env, `$ErrorActionPreference='Stop';$b=`+psQ(base)+`
New-Item -ItemType Directory -Force -Path "$b\data" | Out-Null
$u=New-Object Text.UTF8Encoding $false
[IO.File]::WriteAllText("$b\data\app.conf","db_host=10.0.0.5`+"`r`n"+`password=hunter2-very-secret`+"`r`n"+`port=22`+"`r`n"+`",$u)
[IO.File]::WriteAllText("$b\data\notakey.txt","-----BEGIN OPENSSH PRIVATE KEY-----`+"`r`n"+`AAAAfake`+"`r`n"+`-----END OPENSSH PRIVATE KEY-----`+"`r`n"+`",$u)
[IO.File]::WriteAllText("$b\data\administrators_authorized_keys",`+psQ(keys)+`,$u)
cmd /c mklink /J "$b\jwin" C:\Windows 2>&1
cmd /c mklink /D "$b\sssh" C:\ProgramData\ssh 2>&1
cmd /c mklink /D "$b\ddata" data 2>&1
cmd /c mklink "$b\innocent.txt" data\app.conf 2>&1
cmd /c mklink "$b\notes.txt" data\notakey.txt 2>&1
cmd /c mklink "$b\keys.txt" data\administrators_authorized_keys 2>&1
cmd /c mklink /D "$b\loopa" "$b\loopb" 2>&1
cmd /c mklink /D "$b\loopb" "$b\loopa" 2>&1`))

	set := files.NewSet(files.DefaultLimits())
	dir := t.TempDir()
	saveTo := filepath.Join(dir, "saved.out")
	res := liveResolver{factResolver{set}, saveTo}
	env.Files = res
	add := func(name, content string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(content), 0o644)
		added, errs := set.Add(p)
		if len(errs) > 0 {
			t.Fatal(errs[0])
		}
		return added[0].ID
	}
	fid := add("app.conf", "db_host=10.0.0.5\npassword=changeme\nport=22\n")

	type call struct {
		res  Result
		err  error
		reqs []Request
	}
	ctx := context.Background()
	do := func(name string, args map[string]any, approve func(Request) error, auto bool) call {
		raw, _ := json.Marshal(args)
		var c call
		cl := Caller{Source: "assistant", Files: res, Redact: linRedactor(), Approve: func(_ context.Context, r Request) error {
			c.reqs = append(c.reqs, r)
			if approve != nil {
				return approve(r)
			}
			return nil
		}}
		if auto {
			// automatic approval, but only for what lies in the test's own data folder (a link that leads out of it must
			// still be asked; the first version approved everything and wrote through the junction into C:\Windows)
			cl.Auto = func(r Request) bool {
				return r.Preview != nil && strings.HasPrefix(r.Preview.RemotePath, base+`\data\`)
			}
		}
		c.res, c.err = Default(env).Call(ctx, cl, name, raw)
		return c
	}
	deny := func(Request) error { return ErrDenied }
	show := func(label string, c call) string {
		for _, r := range c.reqs {
			pv := Preview{}
			if r.Preview != nil {
				pv = *r.Preview
			}
			t.Logf("%s: asked level=%v always_ask=%v path_risk=%q remote=%q\n      describe=%q notes=%v", label, r.Level, pv.AlwaysAsk, pv.PathRisk, pv.RemotePath, r.Describe, pv.Notes)
		}
		d, _ := json.Marshal(c.res.Data)
		s := string(d)
		t.Logf("%s: err=%v summary=%q data=%.900s", label, c.err, c.res.Summary, s)
		return s + c.res.Summary
	}
	diff := func(p string) call {
		return do("file.diff", map[string]any{"file": fid, "server": "win", "remote_path": p}, nil, false)
	}

	t.Log("== read levels and redaction (file.diff)")
	for _, lv := range []files.Level{files.L0, files.L1, files.L2, files.L3} {
		if err := set.SetLevel(fid, lv); err != nil {
			t.Fatal(err)
		}
		out := show("diff at "+lv.String(), diff(base+`\data\app.conf`))
		if strings.Contains(out, "hunter2") {
			t.Errorf("%s: the password reached the answer", lv)
		}
		if has := strings.Contains(out, `"differences"`); has != (lv >= files.L2) {
			t.Errorf("%s: differences given = %v", lv, has)
		}
	}
	set.SetLevel(fid, files.L2)

	t.Log("== reads through links")
	c := diff(base + `\innocent.txt`)
	if out := show("diff via a file symlink", c); c.err != nil || !strings.Contains(out, `remote_path_real`) || strings.Contains(out, "hunter2") {
		t.Errorf("file symlink read: %v", c.err)
	}
	c = diff(base + `\ddata\app.conf`)
	if out := show("diff via a relative directory symlink", c); c.err != nil || !strings.Contains(out, `remote_path_real`) {
		t.Errorf("directory symlink read: %v", c.err)
	}
	for _, p := range []string{base + `\notes.txt`, base + `\data\notakey.txt`, base + `\loopa\x.txt`} {
		c = diff(p)
		show("diff "+strings.TrimPrefix(p, base+`\`), c)
		if c.err == nil {
			t.Errorf("%s was compared", p)
		}
	}
	c = do("file.download", map[string]any{"servers": []string{"win"}, "remote_path": base + `\jwin\win.ini`, "save_to": "@save"}, deny, false)
	show("download through a junction to C:\\Windows", c)
	if len(c.reqs) == 0 || c.reqs[0].Level < risk.High || !strings.Contains(c.reqs[0].Describe+strings.Join(c.reqs[0].Preview.Notes, " "), `C:\Windows`) {
		t.Errorf("download through the junction was not rated high or does not say where it reads")
	}

	t.Log("== key lists: L1 only (counts and fingerprints)")
	forbidden := []string{"SECRETCOMMENT", "OPTCOMMENT", "command=", "from=", "AAAAC3Nza", "AAAAB3Nza", "ssh-ed25519 ", "ssh-rsa "}
	for _, p := range []string{base + `\data\administrators_authorized_keys`, base + `\keys.txt`, base + `\sssh\administrators_authorized_keys`, `C:\ProgramData\ssh\administrators_authorized_keys`} {
		c = diff(p)
		out := show("diff "+p, c)
		if c.err == nil && !strings.Contains(out, `"kind":"authorized_keys"`) {
			t.Errorf("%s: not treated as a key list", p)
		}
		if c.err != nil && strings.Contains(c.err.Error(), "not a regular file") {
			t.Errorf("%s: inaccurate error %v", p, c.err)
		}
		for _, f := range forbidden {
			if strings.Contains(out, f) {
				t.Errorf("%s: %q appears in the answer", p, f)
			}
		}
	}

	t.Log("== writes through links: only as far as the approval")
	for _, name := range []string{`jwin\vpsm-qa-new.txt`, `sssh\vpsm-qa-new`, `sssh\administrators_authorized_keys`} {
		c := do("file.upload", map[string]any{"file": fid, "servers": []string{"win"}, "remote_path": base + `\` + name, "overwrite": true}, deny, true)
		show("upload "+name, c)
		if len(c.reqs) != 1 || c.reqs[0].Level < risk.High {
			t.Errorf("upload via %s: asked %d times, want once at high", name, len(c.reqs))
		} else if !strings.Contains(c.reqs[0].Describe+c.reqs[0].Preview.RemotePath+strings.Join(c.reqs[0].Preview.Notes, " "), "符号链接") {
			t.Errorf("the approval for %s does not mention the link", name)
		}
	}
	if out := winPS(t, env, `@(Test-Path C:\Windows\vpsm-qa-new.txt; Test-Path C:\ProgramData\ssh\vpsm-qa-new) -join ','`); out != "False,False" {
		t.Errorf("something was written below C:\\Windows or C:\\ProgramData\\ssh: %s", out)
	}
	c = do("file.upload", map[string]any{"file": fid, "servers": []string{"win"}, "remote_path": base + `\loopa\x.txt`}, deny, false)
	show("upload into a loop", c)
	if c.err == nil || len(c.reqs) != 0 {
		t.Errorf("a loop must be refused without asking")
	}
	c = do("file.upload", map[string]any{"file": fid, "servers": []string{"win"}, "remote_path": base + `\innocent.txt`, "overwrite": true}, nil, false)
	show("upload over a file symlink (inside the QA folder)", c)
	if got := winPS(t, env, "Get-Content -Raw -LiteralPath "+psQ(base+`\data\app.conf`)); !strings.Contains(got, "changeme") {
		t.Errorf("the link target was not written: %q", got)
	}
	if got := winPS(t, env, "[bool]((Get-Item -LiteralPath "+psQ(base+`\innocent.txt`)+").Attributes -band [IO.FileAttributes]::ReparsePoint)"); got != "True" {
		t.Errorf("the link was replaced by a file")
	}

	t.Log("== file.run")
	ps1 := add("hello.ps1", "param($a)\r\nWrite-Output \"hello $a\"\r\n[Console]::Error.WriteLine('warn 中文')\r\nexit 4\r\n")
	c = do("file.run", map[string]any{"file": ps1, "servers": []string{"win"}, "args": []string{"it's me"}}, nil, false)
	out := show("run .ps1", c)
	if c.err != nil || !strings.Contains(out, "hello it's me") || !strings.Contains(out, `"exit_code":4`) || !strings.Contains(out, "warn 中文") || strings.Contains(out, "CLIXML") {
		t.Errorf("ps1 run: %v", c.err)
	}
	bat := add("hello.bat", "@echo off\r\necho bat %1\r\nexit /b 2\r\n")
	c = do("file.run", map[string]any{"file": bat, "servers": []string{"win"}, "args": []string{"one"}}, nil, false)
	out = show("run .bat", c)
	if c.err != nil || !strings.Contains(out, "bat one") || !strings.Contains(out, `"exit_code":2`) {
		t.Errorf("bat run: %v", c.err)
	}
	if left := winPS(t, env, "@(Get-ChildItem (Join-Path $env:TEMP 'servermaster-upload') -ErrorAction SilentlyContinue).Count"); left != "0" {
		t.Errorf("upload folder not cleaned: %s", left)
	}

	t.Log("== file.deploy_config")
	cfgPath := base + `\data\sshd_config`
	winPS(t, env, "Set-Content -LiteralPath "+psQ(cfgPath)+" -Value 'Port 22'")
	bad := add("bad_sshd_config", "BADOPTION yes\r\n")
	c = do("file.deploy_config", map[string]any{"file": bad, "servers": []string{"win"}, "remote_path": cfgPath, "config_type": "sshd"}, nil, false)
	out = show("deploy a bad sshd_config", c)
	if !strings.Contains(out, "validate_failed") || !strings.Contains(winPS(t, env, "Get-Content -Raw -LiteralPath "+psQ(cfgPath)), "Port 22") {
		t.Errorf("a bad configuration was not refused cleanly")
	}
	good := add("good_sshd_config", "Port 2222\r\n")
	c = do("file.deploy_config", map[string]any{"file": good, "servers": []string{"win"}, "remote_path": cfgPath, "config_type": "sshd"}, nil, false)
	out = show("deploy a good sshd_config", c)
	if !strings.Contains(out, `"outcome":"ok"`) || !strings.Contains(out, `"backup":`) || !strings.Contains(winPS(t, env, "Get-Content -Raw -LiteralPath "+psQ(cfgPath)), "2222") {
		t.Errorf("good deployment failed")
	}
	c = do("file.deploy_config", map[string]any{"file": good, "servers": []string{"win"}, "remote_path": base + `\sssh\sshd_config`}, deny, false)
	show("deploy through a link to the real sshd_config (denied)", c)
	if len(c.reqs) != 1 || c.reqs[0].Preview.ConfigType != "sshd" || c.reqs[0].Preview.PathRisk != "high" {
		t.Errorf("deploy through the link: %+v", c.reqs)
	}
	t.Logf("real sshd_config untouched: %s", winPS(t, env, `(Get-FileHash C:\ProgramData\ssh\sshd_config).Hash.Substring(0,12)+' '+(Get-Item C:\ProgramData\ssh\sshd_config).LastWriteTime.ToString('s')`))
}
