// Package sshx is ServerMaster's SSH layer: one pooled connection per server, exec sessions for
// scripts and commands, PTY shells for terminal windows, TOFU host keys and jump hosts.
package sshx

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// AuthType is how a target authenticates.
type AuthType string

const (
	AuthPassword AuthType = "password"
	AuthKey      AuthType = "key"
	AuthAgent    AuthType = "agent"
)

// Target describes how to reach one server.
type Target struct {
	ID       string // server id, used as pool key and host key owner
	Host     string
	Port     int
	User     string
	Auth     AuthType
	Password string // for AuthPassword
	Key      []byte // PEM private key for AuthKey
	KeyPass  string // passphrase of Key, if any
	Windows  bool   // target runs Windows (commands go to PowerShell, no POSIX process groups)
	Jump     *Target
	// Proxy routes the connection through an app proxy (SOCKS5 / HTTP CONNECT / HTTPS CONNECT). It excludes Jump.
	Proxy         *netproxy.Proxy
	ProxyPassword string
}

func (t Target) addr() string { return net.JoinHostPort(t.Host, strconv.Itoa(max(t.Port, 1))) }

// HostKeys decides whether a server's host key is trusted. Implementations persist fingerprints.
type HostKeys interface {
	// Known returns the stored SHA256 fingerprint for a server, or "" when none is stored yet.
	Known(serverID string) string
	// Trust is asked about a first-seen key (TOFU); returning true stores the fingerprint.
	Trust(serverID, host, fingerprint string) bool
}

// ErrHostKeyChanged is returned when a server presents a different key than the stored one.
type ErrHostKeyChanged struct{ ServerID, Want, Got string }

func (e *ErrHostKeyChanged) Error() string {
	return fmt.Sprintf("host key of %s changed: expected %s, got %s", e.ServerID, e.Want, e.Got)
}

// ErrNoCredential is returned by a target builder when the credential a server needs is known not to exist: no
// password in the keychain, no private key (none set, not in the keychain, or the file is gone). Nothing was tried
// against the server. Kind is "password" or "key".
type ErrNoCredential struct{ Kind string }

func (e *ErrNoCredential) Error() string {
	if e.Kind == "key" {
		return "no private key for this server"
	}
	return "no password for this server"
}

// ErrHostKeyRejected is returned when the user declined a first-seen key.
var ErrHostKeyRejected = errors.New("host key not trusted")

func hostKeyCallback(id string, hk HostKeys) ssh.HostKeyCallback {
	return func(hostname string, _ net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		known := hk.Known(id)
		if known == "" {
			if hk.Trust(id, hostname, fp) {
				return nil
			}
			return ErrHostKeyRejected
		}
		if subtle.ConstantTimeCompare([]byte(known), []byte(fp)) != 1 {
			return &ErrHostKeyChanged{ServerID: id, Want: known, Got: fp}
		}
		return nil
	}
}

