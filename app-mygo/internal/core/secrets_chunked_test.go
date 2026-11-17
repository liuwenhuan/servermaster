package core

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

// limitSecrets behaves like the Windows Credential Manager: an entry over Limit bytes is refused.
type limitSecrets struct {
	Limit int
	m     map[string][]byte
}

func newLimit(n int) *limitSecrets { return &limitSecrets{Limit: n, m: map[string][]byte{}} }

func (l *limitSecrets) Get(k string) ([]byte, error) {
	v, ok := l.m[k]
	if !ok {
		return nil, ErrNoSecret
	}
	return append([]byte(nil), v...), nil
}
func (l *limitSecrets) Set(k string, v []byte) error {
	if len(v) > l.Limit {
		return fmt.Errorf("credential manager: write: The parameter is incorrect (%d bytes)", len(v))
	}
	l.m[k] = append([]byte(nil), v...)
	return nil
}
func (l *limitSecrets) Delete(k string) error { delete(l.m, k); return nil }

func TestChunkedSecretsLargeKeyRoundTrip(t *testing.T) {
	in := newLimit(2560)
	c := ChunkedSecrets{Inner: in, Max: 2048}
	key := bytes.Repeat([]byte("-----BEGIN RSA PRIVATE KEY-----\nabcdef\n"), 200) // ~8 KB
	if err := (ChunkedSecrets{Inner: in}).Set("k", key); err == nil {
		t.Fatal("the fake keychain should refuse a large value without chunking")
	}
	if err := c.Set("k", key); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get("k")
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("round trip: %v, equal=%v", err, bytes.Equal(got, key))
	}
	// shrink to a small value: the parts go away
	if err := c.Set("k", []byte("small")); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Get("k"); string(got) != "small" {
		t.Fatalf("got %q", got)
	}
	if len(in.m) != 1 {
		t.Fatalf("parts left behind: %d entries", len(in.m))
	}
	// grow, then delete: nothing is left
	_ = c.Set("k", key)
	if err := c.Delete("k"); err != nil {
		t.Fatal(err)
	}
	if len(in.m) != 0 {
		t.Fatalf("entries left after Delete: %d", len(in.m))
	}
	if _, err := c.Get("k"); !errors.Is(err, ErrNoSecret) {
		t.Fatalf("Get after Delete: %v", err)
	}
}

func TestChunkedSecretsSmallValuesAreUntouched(t *testing.T) {
	in := newLimit(2560)
	c := ChunkedSecrets{Inner: in, Max: 2048}
	if err := c.Set("p", []byte("pässwörd-密码")); err != nil {
		t.Fatal(err)
	}
	if string(in.m["p"]) != "pässwörd-密码" || len(in.m) != 1 {
		t.Fatalf("small values must be stored as they are: %v", in.m)
	}
	// a part lost behind our back is reported, not returned as a truncated key
	_ = c.Set("big", bytes.Repeat([]byte("x"), 5000))
	delete(in.m, chunkKey("big", 2))
	if _, err := c.Get("big"); err == nil {
		t.Fatal("a missing part must be an error")
	}
}

func TestChunkedSecretsFailedWriteLeavesNothing(t *testing.T) {
	in := newLimit(100) // even a part (Max) is too big -> the first part fails
	c := ChunkedSecrets{Inner: in, Max: 200}
	if err := c.Set("k", bytes.Repeat([]byte("x"), 500)); err == nil {
		t.Fatal("want an error")
	}
	if len(in.m) != 0 {
		t.Fatalf("leftovers: %d", len(in.m))
	}
}
