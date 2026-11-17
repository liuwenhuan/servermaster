package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// countSecrets counts keychain reads.
type countSecrets struct {
	MemSecrets
	gets atomic.Int32
}

func (c *countSecrets) Get(k string) ([]byte, error) { c.gets.Add(1); return c.MemSecrets.Get(k) }

func TestKeychainOnlyWhenNeeded(t *testing.T) {
	dir := t.TempDir()
	plain, enc := filepath.Join(dir, "plain"), filepath.Join(dir, "enc")
	for p, pass := range map[string]string{plain: "", enc: "s3cret"} {
		if err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", pass, "-f", p).Run(); err != nil {
			t.Skip("ssh-keygen not available")
		}
	}
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sec := &countSecrets{}
	c := New(Options{Store: st, Secrets: sec, Background: time.Hour})
	defer c.Close()
	ctx := context.Background()
	for _, s := range []store.Server{
		{ID: "plain", Alias: "plain", Host: "192.0.2.1", Username: "root", AuthType: "key", KeyPath: plain},
		{ID: "enc", Alias: "enc", Host: "192.0.2.2", Username: "root", AuthType: "key", KeyPath: enc},
	} {
		if err := st.SaveServer(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	_ = sec.Set(SecretKey("enc", "passphrase"), []byte("s3cret"))
	for i := 0; i < 5; i++ {
		if _, err := c.Resolve(ctx, "plain"); err != nil {
			t.Fatal(err)
		}
		tg, err := c.Resolve(ctx, "enc")
		if err != nil || tg.KeyPass != "s3cret" {
			t.Fatalf("enc: %v %q", err, tg.KeyPass)
		}
	}
	if n := sec.gets.Load(); n != 1 {
		t.Fatalf("keychain read %d times, want 1 (only the encrypted key, cached)", n)
	}
	_ = os.Remove(plain)
}
