package actions

// file.run and file.deploy_config on Windows servers (fake transfers; the real machine is covered by
// internal/transfer/windows_real_test.go).

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func (r *factRig) addWindows(id string) {
	r.t.Helper()
	ctx := context.Background()
	if err := r.env.Core.Store.SaveServer(ctx, store.Server{ID: id, Alias: id, Host: "203.0.113.20", Port: 22, Username: "admin", AuthType: "password", OSFamily: "windows", Sort: 9}); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.env.Core.Reload(ctx); err != nil {
		r.t.Fatal(err)
	}
}

func TestFactRunWindows(t *testing.T) {
	r := newFactRig(t)
	r.addWindows("win-1")
	ps1 := r.attach("cleanup.ps1", "param($Days)\r\nGet-ChildItem C:\\logs\r\n")
	if _, err := r.call("assistant", "file.run", map[string]any{"file": ps1, "servers": []string{"win-1"}, "args": []string{"-Days", "30"}}); err != nil {
		t.Fatal(err)
	}
	q := r.lastAsked()
	if q.Level < risk.Medium || !strings.Contains(q.Describe, "powershell") || q.Preview.Script == nil || q.Preview.Script.Interpreter != "powershell" {
		t.Fatalf("ps1 approval: level %v describe %q", q.Level, q.Describe)
	}
	if n := strings.Join(q.Preview.Notes, " "); !strings.Contains(n, "sudo") || strings.Contains(n, "CRLF") {
		t.Errorf("notes %v", q.Preview.Notes)
	}
	if got := strings.Join(r.runs, ","); got != "win-1:powershell" {
		t.Fatalf("runs %s", got)
	}

	// what the script does is rated: a recursive delete is high
	bad := r.attach("wipe.ps1", "Remove-Item -Recurse -Force C:\\data\r\n")
	if _, err := r.call("assistant", "file.run", map[string]any{"file": bad, "servers": []string{"win-1"}}); err != nil {
		t.Fatal(err)
	}
	if q := r.lastAsked(); q.Level != risk.High {
		t.Errorf("Remove-Item -Recurse rated %v", q.Level)
	}

	// pwsh when asked; a batch file with cmd; root is meaningless on Windows and does not make it high by itself
	if _, err := r.call("assistant", "file.run", map[string]any{"file": ps1, "servers": []string{"win-1"}, "interpreter": "pwsh"}); err != nil {
		t.Fatal(err)
	}
	bat := r.attach("t.bat", "@echo off\r\necho hi %1\r\n")
	if _, err := r.call("assistant", "file.run", map[string]any{"file": bat, "servers": []string{"win-1"}, "args": []string{"one"}, "root": true}); err != nil {
		t.Fatal(err)
	}
	if q := r.lastAsked(); q.Level == risk.High || q.Preview.Root {
		t.Errorf("root on Windows: level %v root %v", q.Level, q.Preview.Root)
	}
	if got := strings.Join(r.runs, ","); got != "win-1:powershell,win-1:powershell,win-1:pwsh,win-1:cmd" {
		t.Fatalf("runs %s", got)
	}

	// refused before anyone is asked
	asked := len(r.asked)
	sh := r.attach("fix.sh", "echo hi\n")
	exe := r.attach("tool.exe", "MZ not really")
	for _, c := range []map[string]any{
		{"file": sh, "servers": []string{"win-1"}},                                 // not a Windows script
		{"file": exe, "servers": []string{"win-1"}},                                // a program
		{"file": bat, "servers": []string{"win-1"}, "args": []string{"a & del x"}}, // cmd metacharacters
		{"file": ps1, "servers": []string{"win-1"}, "interpreter": "cmd"},          // wrong interpreter for .ps1
		{"file": ps1, "servers": []string{"win-1"}, "interpreter": "bash"},         // not a Windows interpreter
		{"file": ps1, "servers": []string{"win-1", "web-1"}},                       // mixed families
	} {
		if _, err := r.call("assistant", "file.run", c); Code(err) != "bad_args" {
			t.Errorf("%v: %v", c, err)
		}
	}
	if len(r.asked) != asked {
		t.Errorf("a refused run was shown for approval")
	}
}

