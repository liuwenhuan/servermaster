package gui

import (
	"github.com/vpsmaster/app-mygo/internal/portable"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/core"
)

func TestImportWizardAndConfigFile(t *testing.T) {
	a := fixture(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config")
	os.WriteFile(cfg, []byte("Host bastion\n  HostName 203.0.113.9\n  User ops\n\nHost app-1\n  HostName 10.0.0.5\n  ProxyJump bastion\n  IdentityFile ~/.ssh/id_ed25519\n\nHost tokyo-web-01\n  HostName 1.2.3.4\n\nHost *\n  ServerAliveInterval 30\n"), 0o600)
	out := filepath.Join(dir, "export.json")
	a.openDialog = func() string { return cfg }
	a.saveDialog = func(string) string { return out }

	for _, size := range [][2]int{{420, 760}, {1100, 720}} {
		name := map[bool]string{true: "wide", false: "narrow"}[size[0] > 800]
		a.openSettings("导入与导出")
		tt := ui.NewTester(a.View, size[0], size[1])
		settle(tt)
		if err := tt.Click("选择文件…"); err != nil { // first match: the ssh config picker
			t.Fatal(err)
		}
		settle(tt)
		x := a.settings.xf
		if len(x.hosts) != 3 || !x.exists["tokyo-web-01"] || *x.pick["bastion"] != true {
			t.Fatalf("hosts %+v exists %v err %q", x.hosts, x.exists, x.sshErr)
		}
		if !tt.HasText("已存在") || !tt.HasText("导入 2 台") {
			t.Fatalf("wizard: %q", tt.Texts())
		}
		shot(t, tt, "import-wizard-"+name)
		if name == "wide" {
			*x.pick["bastion"] = false
			settle(tt)
			if !tt.HasText("导入 1 台") {
				t.Fatalf("count: %q", tt.Texts())
			}
			if err := tt.Click("导入 1 台"); err != nil {
				t.Fatal(err)
			}
			settle(tt)
			if !hasAlias(a, "app-1") {
				t.Fatal("app-1 not imported")
			}
			if hasAlias(a, "bastion") {
				t.Fatal("unchecked host imported")
			}
			if !tt.HasText("已导入 1 台") {
				t.Fatalf("msg: %q", tt.Texts())
			}
			shot(t, tt, "import-done-"+name)
		}
		a.settings = nil
	}

	// Export, wipe one server, import again: it comes back, and the file has no secrets.
	a.openSettings("导入与导出")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if err := tt.Click("导出…"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	x := a.settings.xfer()
	// without a management password, or with one too short for the file's encryption, nothing is written
	a.exportConfig(x)
	if x.fileErr == "" {
		t.Fatal("an export without a management password was accepted")
	}
	if err := a.setManagePassword("short"); err != nil {
		t.Fatal(err)
	}
	a.exportConfig(x)
	if x.fileErr == "" {
		t.Fatal("a short management password was accepted for the export")
	}
	shot(t, tt, "config-export-password")
	if err := a.setManagePassword("export-pass-1"); err != nil {
		t.Fatal(err)
	}
	a.exportConfig(x)
	pump(t, a, tt, func() bool { return x.fileMsg != "" || x.fileErr != "" })
	if x.fileErr != "" {
		t.Fatal(x.fileErr)
	}
	data, err := os.ReadFile(out)
	if err != nil || len(data) < 50 || !portable.IsSealed(data) {
		t.Fatalf("export: %v %d sealed=%v", err, len(data), portable.IsSealed(data))
	}
	if strings.Contains(string(data), "tokyo-web-01") {
		t.Fatal("the exported file is readable")
	}
	if _, err := a.Core.DeleteServer(t.Context(), "la-backup"); err != nil {
		t.Fatal(err)
	}
	a.openDialog = func() string { return out }
	a.reloadServers(t.Context())
	a.openSettings("导入与导出")
	settle(tt)
	x = a.settings.xfer()
	a.importConfig(x)
	settle(tt)
	if x.impData == nil || hasAlias(a, "la-backup") {
		t.Fatalf("an encrypted file must wait for its password; waiting=%v", x.impData != nil)
	}
	shot(t, tt, "config-import-password")
	x.impPw = "wrong-password"
	a.importSealed(x)
	pump(t, a, tt, func() bool { return x.fileErr != "" })
	if hasAlias(a, "la-backup") || x.impData == nil || !strings.Contains(x.fileErr, "不正确") {
		t.Fatalf("wrong password: restored=%v waiting=%v err=%q", hasAlias(a, "la-backup"), x.impData != nil, x.fileErr)
	}
	x.impPw = "export-pass-1"
	a.importSealed(x)
	pump(t, a, tt, func() bool { return x.fileMsg != "" })
	if !hasAlias(a, "la-backup") {
		t.Fatalf("not restored; msg %q err %q", x.fileMsg, x.fileErr)
	}
	if !tt.HasText("新增 1 台") {
		t.Fatalf("report: %q", tt.Texts())
	}
	shot(t, tt, "config-import-done")
}

func hasAlias(a *App, alias string) bool {
	for _, s := range a.servers {
		if s.Alias == alias {
			return true
		}
	}
	return false
}

type hungKeychain struct{}

func (hungKeychain) Get(string) ([]byte, error) { select {} }
func (hungKeychain) Set(string, []byte) error   { select {} }
func (hungKeychain) Delete(string) error        { select {} }

// A keychain that never answers (locked Secret Service) must not leave the import on "正在解密…" forever: the hosts
// come in, the credentials that were not written are listed, and a retry with a working keychain writes them.
func TestImportWithHungKeychain(t *testing.T) {
	a := fixture(t)
	old := importKeychainTimeout
	importKeychainTimeout = 150 * time.Millisecond
	defer func() { importKeychainTimeout = old }()
	cfg := portable.Config{Version: portable.Version, Groups: []string{"新组"}, Secrets: &portable.Secrets{}}
	for _, n := range []string{"imp-a", "imp-b", "imp-c"} {
		cfg.Servers = append(cfg.Servers, portable.Server{Alias: n, Group: "新组", Host: n + ".example", Port: 22, Username: "root", AuthType: "password"})
		cfg.Secrets.Servers = append(cfg.Secrets.Servers, portable.ServerSecret{Alias: n, Password: "pw-" + n})
	}
	raw, _ := portable.Marshal(cfg)
	data, err := portable.Seal(raw, "export-pass-1")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "renamed.bin") // the name does not matter
	os.WriteFile(out, data, 0o600)
	a.openDialog = func() string { return out }
	hung := a.Secrets
	a.Secrets = hungKeychain{}
	a.openSettings("导入与导出")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	x := a.settings.xfer()
	a.importConfig(x)
	settle(tt)
	x.impPw = "export-pass-1"
	a.importSealed(x)
	pump(t, a, tt, func() bool { return !x.impBusy && x.fileMsg != "" })
	if !hasAlias(a, "imp-a") || len(x.pending) != 3 {
		t.Fatalf("hosts in=%v pending=%d msg=%q err=%q", hasAlias(a, "imp-a"), len(x.pending), x.fileMsg, x.fileErr)
	}
	settle(tt)
	if !tt.HasText("3 项密码/私钥没有写入") || !tt.HasText("重试写入") {
		t.Fatalf("no pending block: %q", tt.Texts())
	}
	shot(t, tt, "config-import-pending")
	mem := &core.MemSecrets{}
	a.Secrets = mem
	_ = hung
	a.retryPending(x)
	pump(t, a, tt, func() bool { return !x.pendingBusy })
	if len(x.pending) != 0 || !strings.Contains(x.fileMsg, "已写入 3 项") {
		t.Fatalf("retry: pending=%d msg=%q", len(x.pending), x.fileMsg)
	}
}
