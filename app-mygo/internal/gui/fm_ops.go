package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

// Setting keys of the file windows (interface memory: RegisterNotOpen in internal/actions/fs.go).
const (
	keyFmRecent = "fm.recent"  // JSON: host id -> the folders uploads went to, most recent first
	keyFmHidden = "fm.hidden"  // "true": the panes show hidden files
	keyFmLast   = "fm.lastdir" // JSON: host id ("@local" = this computer) -> the folder its pane showed last
)

// fmLastKey is the key of a host in fm.lastdir.
func fmLastKey(host string) string {
	if host == "" {
		return "@local"
	}
	return host
}

// fmLastDir is the folder a pane of the host showed last ("" = none: the home folder).
func (a *App) fmLastDir(host string) string {
	if !a.fm.lastRead {
		a.fm.lastRead = true
		a.fm.last = map[string]string{}
		if a.Core != nil && a.Core.Store != nil {
			_ = json.Unmarshal([]byte(a.Core.Store.Setting(context.Background(), keyFmLast, "{}")), &a.fm.last)
		}
	}
	return a.fm.last[fmLastKey(host)]
}

// fmSaveLastDir remembers the folder a pane of the host shows, for the next time its window opens.
func (a *App) fmSaveLastDir(host, dir string) {
	if dir == "" || a.fmLastDir(host) == dir {
		return
	}
	a.fm.last[fmLastKey(host)] = dir
	if a.Core != nil && a.Core.Store != nil {
		b, _ := json.Marshal(a.fm.last)
		_ = a.Core.Store.SetSetting(context.Background(), keyFmLast, string(b))
	}
}

func (a *App) fmHiddenSetting() bool {
	if a.Core == nil || a.Core.Store == nil {
		return false
	}
	return a.Core.Store.Setting(context.Background(), keyFmHidden, "false") == "true"
}

func (a *App) fmSaveHidden(on bool) {
	if a.Core == nil || a.Core.Store == nil {
		return
	}
	_ = a.Core.Store.SetSetting(context.Background(), keyFmHidden, fmt.Sprint(on))
}

// fmRecent is the folders uploads to a host went to.
func (a *App) fmRecent(id string) []string {
	if !a.fm.recentRead {
		a.fm.recentRead = true
		a.fm.recent = map[string][]string{}
		if a.Core != nil && a.Core.Store != nil {
			_ = json.Unmarshal([]byte(a.Core.Store.Setting(context.Background(), keyFmRecent, "{}")), &a.fm.recent)
		}
	}
	return a.fm.recent[id]
}

func (a *App) fmRemember(id, dir string) {
	list := []string{dir}
	for _, d := range a.fmRecent(id) {
		if d != dir && len(list) < 5 {
			list = append(list, d)
		}
	}
	a.fm.recent[id] = list
	if a.Core != nil && a.Core.Store != nil {
		b, _ := json.Marshal(a.fm.recent)
		_ = a.Core.Store.SetSetting(context.Background(), keyFmRecent, string(b))
	}
}

// fmItem is one thing to copy: the entry, the name it gets, and whether it replaces what is there.
type fmItem struct {
	e         fmEntry
	name      string
	overwrite bool
}

// fmFreeName is "name (1).ext", "name (2).ext" … that has() does not know.
func fmFreeName(has func(string) bool, name string, dir bool) string {
	stem, ext := name, ""
	if !dir {
		if i := strings.LastIndexByte(name, '.'); i > 0 {
			stem, ext = name[:i], name[i:]
		}
	}
	for i := 1; ; i++ {
		n := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		if !has(n) || i > 9999 {
			return n
		}
	}
}

// resolve asks about the names that exist in the destination, then hands over what to copy (nothing when the user
// cancelled).
func (fw *fmWin) resolve(es []fmEntry, has func(string) bool, where string, done func([]fmItem)) {
	var out []fmItem
	var conf []fmEntry
	for _, e := range es {
		if has(e.Name) {
			conf = append(conf, e)
		} else {
			out = append(out, fmItem{e, e.Name, false})
		}
	}
	taken := map[string]bool{}
	hasAny := func(n string) bool { return has(n) || taken[n] }
	apply := func(e fmEntry, v fmAnswer) {
		switch v {
		case fmOverwrite:
			out = append(out, fmItem{e, e.Name, true})
		case fmRename:
			n := fmFreeName(hasAny, e.Name, e.dir())
			taken[n] = true
			out = append(out, fmItem{e, n, false})
		}
	}
	var step func(i int, all fmAnswer, useAll bool)
	step = func(i int, all fmAnswer, useAll bool) {
		if i == len(conf) {
			done(out)
			return
		}
		e := conf[i]
		if useAll {
			apply(e, all)
			step(i+1, all, true)
			return
		}
		kind := tr("文件")
		if e.dir() {
			kind = tr("文件夹")
		}
		q := &fmAsk{title: tr("已有同名项"), text: fmt.Sprintf(tr("%s 里已经有名为「%s」的%s。"), where, e.Name, kind), conflict: true, more: len(conf) - i - 1}
		if e.dir() {
			q.notes = []string{tr("文件夹选「覆盖」是合并：同名文件被替换，其余保留")}
		}
		fw.askNow(q, func(v fmAnswer, a bool) {
			if v == fmNo {
				done(nil)
				return
			}
			apply(e, v)
			step(i+1, v, a)
		})
	}
	step(0, 0, false)
}

