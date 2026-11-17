package netproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	xproxy "golang.org/x/net/proxy"
)

// Kinds of failure, see ErrKind.
const (
	KindAuth    = "auth"
	KindRefused = "refused"
	KindTimeout = "timeout"
	KindOther   = "other"
)

// Error is a failed connection through a proxy. Its text is for people and never holds the proxy password.
type Error struct {
	Kind string
	Msg  string
	Err  error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Err }

// ErrKind classifies an error from DialVia: auth, refused, timeout or other.
func ErrKind(err error) string {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Kind
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return KindTimeout
	}
	return KindOther
}

// dialTimeout bounds the connection to the proxy and the handshake when the context has no deadline.
const dialTimeout = 15 * time.Second

// tlsHook lets tests trust a test certificate of an https proxy.
var tlsHook func(*tls.Config)

// DialVia opens a connection to addr (host:port) through proxy p: SOCKS5 (with user name and password), HTTP
// CONNECT, or CONNECT inside TLS for an https proxy. network must be "tcp"-like.
func DialVia(ctx context.Context, p Proxy, password, network, addr string) (net.Conn, error) {
	if err := p.Validate(); err != nil {
		return nil, &Error{Kind: KindOther, Msg: err.Error()}
	}
	if !strings.HasPrefix(network, "tcp") {
		return nil, &Error{Kind: KindOther, Msg: fmt.Sprintf(i18n.Tr("代理只支持 TCP，收到 %q"), network)}
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	d := net.Dialer{KeepAlive: 30 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", p.Addr())
	if err != nil {
		return nil, wrapErr(p, password, err, i18n.Tr("连接代理"))
	}
	// Abort a stuck handshake when the context ends; stop watching once it is done.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			raw.Close()
		case <-done:
		}
	}()
	conn, err := handshake(ctx, raw, p, password, addr)
	close(done)
	if err != nil {
		raw.Close()
		if ctx.Err() != nil && !errors.Is(err, errAuth) {
			err = ctx.Err()
		}
		return nil, wrapErr(p, password, err, i18n.Tr("经代理连接"))
	}
	return conn, nil
}

var errAuth = errors.New("proxy authentication failed")

func handshake(ctx context.Context, raw net.Conn, p Proxy, password, addr string) (net.Conn, error) {
	if dl, ok := ctx.Deadline(); ok {
		raw.SetDeadline(dl)
		defer raw.SetDeadline(time.Time{})
	}
	switch p.Type {
	case TypeSOCKS5:
		var auth *xproxy.Auth
		if p.Username != "" {
			auth = &xproxy.Auth{User: p.Username, Password: password}
		}
		dlr, err := xproxy.SOCKS5("tcp", p.Addr(), auth, connDialer{raw})
		if err != nil {
			return nil, err
		}
		c, err := dlr.Dial("tcp", addr)
		if err != nil {
			if strings.Contains(err.Error(), "authentication failed") || strings.Contains(err.Error(), "no acceptable authentication") {
				return nil, errAuth
			}
			return nil, err
		}
		return c, nil
	case TypeHTTP, TypeHTTPS:
		conn := raw
		if p.Type == TypeHTTPS {
			cfg := &tls.Config{ServerName: strings.Trim(p.Host, "[]"), MinVersion: tls.VersionTLS12}
			if tlsHook != nil {
				tlsHook(cfg)
			}
			tc := tls.Client(raw, cfg)
			if err := tc.HandshakeContext(ctx); err != nil {
				return nil, err
			}
			conn = tc
		}
		return connect(conn, p, password, addr)
	}
	return nil, fmt.Errorf("unknown proxy type %q", p.Type)
}

// connDialer hands the already open connection to the SOCKS5 client.
type connDialer struct{ c net.Conn }

func (d connDialer) Dial(string, string) (net.Conn, error) { return d.c, nil }

// connect sends an HTTP CONNECT and reads the answer.
func connect(conn net.Conn, p Proxy, password, addr string) (net.Conn, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: ServerMaster\r\nProxy-Connection: Keep-Alive\r\n", addr, addr)
	if p.Username != "" {
		b.WriteString("Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(p.Username+":"+password)) + "\r\n")
	}
	b.WriteString("\r\n")
	if _, err := conn.Write([]byte(b.String())); err != nil {
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusProxyAuthRequired:
		return nil, errAuth
	default:
		return nil, &statusError{resp.StatusCode, resp.Status}
	}
	if br.Buffered() > 0 { // bytes the target sent right after the answer
		return &bufConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

type statusError struct {
	code   int
	status string
}

func (e *statusError) Error() string { return "proxy answered " + e.status }

type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// wrapErr turns a low level error into a friendly *Error without the password.
func wrapErr(p Proxy, password string, err error, doing string) error {
	var pe *Error
	if errors.As(err, &pe) {
		return pe
	}
	where := p.Label()
	var se *statusError
	var ne net.Error
	e := &Error{Kind: KindOther, Err: nil}
	switch {
	case errors.Is(err, errAuth):
		e.Kind, e.Msg = KindAuth, fmt.Sprintf(i18n.Tr("代理 %s 认证失败：请检查用户名和密码"), where)
	case errors.As(err, &se):
		if se.code == http.StatusForbidden {
			e.Kind, e.Msg = KindRefused, fmt.Sprintf(i18n.Tr("代理 %s 拒绝了这个连接（%s）"), where, se.status)
		} else {
			e.Msg = fmt.Sprintf(i18n.Tr("代理 %s 无法连接目标（%s）"), where, se.status)
		}
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		e.Kind, e.Msg = KindTimeout, fmt.Sprintf(i18n.Tr("%s %s 超时"), doing, where)
	case errors.Is(err, context.Canceled):
		e.Msg = i18n.Tr("已取消")
	case strings.Contains(err.Error(), "connection refused"):
		e.Kind, e.Msg = KindRefused, fmt.Sprintf(i18n.Tr("代理 %s 拒绝连接，请确认地址和端口"), where)
	case strings.Contains(err.Error(), "ruleset") || strings.Contains(err.Error(), "not allowed") || strings.Contains(err.Error(), "refused"):
		e.Kind, e.Msg = KindRefused, fmt.Sprintf(i18n.Tr("代理 %s 拒绝了这个连接：%s"), where, scrub(err.Error(), password))
	default:
		e.Msg = fmt.Sprintf(i18n.Tr("%s %s 失败：%s"), doing, where, scrub(err.Error(), password))
	}
	e.Err = errors.New(e.Msg)
	return e
}

// scrub removes a password from a message.
func scrub(s, password string) string {
	if password != "" {
		s = strings.ReplaceAll(s, password, "***")
	}
	return s
}

// TestResult is the outcome of Test.
type TestResult struct {
	OK      bool          `json:"ok"`
	Elapsed time.Duration `json:"elapsed"`
	Target  string        `json:"target"`
	Err     string        `json:"err,omitempty"` // friendly, no password
	Kind    string        `json:"kind,omitempty"`
}

// DefaultTestTarget is where Test connects when no target is given.
const DefaultTestTarget = "1.1.1.1:443"

// Test connects to target (host:port; "" is DefaultTestTarget) through p and reports how long it took.
func Test(ctx context.Context, p Proxy, password, target string) TestResult {
	if target == "" {
		target = DefaultTestTarget
	}
	start := time.Now()
	c, err := DialVia(ctx, p, password, "tcp", target)
	r := TestResult{Target: target, Elapsed: time.Since(start)}
	if err != nil {
		r.Err, r.Kind = scrub(err.Error(), password), ErrKind(err)
		return r
	}
	c.Close()
	r.OK = true
	return r
}
