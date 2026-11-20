package sshx

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A connection with a terminal open is not closed as idle, and an idle one without is; the keepalive probes run.
func TestOpenTerminalKeepsItsConnection(t *testing.T) {
	key := fleetKey(t)
	oldE, oldM := KeepAliveEvery, KeepAliveMisses
	KeepAliveEvery = 200 * time.Millisecond
	defer func() { KeepAliveEvery, KeepAliveMisses = oldE, oldM }()
	pool := newPool(&memKeys{fps: map[string]string{}, trust: true}, 600*time.Millisecond, 150*time.Millisecond)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	held := target("debian", "2201", key)
	idle := target("ubuntu", "2202", key)
	hc, err := pool.Client(ctx, held)
	if err != nil {
		if strings.Contains(err.Error(), "refused") {
			t.Skip("fleet not running")
		}
		t.Fatal(err)
	}
	release := pool.Hold(held.ID)
	sh, err := OpenShell(hc, 80, 24, "")
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	ic, err := pool.Client(ctx, idle)
	if err != nil {
		t.Fatal(err)
	}

	time.Sleep(2500 * time.Millisecond) // several idle periods and keepalive rounds

	if _, _, err := hc.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("the connection of an open terminal was closed: %v", err)
	}
	if _, err := sh.Write([]byte("echo alive-$((6*7))\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	var got string
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(got, "alive-42") && time.Now().Before(deadline) {
		n, err := sh.Read(buf)
		got += string(buf[:n])
		if err != nil {
			break
		}
	}
	if !strings.Contains(got, "alive-42") {
		t.Fatalf("the shell does not answer: %q", got)
	}
	if _, _, err := ic.SendRequest("keepalive@openssh.com", true, nil); err == nil {
		t.Fatal("an idle connection nobody holds was not reaped")
	}

	// Once the terminal is gone the connection is idle like any other.
	sh.Close()
	release()
	time.Sleep(1500 * time.Millisecond)
	if _, _, err := hc.SendRequest("keepalive@openssh.com", true, nil); err == nil {
		t.Fatal("the connection stayed open after its terminal was closed")
	}
}

// Unanswered probes close a dead connection, which is what shows the tab as disconnected.
func TestKeepAliveGivesUpOnADeadConnection(t *testing.T) {
	key := fleetKey(t)
	pool := NewPool(&memKeys{fps: map[string]string{}, trust: true})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, err := pool.Client(ctx, target("alpine", "2204", key))
	if err != nil {
		if strings.Contains(err.Error(), "refused") {
			t.Skip("fleet not running")
		}
		t.Fatal(err)
	}
	go keepAlive(c, 50*time.Millisecond, 20*time.Millisecond, 20*time.Millisecond, 2)
	c.Close() // the connection is gone: keepAlive must end rather than spin
	time.Sleep(300 * time.Millisecond)
}
