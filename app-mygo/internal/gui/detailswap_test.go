package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The detail of a host shares the place at the right of the overview with the docked terminals and the assistant:
// whichever opens takes the place of the one that was there, never a third column beside it.

func TestDetailReplacesDockedTerminal(t *testing.T) {
	a, tt := swapRig(t, true)
	x0, ok := dividerX(tt)
	if !ok {
		t.Fatal("no docked terminals to begin with")
	}
	tab := a.terms.tabs[0]
	a.openDetail("tokyo-web-01")
	settle(tt)
	if _, ok := dividerX(tt); ok {
		t.Fatal("the terminals are still shown beside the detail")
	}
	if a.detail != "tokyo-web-01" || !a.panelOpen() {
		t.Fatalf("the detail is not open: %q", a.detail)
	}
	if !a.terms.hidden || len(a.terms.tabs) != 1 || a.terms.tabs[0] != tab {
		t.Fatalf("the terminal session was not kept: hidden=%v tabs=%d", a.terms.hidden, len(a.terms.tabs))
	}
	if x := sheetX(a); x > x0+a.sheetWidth() {
		t.Errorf("the detail starts at %v, further right than the terminals did (%v)", x, x0)
	}
	if !tt.HasText("终端已收起，可从右下角「终端」恢复") {
		t.Errorf("no toast: %q", tt.Texts())
	}
	// another host: the detail changes, nothing else
	a.openDetail("fra-db-01")
	settle(tt)
	if a.detail != "fra-db-01" || !a.terms.hidden {
		t.Errorf("detail %q hidden=%v", a.detail, a.terms.hidden)
	}
}

func TestTerminalReplacesDetail(t *testing.T) {
	a, tt := swapRig(t, false)
	a.openDetail("tokyo-web-01")
	settle(tt)
	tw := &TermWindow{app: a, nextID: 1, docked: true}
	tab := &termTab{id: 1, serverID: "tokyo-web-01", title: "tokyo-web-01", err: "x"}
	tw.tabs = []*termTab{tab}
	a.terms = tw
	a.terminalsTakeDock(true) // what openTerminal does for a docked terminal
	settle(tt)
	if a.detail != "" || a.panelOpen() {
		t.Fatalf("the detail is still open beside the terminals: %q", a.detail)
	}
	if _, ok := dividerX(tt); !ok {
		t.Fatalf("the terminals are not shown: %q", tt.Texts())
	}
	if a.Core == nil || a.snaps == nil {
		t.Fatal("rig broken")
	}
}

func TestAssistantAndDetailReplaceEachOther(t *testing.T) {
	a, tt := swapRig(t, false)
	a.openDetail("tokyo-web-01")
	settle(tt)
	a.askServer("tokyo-web-01") // 问助手 on the detail
	settle(tt)
	if a.detail != "" || a.ai == nil || !a.aiDockedNow() {
		t.Fatalf("the assistant should take the detail's place: detail=%q ai=%v", a.detail, a.ai != nil)
	}
	a.openDetail("fra-db-01") // a host's detail while the assistant is open
	settle(tt)
	if a.ai != nil || a.detail != "fra-db-01" {
		t.Fatalf("the detail should take the assistant's place: detail=%q ai=%v", a.detail, a.ai != nil)
	}
}

// Detail, terminals and assistant in turn: at no point are two of them shown at once.
func TestDetailTerminalAssistantNeverShareTheRow(t *testing.T) {
	a, tt := swapRig(t, true)
	shown := func() (n int) {
		if _, ok := dividerX(tt); ok {
			n++
		}
		if a.panelOpen() {
			n++
		}
		return n
	}
	if shown() != 1 {
		t.Fatalf("start: %d shown", shown())
	}
	for i, step := range []func(){
		func() { a.openDetail("tokyo-web-01") },
		func() { a.askServer("tokyo-web-01") },
		func() { a.openDetail("hk-cn2-gia") },
		func() { a.terminalsTakeDock(true) },
		func() { a.askServer("hk-cn2-gia") },
	} {
		step()
		settle(tt)
		if n := shown(); n != 1 {
			t.Fatalf("step %d: %d of detail/terminals/assistant are shown at once", i, n)
		}
	}
	_ = ui.Rect{}
}
