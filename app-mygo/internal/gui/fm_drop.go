package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// fmDropDialog asks where files dropped on a host's card go (design 4).
type fmDropDialog struct {
	host    string
	items   []fmDropItem
	total   int64
	blocked string // why the host cannot take them now ("" when it can)
	win     bool   // the host is Windows

	dir     string // the folder they go to (editable)
	home    string
	loading bool // reading the home folder
	err     string

	browse  bool
	bpath   string
	bents   []fmEntry
	bload   bool
	berr    string
	bseq    int
	conf    []string // names that exist in the folder (after a check)
	confDir string
	choice  int // conflicts: 0 keep both, 1 overwrite, 2 skip
	busy    bool
}

type fmDropItem struct {
	path, name string
	dir        bool
	size       int64
	files      int
}

// fmDropped: files dropped on a host's card (or list row).
func (a *App) fmDropped(id string, paths []string) {
	if a.denyView() {
		return
	}
	if len(paths) == 0 {
		return
	}
	s, ok := a.Core.Server(id)
	if !ok {
		return
	}
	d := &fmDropDialog{host: id, blocked: a.fmBlocked(id), win: s.OSFamily == "windows"}
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		it := fmDropItem{path: p, name: filepath.Base(p), dir: fi.IsDir(), size: fi.Size()}
		if it.dir {
			it.size, it.files = fmDirSize(p)
		}
		d.items = append(d.items, it)
		d.total += it.size
	}
	if len(d.items) == 0 {
		return
	}
	a.fm.drop = d
	if d.blocked == "" {
		d.loading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			m, err := a.fmCall(ctx, a.fmPlainCaller(), "fs.list", map[string]any{"server": s.Alias, "path": "", "limit": 1})
			a.update(func() {
				if a.fm.drop != d {
					return
				}
				d.loading = false
				if err != nil {
					d.err = fmErrText(err)
					return
				}
				d.home, _ = m["home"].(string)
				if d.home == "" {
					d.home, _ = m["path"].(string)
				}
				if d.dir == "" {
					d.dir = d.home
				}
			})
		}()
	}
}

// fmPlainCaller calls read-only actions (fs.list) from the main window.
func (a *App) fmPlainCaller() actions.Caller {
	return actions.Caller{Source: "gui", Approve: func(context.Context, actions.Request) error { return nil }}
}

// fmDirSize adds up the files of a local folder (stops counting after 20000 files).
func fmDirSize(p string) (int64, int) {
	var n int64
	files := 0
	filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || files > 20000 {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
				files++
			}
		}
		return nil
	})
	return n, files
}

// browseTo lists the folders of a remote path in the dialog's small browser.
func (a *App) fmBrowse(d *fmDropDialog, path string) {
	d.bseq++
	seq := d.bseq
	d.bload, d.berr = true, ""
	alias := a.fmAlias(d.host)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		m, err := a.fmCall(ctx, a.fmPlainCaller(), "fs.list", map[string]any{"server": alias, "path": path})
		var l fmListing
		if err == nil {
			b, _ := json.Marshal(m)
			err = json.Unmarshal(b, &l)
		}
		a.update(func() {
			if d.bseq != seq {
				return
			}
			d.bload = false
			if err != nil {
				d.berr = fmErrText(err)
				return
			}
			d.bpath, d.bents = l.Path, nil
			for _, e := range l.Entries {
				if e.dir() {
					d.bents = append(d.bents, e)
				}
			}
		})
	}()
}

