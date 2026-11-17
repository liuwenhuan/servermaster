package gui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A new server logs in with a password by default, the password box has no hint text, the key box can be typed into or
// filled from the key files of ~/.ssh, and the ssh-agent line is short.
func TestAddServerAuthDefaults(t *testing.T) {
	dir := t.TempDir()
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n"
	for name, body := range map[string]string{"id_ed25519": key, "id_rsa": key, "work_key": "-----BEGIN RSA PRIVATE KEY-----\nx\n", "id_rsa.pub": "ssh-rsa AAAA", "known_hosts": "h", "config": "Host *", "notes.txt": "hello"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := sshDirFn
	sshDirFn = func() string { return dir }
	defer func() { sshDirFn = old }()
	if got := sshKeyFiles(); len(got) != 3 || got[0] != "~/.ssh/id_ed25519" || got[1] != "~/.ssh/id_rsa" || got[2] != "~/.ssh/work_key" {
		t.Fatalf("key files: %v", got)
	}

	a := fixture(t)
	tt := ui.NewTesterWith(a.View, 1100, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	a.openForm("")
	settle(tt)
	if a.form.authIdx != 0 || authTypes[a.form.authIdx] != "password" {
		t.Fatalf("default login is %q", authTypes[a.form.authIdx])
	}
	for _, s := range tt.Texts() {
		if s == "~/.ssh/id_ed25519" {
			t.Errorf("the password mode shows a key hint: %q", s)
		}
	}
	shot(t, tt, "form-auth-password")

	if err := tt.Click("私钥"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.form.sv.KeyPath != "~/.ssh/id_ed25519" {
		t.Fatalf("key path not filled in: %q", a.form.sv.KeyPath)
	}
	if err := tt.Click("从 ~/.ssh 选择私钥"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	for _, want := range []string{"~/.ssh/id_rsa", "~/.ssh/work_key"} {
		if !tt.HasText(want) {
			t.Fatalf("drop-down lacks %q: %q", want, tt.Texts())
		}
	}
	shot(t, tt, "form-auth-key-list")
	if err := tt.Click("~/.ssh/work_key"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.form.sv.KeyPath != "~/.ssh/work_key" {
		t.Fatalf("picking did not set the path: %q", a.form.sv.KeyPath)
	}

	if err := tt.Click("ssh-agent"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("使用 ssh-agent 中已加载的密钥") || tt.HasText("SSH_AUTH_SOCK") {
		t.Fatalf("agent line: %q", tt.Texts())
	}
}

// With a private key or ssh-agent the user name stays, on a line of its own above the key (or the note).
func TestUserNameStaysAboveKeyAndAgent(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTesterWith(a.View, 1100, 900, testTextScaleOpts(1))
	settle(tt)
	a.openForm("")
	settle(tt)
	userField := func() (ui.Rect, bool) {
		for _, in := range tt.AccessAll() {
			if in.Role == ui.RoleTextField && in.Bounds.H > 0 && in.Value == "root" {
				return in.Bounds, true
			}
		}
		return ui.Rect{}, false
	}
	for _, mode := range []string{"私钥", "ssh-agent"} {
		if err := tt.Click(mode); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		u, ok := userField()
		if !ok {
			t.Fatalf("%s: the user name input is gone", mode)
		}
		var below ui.Rect
		if mode == "私钥" {
			for _, in := range tt.AccessAll() {
				if in.Role == ui.RoleTextField && in.Bounds.H > 0 && in.Value == a.form.sv.KeyPath && in.Value != "" {
					below = in.Bounds
				}
			}
			if below.H == 0 || below.Y <= u.Y+u.H-1 || below.W <= u.W {
				t.Errorf("%s: the key path %+v is not on a line below the user name %+v", mode, below, u)
			}
		} else if r, ok := tt.Find("使用 ssh-agent 中已加载的密钥"); !ok || r.Y <= u.Y+u.H-1 {
			t.Errorf("%s: the note %+v is not below the user name %+v", mode, r, u)
		}
		shot(t, tt, "form-user-"+map[string]string{"私钥": "key", "ssh-agent": "agent"}[mode])
	}
}
