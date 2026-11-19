package gui

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// fmPhone is the file window of tokyo-web-01 on a phone (one pane at a time), with a folder "www/css" under its home; the
// window closing is counted instead of done (there is no OS window in a test).
func fmPhone(t *testing.T) (*App, *fmWin, *ui.Tester, *int) {
	t.Helper()
	a, f, _ := fmRig(t)
	old := onPhone
	onPhone = func() bool { return true }
	oldClose := fmCloseWindow
	closed := 0
	fmCloseWindow = func(*fmWin) { closed++ }
	t.Cleanup(func() { onPhone, fmCloseWindow = old, oldClose })
	h := f.home("tokyo-web-01")
	fmWrite(t, filepath.Join(h, "www", "css", "a.css"), "a")
	fmWrite(t, filepath.Join(h, "notes.txt"), "n")
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 390, 780)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	tt.Frame()
	return a, fw, tt, &closed
}

// back is the Escape the phone's back key arrives as.
func fmBack(t *testing.T, a *App, tt *ui.Tester, fw *fmWin) {
	t.Helper()
	settle(tt) // a person is slower than a frame: a dialog that closed has left
	tt.Key(0, ui.KeyEscape)
	settle(tt) // the shortcut takes the key in a frame after it came
	fmPump(t, a, tt, "back", func() bool { return !fw.panes[0].loading && !fw.panes[1].loading })
}

// The framework's contract this fix rests on, seen from the Tester: the system's back counts as taken only when a shortcut
// of the window is registered (an overlay's Escape does not count), and a window shortcut built outside a dialog waits while
// the dialog is open, so the dialogs register one of their own inside their backdrop (claimBack).
func TestFmBackClaimInsideDialogContract(t *testing.T) {
	open := false
	var outside, inside int
	tt := ui.NewTester(func(c *ui.Context) {
		if c.Shortcut(0, ui.KeyEscape) {
			outside++
		}
		if !open {
			return
		}
		ui.Overlay(c, func() {
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal().Children(func() {
				if c.Shortcut(0, ui.KeyEscape) {
					inside++
				}
				ui.Text(c, "dialog")
			})
		})
	}, 390, 780)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if outside != 1 {
		t.Fatalf("without a dialog the window's shortcut fires: %d", outside)
	}
	open = true
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if inside != 1 || outside != 1 {
		t.Fatalf("with a dialog the one inside fires (%d) and the one outside waits (%d)", inside, outside)
	}
}

// A desktop window keeps Escape to itself (its X closes it).
func TestFmEscapeDoesNothingOnDesktop(t *testing.T) {
	a, f, _ := fmRig(t)
	fw := a.fmGet("tokyo-web-01")
	sub := filepath.Join(f.home("tokyo-web-01"), "sub")
	fmWrite(t, filepath.Join(sub, "z.txt"), "z")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	r := fw.panes[0]
	r.open(sub)
	fmPump(t, a, tt, "sub", func() bool { return r.path == sub && !r.loading })
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if r.path != sub {
		t.Error("a desktop file window takes Escape")
	}
}