func authMethods(t Target) ([]ssh.AuthMethod, func(), error) {
	switch t.Auth {
	case AuthPassword:
		pw := t.Password
		return []ssh.AuthMethod{
			ssh.Password(pw),
			ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
				ans := make([]string, len(qs))
				for i := range qs {
					ans[i] = pw
				}
				return ans, nil
			}),
		}, func() {}, nil
	case AuthKey:
		var signer ssh.Signer
		var err error
		if t.KeyPass != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(t.Key, []byte(t.KeyPass))
		} else {
			signer, err = ssh.ParsePrivateKey(t.Key)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("private key: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, func() {}, nil
	case AuthAgent:
		sock := os.Getenv("SSH_AUTH_SOCK")
		if sock == "" {
			return nil, nil, errors.New("ssh-agent is not running (SSH_AUTH_SOCK is empty)")
		}
		c, err := net.Dial("unix", sock)
		if err != nil {
			return nil, nil, fmt.Errorf("ssh-agent: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeysCallback(agent.NewClient(c).Signers)}, func() { c.Close() }, nil
	}
	return nil, nil, fmt.Errorf("unknown auth type %q", t.Auth)
}

// ErrJumpNoForwarding is what Dial returns (wrapped) when the jump host refuses to open the connection to the target: its
// sshd forbids forwarding (AllowTcpForwarding no, or a restricted account).
var ErrJumpNoForwarding = errors.New("does not allow forwarding")

// ErrJumpCannotReach is what Dial returns (wrapped) when the jump host accepted the request but could not connect to the target.
var ErrJumpCannotReach = errors.New("could not connect to the target")

// jumpDialError says what went wrong when a jump host would not open the way to the target.
func jumpDialError(jump, target string, err error) error {
	var oc *ssh.OpenChannelError
	if errors.As(err, &oc) {
		if oc.Reason == ssh.Prohibited {
			return fmt.Errorf("jump host %s %w (AllowTcpForwarding is off in its sshd_config, or its account may not forward)", jump, ErrJumpNoForwarding)
		}
		return fmt.Errorf("jump host %s %w %s: %s: %w", jump, ErrJumpCannotReach, target, oc.Message, err)
	}
	return fmt.Errorf("jump host %s: %w", jump, err)
}

// Dial opens a new SSH connection to t (through t.Jump when set).
func Dial(ctx context.Context, t Target, hk HostKeys) (*ssh.Client, error) {
	if t.Proxy != nil && t.Jump != nil {
		return nil, errors.New("a server goes through a proxy or a jump host, not both")
	}
	auth, release, err := authMethods(t)
	if err != nil {
		return nil, err
	}
	cfg := &ssh.ClientConfig{
		User:            t.User,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback(t.ID, hk),
		Timeout:         15 * time.Second,
	}
	var conn net.Conn
	var jump *ssh.Client
	if t.Jump != nil {
		jump, err = Dial(ctx, *t.Jump, hk)
		if err != nil {
			release()
			return nil, fmt.Errorf("jump host %s: %w", t.Jump.Host, err)
		}
		conn, err = jump.DialContext(ctx, "tcp", t.addr())
		if err != nil {
			err = jumpDialError(t.Jump.Host, t.addr(), err)
		}
	} else if t.Proxy != nil {
		conn, err = netproxy.DialVia(ctx, *t.Proxy, t.ProxyPassword, "tcp", t.addr())
	} else {
		d := net.Dialer{Timeout: cfg.Timeout, KeepAlive: 30 * time.Second}
		conn, err = d.DialContext(ctx, "tcp", t.addr())
	}
	if err != nil {
		release()
		if jump != nil {
			jump.Close()
		}
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	// The handshake does not look at ctx: a cancel (the user asked to reconnect, Pool.Drop) closes the connection
	// under it, so that it ends at once and not when the deadline comes.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, t.addr(), cfg)
	release()
	if err != nil {
		stop()
		conn.Close()
		if jump != nil {
			jump.Close()
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, err // a deadline's own error says more (i/o timeout) than "context deadline exceeded"
	}
	if !stop() { // cancelled just as the handshake ended: the connection is closed already
		c.Close()
		if jump != nil {
			jump.Close()
		}
		return nil, ctx.Err()
	}
	conn.SetDeadline(time.Time{})
	client := ssh.NewClient(c, chans, reqs)
	go keepAlive(client, KeepAliveEvery, KeepAliveRetry, KeepAliveWait, KeepAliveMisses)
	if jump != nil {
		go func() { client.Wait(); jump.Close() }()
	}
	return client, nil
}

// ExecResult is the outcome of one command.
type ExecResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int // -1 if the command was killed by a signal or the connection dropped
	Duration time.Duration
}

// pidMarker is printed to stderr by the wrapper Exec puts around Linux commands, so a cancelled
// command can be killed: sshd starts the command's shell as a session leader, so its pid is the
// process group of everything the command starts.
const pidMarker = "__VPSM_PID__"

// Exec runs command with stdin on c and waits for it, honoring ctx cancellation.
// onOutput, when not nil, receives stdout chunks as they arrive (for live batch output).
// For POSIX targets (posix=true) a cancelled command's whole process group is killed on the server.
func Exec(ctx context.Context, c *ssh.Client, command string, stdin []byte, onOutput func([]byte), posix bool) (ExecResult, error) {
	start := time.Now()
	s, err := c.NewSession()
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	defer s.Close()
	var out bytes.Buffer
	errb := &pidSniffer{}
	if onOutput != nil {
		s.Stdout = io.MultiWriter(&out, writerFunc(onOutput))
	} else {
		s.Stdout = &out
	}
	s.Stderr = errb
	if stdin != nil {
		s.Stdin = bytes.NewReader(stdin)
	}
	run := command
	if posix {
		run = "printf '" + pidMarker + "%s\\n' $$ >&2; " + command
	}
	if err := s.Start(run); err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	done := make(chan error, 1)
	go func() { done <- s.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		if pid := errb.PID(); posix && pid > 0 {
			kill(c, pid)
		} else {
			s.Signal(ssh.SIGTERM) // OpenSSH 8.1+ may deliver it; older servers ignore it
		}
		s.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		return ExecResult{Stdout: out.Bytes(), Stderr: errb.Bytes(), ExitCode: -1, Duration: time.Since(start)}, ctx.Err()
	}
	res := ExecResult{Stdout: out.Bytes(), Stderr: errb.Bytes(), Duration: time.Since(start)}
	if !posix {
		res.Stderr = winText(cleanCLIXML(res.Stderr))
		res.Stdout = winText(res.Stdout)
	}
	var ee *ssh.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitStatus()
		err = nil
	default:
		res.ExitCode = -1
	}
	return res, err
}

// kill terminates a process group on the server from a fresh session: TERM, then KILL after a second.
func kill(c *ssh.Client, pid int) {
	s, err := c.NewSession()
	if err != nil {
		return
	}
	defer s.Close()
	p := strconv.Itoa(pid)
	s.Run("kill -TERM -- -" + p + " 2>/dev/null || kill -TERM " + p + " 2>/dev/null; sleep 1; kill -KILL -- -" + p + " 2>/dev/null; true")
}

// pidSniffer collects stderr, removing the wrapper's pid line. The line is not always the first thing on stderr: a
// remote shell's startup files (.bashrc, /etc/profile.d) may print before the command runs, so it is looked for in
// the first pidSniffMax bytes, anywhere in the text.
type pidSniffer struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	pid  int
	seen bool
}

const pidSniffMax = 64 << 10

func (p *pidSniffer) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(b)
	p.buf.Write(b)
	if p.seen {
		return n, nil
	}
	data := p.buf.Bytes()
	if i := bytes.Index(data, []byte(pidMarker)); i >= 0 {
		j := bytes.IndexByte(data[i:], '\n')
		if j < 0 {
			return n, nil // the line is not complete yet
		}
		p.seen = true
		p.pid, _ = strconv.Atoi(strings.TrimSpace(string(data[i+len(pidMarker) : i+j])))
		rest := append(append([]byte(nil), data[:i]...), data[i+j+1:]...)
		p.buf.Reset()
		p.buf.Write(rest)
		return n, nil
	}
	if len(data) > pidSniffMax {
		p.seen = true
	}
	return n, nil
}