// fmDropUpload checks the folder for names that are there, then queues the uploads in the host's file window.
func (a *App) fmDropUpload(d *fmDropDialog) {
	dir := strings.TrimSpace(d.dir)
	if dir == "" {
		d.err = tr("请选择目标文件夹")
		return
	}
	if d.conf != nil && d.confDir == dir {
		a.fmDropQueue(d, dir)
		return
	}
	d.busy, d.err = true, ""
	alias := a.fmAlias(d.host)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		m, err := a.fmCall(ctx, a.fmPlainCaller(), "fs.list", map[string]any{"server": alias, "path": dir, "hidden": true, "limit": 20000})
		var l fmListing
		if err == nil {
			b, _ := json.Marshal(m)
			err = json.Unmarshal(b, &l)
		}
		a.update(func() {
			if a.fm.drop != d {
				return
			}
			d.busy = false
			if err != nil {
				d.err = fmErrText(err)
				return
			}
			have := map[string]bool{}
			for _, e := range l.Entries {
				have[e.Name] = true
			}
			d.conf, d.confDir = []string{}, dir
			if l.Path != "" {
				d.dir, d.confDir = l.Path, l.Path
			}
			for _, it := range d.items {
				if have[it.name] {
					d.conf = append(d.conf, it.name)
				}
			}
			if len(d.conf) == 0 {
				a.fmDropQueue(d, d.dir)
			}
		})
	}()
}

func (a *App) fmDropQueue(d *fmDropDialog, dir string) {
	fw := a.fmGet(d.host)
	conf := map[string]bool{}
	for _, n := range d.conf {
		conf[n] = true
	}
	taken := map[string]bool{}
	for _, it := range d.items {
		taken[it.name] = true
	}
	n := 0
	for _, it := range d.items {
		item := fmItem{e: fmEntry{Name: it.name, Kind: map[bool]string{true: "dir", false: "file"}[it.dir], Size: it.size}, name: it.name}
		if conf[it.name] {
			switch d.choice {
			case 1:
				item.overwrite = true
			case 2:
				continue
			default:
				item.name = fmFreeName(func(s string) bool { return conf[s] || taken[s] }, it.name, it.dir)
				taken[item.name] = true
			}
		}
		fw.enqueue(fw.uploadTask(d.host, dir, it.path, item))
		n++
	}
	a.fmRemember(d.host, dir)
	a.fm.drop = nil
	if n > 0 {
		a.toastMsg = fmt.Sprintf(tr("开始上传 %d 项到 %s，进度见状态栏的「传输」"), n, a.fmAlias(d.host))
	}
}

func (a *App) fmDropWindow(c *ui.Context, tk *Tokens, w, h float32) {
	d := a.fm.drop
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.fm.drop = nil
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("fm-drop")).Width(min(500, w-32)).MaxHeight(h-32).Radius(14), tk).Border(1, tk.Line).Padding(18).Gap(12).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iXfer).FontSize(17).TextColor(tk.Accent)
					ui.Text(c, fmt.Sprintf(tr("上传到 %s"), a.fmAlias(d.host))).FontWeight(650).FontSize(15).SingleLine().Shrink(1).MinWidth(0)
				})
				// what
				ui.Column(c.Key("items")).Radius(9).Border(1, tk.Line).Clip().Children(func() {
					ui.Scroll(c.Key("is")).MaxHeight(132).Children(func() {
						for i, it := range d.items {
							r := ui.Row(c.Key(fmt.Sprintf("i%d", i))).Padding(6, 10).Gap(8).AlignItems(ui.Center)
							if i > 0 {
								r.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
							}
							r.Children(func() {
								svg := iFile
								if it.dir {
									svg = iFolder
								}
								ui.Icon(c, svg).FontSize(14).TextColor(tk.Muted)
								ui.Text(c, it.name).SingleLine().Grow(1).Shrink(1).MinWidth(0).FontSize(12.5)
								meta := fmSize(it.size)
								if it.dir {
									meta = fmt.Sprintf(tr("文件夹 · %d 个文件 · %s"), it.files, fmSize(it.size))
								}
								ui.Text(c, meta).FontSize(11.5).TextColor(tk.Muted).SingleLine().Shrink(0)
							})
						}
					})
					ui.Row(c.Key("tot")).Padding(6, 10).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Background(tk.Sunken.Alpha(0.4)).Children(func() {
						ui.Text(c, fmt.Sprintf(tr("共 %d 项 · %s"), len(d.items), fmSize(d.total))).FontSize(12).TextColor(tk.Muted)
					})
				})
				if d.blocked != "" {
					ui.Row(c.Key("blocked")).Gap(8).Padding(10).Radius(8).Background(tk.BadWeak).Children(func() {
						ui.Icon(c, iInfo).FontSize(14).TextColor(tk.Bad)
						ui.Text(c, d.blocked+tr("，现在不能上传。")).FontSize(12.5).TextColor(tk.Bad).Wrap().Grow(1).Basis(0)
					})
				} else {
					a.fmDropTarget(c, tk, d)
				}
				errorBox(c, tk, d.err)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					if a.fileAPI() != nil && smallButton(c, tk, tr("交给助手"), iChat).Tooltip(tr("不上传，把这些文件附加到这台主机的助手对话")).Clicked() {
						var ps []string
						for _, it := range d.items {
							ps = append(ps, it.path)
						}
						a.fm.drop = nil
						a.fgDroppedOnHost(d.host, ps)
						return
					}
					ui.Spacer(c)
					if smallButton(c, tk, tr("取消"), nil).Clicked() {
						a.fm.drop = nil
						return
					}
					if d.blocked == "" {
						lbl := tr("上传")
						if d.busy {
							lbl = tr("正在检查…")
						} else if len(d.conf) > 0 && d.confDir == strings.TrimSpace(d.dir) {
							lbl = tr("继续上传")
						}
						b := accentButton(c, tk, lbl, nil)
						if d.busy || d.loading || strings.TrimSpace(d.dir) == "" {
							b.Disabled(true).Opacity(0.6)
						} else if b.Clicked() {
							a.fmDropUpload(d)
						}
					}
				})
			})
		})
	})
}

