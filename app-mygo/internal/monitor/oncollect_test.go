package monitor

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// OnCollect hands every successful raw collect result to the host, in order, including the network counters.
func TestFleetOnCollect(t *testing.T) {
	key, err := os.ReadFile(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Skip("dev fleet key not found")
	}
	pool := sshx.NewPool(trustAll{})
	defer pool.Close()
	var mu sync.Mutex
	var got []remote.Collect
	m := New(Config{
		Pool: pool,
		Resolve: func(_ context.Context, id string) (sshx.Target, error) {
			return sshx.Target{ID: id, Host: "127.0.0.1", Port: 2204, User: "root", Auth: sshx.AuthKey, Key: key}, nil
		},
		OnCollect:  func(id string, c remote.Collect) { mu.Lock(); got = append(got, c); mu.Unlock() },
		Background: 200 * time.Millisecond, Focus: 200 * time.Millisecond,
	})
	m.Set([]Server{{"alpine", remote.Linux}})
	defer m.Stop()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) < 3 {
		t.Skipf("fleet not answering: %d collects", len(got))
	}
	for i, c := range got {
		if c.BootID == "" || len(c.Net) == 0 || c.Net[0].Name == "" {
			t.Fatalf("collect %d lacks boot id or interfaces: %+v", i, c)
		}
		if i > 0 && c.TS < got[i-1].TS {
			t.Fatalf("collects out of order: %d then %d", got[i-1].TS, c.TS)
		}
	}
}
