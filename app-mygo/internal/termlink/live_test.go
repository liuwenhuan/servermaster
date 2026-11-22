package termlink_test

import (
	"context"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/termlink"
)

// The live test runs against a real sshd: SM_LIVE_SSHD=host:port and SM_LIVE_KEY=path of a private key for the
// current user. Between them is a proxy that can play a change of network: the connections it carries stop moving
// for good (no error, no close), and new ones go through once the network is "back".

type trustAll struct{}

func (trustAll) Known(string) string               { return "" }
func (trustAll) Trust(string, string, string) bool { return true }

// netSim forwards to target; cut freezes every connection made so far forever, and fails new ones until mend.
type netSim struct {
	target string
	ln     net.Listener
	mu     sync.Mutex
	epoch  int // connections of an older epoch are dead
	down   bool
	cond   *sync.Cond
}

func newNetSim(t *testing.T, target string) *netSim {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n := &netSim{target: target, ln: ln}
	n.cond = sync.NewCond(&n.mu)
	go n.accept()
	t.Cleanup(func() { ln.Close() })
	return n
}

func (n *netSim) addr() (string, int) {
	a := n.ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port
}

func (n *netSim) cut() {
	n.mu.Lock()
	n.epoch++
	n.down = true
	n.cond.Broadcast()
	n.mu.Unlock()
}

func (n *netSim) mend() {
	n.mu.Lock()
	n.down = false
	n.cond.Broadcast()
	n.mu.Unlock()
}

func (n *netSim) accept() {
	for {
		c, err := n.ln.Accept()
		if err != nil {
			return
		}
		go n.serve(c)
	}
}

func (n *netSim) serve(c net.Conn) {
	n.mu.Lock()
	if n.down { // no route: the attempt fails at once, as on a phone between two networks
		n.mu.Unlock()
		c.Close()
		return
	}
	epoch := n.epoch
	n.mu.Unlock()
	s, err := net.Dial("tcp", n.target)
	if err != nil {
		c.Close()
		return
	}
	pipe := func(dst, src net.Conn) {
		buf := make([]byte, 32<<10)
		for {
			k, err := src.Read(buf)
			n.mu.Lock()
			for n.epoch != epoch { // the network this connection used is gone: nothing moves, nothing closes
				n.cond.Wait()
			}
			n.mu.Unlock()
			if k > 0 {
				if _, werr := dst.Write(buf[:k]); werr != nil {
					return
				}
			}
			if err != nil {
				dst.Close()
				return
			}
		}
	}
	go pipe(s, c)
	go pipe(c, s)
}

func TestLiveReconnectAfterNetworkChange(t *testing.T) {
	addr, keyPath := os.Getenv("SM_LIVE_SSHD"), os.Getenv("SM_LIVE_KEY")
	if addr == "" || keyPath == "" {
		t.Skip("set SM_LIVE_SSHD and SM_LIVE_KEY to run against a real sshd")
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	oldE, oldR, oldW := sshx.KeepAliveEvery, sshx.KeepAliveRetry, sshx.KeepAliveWait
	sshx.KeepAliveEvery, sshx.KeepAliveRetry, sshx.KeepAliveWait = time.Second, 300*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { sshx.KeepAliveEvery, sshx.KeepAliveRetry, sshx.KeepAliveWait = oldE, oldR, oldW })

	for _, kept := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "tmux"}[kept], func(t *testing.T) {
			sim := newNetSim(t, addr)
			host, port := sim.addr()
			user := os.Getenv("USER")
			tg := sshx.Target{ID: "live", Host: host, Port: port, User: user, Auth: sshx.AuthKey, Key: key}
			pool := sshx.NewPool(trustAll{})
			defer pool.Close()
			keep := ""
			if kept {
				keep = "servermaster-livetest" + strconv.Itoa(os.Getpid())
			}
			dial := func(ctx context.Context, cols, rows int) (termlink.Conn, error) {
				pool.Retry(tg.ID) // as the app's dialer does: the tab paces its attempts, not the pool
				cl, err := pool.Client(ctx, tg)
				if err != nil {
					return nil, err
				}
				cmd := ""
				if keep != "" {
					if cmd, err = sshx.KeepCommand(keep, sshx.KeepOptions{NoTmux: "no tmux"}); err != nil {
						return nil, err
					}
				}
				sh, err := sshx.OpenShellCmd(cl, cols, rows, "xterm-256color", cmd)
				if err != nil {
					return nil, err
				}
				return sh, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			first, err := dial(ctx, 100, 30)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var out strings.Builder
			l := termlink.New(first, termlink.Options{Dial: dial, Cols: 100, Rows: 30, DialTimeout: 2 * time.Second,
				Backoff:  func(int) time.Duration { return 200 * time.Millisecond },
				DropText: func() []byte { return []byte("[DROP]") }, BackText: func() []byte { return []byte("[BACK]") }})
			defer l.Close()
			go func() {
				buf := make([]byte, 4096)
				for {
					k, err := l.Read(buf)
					mu.Lock()
					out.Write(buf[:k])
					mu.Unlock()
					if err == io.EOF || err != nil {
						return
					}
				}
			}()
			seen := func(s string) bool { mu.Lock(); defer mu.Unlock(); return strings.Contains(out.String(), s) }
			wait := func(what string, d time.Duration, cond func() bool) {
				t.Helper()
				end := time.Now().Add(d)
				for !cond() {
					if time.Now().After(end) {
						mu.Lock()
						tail := out.String()
						mu.Unlock()
						if len(tail) > 600 {
							tail = tail[len(tail)-600:]
						}
						t.Fatalf("timed out waiting for %s; state %v; output tail %q", what, l.Status(), tail)
					}
					time.Sleep(20 * time.Millisecond)
				}
			}

			l.Write([]byte("X=hello$((40+2)); echo set-$X\r"))
			wait("the first command", 5*time.Second, func() bool { return seen("set-hello42") })

			start := time.Now()
			sim.cut()
			l.Write([]byte("echo into-the-void\r")) // no echo: the link probes the connection
			wait("the drop to be noticed", 5*time.Second, func() bool { return l.Status().State == termlink.Reconnecting })
			t.Logf("drop noticed after %v", time.Since(start).Round(10*time.Millisecond))
			if !seen("[DROP]") {
				t.Fatal("no drop notice in the terminal")
			}
			// failed attempts while the network is down, long enough for the pool's own backoff to grow past the
			// time the reconnect is given below
			time.Sleep(4 * time.Second)
			sim.mend()
			back := time.Now()
			wait("reconnected", 3*time.Second, func() bool { return l.Status().State == termlink.Live })
			t.Logf("reconnected %v after the network was back", time.Since(back).Round(10*time.Millisecond))
			time.Sleep(700 * time.Millisecond) // the new shell (or tmux's redraw) settles
			l.Write([]byte("echo got-[$X]\r"))
			if kept {
				wait("the old shell's variable", 5*time.Second, func() bool { return seen("got-[hello42]") })
			} else {
				wait("a new shell", 5*time.Second, func() bool { return seen("got-[]") })
			}
			if kept {
				cmd, _ := sshx.KillKeepCommand(keep)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, err := pool.Exec(ctx, tg, cmd, nil, nil); err != nil {
					t.Logf("kill tmux session: %v", err)
				}
			}
		})
	}
}
