package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// asPhone makes the app a phone for the test.
func asPhone(t *testing.T) {
	t.Helper()
	old := onPhone
	onPhone = func() bool { return true }
	t.Cleanup(func() { onPhone = old })
}

// A phone folded out is 724 dp wide; at the system's font scale of 1.15 the app has 629.6 of them. That holds two columns of
// cards by the plain sum, and no more than one when folded.
func TestFoldedOutPhoneShowsTwoColumns(t *testing.T) {
	asPhone(t)
	for w, want := range map[int]bool{630: true, 724: true, 360: false, 390: false} {
		a := fixture(t)
		tt := ui.NewTester(a.View, w, 1100)
		settle(tt)
		first, ok1 := tt.Find("tokyo-web-01")
		second, ok2 := tt.Find("fra-db-01")
		if !ok1 || !ok2 {
			t.Fatalf("width %d: cards missing", w)
		}
		sideBySide := second.Y < first.Y+first.H/2 && second.X > first.X+first.W/2
		if sideBySide != want {
			t.Errorf("width %d: cards side by side = %v, want %v (%v %v)", w, sideBySide, want, first, second)
		}
		shot(t, tt, "fold-cards-"+map[int]string{630: "630", 724: "724", 360: "360", 390: "390"}[w])
	}
}

// With the phone folded out a panel sits beside the list, half and half; folded it covers the window.
func TestFoldedOutPhoneSplitsTheWindow(t *testing.T) {
	asPhone(t)
	for _, c := range []struct {
		w     int
		split bool
	}{{630, true}, {724, true}, {600, false}, {390, false}} {
		a := fixture(t)
		tt := ui.NewTester(a.View, c.w, 1100)
		settle(tt)
		a.openDetail("tokyo-web-01")
		settle(tt)
		if got := a.docks(float32(c.w)); got != c.split {
			t.Fatalf("width %d: docks = %v, want %v", c.w, got, c.split)
		}
		list, listOK := tt.Find("fra-db-01")
		if c.split {
			if !listOK {
				t.Fatalf("width %d: the list is gone beside the panel", c.w)
			}
			if sw := a.sheetWidth(); sw < phoneSheetMin || sw > float32(c.w)-phoneSheetMin {
				t.Errorf("width %d: panel %v wide, each side needs %v", c.w, sw, phoneSheetMin)
			}
			if list.X+list.W > float32(c.w)-a.sheetWidth()+1 {
				t.Errorf("width %d: the list runs under the panel: %v", c.w, list)
			}
		}
		shot(t, tt, "fold-split-"+map[int]string{630: "630", 724: "724", 600: "600", 390: "390"}[c.w])
		a.openAssistant(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{"tokyo-web-01"}})
		settle(tt)
		shot(t, tt, "fold-split-ai-"+map[int]string{630: "630", 724: "724", 600: "600", 390: "390"}[c.w])
	}
}

// Back closes the docked panel too: the window's Escape, as on a covering one.
func TestFoldedOutPhoneBackClosesTheSplitPanel(t *testing.T) {
	asPhone(t)
	a := fixture(t)
	tt := ui.NewTester(a.View, 630, 1100)
	a.openDetail("tokyo-web-01")
	settle(tt)
	if !a.backHasWork(630) {
		t.Fatal("with a panel beside the list there is something to go back from")
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if a.detail != "" {
		t.Errorf("back should close the detail, still %q", a.detail)
	}
}