// copySel copies what is chosen in a pane to the folder of the other pane.
func (fw *fmWin) copySel(from int) {
	src := fw.panes[from]
	if src.drives() {
		return // a whole drive is not copied
	}
	var names []string
	for _, e := range src.chosen() {
		names = append(names, e.Name)
	}
	fw.copyNames(src, fw.panes[1-from], names)
}

func (fw *fmWin) copyNames(src, dst *fmPane, names []string) {
	if len(names) == 0 {
		return
	}
	if src.local() && dst.local() {
		fw.say(tr("两侧都是本机：请把右栏切换到一台主机"))
		return
	}
	if src.drives() {
		return
	}
	if dst.drives() {
		fw.say(tr("「此电脑」里只有盘符，不能放文件：先打开一个盘"))
		return
	}
	if dst.path == "" || dst.err != "" && len(dst.entries) == 0 {
		fw.say(tr("目标一侧还没有打开文件夹"))
		return
	}
	var es []fmEntry
	for _, n := range names {
		for _, e := range src.entries {
			if e.Name == n {
				es = append(es, e)
			}
		}
	}
	srcDir, dstDir, dstHost := src.path, dst.path, dst.host
	where := fmt.Sprintf("%s %s", dst.title(), dst.path)
	run := func(direct bool) {
		fw.resolve(es, dst.has, where, func(items []fmItem) {
			for _, it := range items {
				t := fw.taskFor(src, dst, srcDir, dstDir, dstHost, it)
				if direct && t.op == "copy" {
					t.direct = true
					t.args["mode"], t.args["allow_agent_forward"] = "direct", true
				}
				fw.enqueue(t)
			}
		})
	}
	if src.local() || dst.local() || len(es) == 0 {
		run(false)
		return
	}
	// between two servers: how to send it
	fw.askCopyMode(src, dst, len(es), run)
}

// taskFor is the transfer of one item between two panes.
func (fw *fmWin) taskFor(src, dst *fmPane, srcDir, dstDir, dstHost string, it fmItem) *fmTask {
	a := fw.app
	t := &fmTask{name: it.name, dir: it.e.dir(), destHost: dstHost, destDir: dstDir}
	srcPath := fmJoin(srcDir, it.e.Name, src.local(), src.win)
	dstPath := fmJoin(dstDir, it.name, dst.local(), dst.win)
	t.from = fmWhere(a, src.host, srcPath)
	t.to = fmWhere(a, dst.host, dstPath)
	switch {
	case src.local():
		t.op, t.action = "upload", "fs.upload"
		t.args = map[string]any{"server": a.fmAlias(dst.host), "local": srcPath, "remote_dir": dstDir, "name": it.name, "overwrite": it.overwrite}
	case dst.local():
		t.op, t.action = "download", "fs.download"
		t.args = map[string]any{"server": a.fmAlias(src.host), "remote_path": srcPath, "save_to": dstPath, "overwrite": it.overwrite}
	default:
		t.op, t.action = "copy", "fs.copy"
		t.args = map[string]any{"server": a.fmAlias(src.host), "path": srcPath, "to_server": a.fmAlias(dst.host), "to_dir": dstDir, "name": it.name, "overwrite": it.overwrite}
	}
	if !it.e.dir() {
		t.total = it.e.Size
	}
	return t
}

