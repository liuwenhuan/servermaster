package gui

// Closing the terminal window while an assistant turn is still running: the turn's goroutine reads tw.win / tw.docked
// (update, ensureAI's upd) while the UI thread writes them. Run with -race.

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func TestFraceCloseWindowWithTurnRunning(t *testing.T) {
	e := qemSetup(t, 1400, "tokyo-web-01")
	win := &mygo.Window{}
	p := e.open(t)
	// a real turn (the hanging model), not a counter in place of the cancel
	typeAndSend(t, e.tt, "你好")
	pumpUntil(t, e.a, e.tt, "turn started", func() bool { return e.m.started.Load() == 1 })
	if !p.busy {
		t.Fatal("the panel should be busy")
	}
	// the terminals leave the main window for a window of their own, which is then closed
	e.tw.setDocked(false)
	e.tw.setWin(win)
	// Other goroutines of the terminal (connect, OnTitle, OnExit) call update while the window is closed.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					e.tw.snapshot()
					time.Sleep(50 * time.Microsecond)
				}
			}
		}()
	}
	e.tw.windowClosed(win) // cancels the turn, whose goroutine then reports through upd
	pumpUntil(t, e.a, e.tt, "turn cancelled", func() bool { return e.m.cancelled.Load() == 1 })
	close(stop)
	wg.Wait()
	settle(e.tt)
	if w, _ := e.tw.snapshot(); w != nil {
		t.Errorf("window still set after close: %v", w)
	}
}
