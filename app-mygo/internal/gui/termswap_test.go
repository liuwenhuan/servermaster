package gui

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// swapRig is a maximized 1400-wide app with scripted assistants; with term, one docked terminal tab on tokyo-web-01
// (its connection failed, so nothing dials out).
func swapRig(t *testing.T, term bool) (*App, *ui.Tester) {
	t.Helper()
	a, _, _ := aiApp(t)
	a.maximized = func() bool { return true }
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { t.Error("a window was opened"); return nil }
	t.Cleanup(func() { newWindow = old })
	if term {
		tw := &TermWindow{app: a, nextID: 1, docked: true}
		tw.tabs = []*termTab{{id: 1, serverID: "tokyo-web-01", title: "tokyo-web-01", err: "x"}}
		a.terms = tw
	}
	tt := ui.NewTesterWith(a.View, 1400, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	return a, tt
}

// dividerX is where the docked terminals start (their divider), or false when none are shown.
func dividerX(tt *ui.Tester) (float32, bool) {
	r, ok := tt.Find("拖动调整终端宽度")
	return r.X, ok
}

// sheetX is where the docked panel starts: the window less its width.
func sheetX(a *App) float32 { return 1400 - a.sheetWidth() }

func near(a, b float32) bool { return a-b < 1.5 && b-a < 1.5 }

// assertSwappedOut checks the terminals gave their place to the assistant: hidden, still there, and the assistant
// starting where they started.
func assertSwappedOut(t *testing.T, a *App, tt *ui.Tester, x0 float32, tab *termTab) {
	t.Helper()
	if _, ok := dividerX(tt); ok {
		t.Fatal("the terminals are still shown beside the assistant")
	}
	if a.ai == nil || !a.aiDockedNow() {
		t.Fatal("no docked assistant")
	}
	if !a.terms.hidden || len(a.terms.tabs) != 1 || a.terms.tabs[0] != tab {
		t.Fatalf("the terminal session was not kept: hidden=%v tabs=%d", a.terms.hidden, len(a.terms.tabs))
	}
	if x := sheetX(a); !near(x, x0) {
		t.Fatalf("the assistant starts at %v, the terminals started at %v", x, x0)
	}
	if !tt.HasText("终端已收起，可从右下角「终端」恢复") {
		t.Fatalf("no toast: %q", tt.Texts())
	}
}

// restoreFromMenu brings the terminals back from the status bar's list.
func restoreFromMenu(t *testing.T, tt *ui.Tester, item, shotName string) {
	t.Helper()
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	shot(t, tt, shotName)
	if err := tt.ChooseMenuItem(item); err != nil {
		t.Fatalf("%v: %q", err, tt.Menu())
	}
	settle(tt)
}

// A host's assistant opened while a terminal is docked takes the terminal's place instead of splitting the window; the
// terminal stays connected and comes back from the status bar, in the assistant's place.
func TestHostAssistantReplacesDockedTerminal(t *testing.T) {
	a, tt := swapRig(t, true)
	tab := a.terms.tabs[0]
	x0, ok := dividerX(tt)
	if !ok {
		t.Fatal("terminal not docked")
	}
	a.askServer("fra-db-01")
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	tt.Frame()
	assertSwappedOut(t, a, tt, x0, tab)
	shot(t, tt, "termswap-ai-in-term-place")
	host := a.ai

	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("已收起") {
		t.Fatalf("the list does not say the terminal is set aside: %q", tt.Menu())
	}
	shot(t, tt, "termswap-term-menu-hidden")
	if err := tt.ChooseMenuItem("tokyo-web-01"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	x1, ok := dividerX(tt)
	if !ok || a.terms.hidden || a.terms.tabs[0] != tab {
		t.Fatal("the terminal did not come back")
	}
	if a.ai != nil || a.aiParked[scopeKey(host.scope)] != host {
		t.Fatal("the assistant was not set aside for the terminal")
	}
	if !near(x1, x0) {
		t.Fatalf("the terminal came back at %v, it was at %v", x1, x0)
	}
	if !tt.HasText("助手已收起，可从右下角「AI助手」恢复") {
		t.Fatalf("no toast: %q", tt.Texts())
	}
}

// The all-servers assistant from the status bar does the same.
func TestAllServersAssistantReplacesDockedTerminal(t *testing.T) {
	a, tt := swapRig(t, true)
	tab := a.terms.tabs[0]
	x0, _ := dividerX(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	tt.Frame()
	if a.ai.scope.Kind != assistant.ScopeAll {
		t.Fatalf("scope %v", a.ai.scope.Kind)
	}
	assertSwappedOut(t, a, tt, x0, tab)
	// opening a terminal from a host card puts the terminals back, with a new tab, in the assistant's place
	a.openTerminal("fra-db-01")
	settle(tt)
	if x, ok := dividerX(tt); !ok || !near(x, x0) || len(a.terms.tabs) != 2 || a.ai != nil {
		t.Fatalf("terminals at %v (shown %v, was %v), tabs %d, assistant %v", x, ok, x0, len(a.terms.tabs), a.ai != nil)
	}
}

// The terminal's own assistant (its tab's 助手) keeps sharing the terminal pane: nothing is replaced.
func TestTerminalOwnAssistantUnchanged(t *testing.T) {
	a, tt := swapRig(t, true)
	x0, _ := dividerX(tt)
	a.terms.toggleAI()
	settle(tt)
	if x, ok := dividerX(tt); !ok || !near(x, x0) || a.terms.hidden || a.ai != nil {
		t.Fatalf("the terminal's own assistant changed the dock: shown=%v x=%v hidden=%v", ok, x, a.terms.hidden)
	}
	if a.terms.tabs[0].ai == nil || !a.terms.aiOpen {
		t.Fatal("no assistant in the terminal")
	}
}

// A terminal opened while an assistant is docked takes the assistant's place and width; the assistant is parked.
func TestTerminalReplacesDockedAssistant(t *testing.T) {
	a, tt := swapRig(t, false)
	a.askServer("fra-db-01")
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	p := a.ai
	x0 := sheetX(a)
	a.openTerminal("tokyo-web-01")
	settle(tt)
	x, ok := dividerX(tt)
	if !ok || a.ai != nil {
		t.Fatalf("not replaced: terminals shown %v, assistant %v", ok, a.ai != nil)
	}
	if a.aiParked[scopeKey(p.scope)] != p {
		t.Fatal("the assistant was not parked")
	}
	if !near(x, x0) {
		t.Fatalf("the terminal starts at %v, the assistant started at %v", x, x0)
	}
	shot(t, tt, "termswap-term-in-ai-place")
	// and the assistant from the status bar takes it back, at the same place
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.ChooseMenuItem(p.label); err != nil {
		t.Fatalf("%v: %q", err, tt.Menu())
	}
	settle(tt)
	if a.ai != p || !a.terms.hidden || !near(sheetX(a), x0) {
		t.Fatalf("assistant back %v, terminals hidden %v, at %v (was %v)", a.ai == p, a.terms.hidden, sheetX(a), x0)
	}
}

// The writing assistant beside the settings: a terminal opened then closes the settings and parks it the same way.
func TestTerminalReplacesWritingAssistant(t *testing.T) {
	a, tt := swapRig(t, false)
	a.openSettings("指令")
	a.openAuthoring(assistant.ScopeAuthorTemplate)
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	p := a.ai
	a.openTerminal("tokyo-web-01")
	settle(tt)
	if _, ok := dividerX(tt); !ok || a.ai != nil || a.settings != nil || a.aiParked[scopeKey(p.scope)] != p {
		t.Fatalf("shown %v, assistant %v, settings %v", ok, a.ai != nil, a.settings != nil)
	}
	// opening it again from the settings sets the terminals aside
	a.openSettings("指令")
	a.openAuthoring(assistant.ScopeAuthorTemplate)
	settle(tt)
	if a.ai != p || !a.terms.hidden {
		t.Fatalf("assistant back %v, terminals hidden %v", a.ai == p, a.terms.hidden)
	}
	a.settings = nil
	settle(tt)
	if _, ok := dividerX(tt); ok {
		t.Fatal("closing the settings split the window into assistant and terminals")
	}
}

// The assistant of a terminal tab is listed in the status bar's AI list (the terminal list has the hosts' names
// only); picking it brings the terminal back with it open.
func TestTerminalAssistantInStatusBarLists(t *testing.T) {
	a, tt := swapRig(t, true)
	a.terms.toggleAI()
	settle(tt)
	a.askServer("fra-db-01") // the terminals go aside, their assistant with them
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	a.terms.aiOpen = false
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("tokyo-web-01 · 终端内助手") {
		t.Fatalf("the AI list lacks the terminal's assistant: %q", tt.Menu())
	}
	shot(t, tt, "termswap-ai-menu")
	tt.CloseMenu()
	settle(tt)
	// The terminal list names the host and nothing about its assistant.
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("tokyo-web-01") || tt.HasText("tokyo-web-01 · 助手") || tt.HasText("终端内助手") {
		t.Fatalf("the terminal list is not the host names only: %q", tt.Menu())
	}
	shot(t, tt, "termswap-term-menu-names")
	tt.CloseMenu()
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.ChooseMenuItem("tokyo-web-01 · 终端内助手"); err != nil {
		t.Fatalf("%v: %q", err, tt.Menu())
	}
	settle(tt)
	if a.terms.hidden || !a.terms.aiOpen || a.ai != nil {
		t.Fatalf("not back with its assistant from the AI list: hidden=%v aiOpen=%v", a.terms.hidden, a.terms.aiOpen)
	}
}
