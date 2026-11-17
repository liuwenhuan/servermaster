package core

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type hangSecrets struct{ calls atomic.Int32 }

func (h *hangSecrets) Get(string) ([]byte, error) { h.calls.Add(1); select {} }
func (h *hangSecrets) Set(string, []byte) error   { h.calls.Add(1); select {} }
func (h *hangSecrets) Delete(string) error        { h.calls.Add(1); select {} }

func TestGuardedSecretsTimesOutOnce(t *testing.T) {
	h := &hangSecrets{}
	g := GuardSecrets(h, 50*time.Millisecond)
	t0 := time.Now()
	for i := 0; i < 20; i++ {
		if err := g.Set("k", []byte("v")); !errors.Is(err, ErrKeychainTimeout) {
			t.Fatalf("Set %d: %v", i, err)
		}
	}
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("20 calls took %v, want one timeout only", d)
	}
	if n := h.calls.Load(); n != 1 {
		t.Fatalf("keychain asked %d times", n)
	}
}