// Back, in order: the dialog goes first and nothing else happens; then a folder up; at the root the window closes.
func TestFmBackClosesTheDialogThenGoesUpThenClosesTheWindow(t *testing.T) {
	a, fw, tt, closed := fmPhone(t)
	h := fw.panes[0].path
	left := fw.panes[0]
	left.open(filepath.Join(h, "www", "css"))
	fmPump(t, a, tt, "css", func() bool { return left.path == filepath.Join(h, "www", "css") && !left.loading })

	// a name prompt: back closes it only
	fw.newFolder(left)
	tt.Frame()
	if fw.input == nil {
		t.Fatal("no prompt")
	}
	fmBack(t, a, tt, fw)
	if fw.input != nil || left.path != filepath.Join(h, "www", "css") || *closed != 0 {
		t.Fatalf("prompt %v, folder %q, closed %d", fw.input, left.path, *closed)
	}

	// a question (delete): back answers no
	left.sel.Add("a.css")
	fw.deleteSel(left)
	fmPump(t, a, tt, "question", func() bool { return fw.firstAsk() != nil })
	seq := left.seq
	fmBack(t, a, tt, fw)
	// the declined delete refreshes the folder once it has heard the answer: wait for that, or it lands over the next step
	fmPump(t, a, tt, "refresh", func() bool { return left.seq > seq && !left.loading })
	if fw.firstAsk() != nil || left.path != filepath.Join(h, "www", "css") || *closed != 0 {
		t.Fatalf("question %v, folder %q, closed %d", fw.firstAsk(), left.path, *closed)
	}

	// the folders go up one at a time
	fmBack(t, a, tt, fw)
	if left.path != filepath.Join(h, "www") || *closed != 0 {
		t.Fatalf("folder %q, closed %d", left.path, *closed)
	}
	fmBack(t, a, tt, fw)
	if left.path != h || *closed != 0 {
		t.Fatalf("folder %q, closed %d", left.path, *closed)
	}
	// at the home folder the parent of a server's home is still a folder: go on to the root, then close
	for i := 0; i < 20 && *closed == 0; i++ {
		fmBack(t, a, tt, fw)
	}
	if *closed != 1 || left.parent() != "" {
		t.Fatalf("closed %d at %q", *closed, left.path)
	}
}

// The pane that shows is the one that goes up: the right one when the segmented control chose it.
func TestFmBackGoesUpInTheShownPane(t *testing.T) {
	a, fw, tt, closed := fmPhone(t)
	right := fw.panes[1]
	sub := filepath.Join(right.path, "sub")
	fmWrite(t, filepath.Join(sub, "z.txt"), "z")
	fw.narrow, fw.focus = 1, 1
	right.open(sub)
	fmPump(t, a, tt, "sub", func() bool { return right.path == sub && !right.loading })
	left := fw.panes[0]
	before := left.path
	fmBack(t, a, tt, fw)
	if right.path != filepath.Dir(sub) || left.path != before || *closed != 0 {
		t.Fatalf("right %q left %q closed %d", right.path, left.path, *closed)
	}
}

// The root "切换" picker is a popup: back closes it and nothing else happens.
func TestFmBackClosesThePickerFirst(t *testing.T) {
	a, fw, tt, closed := fmPhone(t)
	fw.narrow, fw.focus = 1, 1
	tt.Frame()
	right := fw.panes[1]
	sub := filepath.Join(right.path, "sub")
	fmWrite(t, filepath.Join(sub, "z.txt"), "z")
	right.open(sub)
	fmPump(t, a, tt, "sub", func() bool { return right.path == sub && !right.loading })
	if err := tt.Click("切换"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("与左栏同一台") {
		t.Fatalf("the picker did not open: %q", tt.Texts())
	}
	fmBack(t, a, tt, fw)
	if tt.HasText("与左栏同一台") {
		t.Error("the picker is still open")
	}
	if right.path != sub || *closed != 0 {
		t.Errorf("the picker's back also went up or closed: %q %d", right.path, *closed)
	}
	fmBack(t, a, tt, fw)
	if right.path == sub {
		t.Error("the next back should go up")
	}
}

// The title bar's arrow does the same as the key, and a phone has no minimize / maximize / close buttons here.
func TestFmPhoneTitleBarHasBackArrow(t *testing.T) {
	a, fw, tt, _ := fmPhone(t)
	before := fw.panes[0].path
	for _, n := range []string{"最小化", "最大化", "关闭"} {
		if len(byName(tt, n)) != 0 {
			t.Errorf("%s on a phone", n)
		}
	}
	if err := tt.Click("返回"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "up", func() bool { return fw.panes[0].path == filepath.Dir(before) && !fw.panes[0].loading })
}
