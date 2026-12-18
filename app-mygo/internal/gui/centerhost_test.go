package gui

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// manyHosts adds n hosts to the group 生产 so that the overview scrolls.
func manyHosts(t *testing.T, a *App, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("h%02d", i)
		sv := store.Server{ID: id, Alias: id, Group: "生产", Host: "127.0.0.1", Port: 1, Username: "root", AuthType: "password", Sort: 100 + i}
		if err := a.Core.Store.SaveServer(context.Background(), sv); err != nil {
			t.Fatal(err)
		}
	}
	a.reloadServers(context.Background())
}

// offCenter is how far the middle of host id's card (or row) is from the middle of the overview's scroll area.
func offCenter(a *App, id string) (float32, bool) {
	r, ok := a.rects[id]
	if !ok || a.ovView.H == 0 {
		return 0, false
	}
	return (r.Y + r.H/2) - (a.ovView.Y + a.ovView.H/2), true
}

// centerDragDivider drags the divider at (x,y) by dx in small steps, calling check after each one.
func centerDragDivider(tt *ui.Tester, x, y, dx float32, steps int, check func(step int)) {
	tt.Move(x, y)
	tt.Press(x, y)
	for i := 1; i <= steps; i++ {
		tt.Move(x+dx*float32(i)/float32(steps), y)
		tt.Frame()
		tt.Frame()
		check(i)
	}
	tt.Release(x+dx, y)
	settle(tt)
}

func TestDockedHostStaysCentredWhileDraggingTheSplit(t *testing.T) {
	for _, list := range []bool{false, true} {
		for _, kind := range []string{"terminal", "detail", "assistant"} {
			t.Run(fmt.Sprintf("list=%v/%s", list, kind), func(t *testing.T) {
				a, tt := swapRig(t, kind == "terminal")
				manyHosts(t, a, 30)
				a.listView = list
				const id = "h20"
				switch kind {
				case "terminal":
					a.terms.tabs[0].serverID = id
				case "detail":
					a.openDetail(id)
				case "assistant":
					a.openAssistant(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{id}})
				}
				settle(tt)
				grip := "拖动调整面板宽度，双击恢复"
				if kind == "terminal" {
					grip = "拖动调整终端宽度"
				}
				if kind == "detail" {
					grip = "拖动调整面板宽度，双击恢复"
				}
				r, ok := tt.Find(grip)
				if !ok {
					t.Fatalf("no divider %q", grip)
				}
				x, y := r.X+r.W/2, r.Y+r.H/2
				// the user scrolls the card away from the middle; dragging the divider brings it back
				tt.Wheel(300, a.ovView.Y+a.ovView.H/2, 0, -180)
				settle(tt)
				if off0, _ := offCenter(a, id); math.Abs(float64(off0)) < 40 {
					t.Fatalf("the wheel left the card %v from the middle", off0)
				}
				centerDragDivider(tt, x, y, -260, 8, func(step int) {
					off, ok := offCenter(a, id)
					if !ok {
						t.Fatalf("step %d: no bounds for %s", step, id)
					}
					if math.Abs(float64(off)) > 3 {
						t.Errorf("step %d: card %.1f px from the middle of the list (view %v, card %v)", step, off, a.ovView, a.rects[id])
					}
				})
				shot(t, tt, fmt.Sprintf("centre-%s-list%v", kind, list))
				// not dragging: the user scrolls and is left where they put it
				tt.Wheel(300, a.ovView.Y+a.ovView.H/2, 0, 120)
				settle(tt)
				before, _ := offCenter(a, id)
				settle(tt)
				after, _ := offCenter(a, id)
				if math.Abs(float64(before)) < 3 {
					t.Fatalf("the wheel did not scroll (still %v from the middle)", before)
				}
				if before != after {
					t.Errorf("scrolled by the user, then pulled to %v from %v", after, before)
				}
			})
		}
	}
}

// Several hosts (a selection) or all of them: nothing to keep in the middle. A host filtered out of the list: no card, no error.
func TestNoCentreForManyHostsOrFilteredHost(t *testing.T) {
	a, tt := swapRig(t, false)
	manyHosts(t, a, 30)
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	settle(tt)
	if got := a.dockedHost(); got != "" {
		t.Errorf("all-servers assistant is for host %q", got)
	}
	a.closeAI()
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeSelection, IDs: []string{"h20", "h21"}})
	settle(tt)
	if got := a.dockedHost(); got != "" {
		t.Errorf("two-host assistant is for host %q", got)
	}
	a.closeAI()
	a.openDetail("h20")
	a.pickCat("备份", true) // the group filter hides h20
	settle(tt)
	r, ok := tt.Find("拖动调整面板宽度，双击恢复")
	if !ok {
		t.Fatal("no divider")
	}
	centerDragDivider(tt, r.X+r.W/2, r.Y+r.H/2, -120, 4, func(int) {
		if _, ok := a.rects["h20"]; ok {
			t.Error("a filtered host has a card")
		}
	})
}

