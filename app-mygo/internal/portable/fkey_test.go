package portable

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func fkeyPEM(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := gossh.MarshalPrivateKey(priv, "fkey")
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(blk))
}

// a source library with one server whose key lives in the keychain
func fkeySource(t *testing.T) (*store.Store, memSecrets, string) {
	t.Helper()
	ctx := context.Background()
	src := openMem(t)
	seed(t, src)
	key := fkeyPEM(t)
	svs, _ := src.Servers(ctx)
	for _, sv := range svs {
		if sv.ID == "db" {
			sv.KeyPath = core.KeyInKeychain
			if err := src.SaveServer(ctx, sv); err != nil {
				t.Fatal(err)
			}
		}
	}
	return src, memSecrets{core.SecretKey("db", "key"): []byte(key)}, key
}

func fkeyFast(t *testing.T) {
	old := defaultKDF
	defaultKDF = fastKDF
	t.Cleanup(func() { defaultKDF = old })
}

// Export -> import into an empty store: the key is back in the keychain (not a file), the server points at it and
// the key parses.
func TestFkeyEncryptedRoundTripRestoresKeychainKey(t *testing.T) {
	fkeyFast(t)
	ctx := context.Background()
	src, kc, key := fkeySource(t)
	data, _, err := ExportSecure(ctx, src, kc, "export-pass-1")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("PRIVATE KEY")) || bytes.Contains(data, []byte(strings.Split(key, "\n")[1])) {
		t.Fatal("the sealed file shows the key")
	}
	dst := openMem(t)
	newKC := memSecrets{}
	keys := filepath.Join(t.TempDir(), "keys")
	rep, err := ImportFile(ctx, dst, data, "export-pass-1", ImportOptions{Secrets: newKC, KeyDir: keys})
	if err != nil {
		t.Fatal(err)
	}
	var db store.Server
	svs, _ := dst.Servers(ctx)
	for _, sv := range svs {
		if sv.Alias == "fra-db-01" {
			db = sv
		}
	}
	if db.KeyPath != core.KeyInKeychain {
		t.Fatalf("KeyPath %q", db.KeyPath)
	}
	got := newKC[core.SecretKey(db.ID, "key")]
	if string(got) != key {
		t.Fatal("key not in the keychain")
	}
	if _, err := gossh.ParsePrivateKey(got); err != nil {
		t.Fatalf("restored key does not parse: %v", err)
	}
	if ents, _ := os.ReadDir(keys); len(ents) != 0 {
		t.Fatalf("key file written: %v", ents)
	}
	// nothing the import reports carries the key
	rj, _ := json.Marshal(rep)
	if bytes.Contains(rj, []byte("PRIVATE KEY")) {
		t.Fatal("the report shows the key")
	}
}

// Wrong or missing password: nothing changes, no key anywhere.
func TestFkeyWrongPasswordImportsNothing(t *testing.T) {
	fkeyFast(t)
	ctx := context.Background()
	src, kc, _ := fkeySource(t)
	data, _, _ := ExportSecure(ctx, src, kc, "export-pass-1")
	dst, newKC := openMem(t), memSecrets{}
	if _, err := ImportFile(ctx, dst, data, "nope", ImportOptions{Secrets: newKC}); !errors.Is(err, ErrBadPassword) {
		t.Fatalf("err %v", err)
	}
	if svs, _ := dst.Servers(ctx); len(svs) != 0 || len(newKC) != 0 {
		t.Fatalf("changed: %d servers, %d secrets", len(svs), len(newKC))
	}
}

// An older file: the key as a file's content with a file path in the server. It imports (into the keychain now);
// a key that already exists at that path on this machine is left alone.
func TestFkeyOldFormatStillImports(t *testing.T) {
	fkeyFast(t)
	ctx := context.Background()
	src := openMem(t)
	seed(t, src)
	key := fkeyPEM(t)
	dir := t.TempDir()
	kp := filepath.Join(dir, "id")
	os.WriteFile(kp, []byte(key), 0o600)
	svs, _ := src.Servers(ctx)
	for _, sv := range svs {
		if sv.ID == "db" {
			sv.KeyPath = kp
			src.SaveServer(ctx, sv)
		}
	}
	data, _, err := ExportSecure(ctx, src, memSecrets{}, "export-pass-1")
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(kp)
	dst, kc := openMem(t), memSecrets{}
	if _, err := ImportFile(ctx, dst, data, "export-pass-1", ImportOptions{Secrets: kc}); err != nil {
		t.Fatal(err)
	}
	var db store.Server
	got, _ := dst.Servers(ctx)
	for _, sv := range got {
		if sv.Alias == "fra-db-01" {
			db = sv
		}
	}
	if db.KeyPath != core.KeyInKeychain || string(kc[core.SecretKey(db.ID, "key")]) != key {
		t.Fatalf("old file: path %q", db.KeyPath)
	}
	// without a keychain the key still goes to a file, as before
	dst2, keys := openMem(t), filepath.Join(dir, "keys")
	if _, err := ImportFile(ctx, dst2, data, "export-pass-1", ImportOptions{KeyDir: keys}); err != nil {
		t.Fatal(err)
	}
	got2, _ := dst2.Servers(ctx)
	for _, sv := range got2 {
		if sv.Alias == "fra-db-01" {
			if b, err := os.ReadFile(sv.KeyPath); err != nil || string(b) != key {
				t.Fatalf("fallback file: %v", err)
			}
		}
	}
}

// The plain export carries no key, and importing it never leaves a server pointing at a keychain entry that is not
// there.
func TestFkeyPlainExportHasNoKey(t *testing.T) {
	ctx := context.Background()
	src, _, key := fkeySource(t)
	cfg, err := Export(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	pj, _ := Marshal(cfg)
	if strings.Contains(string(pj), "PRIVATE KEY") || strings.Contains(string(pj), strings.Split(key, "\n")[1]) {
		t.Fatal("plain export carries the key")
	}
	dst := openMem(t)
	rep, err := Import(ctx, dst, pj)
	if err != nil {
		t.Fatal(err)
	}
	svs, _ := dst.Servers(ctx)
	for _, sv := range svs {
		if sv.KeyPath == core.KeyInKeychain {
			t.Fatalf("%s points at a key that is not there", sv.Alias)
		}
	}
	if len(rep.Warnings) == 0 {
		t.Fatal("no warning about the missing key")
	}
	// restore_secrets=false on a sealed file behaves the same
	fkeyFast(t)
	src2, kc, _ := fkeySource(t)
	data, _, _ := ExportSecure(ctx, src2, kc, "export-pass-1")
	dst2 := openMem(t)
	if _, err := ImportFile(ctx, dst2, data, "export-pass-1", ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	svs, _ = dst2.Servers(ctx)
	for _, sv := range svs {
		if sv.KeyPath == core.KeyInKeychain {
			t.Fatalf("%s dangling after restore off", sv.Alias)
		}
	}
}

// Re-importing over a library that already has the key keeps it working.
func TestFkeyReimportKeepsExistingKeychainKey(t *testing.T) {
	ctx := context.Background()
	src, _, _ := fkeySource(t)
	cfg, _ := Export(ctx, src)
	pj, _ := Marshal(cfg)
	if _, err := Import(ctx, src, pj); err != nil {
		t.Fatal(err)
	}
	svs, _ := src.Servers(ctx)
	for _, sv := range svs {
		if sv.ID == "db" && sv.KeyPath != core.KeyInKeychain {
			t.Fatalf("KeyPath %q", sv.KeyPath)
		}
	}
}
