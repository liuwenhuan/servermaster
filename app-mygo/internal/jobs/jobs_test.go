package jobs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
)

func fakeExec(fail map[string]bool, running *int32, maxSeen *int32) Exec {
	return func(ctx context.Context, t sshx.Target, _ string, _ []byte, on func([]byte)) (sshx.ExecResult, error) {
		n := atomic.AddInt32(running, 1)
		for {
			m := atomic.LoadInt32(maxSeen)
			if n <= m || atomic.CompareAndSwapInt32(maxSeen, m, n) {
				break
			}
		}
		defer atomic.AddInt32(running, -1)
		on([]byte("hello from " + t.ID + "\n"))
		select {
		case <-time.After(30 * time.Millisecond):
		case <-ctx.Done():
			return sshx.ExecResult{ExitCode: -1}, ctx.Err()
		}
		if fail[t.ID] {
			return sshx.ExecResult{ExitCode: 100, Stdout: []byte("E: lock\n")}, nil
		}
		return sshx.ExecResult{ExitCode: 0, Stdout: []byte("ok\n")}, nil
	}
}

func items(ids ...string) []Item {
	var out []Item
	for _, id := range ids {
		out = append(out, Item{ServerID: id, Target: sshx.Target{ID: id}})
	}
	return out
}

func collect(t *testing.T, r *Run, onEvent func(Event)) map[string]Status {
	t.Helper()
	final := map[string]Status{}
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e, ok := <-r.Events():
			if !ok {
				return final
			}
			if onEvent != nil {
				onEvent(e)
			}
			if e.Kind == EvStatus {
				final[e.ServerID] = e.Status
			}
		case <-timeout:
			t.Fatal("run did not finish")
		}
	}
}

func TestCanaryThenConcurrency(t *testing.T) {
	var running, maxSeen int32
	r := Start(fakeExec(map[string]bool{"d": true}, &running, &maxSeen), items("a", "b", "c", "d", "e", "f"), Options{Concurrency: 2, Canary: true})
	sawCanary := false
	final := collect(t, r, func(e Event) {
		if e.Kind == EvCanaryDone {
			sawCanary = true
			if atomic.LoadInt32(&running) != 0 {
				t.Error("others started before the canary was confirmed")
			}
			r.Continue(true)
		}
	})
	if !sawCanary {
		t.Fatal("no canary event")
	}
	if maxSeen > 2 {
		t.Fatalf("concurrency exceeded: %d", maxSeen)
	}
	want := map[string]Status{"a": OK, "b": OK, "c": OK, "d": Failed, "e": OK, "f": OK}
	for k, v := range want {
		if final[k] != v {
			t.Errorf("%s = %s, want %s", k, final[k], v)
		}
	}
}

func TestCanaryRejected(t *testing.T) {
	var running, maxSeen int32
	r := Start(fakeExec(nil, &running, &maxSeen), items("a", "b", "c"), Options{Canary: true})
	final := collect(t, r, func(e Event) {
		if e.Kind == EvCanaryDone {
			r.Continue(false)
		}
	})
	if final["a"] != OK || final["b"] != Cancelled || final["c"] != Cancelled {
		t.Fatalf("got %v", final)
	}
}

func TestPauseOnFail(t *testing.T) {
	var running, maxSeen int32
	r := Start(fakeExec(map[string]bool{"b": true}, &running, &maxSeen), items("a", "b", "c", "d"), Options{Concurrency: 1, PauseOnFail: true})
	paused := false
	final := collect(t, r, func(e Event) {
		if e.Kind == EvPaused {
			paused = true
			r.Continue(false)
		}
	})
	if !paused || final["a"] != OK || final["b"] != Failed || final["c"] != Cancelled || final["d"] != Cancelled {
		t.Fatalf("paused=%v final=%v", paused, final)
	}
}

func TestSkipAndKeep(t *testing.T) {
	var running, maxSeen int32
	it := items("w", "l")
	it[0].Skip = "Windows 不支持"
	final := collect(t, Start(fakeExec(nil, &running, &maxSeen), it, Options{}), nil)
	if final["w"] != Skipped || final["l"] != OK {
		t.Fatalf("got %v", final)
	}
	k := keep([]byte(strings.Repeat("a", 100)+strings.Repeat("z", 100)), 30)
	if !strings.HasPrefix(string(k), "aaaaaaaaaaaaaaaaaaaa") || !strings.HasSuffix(string(k), "zzzzzzzzzz") {
		t.Fatalf("keep: %q", k)
	}
}

func TestFleetBatch(t *testing.T) {
	key, err := os.ReadFile(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Skip("dev fleet key not found")
	}
	pool := sshx.NewPool(trustAll{})
	defer pool.Close()
	var its []Item
	for id, port := range map[string]int{"debian": 2201, "ubuntu": 2202, "rocky": 2203, "alpine": 2204} {
		cmd := ". /etc/os-release; echo \"$PRETTY_NAME\""
		if id == "rocky" {
			cmd = "echo boom >&2; exit 7"
		}
		its = append(its, Item{ServerID: id, Command: cmd,
			Target: sshx.Target{ID: id, Host: "127.0.0.1", Port: port, User: "root", Auth: sshx.AuthKey, Key: key}})
	}
	outputs := map[string]string{}
	final := collect(t, Start(pool.Exec, its, Options{Concurrency: 4}), func(e Event) {
		if e.Kind == EvStatus && (e.Status == OK || e.Status == Failed) {
			outputs[e.ServerID] = string(e.Output) + e.Err
		}
	})
	if strings.Contains(outputs["debian"], "connection refused") {
		t.Skip("fleet not running")
	}
	if final["debian"] != OK || !strings.Contains(outputs["debian"], "Debian") || final["rocky"] != Failed || !strings.Contains(outputs["rocky"], "boom") {
		t.Fatalf("final %v outputs %v", final, outputs)
	}
}

type trustAll struct{}

func (trustAll) Known(string) string               { return "" }
func (trustAll) Trust(string, string, string) bool { return true }
