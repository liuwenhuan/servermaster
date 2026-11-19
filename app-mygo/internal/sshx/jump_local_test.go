package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

// testSSHServer is a small in-process SSH server on a loopback port: password login (user "u", password "pw"), "exec"
// answers with the text it was built with, and "direct-tcpip" forwards when forward is set (what AllowTcpForwarding does)
// and is refused when it is not.
type testSSHServer struct {
	ln       net.Listener
	forwards atomic.Int32 // direct-tcpip channels accepted
}

func startTestSSH(t *testing.T, reply string, forward bool) *testSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &gossh.ServerConfig{PasswordCallback: func(c gossh.ConnMetadata, pw []byte) (*gossh.Permissions, error) {
		if c.User() == "u" && string(pw) == "pw" {
			return nil, nil
		}
		return nil, io.EOF
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &testSSHServer{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(nc, cfg, reply, forward)
		}
	}()
	return s
}

func (s *testSSHServer) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *testSSHServer) serve(nc net.Conn, cfg *gossh.ServerConfig, reply string, forward bool) {
	conn, chans, reqs, err := gossh.NewServerConn(nc, cfg)
	if err != nil {
		nc.Close()
		return
	}
	defer conn.Close()
	go gossh.DiscardRequests(reqs)
	for nch := range chans {
		switch nch.ChannelType() {
		case "session":
			ch, reqs, err := nch.Accept()
			if err != nil {
				continue
			}
			go func() {
				for r := range reqs {
					if r.Type == "exec" {
						r.Reply(true, nil)
						io.WriteString(ch, reply)
						ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
						ch.Close()
						return
					}
					r.Reply(false, nil)
				}
			}()
		case "direct-tcpip":
			if !forward {
				nch.Reject(gossh.Prohibited, "open failed")
				continue
			}
			var p struct {
				Host     string
				Port     uint32
				OrigHost string
				OrigPort uint32
			}
			if gossh.Unmarshal(nch.ExtraData(), &p) != nil {
				nch.Reject(gossh.ConnectionFailed, "bad payload")
				continue
			}
			out, err := net.Dial("tcp", net.JoinHostPort(p.Host, itoa(int(p.Port))))
			if err != nil {
				nch.Reject(gossh.ConnectionFailed, err.Error())
				continue
			}
			ch, reqs, err := nch.Accept()
			if err != nil {
				out.Close()
				continue
			}
			s.forwards.Add(1)
			go gossh.DiscardRequests(reqs)
			go func() { io.Copy(out, ch); out.Close() }()
			go func() { io.Copy(ch, out); ch.Close() }()
		default:
			nch.Reject(gossh.UnknownChannelType, "no")
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func runVia(t *testing.T, tgt Target) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl, err := Dial(ctx, tgt, &memKeys{fps: map[string]string{}, trust: true})
	if err != nil {
		return "", err
	}
	defer cl.Close()
	sess, err := cl.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	out, err := sess.Output("hostname")
	return strings.TrimSpace(string(out)), err
}

// A server is reached through a jump host that allows forwarding: the answer comes from the target, the forwarding
// channel was used, and a chain of two jump hosts works as well.
func TestJumpHostForwardsToTheTarget(t *testing.T) {
	target := startTestSSH(t, "target-host", true)
	jump := startTestSSH(t, "jump-host", true)
	jump2 := startTestSSH(t, "jump2-host", true)
	tg := func(p int) Target {
		return Target{ID: itoa(p), Host: "127.0.0.1", Port: p, User: "u", Auth: AuthPassword, Password: "pw"}
	}
	direct := tg(target.port())
	if out, err := runVia(t, direct); err != nil || out != "target-host" {
		t.Fatalf("direct: %q %v", out, err)
	}
	viaJump := tg(target.port())
	j := tg(jump.port())
	viaJump.Jump = &j
	if out, err := runVia(t, viaJump); err != nil || out != "target-host" {
		t.Fatalf("through the jump host: %q %v", out, err)
	}
	if jump.forwards.Load() != 1 {
		t.Errorf("the jump host forwarded %d connections, want 1", jump.forwards.Load())
	}
	chain := tg(target.port())
	j1, j2 := tg(jump.port()), tg(jump2.port())
	j1.Jump = &j2 // the first jump host is itself reached through another
	chain.Jump = &j1
	if out, err := runVia(t, chain); err != nil || out != "target-host" {
		t.Fatalf("through two jump hosts: %q %v", out, err)
	}
	if jump2.forwards.Load() != 1 {
		t.Errorf("the second jump host forwarded %d, want 1", jump2.forwards.Load())
	}
}

// A jump host whose sshd forbids forwarding (AllowTcpForwarding no) cannot be used, and the error says so and names it.
func TestJumpHostThatForbidsForwarding(t *testing.T) {
	target := startTestSSH(t, "target-host", true)
	jump := startTestSSH(t, "jump-host", false)
	tgt := Target{ID: "t", Host: "127.0.0.1", Port: target.port(), User: "u", Auth: AuthPassword, Password: "pw"}
	j := Target{ID: "j", Host: "127.0.0.1", Port: jump.port(), User: "u", Auth: AuthPassword, Password: "pw"}
	tgt.Jump = &j
	_, err := runVia(t, tgt)
	if !errors.Is(err, ErrJumpNoForwarding) {
		t.Fatalf("a jump host that refuses forwarding: %v", err)
	}
	if !strings.Contains(err.Error(), "jump host 127.0.0.1") || !strings.Contains(err.Error(), "AllowTcpForwarding") {
		t.Errorf("the error names the jump host and the setting: %v", err)
	}
}

// A jump host that forwards but cannot reach the target says that instead.
func TestJumpHostThatCannotReachTheTarget(t *testing.T) {
	dead := startTestSSH(t, "x", true)
	dp := dead.port()
	dead.ln.Close()
	jump := startTestSSH(t, "jump-host", true)
	tgt := Target{ID: "t", Host: "127.0.0.1", Port: dp, User: "u", Auth: AuthPassword, Password: "pw"}
	j := Target{ID: "j", Host: "127.0.0.1", Port: jump.port(), User: "u", Auth: AuthPassword, Password: "pw"}
	tgt.Jump = &j
	_, err := runVia(t, tgt)
	if !errors.Is(err, ErrJumpCannotReach) || errors.Is(err, ErrJumpNoForwarding) {
		t.Fatalf("the target is down: %v", err)
	}
}

// Wrong login on the jump host, and an unreachable jump host, are errors that say which jump host.
func TestJumpHostLoginAndReachability(t *testing.T) {
	target := startTestSSH(t, "target-host", true)
	jump := startTestSSH(t, "jump-host", true)
	tgt := Target{ID: "t", Host: "127.0.0.1", Port: target.port(), User: "u", Auth: AuthPassword, Password: "pw"}
	bad := Target{ID: "j", Host: "127.0.0.1", Port: jump.port(), User: "u", Auth: AuthPassword, Password: "wrong"}
	tgt.Jump = &bad
	if _, err := runVia(t, tgt); err == nil || !strings.Contains(err.Error(), "jump host") {
		t.Errorf("a wrong password on the jump host: %v", err)
	}
	dead := startTestSSH(t, "x", true)
	dp := dead.port()
	dead.ln.Close()
	gone := Target{ID: "j", Host: "127.0.0.1", Port: dp, User: "u", Auth: AuthPassword, Password: "pw"}
	tgt.Jump = &gone
	if _, err := runVia(t, tgt); err == nil || !strings.Contains(err.Error(), "jump host") {
		t.Errorf("an unreachable jump host: %v", err)
	}
}
