package monitor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// A connection the user reset (重连) while it was being made is not a failure of the server: its count and its
// error text stay as they were, and the poll after it goes ahead at once.
func TestResetDialIsNotAFailure(t *testing.T) {
	var reset bool
	m := New(Config{
		Pool: sshx.NewPool(trustAll{}),
		Resolve: func(ctx context.Context, id string) (sshx.Target, error) {
			if reset {
				return sshx.Target{}, sshx.ErrDropped
			}
			return sshx.Target{}, errors.New("dial: refused")
		},
		Background: 20 * time.Millisecond, OfflineAt: 3,
	})
	defer m.Stop()
	m.Set([]Server{{ID: "a"}})
	waitFailures := func(n int) Snapshot {
		t.Helper()
		for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
			if sn, _ := m.Snapshot("a"); sn.Failures >= n {
				return sn
			}
		}
		sn, _ := m.Snapshot("a")
		t.Fatalf("failures stay at %d, want %d: %+v", sn.Failures, n, sn)
		return sn
	}
	waitFailures(1)
	reset = true
	m.Refresh("a")
	time.Sleep(150 * time.Millisecond) // a poll that was already on its way ends
	before, _ := m.Snapshot("a")
	time.Sleep(400 * time.Millisecond) // many polls, all of them reset
	after, _ := m.Snapshot("a")
	if after.Failures != before.Failures || after.Err != before.Err || after.Err == "" {
		t.Fatalf("the reset counted: failures %d -> %d, error %q -> %q", before.Failures, after.Failures, before.Err, after.Err)
	}
}
