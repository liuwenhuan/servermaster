package gui

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	gossh "golang.org/x/crypto/ssh"

	"github.com/vpsmaster/app-mygo/internal/core"
)

func fkeyPEM(t *testing.T) (string, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := gossh.MarshalPrivateKey(priv, "fkey")
	if err != nil {
		t.Fatal(err)
	}
	sp, _ := gossh.NewPublicKey(pub)
	return string(pem.EncodeToMemory(blk)), gossh.FingerprintSHA256(sp)
}

// a server whose key lives in the keychain, and its edit form open
func fkeyOpen(t *testing.T) (*App, *ui.Tester, string, string) {
	t.Helper()
	a := fixture(t)
	key, fp := fkeyPEM(t)
	sv, _ := a.Core.Server("tokyo-web-01")
	sv.AuthType, sv.KeyPath = "key", core.KeyInKeychain
	if _, err := a.Core.SaveServer(context.Background(), sv, core.Credentials{PrivateKey: key}); err != nil {
		t.Fatal(err)
	}
	list, _ := a.Core.Reload(context.Background())
	a.setServers(list)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.openForm("tokyo-web-01")
	settle(tt)
	return a, tt, key, fp
}

// The edit form does not show "keychain:" as a path: it says the key is in the keychain, with its kind and
// fingerprint, and offers to replace it or to use a file path.
func TestFkeyFormShowsKeychainKey(t *testing.T) {
	a, tt, key, fp := fkeyOpen(t)
	for _, want := range []string{"私钥已保存在系统钥匙串", "替换私钥…", "改用私钥文件路径"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("keychain:") {
		t.Error("the path 'keychain:' is shown")
	}
	pump(t, a, tt, func() bool { return a.form.keyInfo != "" })
	tt.Frame()
	if !strings.Contains(a.form.keyInfo, fp) || !tt.HasText(a.form.keyInfo) {
		t.Fatalf("info %q", a.form.keyInfo)
	}
	for _, s := range tt.Texts() {
		if strings.Contains(s, "PRIVATE KEY") || strings.Contains(s, strings.Split(key, "\n")[1]) {
			t.Fatal("key content on screen")
		}
	}
}

// Saving keeps "keychain:" as it is (not validated as a path, not overwritten) and the key stays.
func TestFkeyFormSaveKeepsKeychain(t *testing.T) {
	a, tt, key, _ := fkeyOpen(t)
	a.form.sv.Note = "edited"
	a.saveForm(a.form)
	pump(t, a, tt, func() bool { return a.form == nil })
	sv, _ := a.Core.Server("tokyo-web-01")
	if sv.KeyPath != core.KeyInKeychain || sv.Note != "edited" {
		t.Fatalf("%+v", sv)
	}
	if k, err := a.Secrets.Get(core.SecretKey(sv.ID, "key")); err != nil || string(k) != key {
		t.Fatalf("key: %v", err)
	}
}

// "替换私钥…" picks a file here, stores it through server.update, and the row stays.
func TestFkeyFormReplaceKey(t *testing.T) {
	a, tt, old, _ := fkeyOpen(t)
	nk, nfp := fkeyPEM(t)
	p := filepath.Join(t.TempDir(), "id_new")
	os.WriteFile(p, []byte(nk), 0o600)
	a.openDialog = func() string { return p }
	if err := tt.Click("替换私钥…"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { k, _ := a.Secrets.Get(core.SecretKey("tokyo-web-01", "key")); return string(k) == nk })
	pump(t, a, tt, func() bool { return !a.form.keyBusy })
	if string(old) == nk {
		t.Fatal("same key")
	}
	if a.form.err != "" {
		t.Fatalf("error %q", a.form.err)
	}
	sv, _ := a.Core.Server("tokyo-web-01")
	if sv.KeyPath != core.KeyInKeychain || a.form.sv.KeyPath != core.KeyInKeychain {
		t.Fatalf("path %q / %q", sv.KeyPath, a.form.sv.KeyPath)
	}
	pump(t, a, tt, func() bool { return strings.Contains(a.form.keyInfo, nfp) })
	// the action went through the registry: it is in the audit trail, without the key
	for _, e := range a.extS().log {
		if b, _ := json.Marshal(e); strings.Contains(string(b), "PRIVATE KEY") {
			t.Fatal("key in the audit trail")
		}
	}
}

// A file that is not a key changes nothing and says so.
func TestFkeyFormReplaceWithNotAKey(t *testing.T) {
	a, tt, old, _ := fkeyOpen(t)
	p := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(p, []byte("hello\n"), 0o600)
	a.openDialog = func() string { return p }
	if err := tt.Click("替换私钥…"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { return a.form.err != "" })
	if k, _ := a.Secrets.Get(core.SecretKey("tokyo-web-01", "key")); string(k) != old {
		t.Fatal("the key was changed")
	}
	if !strings.Contains(a.form.err, "替换私钥失败") {
		t.Fatalf("err %q", a.form.err)
	}
}

// "改用私钥文件路径" turns the row into the path input.
func TestFkeyFormSwitchToPath(t *testing.T) {
	a, tt, _, _ := fkeyOpen(t)
	if err := tt.Click("改用私钥文件路径"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.form.sv.KeyPath == core.KeyInKeychain || a.form.sv.KeyPath == "" || tt.HasText("私钥已保存在系统钥匙串") {
		t.Fatalf("path %q", a.form.sv.KeyPath)
	}
}

// The connection test reads the key from the keychain (it does not try to open a file called "keychain:").
func TestFkeyFormProbeUsesKeychainKey(t *testing.T) {
	a, tt, _, _ := fkeyOpen(t)
	a.probeForm(a.form)
	pump(t, a, tt, func() bool { return a.form.busy == "" })
	if strings.Contains(a.form.probeErr, "读取私钥") || strings.Contains(a.form.probeErr, "no such file") {
		t.Fatalf("probe did not use the keychain key: %q", a.form.probeErr)
	}
	if a.form.probeErr == "" {
		t.Fatal("expected a connection failure to the fixture's closed port")
	}
}

// A new server cannot be saved with "keychain:" typed as the key path.
func TestFkeyNewFormRejectsKeychainPath(t *testing.T) {
	a := fixture(t)
	a.openForm("")
	a.form.authIdx = 1 // a new server logs in with a password by default; this is about the private key way
	a.form.sv.Alias, a.form.sv.Host, a.form.sv.KeyPath = "x", "198.51.100.9", core.KeyInKeychain
	if msg := a.validate(a.formServer(a.form)); msg == "" {
		t.Fatal("accepted")
	}
}