// fmDropTarget is the folder part of the dialog: the path, recent folders, a small browser and conflicts.
func (a *App) fmDropTarget(c *ui.Context, tk *Tokens, d *fmDropDialog) {
	fieldRow(c, tk, tr("目标文件夹"), "", func() {
		ui.Row(c.Key("dirrow")).Gap(6).AlignItems(ui.Center).Children(func() {
			in := ui.TextInput(c.Key("dir"), &d.dir).Font(fontMono).FontSize(12.5).Grow(1).MinWidth(0)
			if d.loading {
				in.Placeholder(tr("正在读取家目录…"))
			}
			if in.Changed() {
				d.conf = nil
			}
			if d.home != "" && d.dir != d.home && smallButton(c, tk, tr("家目录"), iHome).Clicked() {
				d.dir, d.conf = d.home, nil
			}
			lbl := tr("浏览…")
			if d.browse {
				lbl = tr("收起")
			}
			if smallButton(c, tk, lbl, iFolder).Clicked() {
				d.browse = !d.browse
				if d.browse {
					start := strings.TrimSpace(d.dir)
					a.fmBrowse(d, start)
				}
			}
		})
	})
	if rec := a.fmRecent(d.host); len(rec) > 0 && !d.browse {
		ui.Row(c.Key("recent")).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("最近：")).FontSize(12).TextColor(tk.Faint)
			for i, r := range rec {
				if chip(c, tk, fmt.Sprintf("rc%d", i), r, r == d.dir).Clicked() {
					d.dir, d.conf = r, nil
				}
			}
		})
	}
	if d.browse {
		ui.Column(c.Key("browser")).Radius(9).Border(1, tk.Line).Clip().Children(func() {
			ui.Row(c.Key("bh")).Height(32).Padding(0, 4, 0, 6).Gap(4).AlignItems(ui.Center).Background(tk.Sunken.Alpha(0.4)).Children(func() {
				up := a.iconButton(c, tk, iUp, "", tr("上一级"), false, 0)
				parent := transfer.ParentPath(d.bpath, d.win)
				if parent == "" {
					up.Disabled(true)
				} else if up.Clicked() {
					a.fmBrowse(d, parent)
				}
				ui.Text(c, d.bpath).Font(fontMono).FontSize(12).SingleLine().Grow(1).MinWidth(0)
				if smallButton(c, tk, tr("选这里"), iCheck).Clicked() && d.bpath != "" {
					d.dir, d.browse, d.conf = d.bpath, false, nil
				}
			})
			ui.Scroll(c.Key("bs")).Height(150).Children(func() {
				switch {
				case d.bload && len(d.bents) == 0:
					ui.Row(c).Padding(12).Children(func() { ui.Text(c, tr("正在读取…")).TextColor(tk.Muted).FontSize(12.5) })
				case d.berr != "":
					ui.Row(c).Padding(12).Children(func() { ui.Text(c, d.berr).TextColor(tk.Bad).FontSize(12.5).Wrap() })
				case len(d.bents) == 0:
					ui.Row(c).Padding(12).Children(func() { ui.Text(c, tr("没有子文件夹")).TextColor(tk.Faint).FontSize(12.5) })
				}
				for i, e := range d.bents {
					r := ui.ButtonBase(c.Key(fmt.Sprintf("b%d-%s", i, e.Name))).Padding(5, 10).Row().Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if r.Hovered() {
						r.Background(tk.Sunken)
					}
					r.Children(func() {
						ui.Icon(c, iFolder).FontSize(14).TextColor(tk.Accent)
						ui.Text(c, e.Name).FontSize(12.5).SingleLine().Grow(1).MinWidth(0)
					})
					if r.Clicked() {
						a.fmBrowse(d, fmJoin(d.bpath, e.Name, false, d.win))
					}
				}
			})
		})
	}
	if len(d.conf) > 0 && d.confDir == strings.TrimSpace(d.dir) {
		ui.Column(c.Key("conf")).Gap(8).Padding(10).Radius(8).Background(tk.WarnWeak).Children(func() {
			names := strings.Join(d.conf[:min(len(d.conf), 4)], tr("、"))
			if len(d.conf) > 4 {
				names += fmt.Sprintf(tr(" 等 %d 项"), len(d.conf))
			}
			ui.Text(c, fmt.Sprintf(tr("目标文件夹里已经有同名的 %s"), names)).FontSize(12.5).Wrap()
			ui.Segmented(c.Key("choice"), &d.choice, tr("保留两者"), tr("覆盖"), tr("跳过")).FillEqually()
		})
	}
}

