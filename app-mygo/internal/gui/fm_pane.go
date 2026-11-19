package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// fmEntry is one row of a pane: what fs.list returns for a server, or what this computer's folder holds.
type fmEntry struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // file, dir, link, other
	Size    int64  `json:"size"`
	MTime   string `json:"mtime"`
	Mode    string `json:"mode"`
	Owner   string `json:"owner"`
	Target  string `json:"target"`
	LinkDir bool   `json:"link_dir"`
	Broken  bool   `json:"broken"`
	Hidden  bool   `json:"hidden"`
	mt      time.Time
	pending bool // shown before the server confirmed it (a folder being made or renamed); the next listing replaces it
}

func (e fmEntry) dir() bool { return e.Kind == "dir" || e.Kind == "link" && e.LinkDir }

// fmPane is one side of the window: a folder of a host ("" = this computer).
type fmPane struct {
	fw      *fmWin
	side    int
	host    string // host id, "" = this computer
	path    string // the folder shown ("/" on Windows = the drives)
	home    string
	win     bool // Windows paths
	entries []fmEntry
	rows    []fmEntry // entries as shown: hidden ones left out, sorted, folders first
	dirty   bool
	loading bool
	listed  string // the folder of the last listing that arrived: refreshing it shows what is known, not a spinner
	err     string
	seq     int
	want    string // the folder the load in flight asked for
	restore bool   // the load in flight is the remembered folder: when it fails, the home folder is shown instead
	trunc   bool
	width   float32 // the pane's width in this frame (columns that do not fit are left out)

	// list is replaced, not cleared, when the folder changes: the toolkit may still hold a press on one of the old rows
	// (a double click opens the folder with the button down), and that press reads this state's frame in the frames
	// that follow. A state zeroed in place made it a nil pointer and ended the application.
	list    *ui.ListState
	sel     ui.Selection[string]
	cur     int
	sort    ui.SortOrder
	hidden  bool
	editing bool
	edit    string
	crumbAt string         // the path the path bar was scrolled to the end of (once per path: the wheel can scroll back)
	crumbSc ui.ScrollState // where the path bar is scrolled
	focusMe bool
}

func newPane(fw *fmWin, side int, host string) *fmPane {
	p := &fmPane{fw: fw, side: side, host: host, cur: -1, sort: ui.SortOrder{Column: "name"}, list: new(ui.ListState)}
	p.hidden = fw.app.fmHiddenSetting()
	p.setHost(host)
	return p
}

func (p *fmPane) local() bool { return p.host == "" }

func (p *fmPane) setHost(host string) {
	p.host = host
	p.win = runtime.GOOS == "windows"
	if host != "" {
		if s, ok := p.fw.app.Core.Server(host); ok {
			p.win = s.OSFamily == "windows"
		}
	}
}

// title is the pane's name: the host's alias, or "本机".
func (p *fmPane) title() string {
	if p.local() {
		return tr("本机")
	}
	return p.fw.app.fmAlias(p.host)
}

// start shows the folder last shown for the pane's host (fmLastDir), or the home folder.
func (p *fmPane) start() {
	if dir := p.fw.app.fmLastDir(p.host); dir != "" {
		p.load(dir)
		p.restore = true
		return
	}
	p.load("")
}

// load reads a folder ("" = the home folder) and shows it when it arrives.
func (p *fmPane) load(path string) {
	p.seq++
	seq := p.seq
	p.loading, p.err, p.want, p.restore = true, "", path, false
	host := p.host
	fw := p.fw
	if host == "" {
		go func() {
			var l fmListing
			err := fmGuard("read "+path, func() (err error) { l, err = fmListLocal(path); return })
			fw.update(func() { p.loaded(seq, l, err) })
		}()
		return
	}
	alias := fw.app.fmAlias(host)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var l fmListing
		err := fmGuard("list "+path, func() error {
			m, err := fw.app.fmCall(ctx, fw.caller(nil), "fs.list", map[string]any{"server": alias, "path": path, "hidden": true})
			if err == nil {
				b, _ := json.Marshal(m)
				err = json.Unmarshal(b, &l)
			}
			return err
		})
		fw.update(func() { p.loaded(seq, l, err) })
	}()
}

