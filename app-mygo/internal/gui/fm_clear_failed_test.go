package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The transfer queue's bar has "清除失败项" while something failed: it drops the failed transfers and keeps the others.
func TestFmQueueClearFailed(t *testing.T) {
	a, _, _ := fmRig(t)
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	if tt.HasText("清除失败项") {
		t.Fatal("the button shows with no transfers at all")
	}
	fw.queue.tasks = []*fmTask{
		{id: 1, name: "a", state: "failed", err: "x"}, {id: 2, name: "b", state: "done"}, {id: 3, name: "c", state: "failed", err: "y"},
	}
	settle(tt)
	if !tt.HasText("清除失败项") || !tt.HasText("清除已完成") {
		t.Fatalf("buttons missing: %q", tt.Texts())
	}
	shot(t, tt, "fm-queue-failed")
	if err := tt.Click("清除失败项"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if n := len(fw.queue.tasks); n != 1 || fw.queue.tasks[0].id != 2 {
		t.Fatalf("after clearing: %d tasks left, want only the finished one", n)
	}
	if tt.HasText("清除失败项") {
		t.Error("the button stays with nothing failed")
	}
}
