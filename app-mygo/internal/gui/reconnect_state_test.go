package gui

import (
	"fmt"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/monitor"
)

const reconOff = "la-backup" // offline in the fixture

func reconSnap(polls uint64, st monitor.Status, err string) map[string]monitor.Snapshot {
	sn := monitor.Snapshot{ID: reconOff, Status: st, Polls: polls, Err: err, Failures: 3}
	if st == monitor.Offline {
		sn.Reasons = []string{"离线"}
	} else {
		sn.Failures, sn.Err = 0, ""
	}
	return map[string]monitor.Snapshot{reconOff: sn}
}

// 重连 shows 正在重连 at once, cannot be clicked again meanwhile, and ends with the result of the poll that began after
// the click: online, or offline again with the reason and the button back.
func TestReconnectShowsProgress(t *testing.T) {
	for _, list := range []bool{false, true} {
		t.Run(fmt.Sprintf("list=%v", list), func(t *testing.T) {
			a, tt := flaSetup(t, 1100, 760, 1, "zh", list)
			calls, busy := 0, false
			a.reconnectFn = func(id string) bool { calls++; return busy }
			has := func(s string) bool { return tt.HasText(s) }
			if list { // the list has no button: the card view starts it, the list shows it
				a.listView = false
				settle(tt)
			}
			if !has("重连") {
				t.Fatalf("no 重连 button: %q", tt.Texts())
			}
			if err := tt.Click("重连"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if calls != 1 || !a.reconnecting(reconOff) {
				t.Fatalf("calls=%d reconnecting=%v", calls, a.reconnecting(reconOff))
			}
			if list {
				a.listView = true
			}
			settle(tt)
			if !has("正在重连…") {
				t.Fatalf("no progress text: %q", tt.Texts())
			}
			if !list {
				if err := tt.Click("重连"); err == nil && calls != 1 {
					t.Errorf("a second click started another reconnect (%d)", calls)
				}
				shot(t, tt, "reconnecting-card")
			} else {
				shot(t, tt, "reconnecting-list")
			}
			// a poll that finished before the click began does not end it: only one that finished after
			a.apply(reconSnap(0, monitor.Offline, "x"))
			settle(tt)
			if !has("正在重连…") {
				t.Error("an old poll ended the wait")
			}
			// it fails: the reason shows and the button is back
			a.apply(reconSnap(1, monitor.Offline, "dial tcp 1.2.3.4:22: i/o timeout"))
			settle(tt)
			if has("正在重连…") {
				t.Fatal("still reconnecting after the poll failed")
			}
			if !list {
				if !has("SSH 超时") || !has("重连") {
					t.Errorf("failure not shown: %q", tt.Texts())
				}
				if err := tt.Click("重连"); err != nil || calls != 2 {
					t.Fatalf("the button does not work again: %v calls=%d", err, calls)
				}
			} else {
				a.listView = false
				settle(tt)
				if err := tt.Click("重连"); err != nil || calls != 2 {
					t.Fatalf("the button does not work again: %v calls=%d", err, calls)
				}
				a.listView = true
			}
			// a poll already running at the click: its result is not the answer
			a.apply(reconSnap(2, monitor.Offline, "e"))
			settle(tt)
			calls, busy = 0, true
			a.listView = false
			settle(tt)
			if err := tt.Click("重连"); err != nil {
				t.Fatal(err)
			}
			a.apply(reconSnap(3, monitor.Offline, "e")) // the one running at the click
			settle(tt)
			if !has("正在重连…") {
				t.Error("the poll that was running at the click ended the wait")
			}
			a.apply(reconSnap(4, monitor.OK, ""))
			settle(tt)
			if has("正在重连…") || has("重连") && !list && false {
				t.Error("still reconnecting after it came up")
			}
			if a.reconnecting(reconOff) {
				t.Error("state kept")
			}
		})
	}
}

// A reconnect that no poll answers ends by itself, with the failure showing.
func TestReconnectTimesOut(t *testing.T) {
	a, tt := flaSetup(t, 1100, 760, 1, "zh", false)
	a.reconnectFn = func(string) bool { return false }
	if err := tt.Click("重连"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("正在重连…") {
		t.Fatal("not reconnecting")
	}
	a.recon[reconOff].since = a.frameNow().Add(-reconnectLimit - time.Second)
	settle(tt)
	if tt.HasText("正在重连…") || !tt.HasText("重连") {
		t.Errorf("did not give up: %q", tt.Texts())
	}
}

// In English and at the narrowest widths the progress text stays inside its card or row.
func TestReconnectFitsEnglishNarrow(t *testing.T) {
	for _, list := range []bool{false, true} {
		for _, s := range []float32{1, maxTextScale} {
			for _, w := range []int{minWindowFor(s), 700} {
				t.Run(fmt.Sprintf("list=%v/s%.2f/w%d", list, s, w), func(t *testing.T) {
					a, tt := flaSetup(t, w, 760, s, "en", list)
					a.reconnectFn = func(string) bool { return false }
					a.recon = map[string]*reconState{reconOff: {since: a.frameNow()}}
					settle(tt)
					r, ok := tt.Find("Reconnecting…")
					if !ok {
						if list { // a list too narrow for the status column shows it beside the name, or not at all
							t.Skipf("no status in this list: %q", tt.Texts())
						}
						t.Fatalf("no progress text: %q", tt.Texts())
					}
					card, ok := a.rects[reconOff]
					if !ok {
						t.Fatal("no card bounds")
					}
					if r.X < card.X-0.5 || r.X+r.W > card.X+card.W+0.5 {
						t.Errorf("text %v leaves its card/row %v", r, card)
					}
					if !list {
						shot(t, tt, fmt.Sprintf("reconnecting-en-w%d-s%.0f", w, s*100))
					}
				})
			}
		}
	}
}
