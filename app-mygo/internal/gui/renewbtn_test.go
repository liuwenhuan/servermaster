package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// "去续费" is no longer in the card/list "…" menu; the host's detail page has it as its last button.
func TestRenewButtonIsOnlyInTheDetailPage(t *testing.T) {
	a := fixture(t)
	urls := captureURLs(a)
	tt := ui.NewTesterWith(a.View, 1100, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	for _, view := range []bool{false, true} { // cards, then the list
		a.listView = view
		settle(tt)
		if err := tt.Click("更多操作"); err != nil {
			t.Fatalf("list=%v: %v", view, err)
		}
		settle(tt)
		if !tt.HasText("执行指令…") {
			t.Fatalf("list=%v: the menu did not open: %q", view, tt.Texts())
		}
		if tt.HasText("去续费") {
			t.Errorf("list=%v: the menu still has 去续费: %q", view, tt.Texts())
		}
		tt.Key(0, ui.KeyEscape)
		settle(tt)
	}
	a.openDetail("tokyo-web-01")
	tt = ui.NewTesterWith(a.View, 1100, 1700, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}}) // the whole page in view
	settle(tt)
	b, ok := tt.Find("去续费")
	if !ok {
		t.Fatalf("no 去续费 button on the detail page: %q", tt.Texts())
	}
	for _, other := range []string{"问助手", "打开终端"} {
		if o, ok := tt.Find(other); ok && o.Y > b.Y {
			t.Errorf("%s is below 去续费", other)
		}
	}
	shot(t, tt, "detail-renew")
	if err := tt.Click("去续费"); err != nil {
		t.Fatal(err)
	}
	if got := urls(); len(got) != 1 || got[0] != "https://example.com/renew" {
		t.Fatalf("opened %v", got)
	}
}
