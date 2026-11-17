package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
)

type credFake struct {
	have map[string]string
	hang bool
}

func (f *credFake) Get(k string) ([]byte, error) {
	if f.hang {
		select {}
	}
	if v, ok := f.have[k]; ok {
		return []byte(v), nil
	}
	return nil, ErrNoSecret
}
func (f *credFake) Set(k string, v []byte) error { f.have[k] = string(v); return nil }
func (f *credFake) Delete(k string) error        { delete(f.have, k); return nil }

func credCore(t *testing.T, kc Secrets) *Core {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(Options{Store: st, Secrets: kc, Background: time.Hour})
}

func addCredServers(t *testing.T, c *Core, keyFile string) {
	t.Helper()
	for _, s := range []store.Server{
		{ID: "pw-have", Alias: "pw-have", Host: "h1", Port: 22, Username: "root", AuthType: "password"},
		{ID: "pw-none", Alias: "pw-none", Host: "h2", Port: 22, Username: "root", AuthType: "password"},
		{ID: "key-nopath", Alias: "key-nopath", Host: "h3", Port: 22, Username: "root", AuthType: "key"},
		{ID: "key-gone", Alias: "key-gone", Host: "h4", Port: 22, Username: "root", AuthType: "key", KeyPath: filepath.Join(t.TempDir(), "nope")},
		{ID: "key-file", Alias: "key-file", Host: "h5", Port: 22, Username: "root", AuthType: "key", KeyPath: keyFile},
		{ID: "key-kc", Alias: "key-kc", Host: "h6", Port: 22, Username: "root", AuthType: "key", KeyPath: KeyInKeychain},
		{ID: "agent", Alias: "agent", Host: "h7", Port: 22, Username: "root", AuthType: "agent"},
	} {
		if err := c.Store.SaveServer(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCredentialStatuses(t *testing.T) {
	kf := filepath.Join(t.TempDir(), "id")
	os.WriteFile(kf, []byte("k"), 0o600)
	c := credCore(t, &credFake{have: map[string]string{SecretKey("pw-have", "password"): "x"}})
	addCredServers(t, c, kf)
	got := map[string]CredStatus{}
	sts, err := c.CredentialStatuses(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sts {
		got[s.ServerID] = s
	}
	want := map[string][2]string{"pw-have": {CredOK, ""}, "pw-none": {CredMissing, "password"}, "key-nopath": {CredMissing, "key"},
		"key-gone": {CredMissing, "key"}, "key-file": {CredOK, ""}, "key-kc": {CredMissing, "key"}, "agent": {CredNA, ""}}
	for id, w := range want {
		if got[id].State != w[0] || got[id].Missing != w[1] {
			t.Errorf("%s: %+v, want %v", id, got[id], w)
		}
	}
}

// A keychain that does not answer is "unknown", never "missing": it must not accuse a server of a lost password.
func TestCredentialStatusLockedKeychainIsUnknown(t *testing.T) {
	c := credCore(t, &credFake{hang: true})
	addCredServers(t, c, "")
	done := make(chan []CredStatus, 1)
	go func() { s, _ := c.CredentialStatuses(context.Background(), "pw-have", "pw-none", "key-kc"); done <- s }()
	select {
	case sts := <-done:
		for _, s := range sts {
			if s.State != CredUnknown {
				t.Errorf("%s: %s, want unknown", s.ServerID, s.State)
			}
		}
	case <-time.After(15 * time.Second):
		t.Fatal("blocked on the keychain")
	}
}

func TestResolveSaysNoCredential(t *testing.T) {
	c := credCore(t, &credFake{have: map[string]string{}})
	addCredServers(t, c, "")
	if _, err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	var nc *sshx.ErrNoCredential
	for id, kind := range map[string]string{"pw-none": "password", "key-nopath": "key", "key-gone": "key", "key-kc": "key"} {
		_, err := c.Resolve(context.Background(), id)
		if !errors.As(err, &nc) || nc.Kind != kind {
			t.Errorf("%s: %v", id, err)
		}
	}
	// a hung keychain is a plain error, not a verdict
	h := credCore(t, &credFake{hang: true})
	addCredServers(t, h, "")
	h.Reload(context.Background())
	old := SecretTimeout
	SecretTimeout = 100 * time.Millisecond
	defer func() { SecretTimeout = old }()
	t0 := time.Now()
	_, err := h.Resolve(context.Background(), "pw-have")
	if errors.As(err, &nc) || !errors.Is(err, ErrKeychainTimeout) || time.Since(t0) > 3*time.Second {
		t.Fatalf("hung keychain: %v after %v", err, time.Since(t0))
	}
}
