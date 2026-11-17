package gui

import (
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"testing"

	"github.com/egoist/mygo/ui"
)

// closeAt returns the centre of the panel's own close (or back) button: the one below the title bar.
func panelClose(tt *ui.Tester) (x, y float32, ok bool) {
	for _, n := range []string{"关闭", "返回"} {
		for _, in := range tt.AccessAll() {
			if in.Name == n && in.Bounds.Y > 44 {
				return in.Bounds.X + in.Bounds.W/2, in.Bounds.Y + in.Bounds.H/2, true
			}
		}
	}
	return 0, 0, false
}

// Whatever the selection opened (assistant, tests, batch), the panel's close button closes it at once.
func TestMultiSelectPanelsCloseWithOneClick(t *testing.T) {
	for _, w := range []int{1100, 420} {
		for _, act := range []string{"助手", "测试", "执行指令"} {
			a := fixture(t)
			tt := ui.NewTester(a.View, w, 720)
			settle(tt)
			if err := tt.Click("选择本组"); err != nil {
				t.Fatal(err)
			}
			settle(tt)
			if err := tt.Click(act); err != nil {
				t.Fatalf("w%d %s: %v", w, act, err)
			}
			settle(tt)
			if !a.panelOpen() {
				t.Fatalf("w%d %s: no panel", w, act)
			}
			closes := 0
			for i := 0; i < 4 && a.panelOpen(); i++ {
				x, y, ok := panelClose(tt)
				if !ok {
					t.Fatalf("w%d %s: panel open but no close button", w, act)
				}
				tt.ClickAt(x, y)
				closes++
				settle(tt)
			}
			if closes != 1 {
				t.Errorf("w%d %s: %d clicks to close", w, act, closes)
			}
		}
	}
}

// Opening one sheet while another is up (a card clicked with the assistant open, the assistant asked while a
// form is open…) must replace it, not stack under it: one close button, one click.
func TestOpeningASheetReplacesTheOthers(t *testing.T) {
	steps := map[string]func(a *App){
		"ai then detail":    func(a *App) { a.openAssistant(assistantAll()); a.openDetail("tokyo-web-01") },
		"form then detail":  func(a *App) { a.openForm(""); a.openDetail("tokyo-web-01") },
		"batch then detail": func(a *App) { a.openBatch([]string{"tokyo-web-01", "fra-db-01"}); a.openDetail("tokyo-web-01") },
		"settings then ai":  func(a *App) { a.openSettings(""); a.openAssistant(assistantAll()) },
		"detail then tests": func(a *App) { a.openDetail("tokyo-web-01"); a.openTests([]string{"tokyo-web-01", "fra-db-01"}) },
		"ai then form":      func(a *App) { a.openAssistant(assistantAll()); a.openForm("") },
		"ai then batch":     func(a *App) { a.openAssistant(assistantAll()); a.openBatch([]string{"tokyo-web-01", "fra-db-01"}) },
		"ai then settings":  func(a *App) { a.openAssistant(assistantAll()); a.openSettings("") },
		"ai then billing":   func(a *App) { a.openAssistant(assistantAll()); a.openBilling() },
	}
	for name, open := range steps {
		a := fixture(t)
		tt := ui.NewTester(a.View, 1100, 720)
		settle(tt)
		open(a)
		settle(tt)
		if a.settings != nil { // the settings are a page of their own, not a sheet: nothing else may stay open
			if a.ai != nil || a.detail != "" || a.form != nil || a.test != nil {
				t.Errorf("%s: a panel stayed open under the settings", name)
			}
			continue
		}
		n := 0
		for a.panelOpen() && n < 5 {
			a.closePanel()
			n++
		}
		if n != 1 {
			t.Errorf("%s: %d closes to clear the panel", name, n)
		}
	}
}

func assistantAll() assistant.Scope { return assistant.Scope{Kind: assistant.ScopeAll} }
