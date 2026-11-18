package gui

import (
	"testing"
	"time"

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
	// the renew link is in the cost block of the detail, on the due row, and only there
	a.billByID = map[string]billRow{"tokyo-web-01": {ServerID: "tokyo-web-01", Price: 6, Currency: "USD", CycleMonths: 1,
		Due: time.Now().AddDate(0, 0, 20), DaysLeft: 20, RenewURL: "https://example.com/renew"}}
	a.openDetail("tokyo-web-01")
	tt = ui.NewTesterWith(a.View, 1100, 1700, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}}) // the whole page in view
	settle(tt)
	b, ok := tt.Find("去续费")
	if !ok {
		t.Fatalf("no 去续费 link on the detail page: %q", tt.Texts())
	}
	if price, ok := tt.Find("价格"); !ok || b.Y-price.Y > 12 || price.Y-b.Y > 12 {
		t.Errorf("the link is not on the price row: link %+v, row %+v", b, price)
	}
	shot(t, tt, "detail-renew")
	if err := tt.Click("去续费"); err != nil {
		t.Fatal(err)
	}
	if got := urls(); len(got) != 1 || got[0] != "https://example.com/renew" {
		t.Fatalf("opened %v", got)
	}
}
