package gui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// fmGated holds chosen fs actions of the fake until released, as a slow server would.
type fmGated struct {
	f    *fmFake
	hold map[string]chan struct{}
}

func fmGate(a *App, f *fmFake) *fmGated {
	g := &fmGated{f: f, hold: map[string]chan struct{}{}}
	a.fm.call = func(ctx context.Context, c actions.Caller, name string, args map[string]any) (map[string]any, error) {
		if ch := g.hold[name]; ch != nil {
			select {
			case <-ch:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return f.call(ctx, c, name, args)
	}
	return g
}

// fmPumpFor runs the window's updates for a while (nothing to wait for).
func fmPumpFor(a *App, tt *ui.Tester, d time.Duration) {
	ch := updates[a]
	end := time.After(d)
	for {
		select {
		case fn := <-ch:
			fn()
			tt.Frame()
		case <-end:
			tt.Frame()
			return
		}
	}
}

// A new folder, a new name and a delete show in the list at once: the window does not wait for the server's operation
// and the listing read after it (seconds on a Windows server, where each is a PowerShell started over SSH).
func TestFmChangesShowAtOnce(t *testing.T) {
	a, f, _ := fmRig(t)
	h := f.home("tokyo-web-01")
	fmWrite(t, filepath.Join(h, "app.log"), "log")
	fmWrite(t, filepath.Join(h, "old.txt"), "o")
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	left := fw.panes[0]
	g := fmGate(a, f)
	g.hold["fs.list"] = make(chan struct{})
	g.hold["fs.mkdir"] = make(chan struct{})
	g.hold["fs.rename"] = make(chan struct{})

	// new folder: shown while the server still makes it
	fw.newFolder(left)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("releases")
	tt.Key(0, ui.KeyEnter)
	fmPumpFor(a, tt, 100*time.Millisecond)
	if !left.has("releases") || !tt.HasText("releases") {
		t.Fatalf("new folder not shown before the server answered: %q", tt.Texts())
	}
	close(g.hold["fs.mkdir"])
	fmPumpFor(a, tt, 100*time.Millisecond)
	if !tt.HasText("releases") {
		t.Fatal("new folder gone while the listing is on its way")
	}

	// rename: the new name at once
	fw.rename(left, fmEntry{Name: "old.txt", Kind: "file"})
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("new.txt")
	tt.Key(0, ui.KeyEnter)
	fmPumpFor(a, tt, 100*time.Millisecond)
	if !tt.HasText("new.txt") || tt.HasText("old.txt") {
		t.Fatalf("new name not shown at once: %q", tt.Texts())
	}
	close(g.hold["fs.rename"])

	// delete: gone as soon as the question is answered
	left.sel.Clear()
	left.sel.Add("app.log")
	fw.deleteSel(left)
	fmPump(t, a, tt, "delete question", func() bool { return len(fw.asks) == 1 })
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	fmPumpFor(a, tt, 150*time.Millisecond)
	if left.has("app.log") || tt.HasText("app.log") {
		t.Fatalf("deleted item still listed: %q", tt.Texts())
	}

	// the listings come back: they agree with what was shown
	close(g.hold["fs.list"])
	fmPump(t, a, tt, "listing", func() bool { return !left.loading })
	for _, n := range []string{"releases", "new.txt"} {
		if !left.has(n) {
			t.Errorf("%s missing after the listing", n)
		}
	}
	for _, e := range left.entries {
		if e.pending {
			t.Errorf("%s still marked pending after the listing", e.Name)
		}
	}
	if left.has("app.log") || left.has("old.txt") {
		t.Error("old names back after the listing")
	}
}

// A failed operation takes back what was shown at once.
func TestFmFailedChangeTakenBack(t *testing.T) {
	a, f, _ := fmRig(t)
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	left := fw.panes[0]
	a.fm.call = func(ctx context.Context, c actions.Caller, name string, args map[string]any) (map[string]any, error) {
		if name == "fs.mkdir" {
			return nil, &actions.Error{Code: "permission", Err: fmt.Errorf("denied")}
		}
		return f.call(ctx, c, name, args)
	}
	fw.newFolder(left)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("nope")
	tt.Key(0, ui.KeyEnter)
	fmPump(t, a, tt, "refused", func() bool { return fw.note != "" && !left.loading })
	if left.has("nope") {
		t.Error("a folder that was not made is still listed")
	}
}

// The delete question of a server says "including everything in the folders" only when folders are among the items.
func TestFmDeleteQuestionFoldersOnly(t *testing.T) {
	a, f, _ := fmRig(t)
	h := f.home("tokyo-web-01")
	fmWrite(t, filepath.Join(h, "a.txt"), "a")
	fmWrite(t, filepath.Join(h, "b.txt"), "b")
	fmWrite(t, filepath.Join(h, "site", "x.css"), "x")
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	left := fw.panes[0]
	// the action's own wording, as the real fs.delete gives it (it does not look up which items are folders)
	a.fm.call = func(ctx context.Context, c actions.Caller, name string, args map[string]any) (map[string]any, error) {
		if name != "fs.delete" {
			return f.call(ctx, c, name, args)
		}
		ps := args["paths"].([]string)
		err := c.Approve(ctx, actions.Request{Action: actions.Action{Domain: "fs", Op: "delete"}, Level: risk.High,
			Describe: fmt.Sprintf("删除 tokyo-web-01 上的 %s（包括文件夹里的全部内容）", strings.Join(ps, "、")),
			Preview:  &actions.Preview{RemotePath: strings.Join(ps, "、")}})
		if err != nil {
			return nil, &actions.Error{Code: "denied", Err: err}
		}
		return nil, nil
	}
	const folders = "（包括文件夹里的全部内容）"
	ask := func(names ...string) string {
		left.sel.Clear()
		for _, n := range names {
			left.sel.Add(n)
		}
		fw.deleteSel(left)
		fmPump(t, a, tt, "question", func() bool { return len(fw.asks) == 1 })
		text := fw.asks[0].text
		if err := tt.Click("取消"); err != nil {
			t.Fatal(err)
		}
		fmPump(t, a, tt, "answered", func() bool { return len(fw.asks) == 0 })
		return text
	}
	if q := ask("a.txt"); strings.Contains(q, folders) || !strings.Contains(q, "a.txt") {
		t.Errorf("one file: %q", q)
	}
	if q := ask("a.txt", "b.txt"); strings.Contains(q, folders) {
		t.Errorf("two files: %q", q)
	}
	if q := ask("site"); !strings.Contains(q, folders) {
		t.Errorf("a folder: %q", q)
	}
	if q := ask("a.txt", "site"); !strings.Contains(q, folders) {
		t.Errorf("a file and a folder: %q", q)
	}
}

// "此电脑" (the drives of a Windows computer): new folder is greyed out and says why; nothing can be renamed, deleted
// or copied there.
func TestFmDrivesViewDisablesChanges(t *testing.T) {
	a, _, _ := fmRig(t)
	fw := a.fmGet("win-build")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	left := fw.panes[0]
	left.win, left.path = true, "/"
	left.entries = []fmEntry{{Name: "C:", Kind: "dir"}, {Name: "D:", Kind: "dir"}}
	left.rows, left.dirty = nil, true
	tt.Frame()
	if !tt.HasText("此电脑") || !tt.HasText("C:") {
		t.Fatalf("drives view: %q", tt.Texts())
	}
	nf, ok := tt.Access("新建文件夹")
	if !ok || !nf.Disabled {
		t.Fatalf("new folder in 此电脑 not disabled: %+v", nf)
	}
	tt.Move(nf.Bounds.X+nf.Bounds.W/2, nf.Bounds.Y+nf.Bounds.H/2)
	tt.Advance(800 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("「此电脑」里只有盘符，不能新建文件夹：先打开一个盘") {
		t.Errorf("no tip saying why: %q", tt.Texts())
	}
	shot(t, tt, "fm-drives-newfolder-off")
	_ = tt.Click("新建文件夹")
	tt.Frame()
	if fw.input != nil {
		t.Error("new folder dialog opened in 此电脑")
	}
	// a drive chosen: no copy, no rename, no delete
	left.sel.Add("C:")
	tt.Frame()
	if mid, ok := tt.Access("复制到右侧"); !ok || !mid.Disabled {
		t.Errorf("copy of a drive offered: %+v", mid)
	}
	fw.deleteSel(left)
	fw.copySel(0)
	fw.rename(left, left.entries[0])
	tt.Frame()
	if len(fw.asks) != 0 || fw.input != nil || len(fw.queue.tasks) != 0 {
		t.Errorf("an operation started on a drive: asks %d input %v tasks %d", len(fw.asks), fw.input != nil, len(fw.queue.tasks))
	}
	r, _ := tt.Find("C:")
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	for _, it := range []string{"重命名", "删除 1 项", "新建文件夹"} {
		if err := tt.ChooseMenuItem(it); err == nil {
			t.Errorf("menu item %q could be chosen in 此电脑", it)
			tt.Frame()
			tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
			tt.Frame()
		}
	}
	tt.CloseMenu()
	if len(fw.asks) != 0 || fw.input != nil {
		t.Error("a menu item started an operation in 此电脑")
	}
	// the right pane copying into 此电脑 is refused too
	right := fw.panes[1]
	fmWrite(t, filepath.Join(right.path, "r.txt"), "r")
	right.refresh()
	fmPump(t, a, tt, "right", func() bool { return right.has("r.txt") && !right.loading })
	right.sel.Add("r.txt")
	tt.Frame()
	if mid, ok := tt.Access("复制到左侧"); !ok || !mid.Disabled {
		t.Errorf("copy into 此电脑 offered: %+v", mid)
	}
}

// The path bar has no scroll bar over the path; a long path shows its end, and the wheel can scroll back to its start
// (it is not pulled back to the end at every frame).
func TestFmCrumbsLongPath(t *testing.T) {
	a, _, local := fmRig(t)
	deep := filepath.Join(local, "alpha-very-long-folder-name", "bravo-very-long-folder-name", "charlie-very-long-folder-name", "delta-last")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	right := fw.panes[1]
	right.open(deep)
	fmPump(t, a, tt, "deep", func() bool { return right.path == deep && !right.loading })
	settle(tt)
	// the path bar of the right pane lies between its refresh and new folder buttons
	var lo, hi float32 = -1, -1
	for _, n := range tt.AccessAll() {
		if n.Name == "刷新（F5）" && n.Bounds.X > 500 {
			lo = n.Bounds.X + n.Bounds.W
		}
		if n.Name == "新建文件夹" && n.Bounds.X > 500 {
			hi = n.Bounds.X
		}
	}
	if lo < 0 || hi < 0 {
		t.Fatal("right pane toolbar not found")
	}
	// a text out of the bar's sight is clipped away (no size, or out of the bar)
	seen := func(s string) (ui.Rect, bool) {
		r, ok := tt.Find(s)
		return r, ok && r.W > 0 && r.X >= lo-1 && r.X+r.W <= hi+1
	}
	last, ok := seen("delta-last")
	if !ok {
		t.Fatalf("the end of a long path is not in sight: %+v in [%v, %v]", last, lo, hi)
	}
	if first, ok := seen("alpha-very-long-folder-name"); ok {
		t.Fatalf("path not long enough to overflow: %+v", first)
	}
	y := last.Y + last.H/2
	before := right.crumbSc.X // the bar starts scrolled to the end of the path
	tt.Move((lo+hi)/2, y)
	for i := 0; i < 10; i++ {
		tt.Wheel((lo+hi)/2, y, 0, -120)
		tt.Frame()
	}
	settle(tt)
	settle(tt)
	// the folders before alpha (this computer's temporary home, a name only the right pane shows) come into sight,
	// up to the start
	// The bar is back at its start. Whether the folder before alpha shows then depends on how many folders lead to
	// this computer's temporary home (a long TMPDIR pushes it out of a bar this narrow), so it is only looked for when
	// that path is short.
	if before <= 0 || right.crumbSc.X != 0 {
		t.Errorf("the wheel cannot scroll back to the start of the path: scrolled %v, was %v", right.crumbSc.X, before)
	}
	if top := filepath.Base(local); len(strings.Split(strings.Trim(local, string(filepath.Separator)), string(filepath.Separator))) <= 3 {
		if first, ok := seen(top); !ok {
			t.Errorf("the folder before alpha is not in sight at the start of the path: %q %+v (bar from %v)", top, first, lo)
		}
	}
	shot(t, tt, "fm-crumbs-long-hover")
	// another folder: its end is shown again
	right.open(filepath.Join(deep, ".."))
	fmPump(t, a, tt, "up", func() bool { return right.path == filepath.Dir(deep) && !right.loading })
	settle(tt)
	if r, ok := seen("charlie-very-long-folder-name"); !ok {
		t.Errorf("end not shown after moving: %+v", r)
	}
}

// Each host's pane opens again in the folder it showed last (kept in the settings); a folder that is gone falls back
// to the home folder.
func TestFmRemembersLastFolder(t *testing.T) {
	a, f, local := fmRig(t)
	h := f.home("tokyo-web-01")
	sub := filepath.Join(h, "www", "logs")
	os.MkdirAll(sub, 0o755)
	lsub := filepath.Join(local, "Downloads")
	os.MkdirAll(lsub, 0o755)
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	if fw.panes[0].path != h {
		t.Fatalf("first opening not at home: %q", fw.panes[0].path)
	}
	fw.panes[0].open(sub)
	fw.panes[1].open(lsub)
	fmPump(t, a, tt, "moved", func() bool { return fw.panes[0].path == sub && fw.panes[1].path == lsub && !fw.panes[0].loading })

	reopen := func() *fmWin {
		delete(a.fm.wins, "tokyo-web-01") // the window was closed
		a.fm.last, a.fm.lastRead = nil, false
		fw := a.fmGet("tokyo-web-01")
		tt = ui.NewTester(fw.view, 1100, 660)
		fmPump(t, a, tt, "reopened", fmLoaded(fw))
		return fw
	}
	fw = reopen()
	if fw.panes[0].path != sub || fw.panes[1].path != lsub {
		t.Fatalf("not reopened where left: %q %q", fw.panes[0].path, fw.panes[1].path)
	}
	if fw.panes[0].err != "" {
		t.Errorf("error: %s", fw.panes[0].err)
	}
	// another host has its own memory
	fw.panes[1].switchTo("fra-db-01")
	fmPump(t, a, tt, "switched", fmLoaded(fw))
	if fw.panes[1].path != f.home("fra-db-01") {
		t.Errorf("another host not at its home: %q", fw.panes[1].path)
	}
	// the folder went away: home, with no error left
	os.RemoveAll(filepath.Join(h, "www"))
	fw = reopen()
	if fw.panes[0].path != h || fw.panes[0].err != "" {
		t.Errorf("gone folder: %q %q", fw.panes[0].path, fw.panes[0].err)
	}
}

// The tips of the buttons right under the title bar show below them, clear of minimize / maximize / close.
func TestTopRightTipsClearWindowButtons(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	var ctrls []ui.Rect
	for _, n := range []string{"最小化", "最大化", "关闭"} {
		r, ok := tt.Access(n)
		if !ok {
			t.Fatalf("no %s", n)
		}
		ctrls = append(ctrls, r.Bounds)
	}
	add, ok := tt.AccessByRole(ui.RoleButton, "添加")
	if !ok {
		t.Fatal("no add button")
	}
	for _, c := range []struct {
		at  ui.Rect
		tip string
	}{{add.Bounds, "添加服务器 (Ctrl N)"}} {
		tt.Move(c.at.X+c.at.W/2, c.at.Y+c.at.H/2)
		tt.Advance(800 * time.Millisecond)
		tt.Frame()
		r, ok := tt.Find(c.tip)
		if !ok {
			t.Fatalf("tip %q not shown: %q", c.tip, tt.Texts())
		}
		if r.Y < c.at.Y+c.at.H {
			t.Errorf("tip %q not below its button: %+v, button %+v", c.tip, r, c.at)
		}
		for _, w := range ctrls {
			if r.X < w.X+w.W && w.X < r.X+r.W && r.Y < w.Y+w.H && w.Y < r.Y+r.H {
				t.Errorf("tip %q %+v covers a window button %+v", c.tip, r, w)
			}
		}
		shot(t, tt, "tip-add-server")
		tt.Move(10, 400)
		tt.Advance(800 * time.Millisecond)
		tt.Frame()
	}
}

// Deleting the last item of a folder leaves it empty while the listing after it is on its way: the pane says the
// folder is empty instead of showing the spinner of a first look (on Windows the listing takes seconds, and the pane
// went blank with "正在读取…").
func TestFmEmptiedFolderRefreshesQuietly(t *testing.T) {
	a, f, _ := fmRig(t)
	h := f.home("tokyo-web-01")
	fmWrite(t, filepath.Join(h, "only.txt"), "x")
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	left := fw.panes[0]
	g := fmGate(a, f)
	g.hold["fs.list"] = make(chan struct{})

	left.sel.Clear()
	left.sel.Add("only.txt")
	fw.deleteSel(left)
	fmPump(t, a, tt, "delete question", func() bool { return len(fw.asks) == 1 })
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	fmPumpFor(a, tt, 200*time.Millisecond)
	if !left.loading {
		t.Skip("no listing after the delete")
	}
	if tt.HasText("正在读取…") || !tt.HasText("空文件夹") {
		t.Fatalf("emptied folder while refreshing: %q", tt.Texts())
	}
	close(g.hold["fs.list"])
	fmPump(t, a, tt, "listing", func() bool { return !left.loading })
	// A folder not seen before still shows the spinner while it is read.
	g.hold["fs.list"] = make(chan struct{})
	fmWrite(t, filepath.Join(h, "sub", "a.txt"), "a")
	left.load(filepath.Join(h, "nowhere-yet"))
	left.entries = nil
	tt.Frame()
	if !tt.HasText("正在读取…") {
		t.Errorf("first look at a folder without the spinner: %q", tt.Texts())
	}
	close(g.hold["fs.list"])
}
