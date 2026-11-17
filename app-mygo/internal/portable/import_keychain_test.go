package portable

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
)

type blockSecrets struct{ n atomic.Int32 }

func (b *blockSecrets) Get(string) ([]byte, error) { b.n.Add(1); select {} }
func (b *blockSecrets) Set(string, []byte) error   { b.n.Add(1); select {} }
func (b *blockSecrets) Delete(string) error        { b.n.Add(1); select {} }

func sealedFixture(t *testing.T) []byte {
	t.Helper()
	cfg := Config{Version: Version, Groups: []string{"g"}, Providers: []Provider{{Kind: "openai", Name: "m1", BaseURL: "https://x", Model: "a"}},
		Secrets: &Secrets{Providers: []ProviderSecret{{Name: "m1", APIKey: "k"}}}}
	for _, a := range []string{"a", "b", "c", "d"} {
		cfg.Servers = append(cfg.Servers, Server{Alias: a, Group: "g", Host: a + ".example", Port: 22, Username: "root", AuthType: "password"})
		cfg.Secrets.Servers = append(cfg.Secrets.Servers, ServerSecret{Alias: a, Password: "pw-" + a})
	}
	cfg.Servers[3].AuthType = "key"
	cfg.Secrets.Servers[3] = ServerSecret{Alias: "d", KeyFile: "-----BEGIN OPENSSH PRIVATE KEY-----\nx\n-----END OPENSSH PRIVATE KEY-----\n"}
	raw, err := Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	data, err := Seal(raw, "password-123")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A keychain that never answers must not hang the import: the hosts are in, the credentials are pending, the key goes
// to the key directory, and a retry against a working keychain writes the rest.
func TestImportWithHungKeychain(t *testing.T) {
	st := openMem(t)
	keys := t.TempDir()
	var stages []string
	done := make(chan Report, 1)
	hang := &blockSecrets{}
	go func() {
		rep, err := ImportFile(context.Background(), st, sealedFixture(t), "password-123", ImportOptions{Secrets: hang, KeyDir: keys,
			KeychainTimeout: 100 * time.Millisecond, Progress: func(s string, d, n int) { stages = append(stages, s) }})
		if err != nil {
			t.Error(err)
		}
		done <- rep
	}()
	var rep Report
	select {
	case rep = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("import hangs on a keychain that does not answer")
	}
	if len(rep.ServersAdded) != 4 {
		t.Fatalf("servers %v", rep.ServersAdded)
	}
	if n := hang.n.Load(); n != 1 {
		t.Fatalf("keychain asked %d times, want 1 (then given up)", n)
	}
	if len(rep.Pending) != 4 { // 3 passwords + the model key; the private key went to a file
		t.Fatalf("pending %d", len(rep.Pending))
	}
	if _, err := os.Stat(filepath.Join(keys, "d")); err != nil {
		t.Fatalf("key file not written to the key dir: %v", err)
	}
	if len(stages) == 0 {
		t.Fatal("no progress reported")
	}
	mem := memSecrets{}
	n, left := RetryPending(rep.Pending, mem, time.Second)
	if len(left) != 0 || n != len(rep.Pending) {
		t.Fatalf("retry restored %d, left %d", n, len(left))
	}
	svs, _ := st.Servers(context.Background())
	for _, s := range svs {
		if s.Alias == "a" {
			if v, err := mem.Get(core.SecretKey(s.ID, "password")); err != nil || string(v) != "pw-a" {
				t.Fatalf("password after retry: %q %v", v, err)
			}
		}
	}
}
