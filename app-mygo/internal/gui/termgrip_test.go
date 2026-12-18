package gui

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const termGripLabel = "拖动调整助手宽度，双击恢复"

// dockedTermWithAI is a maximized app with a terminal docked in the main window (on the right, as wide as the window
// leaves it) and the assistant open beside it.
func dockedTermWithAI(t *testing.T, w, h int) (*App, *ui.Tester) {
	t.Helper()
	a := fixture(t)
	a.maximized = func() bool { return true }
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { t.Error("a window was opened"); return nil }
	t.Cleanup(func() { newWindow = old })
	tt := ui.NewTester(a.View, w, h)
	settle(tt)
	a.openTerminal("tokyo-web-01")
	settle(tt)
	a.terms.toggleAI()
	settle(tt)
	if !a.terms.aiOpen || !a.terms.docked {
		t.Fatalf("assistant open %v, docked %v", a.terms.aiOpen, a.terms.docked)
	}
	return a, tt
}

// divider is the x of the assistant's left edge (the terminal pane is flush with the window's right edge).
func divider(a *App, winW float32) float32 { return winW - a.termPanelWidth(a.sizes().termW) }

// drag presses on the divider, moves the pointer dx sideways in two steps and lets go.
func dragDivider(a *App, tt *ui.Tester, winW, dx float32) {
	x := divider(a, winW) + 3
	tt.Press(x, 400)
	tt.Frame()
	tt.Move(x+dx/2, 400)
	tt.Frame()
	tt.Move(x+dx, 400)
	tt.Frame()
	tt.Release(x+dx, 400)
	settle(tt)
}

// Beside a terminal the assistant has a divider that can be dragged: left makes the assistant wider, right narrower;
// it never leaves the terminal less than 320 or the assistant less than 280; the width is saved, double-click
// restores the default, and a window made smaller keeps the terminal's room.
func TestTerminalAssistantDividerDrags(t *testing.T) {
	const winW = 2000
	a, tt := dockedTermWithAI(t, winW, 800)
	if _, ok := tt.Find(termGripLabel); !ok {
		t.Fatalf("no divider beside the assistant: %q", tt.Texts())
	}
	total := a.sizes().termW
	def := a.termPanelWidth(total)
	if def != layout.TerminalPanelWidth {
		t.Fatalf("default width %v", def)
	}

	dragDivider(a, tt, winW, -100) // left: wider
	if got := a.termPanelWidth(total); got != def+100 {
		t.Fatalf("dragged 100 left: %v, want %v", got, def+100)
	}
	if saved := float32(a.settingFloat(keyWTermAI, 0)); saved != def+100 {
		t.Fatalf("saved %v, want %v", saved, def+100)
	}
	dragDivider(a, tt, winW, 60) // right: narrower
	if got := a.termPanelWidth(total); got != def+40 {
		t.Fatalf("dragged 60 right: %v, want %v", got, def+40)
	}
	dragDivider(a, tt, winW, 900) // far right: not under the minimum
	if got := a.termPanelWidth(total); got != minTermAIW {
		t.Fatalf("dragged far right: %v, want %v", got, float32(minTermAIW))
	}
	dragDivider(a, tt, winW, -3000) // far left: the terminal keeps 320
	if got := a.termPanelWidth(total); got != total-320 {
		t.Fatalf("dragged far left: %v, want %v", got, total-320)
	}
	if bw, _ := tt.Find("拖动调整终端宽度"); bw.X >= divider(a, winW) {
		t.Fatalf("the terminal divider (x=%v) is not left of the assistant's (x=%v)", bw.X, divider(a, winW))
	}

	// double-click: the default again
	x := divider(a, winW) + 3
	tt.ClickAt(x, 400)
	tt.ClickAt(x, 400)
	settle(tt)
	if got := a.termPanelWidth(total); got != def {
		t.Fatalf("after a double-click: %v, want %v", got, def)
	}
	if saved := a.settingFloat(keyWTermAI, 0); saved != 0 {
		t.Fatalf("the reset is not saved: %v", saved)
	}
}

// The dragged width is what the next start uses.
func TestTerminalAssistantWidthIsRemembered(t *testing.T) {
	const winW = 2000
	a, tt := dockedTermWithAI(t, winW, 800)
	dragDivider(a, tt, winW, -80)
	want := a.termPanelWidth(a.sizes().termW)

	b := New(a.Core)
	b.loadPrefs()
	if got := b.termPanelWidth(a.sizes().termW); got != want {
		t.Fatalf("a new app uses %v, want %v", got, want)
	}
}

// With a window too narrow to share, the assistant covers the terminal: no divider (and no edge line) then.
func TestTerminalAssistantCoveringHasNoDivider(t *testing.T) {
	a, tt := dockedTermWithAI(t, 1000, 700) // the pane is narrower than 560
	if w := a.sizes().termW; w >= 560 {
		t.Skipf("the terminal pane is %v wide, not narrow", w)
	}
	if _, ok := tt.Find(termGripLabel); ok {
		t.Fatal("a divider on an assistant that covers the whole terminal")
	}
}
