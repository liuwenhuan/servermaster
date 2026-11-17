package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// The card of a host is marked while any side panel about it is open: the command run and the network test, like the
// assistant and the terminal.
func TestHostCardMarkedForEverySidePanel(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTesterWith(a.View, 1300, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	const id, other = "tokyo-web-01", "fra-db-01"
	open := func(name string, f func()) {
		t.Helper()
		f()
		settle(tt)
		if !a.hostOpen(id) {
			t.Errorf("%s: the host is not marked", name)
		}
		if a.hostOpen(other) {
			t.Errorf("%s: another host is marked", name)
		}
		if _, ok := tt.Find("cur"); false && !ok {
			t.Errorf("%s: no marker", name)
		}
		shot(t, tt, "hostopen-"+name)
	}
	open("batch", func() { a.openBatch([]string{id}) })
	open("tests", func() { a.openTests([]string{id}) })
	open("assistant", func() { a.openAssistant(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{id}}) })
	open("detail", func() { a.openDetail(id) })
	a.closeDetail()
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	if a.hostOpen(id) {
		t.Errorf("the all-servers assistant marks a host")
	}
	a.closeAI()
	a.openBatch([]string{id})
	a.batch.minimized = true
	if a.hostOpen(id) {
		t.Errorf("a minimized batch still marks the host")
	}
}
