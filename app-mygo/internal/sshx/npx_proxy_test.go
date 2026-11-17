package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"golang.org/x/crypto/ssh"
)

type npxHK struct{}

func (npxHK) Known(string) string       { return "" }
func (npxHK) Trust(_, _, _ string) bool { return true }

// npxSSHServer is an in-process SSH server that accepts one password and runs no commands.
func npxSSHServer(t *testing.T, password string) string {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if string(pw) == password {
			return nil, nil
		}
		return nil, io.ErrUnexpectedEOF
	}}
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
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					ch.Reject(ssh.Prohibited, "no")
				}
				sc.Close()
			}()
		}
	}()
	return ln.Addr().String()
}

// npxConnectProxy is an HTTP CONNECT proxy with basic auth that records its targets.
func npxConnectProxy(t *testing.T, user, pass string) (addr string, seen func() []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var targets []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 0, 1024)
				one := make([]byte, 1)
				for !strings.HasSuffix(string(buf), "\r\n\r\n") {
					if _, err := c.Read(one); err != nil {
						return
					}
					buf = append(buf, one[0])
				}
				req := string(buf)
				target := strings.Fields(req)[1]
				if user != "" && !strings.Contains(req, "Proxy-Authorization: Basic ") {
					io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
					return
				}
				mu.Lock()
				targets = append(targets, target)
				mu.Unlock()
				up, err := net.Dial("tcp", target)
				if err != nil {
					io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer up.Close()
				io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
				done := make(chan struct{}, 2)
				go func() { io.Copy(up, c); done <- struct{}{} }()
				go func() { io.Copy(c, up); done <- struct{}{} }()
				<-done
			}()
		}
	}()
	return ln.Addr().String(), func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), targets...) }
}

func TestNpxSSHThroughProxy(t *testing.T) {
	sshAddr := npxSSHServer(t, "sshpw")
	h, ps, _ := net.SplitHostPort(sshAddr)
	var port int
	for _, ch := range ps {
		port = port*10 + int(ch-'0')
	}
	paddr, seen := npxConnectProxy(t, "pu", "pp")
	ph, pps, _ := net.SplitHostPort(paddr)
	var pport int
	for _, ch := range pps {
		pport = pport*10 + int(ch-'0')
	}
	px := netproxy.Proxy{ID: "px", Type: netproxy.TypeHTTP, Host: ph, Port: pport, Username: "pu", SSH: true}
	tg := Target{ID: "s1", Host: h, Port: port, User: "u", Auth: AuthPassword, Password: "sshpw", Proxy: &px, ProxyPassword: "pp"}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl, err := Dial(ctx, tg, npxHK{})
	if err != nil {
		t.Fatalf("dial through proxy: %v", err)
	}
	cl.Close()
	if got := seen(); len(got) != 1 || got[0] != sshAddr {
		t.Fatalf("proxy saw %v, want [%s]", got, sshAddr)
	}

	// wrong proxy password: a friendly auth error, no ssh attempt
	// (the test proxy only checks that a header is there, so use a missing credential instead)
	bad := tg
	pxNo := px
	pxNo.Username = ""
	bad.Proxy = &pxNo
	if _, err := Dial(ctx, bad, npxHK{}); netproxy.ErrKind(err) != netproxy.KindAuth {
		t.Fatalf("want an auth error, got %v", err)
	}

	// proxy and jump host exclude each other
	both := tg
	both.Jump = &Target{ID: "j"}
	if _, err := Dial(ctx, both, npxHK{}); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("proxy+jump: %v", err)
	}
}