// fmListLocal reads a folder of this computer (tests put a stand-in that fails).
var fmListLocal = fmLocalList

type fmListing struct {
	Path      string    `json:"path"`
	Home      string    `json:"home"`
	Windows   bool      `json:"windows"`
	Entries   []fmEntry `json:"entries"`
	Truncated bool      `json:"truncated"`
}

func (p *fmPane) loaded(seq int, l fmListing, err error) {
	if seq != p.seq {
		return // another folder was asked for since
	}
	p.loading = false
	if err != nil && p.restore {
		// the remembered folder is gone (or cannot be read): the home folder, as on a first opening
		p.load("")
		return
	}
	p.restore = false
	if err != nil {
		p.err = fmErrText(err)
		if p.path == "" {
			p.path = l.Path
		}
		p.fw.invalidate()
		return
	}
	changed := p.path != l.Path
	p.path, p.trunc, p.listed = l.Path, l.Truncated, l.Path
	if changed {
		p.fw.app.fmSaveLastDir(p.host, l.Path)
	}
	if l.Home != "" {
		p.home = l.Home
	}
	if !p.local() {
		p.win = l.Windows
	}
	for i := range l.Entries {
		if t, err := time.Parse(time.RFC3339, l.Entries[i].MTime); err == nil {
			l.Entries[i].mt = t
		}
	}
	p.entries, p.dirty = l.Entries, true
	if changed {
		p.sel.Clear()
		p.list = new(ui.ListState)
		p.cur = -1
	}
	p.fw.invalidate()
}

func (p *fmPane) refresh() { p.load(p.path) }

// drives says whether the pane shows the drives of a Windows computer ("此电脑"): nothing can be made, renamed,
// deleted or copied there.
func (p *fmPane) drives() bool { return p.win && p.path == "/" }

// change applies an operation's result to the rows shown of the folder dir at once, without waiting for the listing
// (a server answers a listing in a second or more). A listing of that folder still on its way is dropped, as it may
// have been read before the change; one of another folder (the user moved on) is left alone, and then nothing
// changes here. It says whether the rows were changed.
func (p *fmPane) change(dir string, fn func()) bool {
	if p.path != dir {
		return false
	}
	if p.loading {
		if p.want != dir && !(p.want == "" && dir == p.home) {
			return false
		}
		p.seq++
		p.loading = false
	}
	fn()
	p.rows, p.dirty = nil, true
	p.fw.invalidate()
	return true
}

// added shows a new folder in dir; renamed and removed are the same for a new name and deleted items.
func (p *fmPane) added(dir string, e fmEntry) {
	p.change(dir, func() {
		if !p.has(e.Name) {
			p.entries = append(p.entries, e)
		}
	})
}

func (p *fmPane) renamed(dir, from, to string) {
	p.change(dir, func() {
		for i := range p.entries {
			if p.entries[i].Name == from {
				p.entries[i].Name = to
				p.entries[i].pending = true
			}
		}
		if p.sel.Has(from) {
			p.sel.Remove(from)
			p.sel.Add(to)
		}
	})
}

func (p *fmPane) removed(dir string, names []string) {
	p.change(dir, func() {
		p.entries = slices.DeleteFunc(p.entries, func(e fmEntry) bool { return slices.Contains(names, e.Name) })
		for _, n := range names {
			p.sel.Remove(n)
		}
	})
}

func (p *fmPane) open(path string) {
	p.editing = false
	p.load(path)
}

