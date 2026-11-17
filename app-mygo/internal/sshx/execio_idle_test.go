package sshx

// Regression tests for long streaming commands (file transfers): the idle reaper must not close a connection that is
// in the middle of one, a slow server-side reader must only slow the transfer down, and a server that drops the
// channel must make ExecIO return instead of hanging. A fake SSH server with a programmable "command" is used.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// execServer runs handler for every exec request: it gets the channel (stdin/stdout) and returns the exit status to
// send, or -1 to close the channel without one.
func execServer(t *testing.T, handler func(cmd string, ch ssh.Channel) int) (host string, port int) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{NoClientAuth: false, PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					c.Close()
					return
				}
				defer sc.Close()
				go func() {
					for r := range reqs {
						if r.WantReply {
							r.Reply(false, nil)
						}
					}
				}()
				for nc := range chans {
					ch, creqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						for r := range creqs {
							if r.Type != "exec" {
								if r.WantReply {
									r.Reply(false, nil)
								}
								continue
							}
							r.Reply(true, nil)
							cmd := string(r.Payload[4:])
							go func() {
								code := handler(cmd, ch)
								if code >= 0 {
									ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{uint32(code)}))
								}
								ch.Close()
							}()
						}
					}()
				}
			}()
		}
	}()
	h, p, _ := net.SplitHostPort(ln.Addr().String())
	pn, _ := strconv.Atoi(p)
	return h, pn
}

type idleHK struct{}

func (idleHK) Known(string) string       { return "" }
func (idleHK) Trust(_, _, _ string) bool { return true }

func execTarget(host string, port int) Target {
	return Target{ID: "x", Host: host, Port: port, User: "u", Auth: AuthPassword, Password: "p"}
}

// trickle yields n bytes in small pieces over about d.
type trickle struct {
	n     int
	every time.Duration
}

func (r *trickle) Read(p []byte) (int, error) {
	if r.n <= 0 {
		return 0, io.EOF
	}
	time.Sleep(r.every)
	k := min(len(p), 1000, r.n)
	r.n -= k
	return k, nil
}

func TestExecIOSurvivesIdleReaper(t *testing.T) {
	var got atomic.Int64
	host, port := execServer(t, func(cmd string, ch ssh.Channel) int {
		n, _ := io.Copy(io.Discard, ch)
		got.Store(n)
		return 0
	})
	// idle limit far below the transfer time: before the fix the reaper closed the connection mid-transfer
	p := newPool(idleHK{}, 300*time.Millisecond, 50*time.Millisecond)
	defer p.Close()
	start := time.Now()
	res, err := p.ExecIO(context.Background(), execTarget(host, port), "upload", &trickle{n: 60_000, every: 25 * time.Millisecond}, io.Discard)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("after %v: exit %d err %v", time.Since(start), res.ExitCode, err)
	}
	if time.Since(start) < time.Second || got.Load() != 60_000 {
		t.Errorf("transfer too short to mean anything (%v) or incomplete (%d bytes)", time.Since(start), got.Load())
	}
	// and once nothing runs any more the connection is reaped again
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		e := p.conns["x"]
		p.mu.Unlock()
		e.mu.Lock()
		gone := e.client == nil
		e.mu.Unlock()
		if gone {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("idle connection was never reaped after the command ended")
}

func TestExecIOSlowServerReader(t *testing.T) {
	// the server reads 4 KB every 2 ms: far slower than the client can send 3 MB, so the SSH window runs dry
	const total = 3 << 20
	var got atomic.Int64
	host, port := execServer(t, func(cmd string, ch ssh.Channel) int {
		buf := make([]byte, 4096)
		for {
			n, err := ch.Read(buf)
			got.Add(int64(n))
			if err != nil {
				return 0
			}
			time.Sleep(2 * time.Millisecond)
		}
	})
	p := newPool(idleHK{}, time.Minute, time.Minute)
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := p.ExecIO(ctx, execTarget(host, port), "upload", &zeroReader{n: total}, io.Discard)
	if err != nil || res.ExitCode != 0 || got.Load() != total {
		t.Fatalf("exit %d err %v got %d/%d", res.ExitCode, err, got.Load(), total)
	}
}

type zeroReader struct{ n int }

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.n <= 0 {
		return 0, io.EOF
	}
	k := min(len(p), z.n)
	clear(p[:k])
	z.n -= k
	return k, nil
}

func TestExecIOServerDropsChannel(t *testing.T) {
	host, port := execServer(t, func(cmd string, ch ssh.Channel) int {
		buf := make([]byte, 1000)
		ch.Read(buf) // takes a little, then goes away without an exit status
		return -1
	})
	p := newPool(idleHK{}, time.Minute, time.Minute)
	defer p.Close()
	done := make(chan error, 1)
	go func() {
		_, err := p.ExecIO(context.Background(), execTarget(host, port), "upload", &zeroReader{n: 8 << 20}, io.Discard)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a channel closed without exit status must be an error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ExecIO hangs when the server drops the channel while stdin is still being sent")
	}
}

func TestExecIOManySessionsOnOneConnection(t *testing.T) {
	var started atomic.Int32
	host, port := execServer(t, func(cmd string, ch ssh.Channel) int {
		started.Add(1)
		n, _ := io.Copy(io.Discard, ch)
		io.WriteString(ch, strings.Repeat("x", int(n%7)))
		return int(n % 5)
	})
	p := newPool(idleHK{}, time.Minute, time.Minute)
	defer p.Close()
	for i := 0; i < 60; i++ {
		var out strings.Builder
		res, err := p.ExecIO(context.Background(), execTarget(host, port), "c", &zeroReader{n: 100_000 + i}, &out)
		if err != nil || res.ExitCode != (100_000+i)%5 || out.Len() != (100_000+i)%7 {
			t.Fatalf("run %d: %+v %v out=%d", i, res, err, out.Len())
		}
	}
}
