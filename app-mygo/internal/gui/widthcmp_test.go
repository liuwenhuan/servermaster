package gui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The overview is as wide beside a terminal, an assistant and a file window: the same width of cards.
func TestOverviewSameWidthBesideEveryPanel(t *testing.T) {
	for _, w := range []int{1500, 1200, 1100} {
		t.Run(fmt.Sprint(w), func(t *testing.T) { overviewSame(t, w) })
	}
}

func overviewSame(t *testing.T, winW int) {
	a, _, _ := fmRig(t)
	a.maximized = func() bool { return false }
	tt := ui.NewTester(a.View, winW, 760)
	settle(tt)
	got := map[string]ui.Rect{}
	measure := func(name string) {
		settle(tt)
		r, ok := a.rects["tokyo-web-01"]
		if !ok {
			t.Fatalf("%s: no card", name)
		}
		got[name] = ui.Rect{X: r.X, W: r.W}
		t.Logf("%s: card %+v view %+v main %v", name, r, a.ovView, a.mainWidth(float32(winW)))
	}
	a.openFiles("tokyo-web-01")
	measure("files")
	a.askServer("tokyo-web-01")
	measure("assistant")
	a.openTerminal("tokyo-web-01")
	measure("terminal")
	// widths the user dragged to do not carry over to what opens next
	a.terms.dockW = 500
	a.askServer("tokyo-web-01")
	measure("assistant after a dragged terminal")
	a.sizes().ai = 450
	a.openFiles("tokyo-web-01")
	measure("files after a dragged assistant")
	a.showTerminals()
	measure("terminal after a dragged assistant")
	a.openDetail("tokyo-web-01")
	measure("detail")
	ref := got["files"]
	for n, r := range got {
		if r.X != ref.X || r.W != ref.W {
			t.Errorf("%s: card %+v, files %+v", n, r, ref)
		}
	}
}