func fmJoin(dir, name string, local, win bool) string {
	if local {
		if win && dir == "/" {
			return name + `\`
		}
		return filepath.Join(dir, name)
	}
	if win {
		if dir == "/" {
			return name + `\`
		}
		return strings.TrimRight(dir, `\/`) + `\` + name
	}
	if dir == "/" {
		return "/" + name
	}
	return dir + "/" + name
}

func fmWhere(a *App, host, p string) string {
	if host == "" {
		return tr("本机") + " " + p
	}
	return a.fmAlias(host) + ":" + p
}

// dropLocal: files dragged from the system's file manager onto a pane. A server's pane uploads them into its folder;
// this computer's pane has nothing to do (they are here already).
func (fw *fmWin) dropLocal(p *fmPane, paths []string) {
	if p.local() {
		fw.say(tr("拖到右侧主机或左栏即可上传；本机的文件不需要再复制到本机"))
		return
	}
	if p.drives() {
		fw.say(tr("「此电脑」里只有盘符，不能放文件：先打开一个盘"))
		return
	}
	if p.path == "" {
		fw.say(tr("目标一侧还没有打开文件夹"))
		return
	}
	var es []fmEntry
	for _, lp := range paths {
		fi, err := os.Stat(lp)
		if err != nil {
			continue
		}
		e := fmEntry{Name: filepath.Base(lp), Kind: "file", Size: fi.Size()}
		if fi.IsDir() {
			e.Kind = "dir"
		}
		es = append(es, e)
	}
	byName := map[string]string{}
	for _, lp := range paths {
		byName[filepath.Base(lp)] = filepath.Dir(lp)
	}
	dstDir, dstHost := p.path, p.host
	fw.resolve(es, p.has, fmt.Sprintf("%s %s", p.title(), p.path), func(items []fmItem) {
		for _, it := range items {
			fw.enqueue(fw.uploadTask(dstHost, dstDir, filepath.Join(byName[it.e.Name], it.e.Name), it))
		}
	})
}

// uploadTask uploads one local file or folder into a folder of a host.
func (fw *fmWin) uploadTask(host, dir, local string, it fmItem) *fmTask {
	a := fw.app
	win := false
	if s, ok := a.Core.Server(host); ok {
		win = s.OSFamily == "windows"
	}
	t := &fmTask{op: "upload", action: "fs.upload", name: it.name, dir: it.e.dir(), destHost: host, destDir: dir,
		from: fmWhere(a, "", local), to: fmWhere(a, host, fmJoin(dir, it.name, false, win))}
	t.args = map[string]any{"server": a.fmAlias(host), "local": local, "remote_dir": dir, "name": it.name, "overwrite": it.overwrite}
	if !it.e.dir() {
		t.total = it.e.Size
	}
	return t
}

// newFolder asks for a name and makes the folder in the pane's folder.
// The new folder shows in the pane at once (a server's listing takes a second or more); the listing read after the
// operation then replaces it, and takes it away again when the operation failed.
func (fw *fmWin) newFolder(p *fmPane) {
	if p.path == "" || p.drives() {
		return
	}
	dir := p.path
	fw.input = &fmInput{title: tr("新建文件夹"), label: tr("文件夹名称"), value: tr("新建文件夹"), ok: func(name string) string {
		if p.has(name) && p.path == dir {
			return tr("已有同名项")
		}
		if p.local() {
			if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
				return fmLocalWhy(err)
			}
			p.added(dir, fmEntry{Name: name, Kind: "dir", mt: time.Now()})
			p.refresh()
			return ""
		}
		p.added(dir, fmEntry{Name: name, Kind: "dir", mt: time.Now(), pending: true})
		target := fmJoin(dir, name, false, p.win)
		alias := fw.app.fmAlias(p.host)
		go func() {
			_, err := fw.app.fmCall(context.Background(), fw.caller(nil), "fs.mkdir", map[string]any{"server": alias, "path": target})
			fw.update(func() {
				if err != nil {
					fw.say(tr("新建文件夹失败：") + fmErrText(err))
				}
				if p.path == dir {
					p.refresh()
				}
			})
		}()
		return ""
	}}
}

// rename asks for a new name.
func (fw *fmWin) rename(p *fmPane, e fmEntry) {
	if p.drives() {
		return
	}
	dir := p.path
	fw.input = &fmInput{title: fmt.Sprintf(tr("重命名「%s」"), e.Name), label: tr("新名称"), value: e.Name, ok: func(name string) string {
		if name == e.Name {
			return ""
		}
		if p.has(name) && p.path == dir {
			return tr("已有同名项")
		}
		if p.local() {
			to := filepath.Join(dir, name)
			if _, err := os.Lstat(to); err == nil {
				return tr("已有同名项")
			}
			if err := os.Rename(filepath.Join(dir, e.Name), to); err != nil {
				return fmLocalWhy(err)
			}
			p.renamed(dir, e.Name, name)
			p.refresh()
			return ""
		}
		p.renamed(dir, e.Name, name)
		from := fmJoin(dir, e.Name, false, p.win)
		alias := fw.app.fmAlias(p.host)
		go func() {
			_, err := fw.app.fmCall(context.Background(), fw.caller(nil), "fs.rename", map[string]any{"server": alias, "path": from, "new_name": name})
			fw.update(func() {
				if err != nil {
					fw.say(tr("重命名失败：") + fmErrText(err))
				}
				if p.path == dir {
					p.refresh()
				}
			})
		}()
		return ""
	}}
}

// deleteSel deletes what is chosen in a pane: on a server through fs.delete (whose confirmation is asked in the
// window), on this computer into the recycle bin after a confirmation.
func (fw *fmWin) deleteSel(p *fmPane) {
	ch := p.chosen()
	if len(ch) == 0 || p.drives() {
		return
	}
	dir := p.path
	var paths, names []string
	folders := false
	for _, e := range ch {
		paths = append(paths, fmJoin(dir, e.Name, p.local(), p.win))
		names = append(names, e.Name)
		folders = folders || e.dir()
	}
	list := strings.Join(names[:min(len(names), 5)], tr("、"))
	if len(names) > 5 {
		list += fmt.Sprintf(tr(" 等 %d 项"), len(names))
	}
	if !p.local() {
		alias := fw.app.fmAlias(p.host)
		c := fw.caller(nil)
		// the window's own question: it knows which of the items are folders (the action does not look)
		c.Approve = func(ctx context.Context, r actions.Request) error {
			q := fmAskFromRequest(r)
			shown := list
			if r.Preview != nil && r.Preview.RemotePath != "" {
				shown = r.Preview.RemotePath
			}
			q.text = fmDeleteText(alias, shown, folders)
			if err := fw.ask(ctx, q); err != nil {
				return err
			}
			fw.update(func() { p.removed(dir, names) }) // gone from the list as soon as it is agreed
			return nil
		}
		go func() {
			_, err := fw.app.fmCall(context.Background(), c, "fs.delete", map[string]any{"server": alias, "paths": paths})
			fw.update(func() {
				if err != nil && actions.Code(err) != "denied" {
					fw.say(tr("删除失败：") + fmErrText(err))
				}
				if p.path == dir {
					p.sel.Clear()
					p.refresh()
				}
			})
		}()
		return
	}
	q := &fmAsk{title: tr("移到回收站"), text: fmt.Sprintf(tr("把本机的 %s 移到回收站？"), list), yes: tr("移到回收站"), danger: true}
	for _, lp := range paths {
		if why := fmSensitiveLocal(lp); why != "" {
			q.notes = append(q.notes, fmt.Sprintf(tr("%s 是密钥或凭据类文件：%s"), filepath.Base(lp), why))
		}
	}
	fw.askNow(q, func(v fmAnswer, _ bool) {
		if v != fmYes {
			return
		}
		var failed []string
		for _, lp := range paths {
			if err := fmTrash(lp); err != nil {
				failed = append(failed, filepath.Base(lp)+"："+fmLocalWhy(err))
			}
		}
		if len(failed) > 0 {
			fw.say(tr("没能移到回收站：") + strings.Join(failed, "；"))
		}
		p.sel.Clear()
		p.removed(dir, names)
		p.refresh()
	})
}

// fmDeleteText is the question of a delete on a server: "including everything in them" only when folders are among
// the items.
func fmDeleteText(alias, list string, folders bool) string {
	if folders {
		return fmt.Sprintf(tr("删除 %s 上的 %s（包括文件夹里的全部内容）"), alias, list)
	}
	return fmt.Sprintf(tr("删除 %s 上的 %s"), alias, list)
}

// fmTrash moves a local file to the recycle bin; tests replace it.
var fmTrash = func(p string) error { return mygo.Shell.TrashItem(p) }

// --- transfer queue

// fmTask is one transfer of the queue.
type fmTask struct {
	id       int
	op       string // upload, download, copy
	name     string
	dir      bool
	from, to string // shown: "host:/path" or "本机 /path"
	action   string
	args     map[string]any
	destHost string // where the result lands: the panes showing destDir of destHost are read again
	direct   bool   // a copy between servers sent directly (the user agreed to forward an agent for it)
	destDir  string

	state       string // queued, running, done, failed, cancelled
	err         string
	done, total int64
	speed       float64
	cancel      context.CancelFunc
	started     time.Time
	ended       time.Time
}

// fmQueue is the transfers of one window; at most fmParallel run at once.
type fmQueue struct {
	tasks  []*fmTask
	hidden bool // the panel is folded
}

const fmParallel = 2

func (q *fmQueue) active() bool {
	for _, t := range q.tasks {
		if t.state == "queued" || t.state == "running" {
			return true
		}
	}
	return false
}

func (q *fmQueue) counts() (running, queued, failed, done int) {
	for _, t := range q.tasks {
		switch t.state {
		case "running":
			running++
		case "queued":
			queued++
		case "failed":
			failed++
		case "done":
			done++
		}
	}
	return
}

func (fw *fmWin) enqueue(t *fmTask) {
	fw.app.fm.nextID++
	t.id, t.state = fw.app.fm.nextID, "queued"
	fw.queue.tasks = append(fw.queue.tasks, t)
	fw.queue.hidden = false
	fw.pump()
}

// pump starts queued transfers while fewer than fmParallel run.
func (fw *fmWin) pump() {
	running, _, _, _ := fw.queue.counts()
	for _, t := range fw.queue.tasks {
		if running >= fmParallel {
			break
		}
		if t.state == "queued" {
			fw.start(t)
			running++
		}
	}
	fw.invalidate()
}

func (fw *fmWin) start(t *fmTask) {
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel, t.state, t.started, t.err, t.done, t.speed = cancel, "running", time.Now(), "", 0, 0
	c := fw.callerAgreed(func(p actions.Progress) {
		if p.Note != "" || p.State != "running" {
			return
		}
		fw.update(func() {
			if t.state == "running" {
				t.done, t.speed = p.Done, p.Speed
				if p.Total > 0 {
					t.total = p.Total
				}
			}
		})
	}, t.direct)
	go func() {
		defer cancel()
		_, err := fw.app.fmCall(ctx, c, t.action, t.args)
		fw.update(func() { fw.finish(t, err) })
	}()
}

func (fw *fmWin) finish(t *fmTask, err error) {
	t.ended = time.Now()
	switch {
	case err == nil:
		t.state = "done"
		if t.total > 0 {
			t.done = t.total
		}
	case actions.Code(err) == "cancelled" || t.state == "cancelled":
		t.state = "cancelled"
	case actions.Code(err) == "denied":
		t.state, t.err = "cancelled", fmErrText(err)
	default:
		t.state, t.err = "failed", fmErrText(err)
	}
	for _, p := range fw.panes {
		if p != nil && p.host == t.destHost && p.path == t.destDir {
			p.refresh()
		}
	}
	fw.pump()
	if !fw.queue.active() {
		running, _, failed, done := fw.queue.counts()
		_ = running
		if !fw.shown() {
			a := fw.app
			msg := fmt.Sprintf(tr("%s 的传输已完成：%d 项成功"), a.fmAlias(fw.hostID), done)
			if failed > 0 {
				msg += fmt.Sprintf(tr("，%d 项失败"), failed)
			}
			a.toastMsg = msg
		}
	}
}

func (fw *fmWin) cancelTask(t *fmTask) {
	switch t.state {
	case "running":
		t.state = "cancelled"
		if t.cancel != nil {
			t.cancel()
		}
	case "queued":
		t.state, t.ended = "cancelled", time.Now()
		fw.pump()
	}
}

func (fw *fmWin) retry(t *fmTask) {
	t.state, t.err, t.done = "queued", "", 0
	fw.queue.hidden = false
	fw.pump()
}

func (fw *fmWin) clearFinished() {
	var keep []*fmTask
	for _, t := range fw.queue.tasks {
		if t.state == "queued" || t.state == "running" || t.state == "failed" {
			keep = append(keep, t)
		}
	}
	fw.queue.tasks = keep
}

// clearFailed drops the failed transfers from the queue (the finished and the running ones stay).
func (fw *fmWin) clearFailed() {
	var keep []*fmTask
	for _, t := range fw.queue.tasks {
		if t.state != "failed" {
			keep = append(keep, t)
		}
	}
	fw.queue.tasks = keep
}

// fmEta is the time left of a transfer, "" when unknown.
func fmEta(t *fmTask) string {
	if t.speed <= 1 || t.total <= 0 || t.done >= t.total {
		return ""
	}
	s := time.Duration(float64(t.total-t.done)/t.speed) * time.Second
	switch {
	case s < time.Minute:
		return fmt.Sprintf(tr("剩 %d 秒"), int(s.Seconds())+1)
	case s < time.Hour:
		return fmt.Sprintf(tr("剩 %d 分钟"), int(s.Minutes())+1)
	}
	return fmt.Sprintf(tr("剩 %.1f 小时"), s.Hours())
}
