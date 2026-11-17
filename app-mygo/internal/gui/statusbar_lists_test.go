package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// The status bar's assistant button counts the open conversations and lists them vertically.
func TestStatusBarAssistantList(t *testing.T) {
	a, _, _ := aiApp(t,
		call("c1", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl restart nginx", "reason": "重启 nginx"}, ""),
		say("好了。"),
	)
	tt := ui.NewTesterWith(a.View, 1100, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	if len(a.aiSessions()) != 0 {
		t.Fatalf("sessions before any assistant: %d", len(a.aiSessions()))
	}
	// No conversation: the button opens the global assistant directly, with no list.
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	global := a.ai
	typeAndSend(t, tt, "重启 nginx")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })

	// A second conversation, on one host; the global one waits in the background.
	a.askServer("fra-db-01")
	pumpUntil(t, a, tt, "second session", func() bool { return a.ai != nil && a.ai != global && a.ai.sess != nil })
	settle(tt)
	ss := a.aiSessions()
	if len(ss) != 2 || ss[0] != a.ai || ss[1] != global {
		t.Fatalf("session order: %v", ss)
	}
	if !global.needsAnswer() || a.ai.needsAnswer() {
		t.Fatalf("waiting flags: global=%v host=%v", global.needsAnswer(), a.ai.needsAnswer())
	}

	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	for _, want := range []string{a.ai.label, global.label + " · 等你确认"} {
		if !tt.HasText(want) {
			t.Fatalf("list lacks %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("全部服务器 · 等你确认") == false && global.label == "全部服务器" {
		t.Fatalf("waiting mark missing")
	}
	// The global assistant is open, so the list does not offer to open one more.
	n := 0
	for _, s := range tt.Texts() {
		if s == tr("全部服务器") {
			n++
		}
	}
	if n != 0 {
		t.Fatalf("list offers an extra all-servers item: %d", n)
	}
	shot(t, tt, "statusbar-ai-list")

	// Picking the waiting one brings it back with its card.
	if err := tt.Click(global.label + " · 等你确认"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.ai != global || global.last().kind != aiConfirm || global.last().state != "" {
		t.Fatalf("not back on the waiting assistant")
	}
	// Picking the current one changes nothing.
	host := a.aiSessions()[1]
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click(global.label + " · 等你确认"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.ai != global || len(a.aiSessions()) != 2 || a.aiSessions()[1] != host {
		t.Fatalf("choosing the current conversation changed the sessions")
	}
}

// With only a host assistant open, the list offers a new all-servers one.
func TestStatusBarAssistantListOffersAll(t *testing.T) {
	a, _, _ := aiApp(t)
	tt := ui.NewTesterWith(a.View, 1100, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	a.askServer("fra-db-01")
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("全部服务器") {
		t.Fatalf("no all-servers item: %q", tt.Texts())
	}
	if err := tt.Click("全部服务器"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "global", func() bool { return a.ai != nil && a.ai.scope.Kind == assistant.ScopeAll && a.ai.sess != nil })
}

// The status bar's terminal button counts the tabs and lists them vertically; choosing one activates it.
func TestStatusBarTerminalList(t *testing.T) {
	a := fixture(t)
	tw := &TermWindow{app: a, nextID: 3, active: 0, docked: true}
	tw.tabs = []*termTab{
		{id: 1, serverID: "tokyo-web-01", title: "sess-a", err: "x"},
		{id: 2, serverID: "fra-db-01", title: "sess-b", err: "x"},
		{id: 3, serverID: "tokyo-web-01", title: "sess-c", err: "x"},
	}
	a.terms = tw
	tt := ui.NewTesterWith(a.View, 1400, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	if !tt.HasText("3") {
		t.Fatalf("no tab count: %q", tt.Texts())
	}
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	shot(t, tt, "statusbar-term-list")
	if err := tt.Click("sess-c"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tw.active != 2 || len(tw.tabs) != 3 {
		t.Fatalf("active=%d tabs=%d", tw.active, len(tw.tabs))
	}
	// And back to the middle one.
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click("sess-b"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tw.active != 1 {
		t.Fatalf("active=%d", tw.active)
	}
	_ = strings.TrimSpace
}
