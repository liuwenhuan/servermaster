package sshx

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// After failed dials the pool refuses to dial again for a while; Retry lifts that at once.
func TestRetryLiftsTheBackoff(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // nothing listens: every dial fails at once
	pool := NewPool(&memKeys{fps: map[string]string{}, trust: true})
	defer pool.Close()
	tg := Target{ID: "gone", Host: "127.0.0.1", Port: port, User: "x", Auth: AuthPassword, Password: "x"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := pool.Client(ctx, tg); err == nil {
		t.Fatal("dialed a closed port")
	}
	var bo *ErrBackoff
	if _, err := pool.Client(ctx, tg); !errors.As(err, &bo) {
		t.Fatalf("second try at once: %v, want the backoff", err)
	}
	pool.Retry("gone")
	if _, err := pool.Client(ctx, tg); errors.As(err, &bo) || err == nil {
		t.Fatalf("after Retry: %v, want a fresh dial error", err)
	}
}