// fmButton is the "文件传输" button of a card and a list row.
func (a *App) fmButton(c *ui.Context, tk *Tokens, id string) {
	why := a.fmBlocked(id)
	tip := tr("文件传输（双栏文件窗口）")
	if why != "" {
		tip = tr("文件传输：") + why
	}
	b := a.ops(a.iconButton(c, tk, iFolder, "", tip, false, 0))
	if why != "" {
		b.Opacity(0.45)
	}
	if b.Clicked() {
		if why != "" {
			a.toastMsg = why
			return
		}
		a.openFiles(id)
	}
}

// fmDropHint floats over a card or row while files are dragged over it.
func (a *App) fmDropHint(c *ui.Context, tk *Tokens, id string) {
	why := a.fmBlocked(id)
	msg := fmt.Sprintf(tr("松开即上传到 %s"), a.fmAlias(id))
	bg, fg := tk.Accent, tk.AccentFg
	if why != "" {
		msg, bg, fg = why, tk.Bad, ui.RGB(255, 255, 255)
	}
	ui.Row(c.Key("drop-hint")).Absolute().Left(8).Right(8).Bottom(8).Justify(ui.Center).PassThrough().Children(func() {
		ui.Row(c).Gap(6).Padding(5, 10).Radius(999).Background(bg).AlignItems(ui.Center).Shadow(0, 6, 18, -6, ui.RGBA(0, 0, 0, 0.35)).
			Transition(popIn()).Children(func() {
			ui.Icon(c, iXfer).FontSize(13).TextColor(fg)
			ui.Text(c, msg).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
		})
	})
}
