package core

import (
	"errors"
	"testing"
)

func TestFallbackSecretsReadsOldServiceAndCopiesForward(t *testing.T) {
	primary, old1, old2 := &MemSecrets{}, &MemSecrets{}, &MemSecrets{}
	old2.Set("pw:a", []byte("secret-a"))
	old1.Set("pw:b", []byte("secret-b-old1"))
	old2.Set("pw:b", []byte("secret-b-old2"))
	f := FallbackSecrets{Primary: primary, Legacy: []Secrets{old1, old2}}

	got, err := f.Get("pw:a")
	if err != nil || string(got) != "secret-a" {
		t.Fatalf("fallback read: %q %v", got, err)
	}
	// Written to the new service, the old entry stays.
	if v, err := primary.Get("pw:a"); err != nil || string(v) != "secret-a" {
		t.Errorf("not copied to the new service: %q %v", v, err)
	}
	if v, err := old2.Get("pw:a"); err != nil || string(v) != "secret-a" {
		t.Errorf("old entry must stay: %q %v", v, err)
	}
	// The first legacy service that has the key wins.
	if got, _ := f.Get("pw:b"); string(got) != "secret-b-old1" {
		t.Errorf("order: %q", got)
	}
	// The new value shadows the old one from now on.
	f.Set("pw:a", []byte("changed"))
	if got, _ := f.Get("pw:a"); string(got) != "changed" {
		t.Errorf("new service must win: %q", got)
	}
	// Missing everywhere.
	if _, err := f.Get("nope"); !errors.Is(err, ErrNoSecret) {
		t.Errorf("missing: %v", err)
	}
}

func TestFallbackSecretsDeleteRemovesEverywhere(t *testing.T) {
	primary, old := &MemSecrets{}, &MemSecrets{}
	old.Set("k", []byte("v"))
	f := FallbackSecrets{Primary: primary, Legacy: []Secrets{old}}
	if _, err := f.Get("k"); err != nil {
		t.Fatal(err)
	}
	if err := f.Delete("k"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get("k"); !errors.Is(err, ErrNoSecret) {
		t.Errorf("a deleted credential came back: %v", err)
	}
}

// Errors other than "not found" of the new service are not hidden by the old one.
type failingSecrets struct{ MemSecrets }

func (*failingSecrets) Get(string) ([]byte, error) { return nil, errors.New("keyring locked") }

func TestFallbackSecretsKeepsRealErrors(t *testing.T) {
	old := &MemSecrets{}
	old.Set("k", []byte("v"))
	f := FallbackSecrets{Primary: &failingSecrets{}, Legacy: []Secrets{old}}
	if _, err := f.Get("k"); err == nil || errors.Is(err, ErrNoSecret) {
		t.Errorf("got %v", err)
	}
}
