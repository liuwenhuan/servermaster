package sshx

// A connection of its own to one server that forwards an SSH agent, for the direct copy between two servers
// (spec/design/file-manager.md, "服务器直连"): the source server runs scp/rsync to the destination and authenticates
// with the destination's key through the forwarded agent. The agent is not the system's: it is a keyring in this
// process holding that one key only, read-only, good for a few signatures, and closed with the connection.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// ErrAgentClosed is what the forwarded agent answers after the copy (or once its signatures are used up).
var ErrAgentClosed = errors.New("the forwarded agent is closed")

var errAgentReadOnly = errors.New("the forwarded agent does not take changes")

// LimitedAgent is an in-process SSH agent with a fixed set of keys: it lists them and signs with them at most
// MaxSigns times in all, refuses every change (add, remove, lock), and answers nothing once closed.
type LimitedAgent struct {
	mu       sync.Mutex
	ring     agent.Agent
	maxSigns int
	signs    int
	closed   bool
}

// NewLimitedAgent makes an agent holding the given raw private keys (ed25519.PrivateKey, *rsa.PrivateKey …).
func NewLimitedAgent(maxSigns int, keys ...any) (*LimitedAgent, error) {
	ring := agent.NewKeyring()
	for _, k := range keys {
		if err := ring.Add(agent.AddedKey{PrivateKey: k, Comment: "servermaster-direct-copy"}); err != nil {
			return nil, err
		}
	}
	return &LimitedAgent{ring: ring, maxSigns: maxSigns}, nil
}

func (a *LimitedAgent) List() ([]*agent.Key, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil, nil
	}
	return a.ring.List()
}

func (a *LimitedAgent) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	return a.SignWithFlags(key, data, 0)
}

// SignWithFlags lets the agent sign with rsa-sha2-256/512 (OpenSSH asks for them).
func (a *LimitedAgent) SignWithFlags(key ssh.PublicKey, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.signs >= a.maxSigns {
		return nil, ErrAgentClosed
	}
	a.signs++
	if ext, ok := a.ring.(agent.ExtendedAgent); ok {
		return ext.SignWithFlags(key, data, flags)
	}
	return a.ring.Sign(key, data)
}

func (a *LimitedAgent) Extension(string, []byte) ([]byte, error) {
	return nil, agent.ErrExtensionUnsupported
}

func (a *LimitedAgent) Add(agent.AddedKey) error       { return errAgentReadOnly }
func (a *LimitedAgent) Remove(ssh.PublicKey) error     { return errAgentReadOnly }
func (a *LimitedAgent) RemoveAll() error               { return errAgentReadOnly }
func (a *LimitedAgent) Lock([]byte) error              { return errAgentReadOnly }
func (a *LimitedAgent) Unlock([]byte) error            { return errAgentReadOnly }
func (a *LimitedAgent) Signers() ([]ssh.Signer, error) { return nil, errAgentReadOnly }

// Close forgets the keys: the agent lists nothing and signs nothing from now on.
func (a *LimitedAgent) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		a.closed = true
		a.ring.RemoveAll()
	}
}

// Signs is how many signatures the agent has made.
func (a *LimitedAgent) Signs() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.signs
}

// Closed says whether Close was called.
func (a *LimitedAgent) Closed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed
}

// RawKey is the private key of a target that logs in with a key (for an agent), and its public key.
func RawKey(t Target) (any, ssh.PublicKey, error) {
	if t.Auth != AuthKey || len(t.Key) == 0 {
		return nil, nil, errors.New("the server does not log in with a private key of this app")
	}
	var raw any
	var err error
	if t.KeyPass != "" {
		raw, err = ssh.ParseRawPrivateKeyWithPassphrase(t.Key, []byte(t.KeyPass))
	} else {
		raw, err = ssh.ParseRawPrivateKey(t.Key)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("private key: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("private key: %w", err)
	}
	return raw, signer.PublicKey(), nil
}

// ForwardConn is a connection of its own (not the pool's) whose exec sessions forward an agent. Closing it ends the
// forwarding: the server can no longer open agent channels.
type ForwardConn struct {
	c     *ssh.Client
	posix bool
}

// DialForward connects to t and serves ag to the agent channels the server opens on this connection.
func DialForward(ctx context.Context, t Target, hk HostKeys, ag agent.Agent) (*ForwardConn, error) {
	c, err := Dial(ctx, t, hk)
	if err != nil {
		return nil, err
	}
	if err := agent.ForwardToAgent(c, ag); err != nil {
		c.Close()
		return nil, err
	}
	return &ForwardConn{c: c, posix: !t.Windows}, nil
}

// ErrNoAgentForwarding means the server refused to forward the agent (sshd AllowAgentForwarding no).
var ErrNoAgentForwarding = errors.New("the server does not allow agent forwarding")

// ExecIO runs a command whose session asks for agent forwarding; cancelling ctx kills it as ExecIO does.
func (f *ForwardConn) ExecIO(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (ExecResult, error) {
	return execIO(ctx, f.c, command, stdin, stdout, f.posix, func(s *ssh.Session) error {
		if err := agent.RequestAgentForwarding(s); err != nil {
			return fmt.Errorf("%w: %v", ErrNoAgentForwarding, err)
		}
		return nil
	})
}

// Close closes the connection.
func (f *ForwardConn) Close() error { return f.c.Close() }