// PID is the remote shell's pid once known.
func (p *pidSniffer) PID() int { p.mu.Lock(); defer p.mu.Unlock(); return p.pid }

// Bytes is stderr without the pid line (nor the start of it, while it is still arriving).
func (p *pidSniffer) Bytes() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	data := p.buf.Bytes()
	if !p.seen {
		if i := bytes.Index(data, []byte(pidMarker)); i >= 0 {
			data = data[:i]
		}
	}
	return append([]byte(nil), data...)
}

type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) { f(append([]byte(nil), p...)); return len(p), nil }

// Shell is an interactive PTY session. It satisfies io.ReadWriteCloser and has Resize, which is what
// terminal views (mygo plugins/terminal Options.Conn) expect.
type Shell struct {
	// OnClose runs once when the shell is closed (the pool uses it to release its hold on the connection).
	OnClose func()
	s       *ssh.Session
	client  *ssh.Client
	stdin   io.WriteCloser
	stdout  io.Reader
	once    sync.Once

	waited  chan struct{} // closed when the session ended; waitErr is then its result
	waitErr error
}

// OpenShell starts a login shell with a PTY of the given size.
func OpenShell(c *ssh.Client, cols, rows int, term string) (*Shell, error) {
	return OpenShellCmd(c, cols, rows, term, "")
}

// OpenShellCmd is OpenShell running cmd in the PTY instead of the login shell ("" is the login shell).
func OpenShellCmd(c *ssh.Client, cols, rows int, term, cmd string) (*Shell, error) {
	s, err := c.NewSession()
	if err != nil {
		return nil, err
	}
	if term == "" {
		term = "xterm-256color"
	}
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 38400, ssh.TTY_OP_OSPEED: 38400}
	if err := s.RequestPty(term, max(rows, 1), max(cols, 1), modes); err != nil {
		s.Close()
		return nil, err
	}
	in, err := s.StdinPipe()
	if err != nil {
		s.Close()
		return nil, err
	}
	out, err := s.StdoutPipe()
	if err != nil {
		s.Close()
		return nil, err
	}
	s.Stderr = nil // with a PTY, stderr arrives on stdout
	if cmd == "" {
		err = s.Shell()
	} else {
		err = s.Start(cmd)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	sh := &Shell{s: s, client: c, stdin: in, stdout: out, waited: make(chan struct{})}
	go func() { sh.waitErr = s.Wait(); close(sh.waited) }()
	return sh, nil
}

func (sh *Shell) Read(p []byte) (int, error)  { return sh.stdout.Read(p) }
func (sh *Shell) Write(p []byte) (int, error) { return sh.stdin.Write(p) }

// Resize tells the remote PTY its new size in cells.
func (sh *Shell) Resize(cols, rows int) error { return sh.s.WindowChange(max(rows, 1), max(cols, 1)) }

// Close ends the session.
func (sh *Shell) Close() error {
	var err error
	sh.once.Do(func() {
		sh.stdin.Close()
		err = sh.s.Close()
		if sh.OnClose != nil {
			sh.OnClose()
		}
	})
	return err
}

// Wait blocks until the remote shell exits. It may be called any number of times.
func (sh *Shell) Wait() error {
	<-sh.waited
	return sh.waitErr
}

// dropWait is how long Dropped waits for the session to report how it ended.
var dropWait = 3 * time.Second

// Dropped reports, once the shell's output has ended, whether that was the connection going away rather than the
// shell exiting: the session ended without an exit status (the transport closed under it), or did not end at all.
func (sh *Shell) Dropped() bool {
	select {
	case <-sh.waited:
	case <-time.After(dropWait):
		return true
	}
	var missing *ssh.ExitMissingError
	return errors.As(sh.waitErr, &missing) || errors.Is(sh.waitErr, io.EOF)
}

// Probe makes the keepalive of the shell's connection probe now (see Probe).
func (sh *Shell) Probe() { Probe(sh.client) }
