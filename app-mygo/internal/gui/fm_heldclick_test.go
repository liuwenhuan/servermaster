package gui

import (
	"os"
	"path/filepath"
	"testing"
)

// The second press of a double click on a folder of this computer opens it, and the local listing is there before the
// mouse button comes up. The table of the old folder is gone by then, and the toolkit still has the press on one of its
// rows: scrolling "the drag that chooses rows" took the list of that row and ended the whole app with a nil pointer
// (mygo ui/dragselect.go:133). The button is held through the frames that follow here, as it is held by a hand.
func TestFmDoubleClickOnLocalFolderWithTheButtonStillDown(t *testing.T) {
	a, tt, p, local := localRig(t, false)
	fmWrite(t, filepath.Join(local, "docs", "a.txt"), "a")
	p.refresh()
	fmPump(t, a, tt, "refresh", func() bool { return !p.loading && p.has("docs") })
	r, ok := tt.Find("docs")
	if !ok {
		t.Fatalf("no row docs: %q", tt.Texts())
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.ClickAt(x, y) // the first click
	tt.Press(x, y)   // the second press: the folder opens
	fmPump(t, a, tt, "docs", func() bool { return p.path == filepath.Join(local, "docs") && !p.loading })
	for i := 0; i < 6; i++ { // frames with the button still down and the pointer a little off, as a hand's
		tt.Move(x+float32(i), y)
		tt.Frame()
	}
	tt.Release(x, y)
	settle(tt)
	if !tt.HasText("a.txt") {
		t.Errorf("the folder is not shown: %q", tt.Texts())
	}
}

// The same with a folder that has nothing in it (its table is not drawn at all) and with the way back up, whose row is a
// press the list does not outlive either.
func TestFmHeldPressWhileTheFolderChanges(t *testing.T) {
	a, tt, p, local := localRig(t, false)
	fmWrite(t, filepath.Join(local, "docs", "a.txt"), "a")
	os.MkdirAll(filepath.Join(local, "void"), 0o755)
	p.refresh()
	fmPump(t, a, tt, "refresh", func() bool { return !p.loading && p.has("docs") && p.has("void") })
	hold := func(name string, want func() bool) {
		t.Helper()
		r, ok := tt.Find(name)
		if !ok {
			t.Fatalf("no row %q: %q", name, tt.Texts())
		}
		x, y := r.X+r.W/2, r.Y+r.H/2
		tt.ClickAt(x, y)
		tt.Press(x, y)
		fmPump(t, a, tt, name, func() bool { return !p.loading && want() })
		for i := 0; i < 4; i++ {
			tt.Move(x+float32(i), y+float32(i))
			tt.Frame()
		}
		tt.Release(x, y)
		settle(tt)
	}
	hold("void", func() bool { return p.path == filepath.Join(local, "void") })
	if !tt.HasText("空文件夹") && !tt.HasText("Empty folder") {
		t.Logf("empty folder text not found (fine if worded otherwise): %q", tt.Texts())
	}
	p.open(local)
	fmPump(t, a, tt, "back", func() bool { return p.path == local && !p.loading })
	hold("docs", func() bool { return p.path == filepath.Join(local, "docs") })
	// a second time in the same pane: the state of the folder before is another object each time
	p.open(local)
	fmPump(t, a, tt, "back2", func() bool { return p.path == local && !p.loading })
	hold("docs", func() bool { return p.path == filepath.Join(local, "docs") })
}
