package termexec

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A dropped connection ends the running command as Closed and refuses new ones until it is back; then they run.
func TestDropMidRunThenReconnect(t *testing.T) {
	m, p := newMgr(t)
	r, err := m.Start(Request{Command: "long"})
	if err != nil {
		t.Fatal(err)
	}
	n := nonceOf(t, p.lastWrite())
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\ngot this far\r\n\x1b[?1049h"))
	m.SetConnected(false)
	s := r.Wait(context.Background(), time.Second)
	if s.Status != Closed || s.Output == "" {
		t.Fatalf("after the drop: %+v", s)
	}
	var be *BusyError
	if _, err := m.Start(Request{Command: "ls"}); !errors.As(err, &be) || be.Reason != BusyClosed {
		t.Fatalf("a command was taken while disconnected: %v", err)
	}
	m.SetConnected(true)
	if st := m.State(); st.Fullscreen {
		t.Fatal("the old shell's full screen program is still counted after reconnecting")
	}
	r2, err := m.Start(Request{Command: "ls"})
	if err != nil {
		t.Fatalf("not taken after reconnecting: %v", err)
	}
	reply(m, p.lastWrite(), "a b", "0")
	if s := r2.Wait(context.Background(), time.Second); s.Status != Done {
		t.Fatalf("%+v", s)
	}
}

// A terminal inside a kept tmux session takes no commands, with a reason that says so.
func TestKeptTerminalTakesNoCommand(t *testing.T) {
	p := &fakePane{screen: "user@host:~$ "}
	m := NewManager(p, Options{Timing: fastTiming, Kept: true})
	var be *BusyError
	if _, err := m.Start(Request{Command: "ls"}); !errors.As(err, &be) || be.Reason != BusyFullscreen {
		t.Fatalf("got %v", err)
	}
	if len(p.writes) != 0 {
		t.Fatal("something was typed into the kept terminal")
	}
}
