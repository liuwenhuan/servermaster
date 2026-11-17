package sshx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// These tests run against the dev fleet (dev/fleet/up.sh). They are skipped when it is not running.

type memKeys struct {
	mu    sync.Mutex
	fps   map[string]string
	trust bool
}

func (m *memKeys) Known(id string) string { m.mu.Lock(); defer m.mu.Unlock(); return m.fps[id] }
func (m *memKeys) Trust(id, _, fp string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.trust {
		m.fps[id] = fp
	}
	return m.trust
}

var fleet = []struct{ name, port, family string }{
	{"debian", "2201", "apt"}, {"ubuntu", "2202", "apt"}, {"rocky", "2203", "dnf"}, {"alpine", "2204", "apk"},
}

func fleetKey(t *testing.T) []byte {
	t.Helper()
	k, err := os.ReadFile(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Skip("dev fleet key not found; run dev/fleet/up.sh")
	}
	return k
}

func target(name, port string, key []byte) Target {
	p := 0
	for _, c := range port {
		p = p*10 + int(c-'0')
	}
	return Target{ID: name, Host: "127.0.0.1", Port: p, User: "root", Auth: AuthKey, Key: key}
}

func TestFleetCollectAndSysinfo(t *testing.T) {
	key := fleetKey(t)
	pool := NewPool(&memKeys{fps: map[string]string{}, trust: true})
	defer pool.Close()
	for _, f := range fleet {
		t.Run(f.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			tg := target(f.name, f.port, key)
			sc, _ := remote.Shared("sysinfo", remote.Linux)
			res, err := pool.Exec(ctx, tg, sc.Command, sc.Stdin, nil)
			if err != nil {
				if strings.Contains(err.Error(), "connection refused") {
					t.Skip("fleet not running")
				}
				t.Fatal(err)
			}
			si, err := remote.ParseSysinfo(res.Stdout)
			if err != nil {
				t.Fatalf("%v\n%s", err, res.Stderr)
			}
			if si.PkgFamily() != f.family {
				t.Errorf("pkg family %q, want %q", si.PkgFamily(), f.family)
			}
			sc, _ = remote.Shared("collect", remote.Linux)
			a, err := pool.Exec(ctx, tg, sc.Command, sc.Stdin, nil)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(1100 * time.Millisecond)
			b, err := pool.Exec(ctx, tg, sc.Command, sc.Stdin, nil)
			if err != nil {
				t.Fatal(err)
			}
			ca, err1 := remote.ParseCollect(a.Stdout)
			cb, err2 := remote.ParseCollect(b.Stdout)
			if err1 != nil || err2 != nil {
				t.Fatal(err1, err2)
			}
			r := remote.ComputeRates(&ca, cb)
			if r.Reset || r.CPU == nil || *r.CPU < 0 || *r.CPU > 100 || r.MemTotal <= 0 {
				t.Errorf("bad rates %+v", r)
			}
		})
	}
}

func TestFleetExitCodeAndCancel(t *testing.T) {
	key := fleetKey(t)
	pool := NewPool(&memKeys{fps: map[string]string{}, trust: true})
	defer pool.Close()
	tg := target("debian", "2201", key)
	ctx := context.Background()
	res, err := pool.Exec(ctx, tg, "echo out; echo err >&2; exit 3", nil, nil)
	if err != nil {
		if strings.Contains(err.Error(), "connection refused") {
			t.Skip("fleet not running")
		}
		t.Fatal(err)
	}
	if res.ExitCode != 3 || string(res.Stdout) != "out\n" || string(res.Stderr) != "err\n" {
		t.Fatalf("got %+v", res)
	}
	cctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = pool.Exec(cctx, tg, "sleep 30", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Fatalf("cancel: err=%v after %v", err, time.Since(start))
	}
}

func TestFleetHostKeyChanged(t *testing.T) {
	key := fleetKey(t)
	hk := &memKeys{fps: map[string]string{"debian": "SHA256:not-the-real-one"}}
	_, err := Dial(context.Background(), target("debian", "2201", key), hk)
	if err != nil && strings.Contains(err.Error(), "connection refused") {
		t.Skip("fleet not running")
	}
	var changed *ErrHostKeyChanged
	if !errors.As(err, &changed) {
		t.Fatalf("want ErrHostKeyChanged, got %v", err)
	}
}

func TestFleetShell(t *testing.T) {
	key := fleetKey(t)
	c, err := Dial(context.Background(), target("alpine", "2204", key), &memKeys{fps: map[string]string{}, trust: true})
	if err != nil {
		if strings.Contains(err.Error(), "connection refused") {
			t.Skip("fleet not running")
		}
		t.Fatal(err)
	}
	defer c.Close()
	sh, err := OpenShell(c, 100, 30, "")
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	if err := sh.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	sh.Write([]byte("stty size; exit\n"))
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 1024)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(string(buf), "40 120") {
		n, err := sh.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	if !strings.Contains(string(buf), "40 120") {
		t.Fatalf("pty size not applied; output %q", buf)
	}
}
