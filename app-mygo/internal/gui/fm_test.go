package gui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// fmFake answers the fs actions on folders of this machine: each host is a temporary folder that is its home. It goes
// through the caller's Approve and Progress as the registry would, so the window's questions and queue are exercised.
type fmFake struct {
	t     *testing.T
	mu    sync.Mutex
	homes map[string]string // alias -> folder
	calls []string
	gate  chan struct{} // when set, transfers wait for it (or for their cancel)
	// direct answers fs.direct_check ("from>to" -> "" when possible, else the reason); copies records each fs.copy's
	// mode and whether it was asked again
	direct map[string]string
	copies []string
}

func newFmFake(t *testing.T, a *App, aliases ...string) *fmFake {
	f := &fmFake{t: t, homes: map[string]string{}}
	for _, al := range aliases {
		f.homes[al] = t.TempDir()
	}
	a.fm.call = f.call
	return f
}

func (f *fmFake) home(alias string) string { return f.homes[alias] }

func fmCopyTree(src, dst string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
		ents, _ := os.ReadDir(src)
		for _, e := range ents {
			if err := fmCopyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func (f *fmFake) transfer(ctx context.Context, c actions.Caller, op, src, dst string, overwrite bool) error {
	if _, err := os.Lstat(dst); err == nil && !overwrite {
		return &actions.Error{Code: "exists", Err: errors.New("target already exists")}
	}
	fi, err := os.Stat(src)
	if err != nil {
		return &actions.Error{Code: "not_found", Err: err}
	}
	if c.Progress != nil {
		c.Progress(actions.Progress{Op: op, State: "running", Done: fi.Size() / 2, Total: fi.Size(), Speed: 1 << 20})
	}
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return &actions.Error{Code: "cancelled", Err: ctx.Err()}
		}
	}
	if overwrite {
		os.RemoveAll(dst)
	}
	return fmCopyTree(src, dst)
}

func (f *fmFake) call(ctx context.Context, c actions.Caller, name string, args map[string]any) (map[string]any, error) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
	s := func(k string) string { v, _ := args[k].(string); return v }
	b := func(k string) bool { v, _ := args[k].(bool); return v }
	server := s("server")
	home, ok := f.homes[server]
	if !ok {
		return nil, &actions.Error{Code: "bad_args", Err: fmt.Errorf("unknown server %q", server)}
	}
	ask := func(op, describe string, lvl risk.Level, pv *actions.Preview) error {
		if c.Approve == nil {
			return nil
		}
		return c.Approve(ctx, actions.Request{Action: actions.Action{Domain: "fs", Op: op}, Level: lvl, Describe: describe, Preview: pv})
	}
	switch name {
	case "fs.list":
		p := s("path")
		if p == "" {
			p = home
		}
		ents, err := os.ReadDir(p)
		if err != nil {
			return nil, &actions.Error{Code: "not_found", Err: err}
		}
		var out []any
		for _, e := range ents {
			fi, err := e.Info()
			if err != nil {
				continue // removed meanwhile (a test that ended)
			}
			kind := "file"
			if e.IsDir() {
				kind = "dir"
			}
			out = append(out, map[string]any{"name": e.Name(), "kind": kind, "size": fi.Size(), "mtime": fi.ModTime().UTC().Format(time.RFC3339),
				"mode": "rw-r--r--", "owner": "root:root", "hidden": strings.HasPrefix(e.Name(), ".")})
		}
		return map[string]any{"path": p, "home": home, "entries": out}, nil
	case "fs.mkdir":
		if err := ask("mkdir", "mkdir "+s("path"), risk.Medium, &actions.Preview{}); err != nil {
			return nil, err
		}
		return nil, os.Mkdir(s("path"), 0o755)
	case "fs.rename":
		return nil, os.Rename(s("path"), filepath.Join(filepath.Dir(s("path")), s("new_name")))
	case "fs.delete":
		var ps []string
		for _, p := range args["paths"].([]string) {
			ps = append(ps, p)
		}
		if err := ask("delete", fmt.Sprintf("删除 %s 上的 %s", server, strings.Join(ps, "、")), risk.High, &actions.Preview{Notes: []string{"删除后不能恢复（服务器上没有回收站）"}}); err != nil {
			return nil, &actions.Error{Code: "denied", Err: err}
		}
		for _, p := range ps {
			os.RemoveAll(p)
		}
		return nil, nil
	case "fs.upload":
		if err := ask("upload", "upload", risk.Medium, &actions.Preview{}); err != nil {
			return nil, err
		}
		return nil, f.transfer(ctx, c, "upload", s("local"), filepath.Join(s("remote_dir"), s("name")), b("overwrite"))
	case "fs.download":
		if err := ask("download", "download", risk.Medium, &actions.Preview{}); err != nil {
			return nil, err
		}
		return nil, f.transfer(ctx, c, "download", s("remote_path"), s("save_to"), b("overwrite"))
	case "fs.direct_check":
		f.mu.Lock()
		why, ok := f.direct[server+">"+s("to_server")]
		f.mu.Unlock()
		if !ok {
			why = server + " 用密码登录，无法直连"
		}
		if why == "" {
			return map[string]any{"available": true, "tool": "rsync"}, nil
		}
		return map[string]any{"available": false, "reason": why}, nil
	case "fs.copy":
		pv := &actions.Preview{CopyMode: "stream"}
		lvl := risk.Medium
		if s("mode") == "direct" {
			if !b("allow_agent_forward") {
				return nil, &actions.Error{Code: "bad_args", Err: fmt.Errorf("no consent")}
			}
			pv.CopyMode, pv.AlwaysAsk, pv.AgentForward, lvl = "direct", true, server, risk.High
		}
		err := c.Approve(ctx, actions.Request{Action: actions.Action{Domain: "fs", Op: "copy"}, Level: lvl, Describe: "copy", Preview: pv})
		f.mu.Lock()
		f.copies = append(f.copies, pv.CopyMode)
		f.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return nil, f.transfer(ctx, c, "copy", s("path"), filepath.Join(s("to_dir"), s("name")), b("overwrite"))
	}
	return nil, fmt.Errorf("unexpected %s", name)
}

