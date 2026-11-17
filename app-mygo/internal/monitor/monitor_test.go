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

type trustAll struct{}

func (trustAll) Known(string) string               { return "" }
func (trustAll) Trust(string, string, string) bool { return true }

func TestFleetMonitor(t *testing.T) {
	key, err := os.ReadFile(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Skip("dev fleet key not found")
	}
	pool := sshx.NewPool(trustAll{})
	defer pool.Close()
	ports := map[string]int{"debian": 2201, "alpine": 2204, "dead": 2299}
	var mu sync.Mutex
	got := map[string]Snapshot{}
	m := New(Config{
		Pool: pool,
		Resolve: func(_ context.Context, id string) (sshx.Target, error) {
			return sshx.Target{ID: id, Host: "127.0.0.1", Port: ports[id], User: "root", Auth: sshx.AuthKey, Key: key}, nil
		},
		OnUpdate:   func(s Snapshot) { mu.Lock(); got[s.ID] = s; mu.Unlock() },
		Background: 300 * time.Millisecond,
		Focus:      300 * time.Millisecond,
		Thresholds: Thresholds{CPU: 101},
		OfflineAt:  1,
	})
	m.Set([]Server{{"debian", remote.Linux}, {"alpine", remote.Linux}, {"dead", remote.Linux}})
	defer m.Stop()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		d, a, x := got["debian"], got["alpine"], got["dead"]
		mu.Unlock()
		if d.HasRates && a.HasRates && x.Status == Offline {
			if d.Sysinfo == nil || d.Sysinfo.PkgFamily() != "apt" || a.Sysinfo.PkgFamily() != "apk" {
				t.Fatalf("sysinfo missing: %+v %+v", d.Sysinfo, a.Sysinfo)
			}
			if d.Status != OK || len(d.CPUHist) == 0 || d.MemTotal == 0 {
				t.Fatalf("debian snapshot %+v", d)
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["debian"].Err != "" && got["alpine"].Err != "" {
		t.Skipf("fleet not running: %s", got["debian"].Err)
	}
	t.Fatalf("timeout: %+v", got)
}
