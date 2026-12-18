package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// Opening the file window of one host after another keeps the first; closing the second brings the first back.
func TestSlotFilesComeBackInReverse(t *testing.T) {
	a, _, _ := fmRig(t)
	tt := ui.NewTester(a.View, 1400, 760)
	settle(tt)
	a.openFiles("tokyo-web-01")
	a.openFiles("fra-db-01")
	settle(tt)
	if a.fm.dock != "fra-db-01" || a.fm.wins["tokyo-web-01"] == nil || a.picked != "fra-db-01" {
		t.Fatalf("dock %q picked %q wins %v", a.fm.dock, a.picked, a.fm.wins)
	}
	a.fmCloseDock()
	if a.fm.dock != "tokyo-web-01" || a.fm.wins["fra-db-01"] != nil || a.picked != "tokyo-web-01" {
		t.Errorf("the first did not come back: dock %q picked %q", a.fm.dock, a.picked)
	}
	a.fmCloseDock()
	if a.fm.dock != "" || len(a.fm.wins) != 0 {
		t.Errorf("not all closed: %q %v", a.fm.dock, a.fm.wins)
	}
}

// A file window, an assistant, another file window: closing them goes back one at a time, newest first, whatever kind.
func TestSlotMixedKindsGoBackInOrder(t *testing.T) {
	a, _, _ := fmRig(t)
	tt := ui.NewTester(a.View, 1400, 760)
	settle(tt)
	a.openFiles("tokyo-web-01")
	a.askServer("fra-db-01")
	settle(tt)
	if a.ai == nil || a.fm.dock != "" || a.fm.wins["tokyo-web-01"] == nil {
		t.Fatalf("assistant did not take the place: ai %v dock %q", a.ai != nil, a.fm.dock)
	}
	a.openFiles("fra-db-01")
	settle(tt)
	if a.fm.dock != "fra-db-01" || a.ai != nil {
		t.Fatalf("second file window: dock %q ai %v", a.fm.dock, a.ai != nil)
	}
	a.fmCloseDock() // back to the assistant of fra-db-01 (parked: it has a session or not; a fresh panel is let go)
	if a.ai != nil {
		if a.ai.scope.Kind != assistant.ScopeServer {
			t.Errorf("wrong assistant %+v", a.ai.scope)
		}
		a.closeAIShown()
	}
	if a.fm.dock != "tokyo-web-01" {
		t.Errorf("the first file window did not come back: dock %q", a.fm.dock)
	}
}

// Terminals of two hosts with a file window between them: closing the one on show goes back through them in reverse.
func TestSlotTerminalsAndFilesGoBackInOrder(t *testing.T) {
	a, _, _ := fmRig(t)
	tt := ui.NewTester(a.View, 1400, 760)
	settle(tt)
	tw := &TermWindow{app: a, docked: true}
	a.terms = tw
	tw.tabs = []*termTab{{id: 1, serverID: "tokyo-web-01", title: "tokyo"}, {id: 2, serverID: "fra-db-01", title: "fra"}}
	tw.nextID = 2
	tw.active = 0
	a.terminalsTakeDock(true) // terminal of tokyo on show
	a.openFiles("fra-db-01")  // file window over it
	tw.active = 1
	a.terminalsTakeDock(true) // terminal of fra over the file window
	settle(tt)
	if a.fm.dock != "" || tw.hidden || tw.active != 1 {
		t.Fatalf("setup: dock %q hidden %v active %d", a.fm.dock, tw.hidden, tw.active)
	}
	tw.closeTab(1) // closing fra's terminal: the file window of fra comes back
	if a.fm.dock != "fra-db-01" || !tw.hidden || len(tw.tabs) != 1 {
		t.Fatalf("after closing the terminal: dock %q hidden %v tabs %d", a.fm.dock, tw.hidden, len(tw.tabs))
	}
	a.fmCloseDock() // closing the file window: tokyo's terminal comes back
	if a.fm.dock != "" || tw.hidden || tw.active != 0 {
		t.Errorf("after closing the file window: dock %q hidden %v active %d", a.fm.dock, tw.hidden, tw.active)
	}
}

// What takes the place of the docked file window keeps the width of that place: an assistant, and the terminals.
func TestSlotKeepsTheWidthOfTheFileWindow(t *testing.T) {
	a, _, _ := fmRig(t)
	const winW = 1500
	tt := ui.NewTester(a.View, winW, 760)
	settle(tt)
	a.openFiles("tokyo-web-01")
	settle(tt)
	want := a.fmDockWidth(winW)
	a.askServer("fra-db-01")
	settle(tt)
	if got := a.sheetWidth(); got < want-1 || got > want+1 {
		t.Errorf("assistant %v wide, the file window was %v", got, want)
	}
	// back to a file window, then the terminals
	a.openFiles("tokyo-web-01")
	settle(tt)
	tw := &TermWindow{app: a, docked: true}
	a.terms = tw
	tw.tabs = []*termTab{{id: 1, serverID: "tokyo-web-01", title: "tokyo"}}
	tw.nextID, tw.active = 1, 0
	a.terminalsTakeDock(true)
	settle(tt)
	if got := tw.dockWidth(winW) + dockSplitW; got < want-1 || got > want+1 {
		t.Errorf("terminals %v wide, the file window was %v", got, want)
	}
}

// A terminal opened while the file window is docked shows docked in its place (no window of its own), and closing it
// brings the file window back.
func TestSlotTerminalOpensDockedOverTheFileWindow(t *testing.T) {
	a, _, _ := fmRig(t)
	tt := ui.NewTester(a.View, 1500, 760)
	settle(tt)
	a.openFiles("tokyo-web-01")
	settle(tt)
	want := a.fmDockWidth(1500)
	a.openTerminal("fra-db-01")
	settle(tt)
	tw := a.terms
	if tw == nil || !tw.docked || tw.win != nil || len(tw.tabs) != 1 {
		t.Fatalf("not docked: %+v", tw)
	}
	if a.fm.dock != "" || a.fm.wins["tokyo-web-01"] == nil {
		t.Errorf("the file window: dock %q wins %v", a.fm.dock, a.fm.wins)
	}
	if got := tw.dockWidth(1500) + dockSplitW; got < want-1 || got > want+1 {
		t.Errorf("terminal %v wide, the file window was %v", got, want)
	}
	tw.closeTab(0)
	if a.fm.dock != "tokyo-web-01" {
		t.Errorf("the file window did not come back: %q", a.fm.dock)
	}
}

// A terminal opened while an assistant is docked shows docked in its place, with the assistant's width.
func TestSlotTerminalOpensDockedOverTheAssistant(t *testing.T) {
	a, _, _ := fmRig(t)
	tt := ui.NewTester(a.View, 1500, 760)
	settle(tt)
	a.askServer("tokyo-web-01")
	settle(tt)
	want := a.sheetWidth()
	a.openTerminal("fra-db-01")
	settle(tt)
	tw := a.terms
	if tw == nil || !tw.docked || tw.win != nil || len(tw.tabs) != 1 {
		t.Fatalf("not docked: %+v", tw)
	}
	if got := tw.dockWidth(1500) + dockSplitW; got < want-1 || got > want+1 {
		t.Errorf("terminal %v wide, the assistant was %v", got, want)
	}
}
