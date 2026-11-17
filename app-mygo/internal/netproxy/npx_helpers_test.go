package netproxy

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// npxEcho listens and answers every connection with "echo:" + the first line it reads.
func npxEcho(t *testing.T) string {
	t.Helper()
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
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				io.WriteString(c, "echo:"+line)
			}()
		}
	}()
	return ln.Addr().String()
}

type npxProxy struct {
	Addr        string
	User, Pass  string
	Delay       time.Duration
	Deny        bool // refuse every target
	mu          sync.Mutex
	targets     []string
	authHeaders []string
	ln          net.Listener
	cert        *x509.CertPool
}

func (p *npxProxy) Targets() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...)
}

func (p *npxProxy) note(t string) {
	p.mu.Lock()
	p.targets = append(p.targets, t)
	p.mu.Unlock()
}

func (p *npxProxy) serve(handle func(net.Conn)) {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go handle(c)
	}
}

// npxSocks starts a minimal SOCKS5 server (CONNECT only, optional user/password).
func npxSocks(t *testing.T, user, pass string) *npxProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &npxProxy{Addr: ln.Addr().String(), User: user, Pass: pass, ln: ln}
	t.Cleanup(func() { ln.Close() })
	go p.serve(p.socksConn)
	return p
}

func (p *npxProxy) socksConn(c net.Conn) {
	defer c.Close()
	b := make([]byte, 262)
	if _, err := io.ReadFull(c, b[:2]); err != nil || b[0] != 5 {
		return
	}
	n := int(b[1])
	if _, err := io.ReadFull(c, b[:n]); err != nil {
		return
	}
	hasUP := false
	for _, m := range b[:n] {
		if m == 2 {
			hasUP = true
		}
	}
	if p.User != "" {
		if !hasUP {
			c.Write([]byte{5, 0xff})
			return
		}
		c.Write([]byte{5, 2})
		if _, err := io.ReadFull(c, b[:2]); err != nil {
			return
		}
		u := make([]byte, int(b[1]))
		io.ReadFull(c, u)
		io.ReadFull(c, b[:1])
		pw := make([]byte, int(b[0]))
		io.ReadFull(c, pw)
		if string(u) != p.User || string(pw) != p.Pass {
			c.Write([]byte{1, 1})
			return
		}
		c.Write([]byte{1, 0})
	} else {
		c.Write([]byte{5, 0})
	}
	if _, err := io.ReadFull(c, b[:4]); err != nil {
		return
	}
	var host string
	switch b[3] {
	case 1:
		io.ReadFull(c, b[:4])
		host = net.IP(b[:4]).String()
	case 3:
		io.ReadFull(c, b[:1])
		h := make([]byte, int(b[0]))
		io.ReadFull(c, h)
		host = string(h)
	case 4:
		io.ReadFull(c, b[:16])
		host = net.IP(b[:16]).String()
	}
	io.ReadFull(c, b[:2])
	port := int(b[0])<<8 | int(b[1])
	target := net.JoinHostPort(host, strconv.Itoa(port))
	p.note(target)
	if p.Delay > 0 {
		time.Sleep(p.Delay)
	}
	if p.Deny {
		c.Write([]byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	up, err := net.Dial("tcp", p.backend(target))
	if err != nil {
		c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	pipe(c, up)
}

// Backend, when set, is where every target is really connected to (so a made-up host name works).
var npxBackend sync.Map

func (p *npxProxy) backend(target string) string {
	if v, ok := npxBackend.Load(p.Addr); ok {
		return v.(string)
	}
	return target
}

func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) { io.Copy(dst, src); done <- struct{}{} }
	go cp(a, b)
	go cp(b, a)
	<-done
}

// npxConnect starts an HTTP CONNECT proxy (TLS when useTLS: an https proxy). It also forwards plain http requests.
func npxConnect(t *testing.T, user, pass string, useTLS bool) *npxProxy {
	t.Helper()
	p := &npxProxy{User: user, Pass: pass}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.authHeaders = append(p.authHeaders, r.Header.Get("Proxy-Authorization"))
		p.mu.Unlock()
		if user != "" {
			want := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
			if r.Header.Get("Proxy-Authorization") != want {
				w.Header().Set("Proxy-Authenticate", `Basic realm="x"`)
				w.WriteHeader(http.StatusProxyAuthRequired)
				return
			}
		}
		if p.Delay > 0 {
			time.Sleep(p.Delay)
		}
		if r.Method != http.MethodConnect { // forward proxy request for http://
			p.note(r.URL.String())
			io.WriteString(w, "forwarded:"+r.URL.Host)
			return
		}
		p.note(r.Host)
		if p.Deny {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		up, err := net.Dial("tcp", p.backend(r.Host))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj := w.(http.Hijacker)
		c, _, err := hj.Hijack()
		if err != nil {
			return
		}
		io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
		pipe(c, up)
		c.Close()
		up.Close()
	})
	var srv *httptest.Server
	if useTLS {
		srv = httptest.NewUnstartedServer(h)
		srv.EnableHTTP2 = false
		srv.StartTLS()
		pool := x509.NewCertPool()
		pool.AddCert(srv.Certificate())
		p.cert = pool
		old := tlsHook
		tlsHook = func(c *tls.Config) { c.RootCAs = pool }
		t.Cleanup(func() { tlsHook = old })
	} else {
		srv = httptest.NewServer(h)
	}
	t.Cleanup(srv.Close)
	p.Addr = srv.Listener.Addr().String()
	return p
}

// hostPort splits an address.
func npxSplit(t *testing.T, addr string) (string, int) {
	t.Helper()
	h, ps, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(ps)
	return h, n
}

func npxProxyOf(t *testing.T, typ string, p *npxProxy, user string) Proxy {
	h, port := npxSplit(t, p.Addr)
	return Proxy{ID: "p1", Name: "test", Type: typ, Host: h, Port: port, Username: user, SSH: true}
}

func npxHas(s []string, sub string) bool {
	for _, x := range s {
		if strings.Contains(x, sub) {
			return true
		}
	}
	return false
}
