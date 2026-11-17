package core

import (
	"errors"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// ErrKeychainTimeout is what a GuardedSecrets returns when the system keychain did not answer in time, or has
// already failed to answer once: a locked Secret Service waits for the user to unlock it behind a dialog that may
// never show up, and the call then never returns.
var ErrKeychainTimeout = errors.New("keychain timeout")

// KeychainTimeoutText is ErrKeychainTimeout in the user's language.
func KeychainTimeoutText() string {
	return i18n.Tr("系统钥匙串没有响应（可能处于锁定状态，正在等待解锁）")
}

// GuardedSecrets runs every call of Inner with a time limit. After the first timeout it stops asking (every later
// call fails at once), so a hung keychain costs one wait and not one per credential. The call that timed out keeps
// running in the background; if it finishes later its result is simply dropped.
type GuardedSecrets struct {
	Inner   Secrets
	Timeout time.Duration

	mu      sync.Mutex
	tripped bool
}

// GuardSecrets wraps s; a nil s stays nil. Wrapping a GuardedSecrets returns it unchanged.
func GuardSecrets(s Secrets, timeout time.Duration) Secrets {
	if s == nil {
		return nil
	}
	if g, ok := s.(*GuardedSecrets); ok {
		return g
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &GuardedSecrets{Inner: s, Timeout: timeout}
}

// Tripped says whether the keychain has already timed out.
func (g *GuardedSecrets) Tripped() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tripped
}

type secretRes struct {
	v   []byte
	err error
}

func (g *GuardedSecrets) run(f func() secretRes) secretRes {
	if g.Tripped() {
		return secretRes{err: ErrKeychainTimeout}
	}
	ch := make(chan secretRes, 1)
	go func() { ch <- f() }()
	t := time.NewTimer(g.Timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r
	case <-t.C:
		g.mu.Lock()
		g.tripped = true
		g.mu.Unlock()
		return secretRes{err: ErrKeychainTimeout}
	}
}

func (g *GuardedSecrets) Get(k string) ([]byte, error) {
	r := g.run(func() secretRes { v, err := g.Inner.Get(k); return secretRes{v, err} })
	return r.v, r.err
}

func (g *GuardedSecrets) Set(k string, v []byte) error {
	return g.run(func() secretRes { return secretRes{err: g.Inner.Set(k, v)} }).err
}

func (g *GuardedSecrets) Delete(k string) error {
	return g.run(func() secretRes { return secretRes{err: g.Inner.Delete(k)} }).err
}
