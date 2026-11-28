package netproxy

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// blockingSecrets is a keychain that does not answer until released: a locked keyring waiting for its unlock dialog.
type blockingSecrets struct {
	release chan struct{}
	calls   atomic.Int32
	value   string
}

func (b *blockingSecrets) Get(key string) ([]byte, error) {
	b.calls.Add(1)
	<-b.release
	if b.value == "" {
		return nil, errors.New("secret not found")
	}
	return []byte(b.value), nil
}
func (b *blockingSecrets) Set(string, []byte) error { return nil }
func (b *blockingSecrets) Delete(string) error      { return nil }

// HasPasswordNow is for the interface's thread (the proxy page, the server form's jump list): it never waits for the
// keychain. Until the password has been read (once, in the background) it says it does not know; then it answers, and
// the app is told to draw again.
func TestHasPasswordNowDoesNotWaitForTheKeychain(t *testing.T) {
	sec := &blockingSecrets{release: make(chan struct{}), value: "hunter2"}
	m := NewManager()
	m.sec = sec
	loaded := make(chan struct{}, 4)
	start := time.Now()
	for i := 0; i < 3; i++ { // drawn every frame
		has, known := m.HasPasswordNow("p1", func() { loaded <- struct{}{} })
		if has || known {
			t.Fatalf("answered before the keychain did: has %v known %v", has, known)
		}
	}
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("took %v: the interface would have stood still for as long as the keychain does", d)
	}
	time.Sleep(100 * time.Millisecond)
	if n := sec.calls.Load(); n != 1 {
		t.Fatalf("the keychain was asked %d times for one proxy, want once", n)
	}
	close(sec.release) // unlocked
	select {
	case <-loaded:
	case <-time.After(3 * time.Second):
		t.Fatal("the app was not told that the answer is in")
	}
	if has, known := m.HasPasswordNow("p1", nil); !has || !known {
		t.Fatalf("after the read: has %v known %v", has, known)
	}
	// a proxy without a password is known to have none, and the keychain is not asked again
	m2 := NewManager()
	sec2 := &blockingSecrets{release: make(chan struct{})}
	close(sec2.release)
	m2.sec = sec2
	done := make(chan struct{}, 1)
	m2.HasPasswordNow("p2", func() { done <- struct{}{} })
	<-done
	if has, known := m2.HasPasswordNow("p2", nil); has || !known {
		t.Fatalf("no password: has %v known %v", has, known)
	}
	m2.HasPasswordNow("p2", nil)
	if n := sec2.calls.Load(); n != 1 {
		t.Fatalf("asked %d times", n)
	}
	// without a keychain at all there is nothing to wait for
	if has, known := NewManager().HasPasswordNow("p3", nil); has || !known {
		t.Fatalf("no keychain: has %v known %v", has, known)
	}
}
