package gui

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/termlink"
	terminal "github.com/vpsmaster/app-mygo/internal/termui"
)

// droppingConn is a shell whose connection drops as soon as it is read.
type droppingConn struct{ closed atomic.Bool }

func (d *droppingConn) Read([]byte) (int, error)    { return 0, io.EOF }
func (d *droppingConn) Write(p []byte) (int, error) { return len(p), nil }
func (d *droppingConn) Close() error                { d.closed.Store(true); return nil }
func (d *droppingConn) Resize(int, int) error       { return nil }
func (d *droppingConn) Dropped() bool               { return true }
func (d *droppingConn) Probe()                      {}

// A tab whose connection dropped says it is reconnecting, in the strip under the terminal and in the tab list, and
// once reconnecting gives up it offers to reconnect; the button starts again.
func TestDroppedTerminalShowsReconnecting(t *testing.T) {
	oldView := termView
	t.Cleanup(func() { termView = oldView })
	termView = func(c *ui.Context, _ *terminal.Terminal) ui.Element { return ui.Box(c) }

	a := fixture(t)
	var dials atomic.Int32
	link := termlink.New(&droppingConn{}, termlink.Options{
		Dial: func(context.Context, int, int) (termlink.Conn, error) {
			dials.Add(1)
			return nil, errors.New("dial tcp: network is unreachable")
		},
		Backoff: func(int) time.Duration { return 30 * time.Millisecond },
		GiveUp:  400 * time.Millisecond,
	})
	go func() { // what the terminal widget does
		buf := make([]byte, 256)
		for {
			if _, err := link.Read(buf); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { link.Close() })
	tab := &termTab{id: 1, serverID: "tokyo-web-01", title: "tokyo-web-01", term: &terminal.Terminal{}, link: link}
	tw := &TermWindow{app: a, nextID: 1, tabs: []*termTab{tab}}
	a.terms = tw

	deadline := time.Now().Add(3 * time.Second)
	for link.Status().State != termlink.Reconnecting && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	tt := ui.NewTester(tw.view, 640, 420)
	settle(tt)
	if _, ok := tt.Find("立即重试"); !ok {
		t.Fatal("no retry button while reconnecting")
	}
	if tab.linkStatus() != termlink.Reconnecting {
		t.Fatalf("state %v", tab.linkStatus())
	}
	shot(t, tt, "term-reconnecting")

	for link.Status().State != termlink.Stopped && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	settle(tt)
	if _, ok := tt.Find("重新连接"); !ok {
		t.Fatalf("no reconnect button after giving up (state %v)", link.Status().State)
	}
	shot(t, tt, "term-reconnect-stopped")
	n := dials.Load()
	if err := tt.Click("重新连接"); err != nil {
		t.Fatal(err)
	}
	for dials.Load() == n && time.Now().Before(deadline.Add(2*time.Second)) {
		time.Sleep(10 * time.Millisecond)
	}
	if dials.Load() == n {
		t.Fatal("the button did not dial again")
	}
}

// The drop notice leaves the alternate screen only when a full-screen program was on: at a plain prompt, leaving it
// restores a cursor position nothing saved, the top left corner, and the notice would be written over the screen's
// first line instead of under the shell's last one.
func TestDropNoticeKeepsTheCursorAtAPrompt(t *testing.T) {
	plain := string(dropNotice(false))
	if strings.Contains(plain, "\x1b[?1049l") || strings.Contains(plain, "\x1b8") || strings.Contains(plain, "\x1b[H") {
		t.Fatalf("the notice at a prompt moves the cursor: %q", plain)
	}
	if !strings.HasPrefix(strings.TrimLeft(plain, "\x1b[0123456789;?lh>m"), "\r\n") {
		t.Fatalf("the notice does not start on a new line: %q", plain)
	}
	if full := string(dropNotice(true)); !strings.HasPrefix(full, "\x1b[?1049l") {
		t.Fatalf("a full-screen program's alternate screen is not left: %q", full)
	}
}
