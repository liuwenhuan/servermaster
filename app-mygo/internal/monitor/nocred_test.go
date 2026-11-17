package monitor

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// A server with no credential is shown as NoCred, nothing is tried against it, and it is polled again as soon as it
// is asked to be.
func TestNoCredentialIsNotOffline(t *testing.T) {
	var calls atomic.Int32
	var have atomic.Bool
	m := New(Config{
		Pool: sshx.NewPool(trustAll{}),
		Resolve: func(ctx context.Context, id string) (sshx.Target, error) {
			calls.Add(1)
			if !have.Load() {
				return sshx.Target{}, &sshx.ErrNoCredential{Kind: "password"}
			}
			return sshx.Target{}, errors.New("dial: refused")
		},
		Background: 20 * time.Millisecond, OfflineAt: 1,
	})
	defer m.Stop()
	m.Set([]Server{{ID: "a"}})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sn, _ := m.Snapshot("a"); sn.Status == NoCred {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sn, _ := m.Snapshot("a")
	if sn.Status != NoCred || sn.Cred != "password" || sn.Failures != 0 || sn.Err != "" || sn.Reasons[0] != "缺少密码" {
		t.Fatalf("snapshot %+v", sn)
	}
	have.Store(true) // the credential arrived: the next poll really tries
	m.Refresh("a")
	for time.Now().Before(deadline) {
		if sn, _ := m.Snapshot("a"); sn.Status == Offline {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	sn, _ = m.Snapshot("a")
	t.Fatalf("after the credential came: %+v", sn)
}
