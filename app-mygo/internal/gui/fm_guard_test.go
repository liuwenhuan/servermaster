package gui

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A panic while a folder of this computer is read (in the goroutine that reads it) used to end the whole app: it now
// shows as the pane's error line.
func TestFmLocalListPanicIsAnErrorLine(t *testing.T) {
	a, tt, p, local := localRig(t, false)
	old := fmListLocal
	fmListLocal = func(string) (fmListing, error) { panic("boom") }
	t.Cleanup(func() { fmListLocal = old })
	p.open(local + "/x")
	fmPump(t, a, tt, "panic", func() bool { return !p.loading && p.err != "" })
	if !tt.HasText(p.err) {
		t.Errorf("error not shown: %q", tt.Texts())
	}
}

// A panic in the file window's own drawing is caught at the window and said under the panes; the app goes on.
func TestFmViewPanicDoesNotEndTheApp(t *testing.T) {
	a, _, _ := fmRig(t)
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	fw.panes[1] = nil // a view of a pane that is not there panics
	tt.Frame()
	if fw.note == "" {
		t.Error("no note after the panic")
	}
	fw.noteAt = time.Now()
}

func TestFmGuardKeepsErrors(t *testing.T) {
	want := errors.New("plain")
	if got := fmGuard("x", func() error { return want }); got != want {
		t.Errorf("got %v", got)
	}
	if fmGuard("x", func() error { panic("p") }) == nil {
		t.Error("panic not turned into an error")
	}
}
