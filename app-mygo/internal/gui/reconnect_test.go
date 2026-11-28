package gui

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/core"
)

// The 重连 button of an offline card runs on the interface's thread. While a dial of that server hangs in its
// handshake (a network that swallows packets: the monitor is retrying it all the time), the click must come back at
// once, and the dial must end instead of running on to its timeout.
func TestReconnectButtonDoesNotStandStill(t *testing.T) {
	a := fixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() { // accepts and never speaks
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	ctx := context.Background()
	sv, _ := a.Core.Server("la-backup")
	sv.Port = ln.Addr().(*net.TCPAddr).Port
	if _, err := a.Core.SaveServer(ctx, sv, core.Credentials{Password: "x"}); err != nil {
		t.Fatal(err)
	}
	tg, err := a.Core.Resolve(ctx, "la-backup")
	if err != nil {
		t.Fatal(err)
	}
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dialed := make(chan error, 1)
	start := time.Now()
	go func() { _, err := a.Core.Pool.Client(dctx, tg); dialed <- err }()
	time.Sleep(400 * time.Millisecond) // in the handshake

	tt := ui.NewTester(a.View, 1200, 900)
	settle(tt)
	if !tt.HasText("重连") {
		t.Fatalf("no 重连 on the offline card: %q", tt.Texts())
	}
	t0 := time.Now()
	if err := tt.Click("重连"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("the click took %v: the window stood still for that long", d)
	}
	select {
	case err := <-dialed:
		if err == nil {
			t.Fatal("the dial of a reset server succeeded")
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("the dial went on for %v after the reset", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the dial is still running 5 s after the reset")
	}
}