func TestFactDeployWindows(t *testing.T) {
	r := newFactRig(t)
	r.addWindows("win-1")
	cfg := r.attach("sshd_config", "Port 22\r\n")
	sshd := `C:\ProgramData\ssh\sshd_config`
	if _, err := r.call("assistant", "file.deploy_config", map[string]any{"file": cfg, "servers": []string{"win-1"}, "remote_path": sshd}); err != nil {
		t.Fatal(err)
	}
	q := r.lastAsked()
	p := q.Preview
	if q.Level != risk.High || p.ConfigType != "sshd" || p.PathRisk != "high" || p.Reload != "" || p.Validate != "sshd.exe -t -f {file}" || p.Backup != "sshd_config.vpsm-bak-<时间>" {
		t.Fatalf("approval: level %v type %q path risk %q reload %q backup %q", q.Level, p.ConfigType, p.PathRisk, p.Reload, p.Backup)
	}
	if !strings.Contains(q.Describe, "不重启服务") || !strings.Contains(strings.Join(p.Notes, " "), "不重启服务") {
		t.Errorf("describe %q notes %v", q.Describe, p.Notes)
	}
	// web.config is IIS; a link with a harmless name to the sshd configuration is found by its real path
	web := r.attach("web.config", "<configuration/>")
	if _, err := r.call("assistant", "file.deploy_config", map[string]any{"file": web, "servers": []string{"win-1"}, "remote_path": `C:\inetpub\wwwroot\web.config`}); err != nil {
		t.Fatal(err)
	}
	r.links[`C:\Users\admin\cfg.txt`] = sshd
	if _, err := r.call("assistant", "file.deploy_config", map[string]any{"file": cfg, "servers": []string{"win-1"}, "remote_path": `C:\Users\admin\cfg.txt`}); err != nil {
		t.Fatal(err)
	}
	if p := r.lastAsked().Preview; p.ConfigType != "sshd" || p.PathRisk != "high" || !strings.Contains(p.RemotePath, sshd) {
		t.Errorf("through a link: type %q risk %q path %q", p.ConfigType, p.PathRisk, p.RemotePath)
	}
	// an unknown file is only uploaded
	if _, err := r.call("assistant", "file.deploy_config", map[string]any{"file": cfg, "servers": []string{"win-1"}, "remote_path": `C:\app\settings.ini`}); err != nil {
		t.Fatal(err)
	}
	if p := r.lastAsked().Preview; p.ConfigType != "" || p.Validate != "" {
		t.Errorf("unknown type: %q %q", p.ConfigType, p.Validate)
	}
	want := `win-1:C:\ProgramData\ssh\sshd_config:sshd,win-1:C:\inetpub\wwwroot\web.config:iis,win-1:C:\ProgramData\ssh\sshd_config:sshd,win-1:C:\app\settings.ini:`
	if got := strings.Join(r.deploy, ","); got != want {
		t.Fatalf("deploys\n%s\nwant\n%s", got, want)
	}

	asked := len(r.asked)
	for _, c := range []map[string]any{
		{"file": cfg, "servers": []string{"win-1"}, "remote_path": "/etc/ssh/sshd_config"},       // not a Windows path
		{"file": cfg, "servers": []string{"win-1"}, "remote_path": `C:\ProgramData\ssh\`},        // a folder
		{"file": cfg, "servers": []string{"win-1"}, "remote_path": `\\srv\share\sshd_config`},    // UNC
		{"file": cfg, "servers": []string{"win-1"}, "remote_path": sshd, "config_type": "nginx"}, // no checker on Windows
		{"file": cfg, "servers": []string{"win-1", "web-1"}, "remote_path": sshd},                // mixed families
		{"file": cfg, "servers": []string{"web-1"}, "remote_path": sshd},                         // a Windows path on Linux
	} {
		if _, err := r.call("assistant", "file.deploy_config", c); Code(err) != "bad_args" {
			t.Errorf("%v: %v", c, err)
		}
	}
	if len(r.asked) != asked {
		t.Errorf("a refused deployment was shown for approval")
	}
}

// A write through a link on a Windows server goes to the path the approval named (the link's target), and stops when
// the link was pointed elsewhere after the approval.
func TestFactUploadWindowsLinkWritesTheTarget(t *testing.T) {
	r := newFactRig(t)
	r.addWindows("win-1")
	id := r.attach("app.conf", "x=1\r\n")
	r.links[`C:\qa\innocent.txt`] = `C:\qa\data\app.conf`
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []string{"win-1"}, "remote_path": `C:\qa\innocent.txt`, "overwrite": true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.lastAsked().Preview.RemotePath, `C:\qa\data\app.conf`) {
		t.Errorf("approval %q", r.lastAsked().Preview.RemotePath)
	}
	if got := strings.Join(r.puts, ","); got != `win-1:C:\qa\data\app.conf` {
		t.Fatalf("puts %s", got)
	}
	// the link moves between the approval and the transfer
	raw, _ := json.Marshal(map[string]any{"file": id, "servers": []string{"win-1"}, "remote_path": `C:\qa\innocent.txt`, "overwrite": true})
	c := Caller{Source: "assistant", Files: factResolver{r.set}, Approve: func(context.Context, Request) error {
		r.mu.Lock()
		r.links[`C:\qa\innocent.txt`] = `C:\Windows\win.ini`
		r.mu.Unlock()
		return nil
	}}
	res, _ := r.reg.Call(context.Background(), c, "file.upload", raw)
	if b, _ := json.Marshal(res.Data); !strings.Contains(string(b), `"status":"failed"`) || len(r.puts) != 1 {
		t.Errorf("a link moved after approval was still written: %s puts=%v", b, r.puts)
	}
}
