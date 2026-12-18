package gui

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Opened from a card, the file window is beside the overview, which is as narrow as it goes: one column of cards. Its bar
// has the button that takes it out into a window of its own, the close button, and the two copy buttons, one at each side
// of the middle of the window (where the divider between the panes is).
func TestFmDockedBesideOneColumnOfCards(t *testing.T) {
	a, _, _ := fmRig(t)
	const winW = 1400
	tt := ui.NewTester(a.View, winW, 760)
	settle(tt)
	if err := tt.Click("文件传输（双栏文件窗口）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.fm.dock != "tokyo-web-01" {
		t.Fatalf("not docked: %q", a.fm.dock)
	}
	fw := a.fm.wins["tokyo-web-01"]
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	shot(t, tt, "fm-docked")
	dockLeft := float32(winW) - a.fmDockWidth(winW)
	if dockLeft != minMainW {
		t.Fatalf("the overview is %v wide, want the narrowest, %v", dockLeft, minMainW)
	}
	// one column of cards: two hosts of the group are one under the other
	t1, ok1 := tt.Find("tokyo-web-01")
	t2, ok2 := tt.Find("fra-db-01")
	if ok1 && ok2 && t1.X >= dockLeft {
		t.Errorf("a host name is in the file window's place: %+v", t1)
	}
	// the buttons of the bar
	for _, n := range []string{"弹出为独立窗口", "关闭文件窗口"} {
		r := btnNamed(tt, n)
		if len(r) != 1 || r[0].X < dockLeft || r[0].Y > 100 {
			t.Fatalf("%s: %v", n, r)
		}
	}
	l, r := btnNamed(tt, "复制到左侧"), btnNamed(tt, "复制到右侧")
	if len(l) != 1 || len(r) != 1 || l[0].Y > 100 || r[0].Y > 100 {
		t.Fatalf("copy buttons: %v %v", l, r)
	}
	if l[0].X+l[0].W > r[0].X {
		t.Errorf("left button %+v is not left of the right one %+v", l[0], r[0])
	}
	// the middle of the pair is the middle of the file window, and so of the panes: the divider between them
	mid := (l[0].X + r[0].X + r[0].W) / 2
	want := dockLeft + 1 + (a.fmDockWidth(winW)-1)/2
	if d := mid - want; d > 2 || d < -2 {
		t.Errorf("the copy buttons are centred on %v, the divider is at %v", mid, want)
	}
	// the panes are the two halves: the right pane starts after the middle
	if p, ok := tt.Find("本机"); ok && p.X < want-4 {
		t.Errorf("the right pane starts at %v, before the middle %v", p.X, want)
	}
	_ = t2
	// the close button of the bar is right under the window's own close button
	if wc, dc := btnNamed(tt, "关闭"), btnNamed(tt, "关闭文件窗口"); len(wc) == 1 && len(dc) == 1 {
		if d := (wc[0].X + wc[0].W) - (dc[0].X + dc[0].W); d > 0.5 || d < -0.5 {
			t.Errorf("window close %+v, file window close %+v: not aligned", wc[0], dc[0])
		}
	} else {
		t.Errorf("close buttons: %v %v", wc, dc)
	}
	// closing it gives the width back
	if err := tt.Click("关闭文件窗口"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.fm.dock != "" || a.fmBeside() {
		t.Errorf("still docked: %q", a.fm.dock)
	}
}

// The copy buttons of a window of its own are in its bar too.
func TestFmWindowOfItsOwnHasTheCopyButtonsInItsBar(t *testing.T) {
	a, _, _ := fmRig(t)
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	shot(t, tt, "fm-window-bar")
	l, r := btnNamed(tt, "复制到左侧"), btnNamed(tt, "复制到右侧")
	if len(l) != 1 || len(r) != 1 || l[0].Y > 44 || r[0].Y > 44 {
		t.Fatalf("copy buttons: %v %v", l, r)
	}
	if mid := (l[0].X + r[0].X + r[0].W) / 2; mid < 548 || mid > 552 {
		t.Errorf("the copy buttons are centred on %v, the middle is 550", mid)
	}
	if n := len(btnNamed(tt, "嵌入应用窗口")); n != 1 {
		t.Errorf("no button to bring the window into the main window (%d)", n)
	}
	// a narrow window has one pane at a time and its own copy button under it
	nt := ui.NewTester(fw.view, 600, 600)
	fmPump(t, a, nt, "narrow", fmLoaded(fw))
	if len(btnNamed(nt, "复制到左侧")) != 0 || len(btnNamed(nt, "复制到右侧")) != 0 {
		t.Error("the copy buttons are in a narrow window's bar")
	}
}

// What else opens at the right takes the file window's place, and the file window takes the place of the terminals.
func TestFmDockSharesTheSlot(t *testing.T) {
	a, _, _ := fmRig(t)
	tt := ui.NewTester(a.View, 1400, 760)
	settle(tt)
	a.openFiles("tokyo-web-01")
	settle(tt)
	if a.fm.dock == "" {
		t.Fatal("not docked")
	}
	a.openDetail("fra-db-01")
	settle(tt)
	if a.fm.dock != "" || a.detail != "fra-db-01" {
		t.Errorf("the details did not take the place: dock %q detail %q", a.fm.dock, a.detail)
	}
	// and the other way round
	a.openFiles("tokyo-web-01")
	settle(tt)
	if a.fm.dock != "tokyo-web-01" || a.detail != "" {
		t.Errorf("the file window did not take the place: dock %q detail %q", a.fm.dock, a.detail)
	}
	// the width of the overview
	if w := a.mainWidth(1400); w != float32(minMainW) {
		t.Errorf("mainWidth %v, want %v", w, minMainW)
	}
	if got := a.mainMinWidth(); got != minMainW+fmDockMin {
		t.Errorf("minimum width %d", got)
	}
}

// At the narrowest the main window goes with the file window beside it, both panes are whole: no switch between them.
func TestFmDockedNarrowestShowsBothPanes(t *testing.T) {
	a, f, local := fmRig(t)
	fmWrite(t, filepath.Join(f.home("tokyo-web-01"), "index.html"), "hi")
	fmWrite(t, filepath.Join(local, "notes.txt"), "hi")
	a.openFiles("tokyo-web-01")
	w := a.mainMinWidth()
	tt := ui.NewTester(a.View, w, 760)
	settle(tt)
	fw := a.fm.wins["tokyo-web-01"]
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	if fw.narrowView {
		t.Errorf("one pane at a time at %d wide", w)
	}
	if len(btnNamed(tt, "复制到左侧")) != 1 || len(btnNamed(tt, "复制到右侧")) != 1 {
		t.Error("the copy buttons are not in the bar")
	}
	// both panes list name, size and time, at the narrowest too
	n := 0
	for _, x := range tt.Texts() {
		if x == "修改时间" {
			n++
		}
	}
	if n != 4 { // a header is two texts (the label and its sort handle)
		t.Errorf("the time column header texts: %d, want 4 (two panes)", n)
	}
	shot(t, tt, "fm-docked-narrowest")
}

// The divider between the overview and the docked file window is dragged: left widens the file window, right narrows it;
// double-click gives back the full width; closing and opening again starts from the full width.
func TestFmDockDividerDrags(t *testing.T) {
	a, _, _ := fmRig(t)
	const winW = 1500
	tt := ui.NewTester(a.View, winW, 760)
	settle(tt)
	a.openFiles("tokyo-web-01")
	settle(tt)
	full := a.fmDockWidth(winW)
	g, ok := tt.Find("拖动调整文件窗口宽度，双击恢复")
	if !ok {
		t.Fatalf("no divider: %q", tt.Texts())
	}
	x, y := g.X+g.W/2, g.Y+g.H/2
	tt.Press(x, y)
	tt.Frame()
	tt.Move(x+100, y)
	tt.Frame()
	tt.Move(x+200, y)
	tt.Frame()
	tt.Release(x+200, y)
	settle(tt)
	if got := a.fmDockWidth(winW); got < full-210 || got > full-190 {
		t.Fatalf("dragged 200 right: %v, was %v", got, full)
	}
	if m := a.mainWidth(winW); m < minMainW+190 {
		t.Errorf("the overview did not take the room: %v", m)
	}
	// far to the left: the overview keeps its narrowest; far to the right: the file window its minimum
	g, _ = tt.Find("拖动调整文件窗口宽度，双击恢复")
	x, y = g.X+g.W/2, g.Y+g.H/2
	tt.Press(x, y)
	tt.Move(x-3000, y)
	tt.Release(x-3000, y)
	settle(tt)
	if got := a.fmDockWidth(winW); got != full {
		t.Errorf("dragged far left: %v, want %v", got, full)
	}
	g, _ = tt.Find("拖动调整文件窗口宽度，双击恢复")
	x, y = g.X+g.W/2, g.Y+g.H/2
	tt.Press(x, y)
	tt.Move(x+3000, y)
	tt.Release(x+3000, y)
	settle(tt)
	if got := a.fmDockWidth(winW); got != fmDockMin {
		t.Errorf("dragged far right: %v, want %v", got, float32(fmDockMin))
	}
	// double-click: all the room again
	g, _ = tt.Find("拖动调整文件窗口宽度，双击恢复")
	x, y = g.X+g.W/2, g.Y+g.H/2
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	settle(tt)
	if got := a.fmDockWidth(winW); got != full {
		t.Errorf("double click: %v, want %v", got, full)
	}
	// narrowed, closed, opened again: full
	a.fm.dockW = 600
	a.fmCloseDock()
	a.openFiles("tokyo-web-01")
	if got := a.fmDockWidth(winW); got != full {
		t.Errorf("opened again at %v, want %v", got, full)
	}
}