// fmPump runs the updates of the app's goroutines and frames tt until cond holds.
func fmPump(t *testing.T, a *App, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	ch := updates[a]
	deadline := time.After(10 * time.Second)
	for !cond() {
		select {
		case fn := <-ch:
			fn()
			tt.Frame()
		case <-time.After(15 * time.Millisecond):
			tt.Frame()
		case <-deadline:
			t.Fatalf("timed out waiting for %s; texts: %q", what, tt.Texts())
		}
	}
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
}

// fmRig is the fixture with fake hosts, a home on this machine and no real windows.
func fmRig(t *testing.T) (*App, *fmFake, string) {
	a := fixture(t)
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	t.Cleanup(func() { newWindow = old })
	f := newFmFake(t, a, "tokyo-web-01", "fra-db-01", "hk-cn2-gia", "win-build")
	local := t.TempDir()
	t.Setenv("HOME", local)
	t.Setenv("USERPROFILE", local)
	oldTrash := fmTrash
	fmTrash = os.RemoveAll
	t.Cleanup(func() { fmTrash = oldTrash })
	return a, f, local
}

func fmWrite(t *testing.T, p, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fmLoaded(fw *fmWin) func() bool {
	return func() bool { return !fw.panes[0].loading && !fw.panes[1].loading }
}

// The card's button and its menu open the host's file window, in the main window beside the overview; a second click
// finds the same one; an offline host says why it cannot; another host's window takes its place.
func TestFmCardOpensWindow(t *testing.T) {
	a, f, _ := fmRig(t)
	opened := 0
	newWindow = func(o mygo.WindowOptions) *mygo.Window {
		if strings.Contains(o.Title, "文件") {
			opened++
		}
		return nil
	}
	fmWrite(t, filepath.Join(f.home("tokyo-web-01"), "index.html"), "hi")
	tt := ui.NewTester(a.View, 1300, 720)
	settle(tt)
	if err := tt.Click("文件传输（双栏文件窗口）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	fw := a.fm.wins["tokyo-web-01"]
	if fw == nil || opened != 0 || a.fm.dock != "tokyo-web-01" {
		t.Fatalf("not docked: %v windows opened %d, dock %q", a.fm.wins, opened, a.fm.dock)
	}
	a.openFiles("tokyo-web-01")
	if len(a.fm.wins) != 1 || a.fm.wins["tokyo-web-01"] != fw || opened != 0 {
		t.Error("a second window state for the same host")
	}
	a.openFiles("la-backup")
	if a.fm.wins["la-backup"] != nil || a.toastMsg == "" {
		t.Errorf("offline host opened: %q", a.toastMsg)
	}
	settle(tt)
	if why := a.fmBlocked("la-backup"); why == "" {
		t.Error("offline host not blocked")
	}
	// another host's window takes the place of the first, which is set aside, not closed
	a.openFiles("fra-db-01")
	if a.fm.dock != "fra-db-01" || a.fm.wins["fra-db-01"] == nil || a.fm.wins["tokyo-web-01"] != fw {
		t.Errorf("dock %q, windows %v", a.fm.dock, a.fm.wins)
	}
}

// Taken out into a window of its own, the file window stays that way for the next ones, until one is brought back in.
func TestFmWindowOfItsOwnAfterPopOut(t *testing.T) {
	a, _, _ := fmRig(t)
	opened := 0
	newWindow = func(o mygo.WindowOptions) *mygo.Window {
		if strings.Contains(o.Title, "文件") {
			opened++
		}
		return nil
	}
	a.openFiles("tokyo-web-01")
	fw := a.fm.wins["tokyo-web-01"]
	if a.fm.dock != "tokyo-web-01" || opened != 0 {
		t.Fatalf("not docked: %q %d", a.fm.dock, opened)
	}
	fw.popOut()
	if a.fm.dock != "" || !a.fm.popped || opened != 1 {
		t.Fatalf("after pop out: dock %q popped %v windows %d", a.fm.dock, a.fm.popped, opened)
	}
	a.openFiles("fra-db-01")
	if a.fm.dock != "" || opened != 2 {
		t.Errorf("the next one is not in a window of its own: dock %q windows %d", a.fm.dock, opened)
	}
	fw.dockIn()
	if a.fm.dock != "tokyo-web-01" || a.fm.popped {
		t.Errorf("after dock in: dock %q popped %v", a.fm.dock, a.fm.popped)
	}
}

// Two panes: the host on the left, this computer on the right; folders open, the right pane switches to another host.
func TestFmPanesBrowseAndSwitch(t *testing.T) {
	a, f, local := fmRig(t)
	h := f.home("tokyo-web-01")
	fmWrite(t, filepath.Join(h, "www", "index.html"), "<h1>")
	fmWrite(t, filepath.Join(h, "notes.txt"), "n")
	fmWrite(t, filepath.Join(h, ".bashrc"), "x")
	fmWrite(t, filepath.Join(local, "report.pdf"), "pdf")
	fmWrite(t, filepath.Join(f.home("fra-db-01"), "dump.sql"), "sql")
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	for _, s := range []string{"tokyo-web-01", "本机", "www", "notes.txt", "report.pdf"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q: %q", s, tt.Texts())
		}
	}
	if tt.HasText(".bashrc") {
		t.Error("hidden file shown")
	}
	shot(t, tt, "fm-light")
	// hidden files
	if err := tt.Click("显示隐藏文件"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(".bashrc") {
		t.Error("hidden file not shown after the toggle")
	}
	// open a folder (double click on the row)
	r, ok := tt.Find("www")
	if !ok {
		t.Fatal("no www row")
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	fmPump(t, a, tt, "www", func() bool { return fw.panes[0].path == filepath.Join(h, "www") && !fw.panes[0].loading })
	if !tt.HasText("index.html") {
		t.Errorf("folder not opened: %q", tt.Texts())
	}
	// back up with the toolbar
	if err := tt.Click("上一级"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "up", func() bool { return fw.panes[0].path == h && !fw.panes[0].loading })
	// the right pane to another host
	if err := tt.Click("切换"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("fra-db-01"); err != nil {
		t.Fatalf("%v: %q", err, tt.Menu())
	}
	fmPump(t, a, tt, "right switched", func() bool {
		return fw.panes[1].host == "fra-db-01" && !fw.panes[1].loading && len(fw.panes[1].entries) == 1
	})
	if !tt.HasText("dump.sql") {
		t.Errorf("right pane: %q", tt.Texts())
	}
	a.themeMode = ThemeDark
	tt.Frame()
	shot(t, tt, "fm-dark-two-hosts")
	a.themeMode = ThemeLight
}

// Copying: the arrow copies what is chosen to the other pane's folder through the queue; a name that is there asks
// what to do; a delete asks first.
func TestFmCopyConflictDelete(t *testing.T) {
	a, f, local := fmRig(t)
	h := f.home("tokyo-web-01")
	fmWrite(t, filepath.Join(h, "app.log"), strings.Repeat("l", 3000))
	fmWrite(t, filepath.Join(h, "site", "a.css"), "body{}")
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	left := fw.panes[0]
	left.sel.Add("app.log")
	left.sel.Add("site")
	tt.Frame()
	if !tt.HasText("已选 2 / 2 项 · 2.9 KB") {
		t.Errorf("selection footer: %q", tt.Texts())
	}
	if err := tt.Click("复制到右侧"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "downloads", func() bool { return len(fw.queue.tasks) == 2 && !fw.queue.active() })
	if b, _ := os.ReadFile(filepath.Join(local, "app.log")); len(b) != 3000 {
		t.Error("file not downloaded")
	}
	if b, _ := os.ReadFile(filepath.Join(local, "site", "a.css")); string(b) != "body{}" {
		t.Error("folder not downloaded")
	}
	fmPump(t, a, tt, "right refreshed", func() bool { return fw.panes[1].has("app.log") })
	shot(t, tt, "fm-queue-done")

	// again: both exist; keep both for the first and "the same for the rest"
	if err := tt.Click("复制到右侧"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "conflict", func() bool { return len(fw.asks) == 1 })
	if !tt.HasText("已有同名项") || !tt.HasText("其余 1 个冲突也这样处理") {
		t.Fatalf("conflict question: %q", tt.Texts())
	}
	shot(t, tt, "fm-conflict")
	if err := tt.Click("其余 1 个冲突也这样处理"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("保留两者"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "renamed copies", func() bool { return len(fw.queue.tasks) == 4 && !fw.queue.active() })
	for _, n := range []string{"app (1).log", "site (1)"} {
		if _, err := os.Stat(filepath.Join(local, n)); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	// the right pane uploads to the left: a conflict answered "overwrite"
	fmWrite(t, filepath.Join(local, "app.log"), "replaced")
	right := fw.panes[1]
	fmPump(t, a, tt, "right list", func() bool { return right.has("app (1).log") })
	right.sel.Clear()
	right.sel.Add("app.log")
	if err := tt.Click("复制到左侧"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "conflict 2", func() bool { return len(fw.asks) == 1 })
	if err := tt.Click("覆盖"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "upload", func() bool { return len(fw.queue.tasks) == 5 && !fw.queue.active() })
	if b, _ := os.ReadFile(filepath.Join(h, "app.log")); string(b) != "replaced" {
		t.Errorf("not overwritten: %q", b)
	}

	// delete on the server: asked in the window; "取消" keeps it
	left.sel.Clear()
	left.sel.Add("app.log")
	fw.deleteSel(left)
	fmPump(t, a, tt, "delete question", func() bool { return len(fw.asks) == 1 })
	if !tt.HasText("删除后不能恢复（服务器上没有回收站）") {
		t.Errorf("delete question: %q", tt.Texts())
	}
	shot(t, tt, "fm-delete-confirm")
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "denied", func() bool { return len(fw.asks) == 0 })
	time.Sleep(50 * time.Millisecond)
	fmPump(t, a, tt, "settled", func() bool { return true })
	if _, err := os.Stat(filepath.Join(h, "app.log")); err != nil {
		t.Error("deleted although cancelled")
	}
	fw.deleteSel(left)
	fmPump(t, a, tt, "delete question 2", func() bool { return len(fw.asks) == 1 })
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "deleted", func() bool {
		_, err := os.Stat(filepath.Join(h, "app.log"))
		return os.IsNotExist(err) && !left.has("app.log")
	})

	// a new folder on the server
	fw.newFolder(left)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("releases")
	tt.Key(0, ui.KeyEnter)
	fmPump(t, a, tt, "mkdir", func() bool { return left.has("releases") })
	// rename on this computer
	fw.rename(right, fmEntry{Name: "app (1).log", Kind: "file"})
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("old.log")
	tt.Key(0, ui.KeyEnter)
	fmPump(t, a, tt, "local rename", func() bool { return right.has("old.log") })
}

// A transfer is cancelled from the queue, retried, and the window's status shows in the main window's status bar.
func TestFmQueueCancelRetryAndStatus(t *testing.T) {
	a, f, local := fmRig(t)
	h := f.home("tokyo-web-01")
	fmWrite(t, filepath.Join(h, "big.iso"), strings.Repeat("x", 1<<16))
	f.gate = make(chan struct{})
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 660)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	fw.panes[0].sel.Add("big.iso")
	fw.copySel(0)
	fmPump(t, a, tt, "running", func() bool { return len(fw.queue.tasks) == 1 && fw.queue.tasks[0].done > 0 })
	if !tt.HasText("32.0 KB / 64.0 KB · 1.0 MB/s · 剩 1 秒") {
		t.Errorf("progress line: %q", tt.Texts())
	}
	shot(t, tt, "fm-queue-running")
	main := ui.NewTester(a.View, 1100, 720)
	settle(main)
	if !main.HasText("传输 1 · 50%") {
		t.Errorf("status bar: %q", main.Texts())
	}
	shot(t, main, "fm-statusbar")
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "cancelled", func() bool { return fw.queue.tasks[0].state == "cancelled" && !fw.queue.active() })
	if _, err := os.Stat(filepath.Join(local, "big.iso")); err == nil {
		t.Error("cancelled download is there")
	}
	close(f.gate)
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "retried", func() bool { return fw.queue.tasks[0].state == "done" })
	if err := tt.Click("清除已完成"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(fw.queue.tasks) != 0 {
		t.Error("finished tasks not cleared")
	}
}

// Files dragged from the system onto a card: the card says where they go, the drop asks for the folder (the home by
// default, recent folders, a browser) and queues the uploads; an offline host says it cannot take them.
func TestFmDropOnCard(t *testing.T) {
	a, f, local := fmRig(t)
	h := f.home("tokyo-web-01")
	os.MkdirAll(filepath.Join(h, "srv", "www"), 0o755)
	fmWrite(t, filepath.Join(h, "deploy.sh"), "old")
	fmWrite(t, filepath.Join(local, "deploy.sh"), "#!/bin/sh\necho new\n")
	fmWrite(t, filepath.Join(local, "assets", "logo.svg"), "<svg/>")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	r := a.rects["tokyo-web-01"]
	if r.W == 0 {
		t.Fatal("no card rect")
	}
	if !tt.DropFiles(r.X+r.W/2, r.Y+r.H/2, filepath.Join(local, "deploy.sh"), filepath.Join(local, "assets")) {
		t.Fatal("the card did not take the files")
	}
	fmPump(t, a, tt, "drop dialog", func() bool { return a.fm.drop != nil && !a.fm.drop.loading })
	d := a.fm.drop
	if d.host != "tokyo-web-01" || d.dir != h || len(d.items) != 2 {
		t.Fatalf("dialog %+v", d)
	}
	for _, s := range []string{"上传到 tokyo-web-01", "deploy.sh", "文件夹 · 1 个文件 · 6 B", "共 2 项 · 25 B"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q: %q", s, tt.Texts())
		}
	}
	shot(t, tt, "fm-drop-dialog")
	// browse into srv/www and choose it
	if err := tt.Click("浏览…"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "browser", func() bool { return !d.bload && len(d.bents) > 0 })
	if err := tt.Click("srv"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "srv", func() bool { return !d.bload && d.bpath == filepath.Join(h, "srv") })
	if err := tt.Click("选这里"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if d.dir != filepath.Join(h, "srv") {
		t.Errorf("dir %q", d.dir)
	}
	// back to the home, where deploy.sh exists: the conflict choice appears
	d.dir = h
	if err := tt.Click("上传"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "conflict", func() bool { return !d.busy && len(d.conf) == 1 })
	if !tt.HasText("目标文件夹里已经有同名的 deploy.sh") {
		t.Errorf("conflict: %q", tt.Texts())
	}
	shot(t, tt, "fm-drop-conflict")
	if err := tt.Click("覆盖"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("继续上传"); err != nil {
		t.Fatal(err)
	}
	fw := a.fm.wins["tokyo-web-01"]
	fmPump(t, a, tt, "uploads", func() bool { return a.fm.drop == nil && fw != nil && len(fw.queue.tasks) == 2 && !fw.queue.active() })
	if b, _ := os.ReadFile(filepath.Join(h, "deploy.sh")); !strings.Contains(string(b), "new") {
		t.Errorf("not uploaded: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(h, "assets", "logo.svg")); string(b) != "<svg/>" {
		t.Error("folder not uploaded")
	}
	if rec := a.fmRecent("tokyo-web-01"); len(rec) != 1 || rec[0] != h {
		t.Errorf("recent %v", rec)
	}

	// the next drop offers the folder as recent
	tt.DropFiles(r.X+r.W/2, r.Y+r.H/2, filepath.Join(local, "deploy.sh"))
	fmPump(t, a, tt, "second dialog", func() bool { return a.fm.drop != nil && !a.fm.drop.loading })
	if !tt.HasText("最近：") {
		t.Errorf("no recent folders: %q", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// offline host
	ro := a.rects["la-backup"]
	tt.DropFiles(ro.X+ro.W/2, ro.Y+ro.H/2, filepath.Join(local, "deploy.sh"))
	tt.Frame()
	if a.fm.drop == nil || a.fm.drop.blocked == "" || !tt.HasText("主机离线，无法浏览文件，现在不能上传。") {
		t.Errorf("offline drop: %q", tt.Texts())
	}
	shot(t, tt, "fm-drop-offline")
}

// The window at a narrow width shows one pane with a switch, at text size 1.3 and in the dark theme.
func TestFmNarrowZoomDark(t *testing.T) {
	a, f, local := fmRig(t)
	fmWrite(t, filepath.Join(f.home("win-build"), "setup.exe"), "MZ")
	fmWrite(t, filepath.Join(local, "a.txt"), "a")
	fw := a.fmGet("tokyo-web-01")
	fmWrite(t, filepath.Join(f.home("tokyo-web-01"), "very-long-file-name-of-a-release-archive-2026-11-17.tar.gz"), "x")
	tt := ui.NewTester(fw.view, 560, 640)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	if !tt.HasText("very-long-file-name-of-a-release-archive-2026-11-17.tar.gz") || tt.HasText("a.txt") {
		t.Errorf("narrow shows the left pane only: %q", tt.Texts())
	}
	shot(t, tt, "fm-narrow")
	if err := tt.Click("本机"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("a.txt") {
		t.Errorf("the switch did not show the right pane: %q", tt.Texts())
	}
	a.textScale = 1.3
	a.themeMode = ThemeDark
	tt.SetSize(1100, 700)
	tt.Frame()
	fw.panes[0].sel.Add("very-long-file-name-of-a-release-archive-2026-11-17.tar.gz")
	tt.Frame()
	shot(t, tt, "fm-zoom13-dark")
	tt.SetSize(600, 700)
	tt.Frame()
	shot(t, tt, "fm-zoom13-narrow")
	a.textScale = 1
	a.themeMode = ThemeLight
}

func TestFmCrumbsAndNames(t *testing.T) {
	cs := fmCrumbs("/var/www/html", false)
	if len(cs) != 4 || cs[0].path != "/" || cs[3].path != "/var/www/html" || cs[2].label != "www" {
		t.Errorf("posix %+v", cs)
	}
	cs = fmCrumbs(`C:\Users\a`, true)
	if len(cs) != 4 || cs[0].path != "/" || cs[1].path != `C:\` || cs[3].path != `C:\Users\a` {
		t.Errorf("windows %+v", cs)
	}
	has := func(s string) bool { return s == "a (1).txt" }
	if n := fmFreeName(has, "a.txt", false); n != "a (2).txt" {
		t.Errorf("free name %q", n)
	}
	if n := fmFreeName(func(string) bool { return false }, "site.v2", true); n != "site.v2 (1)" {
		t.Errorf("dir name %q", n)
	}
	if fmJoin("/", "x", false, false) != "/x" || fmJoin(`C:\a`, "b", false, true) != `C:\a\b` || fmJoin("/", "C:", false, true) != `C:\` {
		t.Error("join")
	}
}

// A copy between two servers asks how to send it: through this computer by default; "server direct" only when the
// check allows it (else greyed with the reason), and only after the user agrees to forward the agent.
func TestFmCopyDirectChoice(t *testing.T) {
	a, f, _ := fmRig(t)
	h := f.home("tokyo-web-01")
	fmWrite(t, filepath.Join(h, "backup.tar"), strings.Repeat("b", 5000))
	f.direct = map[string]string{"tokyo-web-01>hk-cn2-gia": "", "tokyo-web-01>fra-db-01": "fra-db-01 用密码登录，无法直连"}
	fw := a.fmGet("tokyo-web-01")
	tt := ui.NewTester(fw.view, 1100, 700)
	fmPump(t, a, tt, "panes", fmLoaded(fw))
	right := func(host string) {
		fw.panes[1] = newPane(fw, 1, host)
		fw.panes[1].load("")
		fmPump(t, a, tt, "right "+host, fmLoaded(fw))
	}
	copyOnce := func() {
		fw.panes[0].sel.Clear()
		fw.panes[0].sel.Add("backup.tar")
		tt.Frame()
		if err := tt.Click("复制到右侧"); err != nil {
			t.Fatal(err)
		}
		fmPump(t, a, tt, "copy question", func() bool { return fw.copyAsk != nil && !fw.copyAsk.checking })
	}

	// not possible: greyed, with the reason; the stream copy goes on
	right("fra-db-01")
	copyOnce()
	if !tt.HasText("经本机中转（默认）") || !tt.HasText("服务器直连（更快）") || !tt.HasText("fra-db-01 用密码登录，无法直连") {
		t.Fatalf("question: %q", tt.Texts())
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	shot(t, tt, "fm-direct-unavailable")
	if err := tt.Click("服务器直连（更快）"); err == nil {
		tt.Frame()
	}
	if fw.copyAsk.mode != "stream" {
		t.Error("an unavailable direct copy could be chosen")
	}
	if err := tt.Click("复制"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "stream copy", func() bool { return len(fw.queue.tasks) == 1 && !fw.queue.active() })
	if _, err := os.Stat(filepath.Join(f.home("fra-db-01"), "backup.tar")); err != nil {
		t.Error("not copied")
	}

	// possible: choosing it shows the agreement; "复制" waits for it
	right("hk-cn2-gia")
	copyOnce()
	if !tt.HasText("tokyo-web-01 用 rsync 直接发给 hk-cn2-gia，数据不经过本机，通常更快。") {
		t.Fatalf("available: %q", tt.Texts())
	}
	if err := tt.Click("服务器直连（更快）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fw.copyAsk.mode != "direct" || !tt.HasText("本次传输临时把 SSH agent 转发给 tokyo-web-01") {
		t.Fatalf("direct chosen: %q", tt.Texts())
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	shot(t, tt, "fm-direct-consent-light")
	if err := tt.Click("复制"); err == nil {
		tt.Frame()
	}
	if fw.copyAsk == nil || len(fw.queue.tasks) != 1 {
		t.Fatal("copied without the agreement")
	}
	if err := tt.Click("本次传输临时把 SSH agent 转发给 tokyo-web-01"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.themeMode = ThemeDark
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	shot(t, tt, "fm-direct-consent-dark")
	a.themeMode = ThemeLight
	if err := tt.Click("复制"); err != nil {
		t.Fatal(err)
	}
	fmPump(t, a, tt, "direct copy", func() bool { return len(fw.queue.tasks) == 2 && !fw.queue.active() })
	last := fw.queue.tasks[1]
	if !last.direct || last.args["mode"] != "direct" || last.args["allow_agent_forward"] != true || last.state != "done" {
		t.Errorf("direct task: %+v %v", last.args, last.state)
	}
	if len(fw.asks) != 0 {
		t.Error("the agreed direct copy was asked again")
	}
	f.mu.Lock()
	copies := append([]string(nil), f.copies...)
	f.mu.Unlock()
	if strings.Join(copies, ",") != "stream,direct" {
		t.Errorf("copies %v", copies)
	}
	if !tt.HasText("直连") {
		t.Errorf("queue row: %q", tt.Texts())
	}
	shot(t, tt, "fm-direct-queue")
	// the check is remembered for a while: no second fs.direct_check for the same pair
	f.mu.Lock()
	n := 0
	for _, c := range f.calls {
		if c == "fs.direct_check" {
			n++
		}
	}
	f.mu.Unlock()
	copyOnce()
	f.mu.Lock()
	m := 0
	for _, c := range f.calls {
		if c == "fs.direct_check" {
			m++
		}
	}
	f.mu.Unlock()
	if m != n {
		t.Errorf("checked again: %d -> %d", n, m)
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fw.copyAsk != nil {
		t.Error("cancel")
	}
}
