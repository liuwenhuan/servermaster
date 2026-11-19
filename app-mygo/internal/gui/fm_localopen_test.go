package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// fmDoubleClick double-clicks the row named name (the name must be on one pane only).
func fmDoubleClick(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok {
		t.Fatalf("no row %q: %q", name, tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
}

// localRig opens the file window of a fake host and returns the local (right) pane and the home folder. A phone is a
// narrow window showing the local pane alone, with the system bars.
func localRig(t *testing.T, phone bool) (*App, *ui.Tester, *fmPane, string) {
	t.Helper()
	old := onPhone
	onPhone = func() bool { return phone }
	t.Cleanup(func() { onPhone = old })
	a, _, local := fmRig(t)
	fw := a.fmGet("tokyo-web-01")
	w, h := 1100, 660
	if phone {
		w, h, fw.narrow = 390, 780, 1
	}
	tt := ui.NewTesterWith(fw.view, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	if phone {
		tt.SetInsets(28, 0, 24, 0)
	}
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	return a, tt, fw.panes[1], local
}

// Double-clicking a folder of this computer opens it, in a wide window and in a phone's.
func TestFmLocalOpenFolder(t *testing.T) {
	for _, phone := range []bool{false, true} {
		a, tt, p, local := localRig(t, phone)
		fmWrite(t, filepath.Join(local, "docs", "a.txt"), "a")
		p.refresh()
		fmPump(t, a, tt, "refresh", func() bool { return !p.loading && p.has("docs") })
		fmDoubleClick(t, tt, "docs")
		fmPump(t, a, tt, "docs", func() bool { return p.path == filepath.Join(local, "docs") && !p.loading })
		if !tt.HasText("a.txt") {
			t.Errorf("phone=%v: folder not opened: %q", phone, tt.Texts())
		}
	}
}

// An empty folder, one that cannot be read, one that vanished, a link to itself, a link back up, a path with ".." and
// names that are not text: each opens or shows an error line; none of them ends the app.
func TestFmLocalOpenOddFolders(t *testing.T) {
	a, tt, p, local := localRig(t, false)
	for _, d := range []string{"empty", "locked", "gone", "odd"} {
		os.MkdirAll(filepath.Join(local, d), 0o755)
	}
	for _, n := range []string{"bad\xff\xfeutf8", "new\nline", "‮RTL.txt", strings.Repeat("长", 85), "nul\x1b[31mred"} {
		os.WriteFile(filepath.Join(local, "odd", n), []byte("x"), 0o644)
	}
	os.Symlink(filepath.Join(local, "loop"), filepath.Join(local, "loop"))
	os.Symlink(local, filepath.Join(local, "up"))
	os.Chmod(filepath.Join(local, "locked"), 0)
	t.Cleanup(func() { os.Chmod(filepath.Join(local, "locked"), 0o755) })
	p.refresh()
	fmPump(t, a, tt, "refresh", func() bool { return !p.loading && p.has("loop") })
	open := func(name string, want func() bool) {
		t.Helper()
		fmDoubleClick(t, tt, name)
		fmPump(t, a, tt, name, func() bool { return !p.loading && want() })
	}
	home := func() {
		t.Helper()
		p.open(local)
		fmPump(t, a, tt, "home", func() bool { return !p.loading && p.path == local })
	}
	open("empty", func() bool { return p.path == filepath.Join(local, "empty") })
	if !tt.HasText("空文件夹") {
		t.Errorf("empty folder: %q", tt.Texts())
	}
	home()
	if os.Geteuid() != 0 {
		open("locked", func() bool { return p.err != "" })
		if p.path != local || !tt.HasText(p.err) {
			t.Errorf("unreadable folder: path %q, error %q shown %v", p.path, p.err, tt.HasText(p.err))
		}
	}
	os.RemoveAll(filepath.Join(local, "gone"))
	open("gone", func() bool { return p.err != "" })
	if p.path != local {
		t.Errorf("vanished folder moved the pane to %q", p.path)
	}
	// a link to itself cannot be followed: reading it shows an error line
	p.open(filepath.Join(local, "loop"))
	fmPump(t, a, tt, "loop", func() bool { return !p.loading && p.err != "" })
	home()
	// a link up to the folder itself opens, and so does a path with ".."
	open("up", func() bool { return p.path == filepath.Join(local, "up") })
	p.open(filepath.Join(local, "empty", "..", "odd"))
	fmPump(t, a, tt, "dotdot", func() bool { return !p.loading && p.path == filepath.Join(local, "odd") })
	if got := len(p.entries); got != 5 {
		t.Errorf("odd names: %d entries, want 5", got)
	}
}