// The overview's size changes in other ways than a dragged divider: the window resized in either direction, a panel
// shown. The one selected host (or the docked one) is in the middle afterwards, in card and list view.
func TestHostStaysCentredWhenTheLayoutReflows(t *testing.T) {
	for _, list := range []bool{false, true} {
		for _, kind := range []string{"selected", "detail", "assistant"} {
			t.Run(fmt.Sprintf("list=%v/%s", list, kind), func(t *testing.T) {
				a, tt := swapRig(t, false)
				manyHosts(t, a, 30)
				a.listView = list
				const id = "h20"
				a.sel = map[string]bool{id: true}
				settle(tt)
				centred := func(what string) {
					t.Helper()
					off, ok := offCenter(a, id)
					if !ok {
						t.Fatalf("%s: no bounds for %s", what, id)
					}
					if math.Abs(float64(off)) > 3 {
						t.Errorf("%s: card %.1f px from the middle (view %v, card %v)", what, off, a.ovView, a.rects[id])
					}
				}
				away := func() {
					tt.Wheel(300, a.ovView.Y+a.ovView.H/2, 0, -400)
					settle(tt)
				}
				switch kind {
				case "detail":
					a.openDetail(id)
				case "assistant":
					a.openAssistant(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{id}})
				}
				settle(tt)
				centred("panel shown")
				for _, sz := range [][2]int{{1400, 560}, {1400, 720}, {1100, 720}, {900, 640}, {1400, 720}} {
					away()
					before := a.ovView
					tt.SetSize(sz[0], sz[1])
					settle(tt)
					if a.ovView.W == before.W && a.ovView.H == before.H {
						continue // the overview kept its size (it is as narrow as it goes beside a panel): nothing reflowed, the scroll stays
					}
					centred(fmt.Sprintf("window %dx%d", sz[0], sz[1]))
				}
			})
		}
	}
}

// Clicking the assistant or terminal button of a card (not calling the opener) selects the host and, when the panel
// appears beside the list, brings that host to the middle.
func TestClickedCardButtonCentresTheHost(t *testing.T) {
	for _, list := range []bool{false, true} {
		for _, btn := range []string{"问助手（只操作这台）", "打开终端"} {
			t.Run(fmt.Sprintf("list=%v/%s", list, btn), func(t *testing.T) {
				a, tt := swapRig(t, false)
				manyHosts(t, a, 30)
				a.listView = list
				settle(tt)
				// scroll down until some card's button is visible, and click the first one in view
				tt.Wheel(300, a.ovView.Y+a.ovView.H/2, 0, 700)
				settle(tt)
				if err := tt.Click(btn); err != nil {
					t.Fatal(err)
				}
				settle(tt)
				ids := []string{a.dockedHost()} // a click on a card's button selects nothing: the host is the one beside the panel
				if ids[0] == "" {
					t.Fatalf("no host beside the panel after the click")
				}
				if len(a.sel) != 0 {
					t.Fatalf("a card's button selected %v", a.selectedIDs())
				}
				off, ok := offCenter(a, ids[0])
				if !ok {
					t.Fatalf("no bounds for %s", ids[0])
				}
				if math.Abs(float64(off)) > 3 {
					t.Errorf("%s: %.1f px from the middle (view %v, card %v, docked %q)", ids[0], off, a.ovView, a.rects[ids[0]], a.dockedHost())
				}
			})
		}
	}
}

// With animations on, the panel slides in over several frames; the host is in the middle when it has settled.
func TestClickedCardButtonCentresTheHostAnimated(t *testing.T) {
	for _, list := range []bool{false, true} {
		for _, btn := range []string{"问助手（只操作这台）", "打开终端"} {
			t.Run(fmt.Sprintf("list=%v/%s", list, btn), func(t *testing.T) {
				a, _, _ := aiApp(t)
				a.maximized = func() bool { return true }
				tt := ui.NewTester(a.View, 1400, 720)
				settle(tt)
				manyHosts(t, a, 30)
				a.listView = list
				settle(tt)
				tt.Wheel(300, a.ovView.Y+a.ovView.H/2, 0, 700)
				settle(tt)
				if err := tt.Click(btn); err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 60; i++ { // a second at 60 fps
					tt.Advance(16 * time.Millisecond)
					tt.Frame()
				}
				ids := []string{a.dockedHost()} // a click on a card's button selects nothing: the host is the one beside the panel
				if ids[0] == "" {
					t.Fatalf("no host beside the panel after the click")
				}
				if len(a.sel) != 0 {
					t.Fatalf("a card's button selected %v", a.selectedIDs())
				}
				off, ok := offCenter(a, ids[0])
				if !ok {
					t.Fatalf("no bounds for %s", ids[0])
				}
				if math.Abs(float64(off)) > 3 {
					t.Errorf("%s: %.1f px from the middle (view %v, card %v, docked %q)", ids[0], off, a.ovView, a.rects[ids[0]], a.dockedHost())
				}
			})
		}
	}
}

// A panel is already open for one host; the button of another card swaps it in place (the overview keeps its width):
// that host is selected and in the middle.
func TestSwappedPanelCentresTheNewHost(t *testing.T) {
	for _, list := range []bool{false, true} {
		for _, first := range []string{"问助手（只操作这台）", "打开终端"} {
			for _, second := range []string{"问助手（只操作这台）", "打开终端"} {
				t.Run(fmt.Sprintf("list=%v/%s->%s", list, first, second), func(t *testing.T) {
					a, tt := swapRig(t, false)
					manyHosts(t, a, 30)
					a.listView = list
					settle(tt)
					click := func(btn string, scroll float32) {
						tt.Wheel(300, a.ovView.Y+a.ovView.H/2, 0, scroll)
						settle(tt)
						if err := tt.Click(btn); err != nil {
							t.Fatal(err)
						}
						settle(tt)
					}
					click(first, 400)
					one := a.dockedHost()
					click(second, 900) // far from the first host, then the button of the card now in view
					ids := []string{a.dockedHost()}
					if ids[0] == "" || ids[0] == one || len(a.sel) != 0 {
						t.Fatalf("host %v (selection %v) after the second click (first host %s)", ids, a.selectedIDs(), one)
					}
					off, ok := offCenter(a, ids[0])
					if !ok {
						t.Fatalf("no bounds for %s", ids[0])
					}
					if math.Abs(float64(off)) > 3 {
						t.Errorf("%s: %.1f px from the middle (docked %q)", ids[0], off, a.dockedHost())
					}
				})
			}
		}
	}
}
