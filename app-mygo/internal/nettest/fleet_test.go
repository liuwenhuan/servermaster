package nettest

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// slowSrv serves an endless stream of zeros at /f, throttled to rate bytes per second. It is the only "speed test
// site" the automated tests ever use.
type slowSrv struct {
	Addr   string // host:port as listening
	Active atomic.Int32
	Served atomic.Int64
	srv    *http.Server
}

func newSlowSrv(t *testing.T, listen string, rate int) *slowSrv {
	t.Helper()
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		t.Skipf("cannot listen: %v", err)
	}
	s := &slowSrv{Addr: ln.Addr().String()}
	mux := http.NewServeMux()
	mux.HandleFunc("/f", func(w http.ResponseWriter, r *http.Request) {
		s.Active.Add(1)
		defer s.Active.Add(-1)
		chunk := make([]byte, rate/50)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-tick.C:
				n, err := w.Write(chunk)
				s.Served.Add(int64(n))
				if err != nil {
					return
				}
				w.(http.Flusher).Flush()
			}
		}
	})
	s.srv = &http.Server{Handler: mux}
	go s.srv.Serve(ln)
	return s
}

func (s *slowSrv) stop() { s.srv.Close() }

func slowServer(t *testing.T, listen string, rate int) (addr string, stop func()) {
	s := newSlowSrv(t, listen, rate)
	return s.Addr, s.stop
}

type trustAll struct{}

func (trustAll) Known(string) string               { return "" }
func (trustAll) Trust(string, string, string) bool { return true }

var fleet = []struct {
	name string
	port int
}{{"debian", 2201}, {"ubuntu", 2202}, {"rocky", 2203}, {"alpine", 2204}}

// fleetRunner returns a Runner for one dev-fleet container (127.0.0.1:port); tests skip when the fleet is not running.
func fleetRunner(t *testing.T, pool *sshx.Pool, key []byte, name string, port int) remote.Runner {
	t.Helper()
	tg := sshx.Target{ID: name, Host: "127.0.0.1", Port: port, User: "root", Auth: sshx.AuthKey, Key: key}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, tg, "true", nil, nil); err != nil {
		t.Skipf("fleet %s not reachable: %v", name, err)
	}
	return func(ctx context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
		res, err := pool.Exec(ctx, tg, sc.Command, sc.Stdin, on)
		return res.Stdout, res.ExitCode, err
	}
}

func fleetKey(t *testing.T) []byte {
	t.Helper()
	k, err := os.ReadFile(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Skip("dev fleet key not found; run dev/fleet/up.sh")
	}
	return k
}

func shell(t *testing.T, run remote.Runner, cmd string) string {
	t.Helper()
	out, _, err := run(context.Background(), remote.Script{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestFleetRouteAndBench(t *testing.T) {
	key := fleetKey(t)
	pool := sshx.NewPool(trustAll{})
	defer pool.Close()
	for _, f := range fleet {
		t.Run(f.name, func(t *testing.T) {
			run := fleetRunner(t, pool, key, f.name, f.port)
			gw := shell(t, run, `ip route | awk '/^default/{print $3; exit}'`)
			if !regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`).MatchString(gw) {
				t.Skipf("no default gateway: %q", gw)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			// the target is the container's own docker gateway: never leaves the host
			r, err := RunRoute(ctx, run, remote.Linux, gw, false)
			if err != nil {
				t.Fatal(err)
			}
			switch f.name {
			case "debian", "ubuntu": // no tool installed there, and the tests never install any
				if r.Tool != "none" || r.Verdict != NoToolVerdict {
					t.Fatalf("expected no tool: %+v", r)
				}
			case "rocky":
				if r.Tool != "tracepath" {
					t.Fatalf("rocky tool %q", r.Tool)
				}
				fallthrough
			default:
				if len(r.Hops) == 0 || r.Hops[0].IP != gw || !r.Hops[0].Private() {
					t.Fatalf("hops %+v (tool %s)", r.Hops, r.Tool)
				}
			}
			b, err := runBench(ctx, run, remote.Linux, nil, 8, 16)
			if err != nil {
				t.Fatal(err)
			}
			if b.NCPU < 1 || b.CPUSingle == nil || b.MemMBps == nil || b.CPUAlgo != "sha256" {
				t.Fatalf("bench %+v", b)
			}
		})
	}
}

func TestFleetSpeedAndCancel(t *testing.T) {
	key := fleetKey(t)
	pool := sshx.NewPool(trustAll{})
	defer pool.Close()
	srv := newSlowSrv(t, "0.0.0.0:0", 4<<20)
	defer srv.stop()
	port := srv.Addr[strings.LastIndex(srv.Addr, ":")+1:]
	// rocky has curl, alpine has busybox wget; debian/ubuntu have neither (nothing is installed for the test)
	for _, f := range fleet {
		if f.name != "rocky" && f.name != "alpine" {
			continue
		}
		t.Run(f.name, func(t *testing.T) {
			run := fleetRunner(t, pool, key, f.name, f.port)
			gw := shell(t, run, `ip route | awk '/^default/{print $3; exit}'`)
			url := "http://" + gw + ":" + port + "/f"
			if out := shell(t, run, `(command -v curl || command -v wget) >/dev/null && echo yes`); out != "yes" {
				t.Skip("no downloader")
			}
			before := shell(t, run, `ls -d /tmp/tmp.* 2>/dev/null | wc -l`)
			var prog []float64
			s, err := RunSpeed(context.Background(), run, remote.Linux, url, 3, 100, func(m float64) { prog = append(prog, m) })
			if err != nil {
				if strings.Contains(err.Error(), "download failed") {
					t.Skipf("host not reachable from the container (firewall?): %v", err)
				}
				t.Fatal(err)
			}
			if len(prog) < 2 || s.Bytes < 4<<20 || s.Mbps < 8 || s.Mbps > 80 {
				t.Fatalf("speed %+v progress %v", s, prog)
			}
			// cancel in the middle: returns quickly, the downloader on the server is gone and the temp dir removed
			ctx, cancel := context.WithCancel(context.Background())
			go func() { time.Sleep(1500 * time.Millisecond); cancel() }()
			start := time.Now()
			_, err = RunSpeed(ctx, run, remote.Linux, url, 20, 100, nil)
			if err == nil || time.Since(start) > 8*time.Second {
				t.Fatalf("cancel: %v after %v", err, time.Since(start))
			}
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 50 && srv.Active.Load() > 0; i++ {
					time.Sleep(100 * time.Millisecond)
				}
			}()
			wg.Wait()
			if n := srv.Active.Load(); n != 0 {
				t.Errorf("download still running on the server after cancel (%d connections)", n)
			}
			time.Sleep(1500 * time.Millisecond) // the kill sequence waits a second before KILL
			if after := shell(t, run, `ls -d /tmp/tmp.* 2>/dev/null | wc -l`); after != before {
				t.Errorf("temp directories left behind: %s before, %s after", before, after)
			}
			if leftover := shell(t, run, `ps | grep -E 'curl|wget' | grep -v grep | wc -l`); leftover != "0" {
				t.Errorf("downloader still running: %s", leftover)
			}
		})
	}
}