// join is a path inside the pane's folder.
func (p *fmPane) join(name string) string {
	if p.local() {
		if p.win && p.path == "/" {
			return name + `\`
		}
		return filepath.Join(p.path, name)
	}
	return transfer.JoinPath(p.path, name, p.win)
}

func (p *fmPane) parent() string {
	if p.local() {
		if p.win {
			return transfer.ParentPath(p.path, true)
		}
		if p.path == "/" {
			return ""
		}
		return filepath.Dir(p.path)
	}
	return transfer.ParentPath(p.path, p.win)
}

// shown are the rows as the table shows them.
func (p *fmPane) shown() []fmEntry {
	if !p.dirty && p.rows != nil {
		return p.rows
	}
	rows := make([]fmEntry, 0, len(p.entries))
	for _, e := range p.entries {
		if e.Hidden && !p.hidden {
			continue
		}
		rows = append(rows, e)
	}
	desc := p.sort.Descending
	slices.SortStableFunc(rows, func(a, b fmEntry) int {
		if a.dir() != b.dir() {
			if a.dir() {
				return -1
			}
			return 1
		}
		r := 0
		switch p.sort.Column {
		case "size":
			r = cmpInt(a.Size, b.Size)
		case "mtime":
			r = a.mt.Compare(b.mt)
		case "mode":
			r = strings.Compare(a.Mode, b.Mode)
		case "owner":
			r = strings.Compare(a.Owner, b.Owner)
		}
		if r == 0 {
			r = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		}
		if desc {
			r = -r
		}
		return r
	})
	p.rows, p.dirty = rows, false
	return rows
}

func cmpInt(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// chosen are the selected rows, in the order shown.
func (p *fmPane) chosen() []fmEntry {
	var out []fmEntry
	for _, e := range p.shown() {
		if p.sel.Has(e.Name) {
			out = append(out, e)
		}
	}
	return out
}

func (p *fmPane) has(name string) bool {
	for _, e := range p.entries {
		if e.Name == name {
			return true
		}
	}
	return false
}

// fmDrag is rows dragged from one pane to the other.
type fmDrag struct {
	from  *fmPane
	names []string
}

func fmSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func fmTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.Local()
	if t.Year() == time.Now().Year() {
		return t.Format("01-02 15:04")
	}
	return t.Format("2006-01-02")
}

func (p *fmPane) view(c *ui.Context, tk *Tokens, narrow bool) {
	fw := p.fw
	box := ui.Column(c.Key(fmt.Sprintf("pane-%d", p.side))).Grow(1).Basis(0).MinWidth(0).Radius(10).Border(1, tk.Line).Clip()
	fw.app.surface(box, tk)
	if fw.focus == p.side && !narrow {
		box.BorderColor(tk.Accent.Alpha(0.55))
	}
	if d, ok := ui.DragOver[*fmDrag](box); ok && d.from != p {
		box.BorderColor(tk.Accent).Shadow(0, 0, 0, 2, tk.Accent.Alpha(0.35))
	}
	if d, ok := ui.Drop[*fmDrag](box); ok && d.from != p {
		fw.copyNames(d.from, p, d.names)
	}
	if fs := box.DroppedFiles(); fs != nil {
		fw.dropLocal(p, fs)
	}
	if box.FileDragOver() {
		box.BorderColor(tk.Accent).Shadow(0, 0, 0, 2, tk.Accent.Alpha(0.35))
	}
	box.Children(func() {
		p.header(c, tk)
		p.toolbar(c, tk)
		p.table(c, tk)
		p.footer(c, tk)
	})
	if box.Clicked() || box.FocusWithin() {
		fw.focus = p.side
	}
}

// header: whose files; the right pane chooses the host.
func (p *fmPane) header(c *ui.Context, tk *Tokens) {
	fw := p.fw
	a := fw.app
	ui.Row(c.Key("hdr")).Height(38).Shrink(0).Padding(0, 6, 0, 10).Gap(6).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).
		Background(tk.Sunken.Alpha(0.35)).Children(func() {
		svg := iTerm
		if p.local() {
			svg = iCards
		}
		ui.Icon(c, svg).FontSize(14).TextColor(tk.Muted)
		ui.Text(c, p.title()).FontWeight(650).SingleLine().Shrink(1).MinWidth(0)
		if !p.local() {
			if s, ok := a.Core.Server(p.host); ok {
				ui.Text(c, hostPort(s)).Font(fontMono).FontSize(11).TextColor(tk.Faint).SingleLine().Shrink(1).MinWidth(0)
			}
		}
		ui.Spacer(c)
		if p.side == 0 {
			return
		}
		b := ui.ButtonBase(c.Key("switch")).Height(26).Padding(0, 8).Radius(7).Row().AlignItems(ui.Center).Gap(4).Border(1, tk.Line).
			Cursor(ui.CursorPointer).Tooltip(tr("切换右栏：本机或其他主机")).Shrink(0)
		if b.Hovered() {
			b.Background(tk.Sunken)
		}
		b.Children(func() {
			ui.Text(c, tr("切换")).FontSize(12)
			ui.Icon(c, iChev).FontSize(12).TextColor(tk.Muted)
		})
		b.PopoverMenuButton(func(m *ui.Menu) {
			if m.Item(tr("本机")).Icon(menuIcon(iCards)).Checked(p.local()).Chosen() && !p.local() {
				p.switchTo("")
			}
			m.Separator()
			for _, s := range a.servers {
				why := a.fmBlocked(s.ID)
				it := m.Item(s.Alias).Checked(p.host == s.ID).Disabled(why != "")
				if why != "" {
					it.Subtitle(why)
				} else if s.ID == fw.hostID {
					it.Subtitle(tr("与左栏同一台"))
				}
				if it.Chosen() && p.host != s.ID {
					p.switchTo(s.ID)
				}
			}
		}, p.fw.app.menuLook(tk))
	})
}

func (p *fmPane) switchTo(host string) {
	p.setHost(host)
	p.path, p.home, p.entries, p.rows = "", "", nil, nil
	p.sel.Clear()
	p.list = new(ui.ListState)
	p.start()
}

// toolbar: up, home, refresh, the path, new folder, hidden files.
func (p *fmPane) toolbar(c *ui.Context, tk *Tokens) {
	fw := p.fw
	a := fw.app
	ui.Row(c.Key("tools")).Height(38).Shrink(0).Padding(0, 6).Gap(2).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
		up := a.iconButton(c, tk, iUp, "", tr("上一级"), false, 0)
		if p.parent() == "" {
			up.Disabled(true)
		}
		if up.Clicked() && p.parent() != "" {
			p.open(p.parent())
		}
		if a.iconButton(c, tk, iHome, "", tr("家目录"), false, 0).Clicked() {
			if p.local() {
				h, _ := os.UserHomeDir()
				p.open(h)
			} else {
				p.open("")
			}
		}
		if a.iconButton(c, tk, iRefresh, "", tr("刷新（F5）"), p.loading, 0).Clicked() {
			p.refresh()
		}
		p.crumbs(c, tk)
		if p.drives() {
			// a disabled button shows no tip: the box around it says why
			ui.Box(c.Key("fnew-off")).Shrink(0).Tooltip(tr("「此电脑」里只有盘符，不能新建文件夹：先打开一个盘")).Children(func() {
				a.iconButton(c, tk, iFNew, "", tr("新建文件夹"), false, 0).Disabled(true).Opacity(0.4)
			})
		} else if a.iconButton(c, tk, iFNew, "", tr("新建文件夹"), false, 0).Clicked() {
			fw.newFolder(p)
		}
		eye := iEye
		tip := tr("显示隐藏文件")
		if !p.hidden {
			eye = iEyeX
		} else {
			tip = tr("不显示隐藏文件")
		}
		if a.iconButton(c, tk, eye, "", tip, p.hidden, 0).Clicked() {
			p.hidden = !p.hidden
			p.dirty = true
			a.fmSaveHidden(p.hidden)
		}
	})
}

type fmCrumb struct{ label, path string }

// fmCrumbs are the parts of a path, each with the path up to it.
func fmCrumbs(path string, win bool) []fmCrumb {
	if win {
		out := []fmCrumb{{tr("此电脑"), "/"}}
		if path == "/" || path == "" {
			return out
		}
		q := strings.TrimRight(strings.ReplaceAll(path, "/", `\`), `\`)
		parts := strings.Split(q, `\`)
		cur := ""
		for i, s := range parts {
			if s == "" {
				continue
			}
			if i == 0 {
				cur = s + `\`
			} else if strings.HasSuffix(cur, `\`) {
				cur += s
			} else {
				cur += `\` + s
			}
			out = append(out, fmCrumb{s, cur})
		}
		return out
	}
	out := []fmCrumb{{"/", "/"}}
	cur := ""
	for _, s := range strings.Split(strings.Trim(path, "/"), "/") {
		if s == "" {
			continue
		}
		cur += "/" + s
		out = append(out, fmCrumb{s, cur})
	}
	return out
}

func (p *fmPane) crumbs(c *ui.Context, tk *Tokens) {
	if p.editing {
		in := ui.TextInput(c.Key("pathedit"), &p.edit).Font(fontMono).FontSize(12).Grow(1).MinWidth(0).AutoFocus()
		if in.Submitted() {
			p.open(strings.TrimSpace(p.edit))
		}
		if in.Shortcut(0, ui.KeyEscape) {
			p.editing = false
		}
		return
	}
	bc := ui.Row(c.Key("crumbs")).Grow(1).Basis(0).MinWidth(0).Height(28).Padding(0, 6).Radius(7).AlignItems(ui.Center).
		Cursor(ui.CursorText).Tooltip(tr("点击路径段跳转；点空白处输入路径")).Clip()
	if bc.Hovered() {
		bc.Background(tk.Sunken.Alpha(0.6))
	}
	cs := fmCrumbs(p.path, p.win)
	if p.crumbAt != p.path {
		p.crumbAt, p.crumbSc.X = p.path, math.MaxFloat32 // a long path shows its end
	}
	bc.Children(func() {
		// No scroll bar: in a bar this low it covered the path. The wheel scrolls the path sideways (a mouse has no
		// sideways wheel), and Shift or a touchpad as usual.
		sc := ui.ScrollHorizontal(c.Key("cs")).Grow(1).MinWidth(0).Gap(0).AlignItems(ui.Center).Scrollbars(false).TrackScroll(&p.crumbSc)
		sc.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputScroll || ev.DX != 0 || ev.DY == 0 || ev.Mods != 0 || p.crumbSc.MaxX <= 0 {
				return false
			}
			p.crumbSc.X = min(max(p.crumbSc.X+ev.DY, 0), p.crumbSc.MaxX)
			return true
		})
		sc.Children(func() {
			for i, cr := range cs {
				if i > 0 && !(i == 1 && cs[0].label == "/") {
					ui.Text(c.Key(fmt.Sprintf("sep%d", i)), "›").FontSize(12).TextColor(tk.Faint).Padding(0, 2)
				}
				last := i == len(cs)-1
				b := ui.ButtonBase(c.Key(fmt.Sprintf("cr%d", i))).Padding(2, 4).Radius(5).Cursor(ui.CursorPointer).Shrink(0)
				if b.Hovered() {
					b.Background(tk.Sunken)
				}
				b.Children(func() {
					t := ui.Text(c, cr.label).FontSize(12.5).SingleLine()
					if last {
						t.FontWeight(600)
					} else {
						t.TextColor(tk.Muted)
					}
				})
				if b.Clicked() {
					p.open(cr.path)
				}
			}
		})
	})
	if bc.Clicked() {
		p.editing, p.edit = true, p.path
	}
}

func (p *fmPane) table(c *ui.Context, tk *Tokens) {
	rows := p.shown()
	area := ui.Column(c.Key("area")).Grow(1).Basis(0).MinHeight(0)
	area.Children(func() {
		switch {
		case p.err != "" && len(p.entries) == 0:
			ui.Column(c.Key("err")).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Padding(16).Children(func() {
				ui.Icon(c, iInfo).FontSize(22).TextColor(tk.Bad)
				ui.Text(c, p.err).TextColor(tk.Bad).Wrap().MaxWidth(320)
				if smallButton(c, tk, tr("重试"), iRefresh).Clicked() {
					p.refresh()
				}
			})
			return
		case p.loading && len(p.entries) == 0 && !(p.listed != "" && p.want == p.listed):
			// a first look at a folder; a folder known to be empty (its last item just deleted) is refreshed quietly
			ui.Column(c.Key("loading")).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Spinner(c)
				ui.Text(c, tr("正在读取…")).TextColor(tk.Muted).FontSize(12.5)
			})
			return
		case len(rows) == 0:
			ui.Column(c.Key("empty")).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, iFolder).FontSize(22).TextColor(tk.Faint)
				msg := tr("空文件夹")
				if len(p.entries) > 0 {
					msg = fmt.Sprintf(tr("只有 %d 个隐藏项"), len(p.entries))
				}
				ui.Text(c, msg).TextColor(tk.Faint).FontSize(12.5)
			})
			return
		}
		// the columns that fit: the name keeps at least 170, then size, time, permissions and owner in that order
		cols := []ui.TableColumn{{Title: tr("名称"), ID: "name", Sortable: true, MinWidth: 140}, {Title: tr("大小"), ID: "size", Width: 78, Align: ui.End, Sortable: true}}
		room := p.width - 170 - 78
		if p.width == 0 || room >= 104 {
			cols = append(cols, ui.TableColumn{Title: tr("修改时间"), ID: "mtime", Width: 104, Sortable: true})
			room -= 104
		}
		posix := !p.local() && !p.win
		if posix && (p.width == 0 || room >= 92) {
			cols = append(cols, ui.TableColumn{Title: tr("权限"), ID: "mode", Width: 92, Sortable: true})
			room -= 92
		}
		if posix && (p.width == 0 || room >= 96) {
			cols = append(cols, ui.TableColumn{Title: tr("属主"), ID: "owner", Width: 96, Sortable: true})
		}
		p.list.Key = func(i int) any { return rows[i].Name }
		p.list.Label = func(i int) string { return rows[i].Name }
		p.list.Selected = &p.cur
		p.list.Selection = &p.sel
		before := p.sort
		p.list.Sort = &p.sort
		p.list.DragRows = func(rs []int) any {
			if p.drives() {
				return nil // a whole drive is not copied
			}
			d := &fmDrag{from: p}
			for _, r := range rs {
				if r >= 0 && r < len(rows) {
					d.names = append(d.names, rows[r].Name)
				}
			}
			return d
		}
		p.list.CellMenu = func(m *ui.Menu, row, _ int) { p.menu(m, row, rows) }
		t := ui.Table(c.Key(fmt.Sprintf("tbl-%s-%s", p.host, p.path)), p.list, cols, len(rows), func(row, col int) {
			e := rows[row]
			// a chosen row is drawn in the accent color: its texts keep the table's own (contrasting) color
			on := p.sel.Has(e.Name)
			tint := func(el ui.Element, col ui.Color) ui.Element {
				if !on {
					el.TextColor(col)
				}
				return el
			}
			switch cols[col].ID {
			case "name":
				ui.Row(c).Gap(7).AlignItems(ui.Center).MinWidth(0).Children(func() {
					svg, colr := iFile, tk.Muted
					switch {
					case e.Kind == "link":
						svg, colr = iLink, tk.C2
						if e.LinkDir {
							svg = iFolder
						}
					case e.dir():
						svg, colr = iFolder, tk.Accent
					}
					if e.Broken {
						colr = tk.Warn
					}
					tint(ui.Icon(c, svg).FontSize(14).Shrink(0), colr)
					n := ui.Text(c, e.Name).SingleLine().Shrink(1).MinWidth(0)
					if len(e.Name) > 28 {
						n.Tooltip(e.Name)
					}
					if e.Hidden {
						tint(n, tk.Muted)
					}
					if e.pending {
						tint(n, tk.Faint)
					}
					if e.Kind == "link" && e.Target != "" {
						lt := tint(ui.Text(c, "→ "+e.Target).FontSize(11.5).SingleLine().Shrink(2).MinWidth(0), tk.Faint)
						if e.Broken {
							tint(lt, tk.Warn).Tooltip(tr("链接指向的位置不存在"))
						}
					}
				})
			case "size":
				if !e.dir() {
					tint(ui.Text(c, fmSize(e.Size)).FontSize(12).FontFeatures("tnum").SingleLine(), tk.Muted)
				}
			case "mtime":
				tint(ui.Text(c, fmTime(e.mt)).FontSize(12).FontFeatures("tnum").SingleLine(), tk.Muted)
			case "mode":
				tint(ui.Text(c, e.Mode).Font(fontMono).FontSize(11.5).SingleLine(), tk.Muted)
			case "owner":
				tint(ui.Text(c, e.Owner).FontSize(12).SingleLine(), tk.Muted)
			}
		}).Grow(1).Basis(0).MinHeight(0)
		if p.sort != before {
			p.dirty = true
		}
		if p.focusMe && p.list.Focus(c) {
			p.focusMe = false
		}
		if t.Submitted() && p.cur >= 0 && p.cur < len(rows) {
			e := rows[p.cur]
			if e.dir() {
				p.open(p.join(e.Name))
			}
		}
		p.keys(c)
	})
}

// keys are the pane's keyboard shortcuts while its table has the focus.
func (p *fmPane) keys(c *ui.Context) {
	fw := p.fw
	if p.list.FocusWithin(c) {
		fw.focus = p.side
	}
	switch {
	case p.list.Shortcut(c, 0, ui.KeyBackspace):
		if up := p.parent(); up != "" {
			p.open(up)
		}
	case p.list.Shortcut(c, 0, ui.KeyDelete):
		fw.deleteSel(p)
	case p.list.Shortcut(c, 0, ui.KeyF2):
		if ch := p.chosen(); len(ch) == 1 && !p.drives() {
			fw.rename(p, ch[0])
		}
	case p.list.Shortcut(c, 0, ui.KeyF5), p.list.Shortcut(c, ui.Cmd, ui.KeyR):
		p.refresh()
	case p.list.Shortcut(c, ui.Cmd|ui.Shift, ui.KeyN):
		fw.newFolder(p)
	case p.list.Shortcut(c, ui.Cmd, ui.KeyH):
		p.hidden = !p.hidden
		p.dirty = true
	case p.list.Shortcut(c, 0, ui.KeyTab):
		o := fw.panes[1-p.side]
		o.focusMe = true
		fw.focus = o.side
		if fw.narrow == p.side {
			fw.narrow = o.side
		}
	}
}

func (p *fmPane) menu(m *ui.Menu, row int, rows []fmEntry) {
	fw := p.fw
	drives := p.drives() // "此电脑": drives can be opened and their path copied, nothing else
	if row < 0 || row >= len(rows) {
		if m.Item(tr("新建文件夹")).Icon(menuIcon(iFNew)).Disabled(drives).Chosen() {
			fw.newFolder(p)
		}
		return
	}
	if !p.sel.Has(rows[row].Name) {
		p.sel.Clear()
		p.sel.Add(rows[row].Name)
	}
	ch := p.chosen()
	other := fw.panes[1-p.side]
	if rows[row].dir() && len(ch) == 1 && m.Item(tr("打开")).Icon(menuIcon(iFolder)).Chosen() {
		p.open(p.join(rows[row].Name))
	}
	if m.Item(fmt.Sprintf(tr("复制到「%s」"), other.title())).Icon(menuIcon(iXfer)).Disabled(drives).Chosen() {
		fw.copySel(p.side)
	}
	m.Separator()
	if m.Item(tr("重命名")).Icon(menuIcon(iEdit)).Disabled(len(ch) != 1 || drives).Chosen() {
		fw.rename(p, ch[0])
	}
	if m.Item(tr("复制路径")).Icon(menuIcon(iCopy)).Disabled(len(ch) != 1).Chosen() {
		mygo.Clipboard.WriteText(p.join(ch[0].Name))
	}
	if m.Item(tr("新建文件夹")).Icon(menuIcon(iFNew)).Disabled(drives).Chosen() {
		fw.newFolder(p)
	}
	m.Separator()
	if m.Item(fmt.Sprintf(tr("删除 %d 项"), len(ch))).Icon(menuIcon(iTrash)).Disabled(drives).Chosen() {
		fw.deleteSel(p)
	}
}

func (p *fmPane) footer(c *ui.Context, tk *Tokens) {
	rows := p.shown()
	ui.Row(c.Key("foot")).Height(26).Shrink(0).Padding(0, 10).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		txt := fmt.Sprintf(tr("%d 项"), len(rows))
		if ch := p.chosen(); len(ch) > 0 {
			var n int64
			for _, e := range ch {
				if !e.dir() {
					n += e.Size
				}
			}
			txt = fmt.Sprintf(tr("已选 %d / %d 项 · %s"), len(ch), len(rows), fmSize(n))
		}
		if p.trunc {
			txt += tr(" · 只显示了前一部分")
		}
		ui.Text(c, txt).FontSize(11.5).TextColor(tk.Faint).SingleLine().Grow(1).MinWidth(0)
		if p.loading && len(p.entries) > 0 {
			ui.Text(c, tr("正在刷新…")).FontSize(11.5).TextColor(tk.Faint)
		}
		if p.err != "" && len(p.entries) > 0 {
			ui.Text(c, p.err).FontSize(11.5).TextColor(tk.Bad).SingleLine().Shrink(1).MinWidth(0)
		}
	})
}

// --- this computer

// fmLocalList reads a folder of this computer ("" = the home folder; "/" on Windows = the drives).
func fmLocalList(path string) (fmListing, error) {
	home, _ := os.UserHomeDir()
	if path == "" || path == "~" {
		path = home
	}
	if runtime.GOOS == "windows" && (path == "/" || path == `\`) {
		l := fmListing{Path: "/", Home: home, Windows: true}
		for d := 'A'; d <= 'Z'; d++ {
			if _, err := os.Stat(string(d) + `:\`); err == nil {
				l.Entries = append(l.Entries, fmEntry{Name: string(d) + ":", Kind: "dir"})
			}
		}
		return l, nil
	}
	if !filepath.IsAbs(path) {
		return fmListing{Path: path}, errors.New(tr("请输入完整路径"))
	}
	path = filepath.Clean(path)
	ents, err := os.ReadDir(path)
	if err != nil {
		return fmListing{Path: path}, err
	}
	l := fmListing{Path: path, Home: home, Windows: runtime.GOOS == "windows", Entries: []fmEntry{}}
	for _, de := range ents {
		fi, err := de.Info()
		if err != nil {
			continue
		}
		e := fmEntry{Name: de.Name(), Size: fi.Size(), mt: fi.ModTime(), Hidden: strings.HasPrefix(de.Name(), ".")}
		e.MTime = fi.ModTime().UTC().Format(time.RFC3339)
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			e.Kind = "link"
			e.Target, _ = os.Readlink(filepath.Join(path, de.Name()))
			if st, err := os.Stat(filepath.Join(path, de.Name())); err != nil {
				e.Broken = true
			} else {
				e.LinkDir = st.IsDir()
				if !st.IsDir() {
					e.Size = st.Size()
				}
			}
		case fi.IsDir():
			e.Kind = "dir"
		case fi.Mode().IsRegular():
			e.Kind = "file"
		default:
			e.Kind = "other"
		}
		l.Entries = append(l.Entries, e)
	}
	return l, nil
}

// fmLocalWhy is a short reason a local operation failed.
func fmLocalWhy(err error) string {
	switch {
	case errors.Is(err, fs.ErrExist):
		return tr("目标已存在同名项")
	case errors.Is(err, fs.ErrPermission):
		return tr("没有权限")
	case errors.Is(err, fs.ErrNotExist):
		return tr("文件或文件夹不存在")
	}
	return shortErr(err.Error())
}

// fmSensitiveLocal says whether a local file is a key or credential file (its name), for the confirmation.
func fmSensitiveLocal(p string) string {
	why, _ := files.CheckHardDeny(p, nil)
	return why
}
