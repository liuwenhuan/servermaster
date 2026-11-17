package portable

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// fast key derivation for tests
var fastKDF = kdfParams{time: 1, mem: 8, threads: 1}

func TestSealOpenRoundTripAndWrongPassword(t *testing.T) {
	plain := bytes.Repeat([]byte(`{"a":"一些配置"}`), 500)
	sealed, err := seal(plain, "correct horse", fastKDF)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("一些配置")) || !IsSealed(sealed) {
		t.Fatal("the file is not encrypted")
	}
	if len(sealed) > len(plain)/4 {
		t.Errorf("not compressed: %d -> %d", len(plain), len(sealed))
	}
	got, err := Open(sealed, "correct horse")
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("round trip: %v", err)
	}
	if _, err := Open(sealed, "wrong password"); !errors.Is(err, ErrBadPassword) {
		t.Errorf("wrong password: %v", err)
	}
	if _, err := Open(sealed, ""); !errors.Is(err, ErrPasswordRequired) {
		t.Errorf("no password: %v", err)
	}
	for _, i := range []int{3, 9, 20, 40, len(sealed) - 1} { // header and body tampering
		bad := append([]byte(nil), sealed...)
		bad[i] ^= 1
		if _, err := Open(bad, "correct horse"); err == nil {
			t.Errorf("a file damaged at byte %d opened", i)
		}
	}
	if _, err := seal(plain, "short", fastKDF); err == nil {
		t.Error("a short password was accepted")
	}
}

type memSecrets map[string][]byte

func (m memSecrets) Get(k string) ([]byte, error) {
	if v, ok := m[k]; ok {
		return v, nil
	}
	return nil, core.ErrNoSecret
}
func (m memSecrets) Set(k string, v []byte) error { m[k] = v; return nil }
func (m memSecrets) Delete(k string) error        { delete(m, k); return nil }

// Passwords, key files and API keys travel in the encrypted file and come back into a fresh machine.
func TestEncryptedExportCarriesCredentials(t *testing.T) {
	ctx := context.Background()
	src := openMem(t)
	seed(t, src)
	keyDir := t.TempDir()
	keyPath := filepath.Join(keyDir, "id")
	if err := os.WriteFile(keyPath, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nSECRETKEYBYTES\n-----END OPENSSH PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := src.Servers(ctx)
	for _, sv := range s {
		if sv.ID == "db" {
			sv.KeyPath = keyPath
			if err := src.SaveServer(ctx, sv); err != nil {
				t.Fatal(err)
			}
		}
	}
	keychain := memSecrets{core.SecretKey("bast", "password"): []byte("hunter2-Pr0d!"), core.SecretKey("db", "passphrase"): []byte("key-pass"), "llm:p1": []byte("sk-abc123")}

	old := defaultKDF
	defaultKDF = fastKDF
	defer func() { defaultKDF = old }()
	data, cfg, err := ExportSecure(ctx, src, keychain, "export-pass-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"hunter2-Pr0d!", "SECRETKEYBYTES", "sk-abc123", "key-pass", "bastion"} {
		if bytes.Contains(data, []byte(leak)) {
			t.Fatalf("the file shows %q", leak)
		}
	}
	if cfg.Secrets.Count() != 4 {
		t.Fatalf("credentials exported: %d, want 4 (password, passphrase, key file, api key)", cfg.Secrets.Count())
	}

	os.Remove(keyPath) // the other machine does not have the key file yet
	dst := openMem(t)
	newKeychain := memSecrets{}
	newKeys := filepath.Join(t.TempDir(), "keys")
	opt := ImportOptions{Secrets: newKeychain, KeyDir: newKeys}
	if _, err := ImportFile(ctx, dst, data, "", opt); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("no password: %v", err)
	}
	if _, err := ImportFile(ctx, dst, data, "not the password", opt); !errors.Is(err, ErrBadPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	if got, _ := dst.Servers(ctx); len(got) != 0 {
		t.Fatal("a failed import changed the store")
	}
	rep, err := ImportFile(ctx, dst, data, "export-pass-1", opt)
	if err != nil {
		t.Fatal(err)
	}
	if rep.SecretsRestored != 4 {
		t.Errorf("restored %d, want 4; warnings %v", rep.SecretsRestored, rep.Warnings)
	}
	servers, _ := dst.Servers(ctx)
	var bast, db store.Server
	for _, sv := range servers {
		switch sv.Alias {
		case "bastion":
			bast = sv
		case "fra-db-01":
			db = sv
		}
	}
	if string(newKeychain[core.SecretKey(bast.ID, "password")]) != "hunter2-Pr0d!" || string(newKeychain[core.SecretKey(db.ID, "passphrase")]) != "key-pass" {
		t.Errorf("keychain %v", newKeychain)
	}
	if db.KeyPath != core.KeyInKeychain || !bytes.Contains(newKeychain[core.SecretKey(db.ID, "key")], []byte("SECRETKEYBYTES")) {
		t.Fatalf("key not restored into the keychain: path %q", db.KeyPath)
	}
	if ents, _ := os.ReadDir(newKeys); len(ents) != 0 {
		t.Errorf("a key file was written as well: %v", ents)
	}
	ps, _ := dst.Providers(ctx)
	if len(ps) != 1 || string(newKeychain[ps[0].SecretRef]) != "sk-abc123" {
		t.Errorf("provider %+v keychain %v", ps, newKeychain)
	}
}

// A key already at the path on this machine is not overwritten; a plain (older) file still imports, with no
// credentials.
func TestImportKeepsAnExistingKeyAndStillReadsPlainFiles(t *testing.T) {
	ctx := context.Background()
	src := openMem(t)
	seed(t, src)
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "id")
	os.WriteFile(keyPath, []byte("FROM-FILE"), 0o600)
	s, _ := src.Servers(ctx)
	for _, sv := range s {
		if sv.ID == "db" {
			sv.KeyPath = keyPath
			src.SaveServer(ctx, sv)
		}
	}
	old := defaultKDF
	defaultKDF = fastKDF
	defer func() { defaultKDF = old }()
	data, _, err := ExportSecure(ctx, src, memSecrets{}, "export-pass-1")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(keyPath, []byte("LOCAL-KEY"), 0o600) // changed since the export
	dst := openMem(t)
	if _, err := ImportFile(ctx, dst, data, "export-pass-1", ImportOptions{Secrets: memSecrets{}, KeyDir: filepath.Join(dir, "k")}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(keyPath); string(b) != "LOCAL-KEY" {
		t.Errorf("the key on this machine was overwritten: %q", b)
	}
	plain, _ := Export(ctx, src)
	pj, _ := Marshal(plain)
	if rep, err := ImportFile(ctx, openMem(t), pj, "", ImportOptions{}); err != nil || rep.SecretsRestored != 0 {
		t.Errorf("plain file: %v %+v", err, rep)
	}
}
