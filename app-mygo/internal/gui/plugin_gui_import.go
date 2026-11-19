package gui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// pguiImport is the import window of a plug-in: choose the source, wait while it is read and checked, then the
// confirmation (permissions; for a plug-in that runs code the risk text and the tick), then the result.
type pguiImport struct {
	step   int // 0 choose, 1 reading, 2 confirm, 3 installing, 4 done
	path   string
	gitURL string
	gitRef string
	prev   *pguiPreview
	trust  bool
	err    string
	note   string // the last drop or pick that was refused or trimmed: why
	gen    int
	done   *pguiInfo
}

// pguiRisk is a confirmation that tells the risk of running third-party code and asks to go on.
type pguiRisk struct {
	title, body, yes string
	tick             string // the sentence of a tick box that has to be set first; "" = none
	ticked           bool
	onYes            func()
}

// pguiOpenImport opens the window; with a source it starts reading it at once.
func (a *App) pguiOpenImport(src *pguiSource) {
	w := &pguiImport{}
	a.pg.imp = w
	if src == nil {
		return
	}
	switch src.Kind {
	case "git":
		w.gitURL, w.gitRef = src.URL, src.Ref
		if src.URL == "" {
			return
		}
	default:
		w.path = src.Path
	}
	a.pguiInspect(w)
}

func (a *App) pguiAskRisk(r *pguiRisk) { a.pg.risk = r }

// pguiCloseImport closes the window and gives back what was staged.
func (a *App) pguiCloseImport() {
	w := a.pg.imp
	if w == nil {
		return
	}
	w.gen++
	if w.prev != nil && w.step != 4 {
		if b := a.plugAPI(); b != nil {
			b.PluginDiscard(w.prev.Token)
		}
	}
	a.pg.imp = nil
}

// byGit says the git link is the one being filled in; the fields allow only one of the two sources at a time.
func (w *pguiImport) byGit() bool {
	return strings.TrimSpace(w.gitURL) != "" || strings.TrimSpace(w.gitRef) != ""
}

func (w *pguiImport) source() (pguiSource, string) {
	if strings.TrimSpace(w.path) != "" && w.byGit() {
		return pguiSource{}, tr("压缩包和 git 链接只能设置一个，请清空其中一个")
	}
	if w.byGit() {
		u := strings.TrimSpace(w.gitURL)
		if !strings.HasPrefix(strings.ToLower(u), "https://") {
			return pguiSource{}, tr("只支持 https:// 开头的 git 链接")
		}
		return pguiSource{Kind: "git", URL: u, Ref: strings.TrimSpace(w.gitRef)}, ""
	}
	if strings.TrimSpace(w.path) == "" {
		return pguiSource{}, tr("请先选择一个压缩包")
	}
	return pguiSource{Kind: "file", Path: strings.TrimSpace(w.path)}, ""
}

// pguiInspect reads and checks the source in the background; the confirmation follows.
func (a *App) pguiInspect(w *pguiImport) {
	b := a.plugAPI()
	src, msg := w.source()
	if msg != "" {
		w.err = msg
		return
	}
	w.step, w.err, w.trust = 1, "", false
	w.gen++
	gen := w.gen
	var pv pguiPreview
	var err error
	a.pguiGo(func() { pv, err = b.PluginInspect(src) }, func() {
		if a.pg.imp != w || w.gen != gen {
			if err == nil && pv.Token != "" {
				b.PluginDiscard(pv.Token)
			}
			return
		}
		if err != nil {
			w.step, w.err = 0, err.Error()
			return
		}
		w.prev, w.step = &pv, 2
	})
}

// pguiInstall installs the staged package: it is installed, not enabled.
func (a *App) pguiInstall(w *pguiImport) {
	pv := w.prev
	if pv == nil || pv.Builtin || (pv.Dangerous && !w.trust) {
		return
	}
	b := a.plugAPI()
	w.step, w.err = 3, ""
	var in pguiInfo
	var err error
	a.pguiGo(func() { in, err = b.PluginInstall(pv.Token, pguiAck{Risk: w.trust, Hash: pv.Hash}) }, func() {
		if a.pg.imp != w {
			return
		}
		if err != nil {
			w.step, w.err = 2, err.Error()
			return
		}
		w.step, w.done = 4, &in
		if pg, ok := a.settingsPguiPage(); ok {
			pg.reload(a)
		}
	})
}

// settingsPguiPage is the plug-in page state when the settings are open.
func (a *App) settingsPguiPage() (*pguiPage, bool) {
	if a.settings == nil {
		return nil, false
	}
	return a.settings.pguiPage(), true
}

// pguiWindows draws the plug-in windows that float above everything: the import window and the risk question.
func (a *App) pguiWindows(c *ui.Context, tk *Tokens, w, h float32) {
	if a.pg.imp != nil {
		a.pguiImportWindow(c, tk, w, h)
	}
	if a.pg.risk != nil {
		a.pguiRiskWindow(c, tk, w, h)
	}
}

func (a *App) pguiPickArchive(done func(string)) {
	a.pickOpenKinds(tr("选择插件压缩包"), []mygo.FileFilter{{Name: tr("插件压缩包"), Extensions: []string{"zip", "gz", "tgz"}}}, done)
}

// pickOpenKinds is pickOpen with the filters of the caller.
func (a *App) pickOpenKinds(title string, filters []mygo.FileFilter, done func(path string)) {
	if a.openDialog != nil {
		done(a.openDialog())
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.Win, Title: title, Filters: filters})
		p := ""
		if err == nil && len(paths) > 0 {
			p = paths[0]
		}
		a.update(func() { done(p) })
	}()
}

func (a *App) pguiImportWindow(c *ui.Context, tk *Tokens, w, h float32) {
	f := a.pg.imp
	w, h = safeSize(c) // the room the bars and the keyboard leave (the caller's size is the whole window)
	ui.Overlay(c, func() {
		back := ui.Column(c.Key("pg-imp-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if a.pg.risk == nil && back.OverlayShortcut(0, ui.KeyEscape) {
			a.pguiCloseImport()
			return
		}
		if fs := back.DroppedFiles(); len(fs) > 0 && f.step == 0 {
			a.pguiDropFiles(f, fs)
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("pg-imp-win")).Width(min(660, w-32)).MaxHeight(h-32).Radius(14), tk).Border(1, tk.Line).Clip().
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				title := tr("导入插件")
				if f.prev != nil && f.prev.Update != nil {
					title = tr("更新插件")
				}
				ui.Row(c).Padding(12, 14, 10, 18).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
					ui.Icon(c, iShield).FontSize(16).TextColor(tk.Accent)
					ui.Text(c, title).FontWeight(650).FontSize(15).Grow(1)
					if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
						a.pguiCloseImport()
					}
				})
				if a.pg.imp != f {
					return
				}
				ui.Scroll(c).Grow(1).MinHeight(0).MaxHeight(h - 150).Children(func() {
					ui.Column(c).Padding(12, 18, 14, 18).Gap(10).Children(func() { a.pguiImportBody(c, tk, f) })
				})
				a.pguiImportFooter(c, tk, f)
			})
		})
	})
}

func (a *App) pguiImportBody(c *ui.Context, tk *Tokens, f *pguiImport) {
	switch f.step {
	case 1, 3:
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(14, 14)
			if f.step == 1 {
				ui.Text(c, tr("正在读取并检查插件…")).FontSize(12.5).TextColor(tk.Muted)
			} else {
				ui.Text(c, tr("正在安装…")).FontSize(12.5).TextColor(tk.Muted)
			}
		})
	case 2:
		a.pguiPreviewBody(c, tk, f.prev, false)
		errorBox(c, tk, f.err)
	case 4:
		in := f.done
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iCheck).FontSize(16).TextColor(tk.OK)
			ui.Text(c, fmt.Sprintf(tr("已安装「%s」"), in.Name)).FontWeight(650).FontSize(13.5)
		})
		ui.Text(c, tr("它现在是「已安装 · 待启用」：还没有运行，也没有给助手。到设置里确认配置后，由你自己打开启用开关。")).FontSize(12.5).TextColor(tk.Muted)
	default:
		a.pguiSourceBody(c, tk, f)
	}
}

// pguiHintGit and pguiHintFile are the reasons shown when one source blocks the other.
func pguiHintGit() string  { return tr("已选择文件，要改用 git 链接请先清除文件") }
func pguiHintFile() string { return tr("已填写 git 链接，要改用文件请先清空链接") }

// pguiHasFile says an archive is chosen.
func (w *pguiImport) hasFile() bool { return strings.TrimSpace(w.path) != "" }

// pguiDropFiles takes files dropped on the window: one source at a time, the first one in wins.
func (a *App) pguiDropFiles(f *pguiImport, fs []string) {
	f.err = ""
	if f.byGit() {
		f.note = pguiHintFile()
		return
	}
	f.path, f.note = fs[0], ""
	if len(fs) > 1 {
		f.note = fmt.Sprintf(tr("一次只能导入一个文件，已取第一个：%s"), filepath.Base(fs[0]))
	}
}

// pguiSourceBody is the choose step: both sources in the one window, the other disabled as soon as one is used.
func (a *App) pguiSourceBody(c *ui.Context, tk *Tokens, f *pguiImport) {
	file, git := f.hasFile(), f.byGit()
	ui.Text(c, tr("从压缩包或 git 链接导入，二选一。读取后会先给你看它要什么权限、来自哪里，你确认后才安装。")).FontSize(12.5).TextColor(tk.Muted)

	card := func(key, title string, off bool, build func()) {
		col := ui.Column(c.Key(key)).Padding(11, 13).Gap(8).Radius(10).Border(1, tk.Line).Background(tk.Sunken)
		if off {
			col.Opacity(0.62)
		}
		col.Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(650)
			build()
		})
	}
	card("pg-imp-file", tr("从文件导入"), git, func() {
		if file {
			ui.Row(c.Key("pg-imp-chip")).Gap(8).AlignItems(ui.Center).Padding(7, 10).Radius(8).Background(tk.AccentWeak).Children(func() {
				ui.Icon(c, iFolder).FontSize(14).TextColor(tk.Accent)
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					ui.Text(c, filepath.Base(strings.TrimSpace(f.path))).FontSize(12.5).FontWeight(600)
					ui.Text(c, strings.TrimSpace(f.path)).FontSize(11).TextColor(tk.Muted).Selectable()
				})
				if a.iconButton(c, tk, iX, "", tr("清除文件"), false, 0).Clicked() {
					f.path, f.note = "", ""
				}
			})
		} else {
			ui.Column(c.Key("pg-imp-zone")).Padding(14, 12).Gap(8).AlignItems(ui.Center).Radius(8).Border(1, tk.Line).Children(func() {
				ui.Text(c, tr("把 .zip 或 .tar.gz 拖到这个窗口里")).FontSize(12).TextColor(tk.Muted)
				if smallButton(c, tk, tr("选择文件…"), iFolder).Disabled(git).Clicked() && !git {
					a.pguiPickArchive(func(p string) {
						if p != "" && a.pg.imp == f && !f.byGit() {
							f.path, f.err, f.note = p, "", ""
						}
					})
				}
			})
		}
		if git {
			ui.Text(c, pguiHintFile()).FontSize(11.5).TextColor(tk.Warn)
		}
		if f.note != "" && !git {
			ui.Text(c, f.note).FontSize(11.5).TextColor(tk.Warn)
		}
	})
	card("pg-imp-git", tr("从 git 链接导入"), file, func() {
		fieldRow(c, tk, tr("git 链接"), tr("只支持 https。用系统里的 git 读取，不会运行仓库里的任何东西。"), func() {
			ui.TextInput(c.Key("pg-imp-git-url"), &f.gitURL).Placeholder("https://github.com/…").Disabled(file)
		})
		if u := strings.TrimSpace(f.gitURL); u != "" && !strings.HasPrefix(strings.ToLower(u), "https://") {
			ui.Text(c, tr("只支持 https:// 开头的 git 链接")).FontSize(11.5).TextColor(tk.Bad)
		} else if u == "" && strings.TrimSpace(f.gitRef) != "" {
			ui.Text(c, tr("请先填写 git 链接")).FontSize(11.5).TextColor(tk.Bad)
		}
		fieldRow(c, tk, tr("分支、标签或提交"), tr("可不填，默认读默认分支的最新提交。"), func() {
			ui.TextInput(c.Key("pg-imp-git-ref"), &f.gitRef).Placeholder("main / v1.2.0 / 3f2a9c1").Disabled(file)
		})
		if file {
			ui.Text(c, pguiHintGit()).FontSize(11.5).TextColor(tk.Warn)
		}
	})
	errorBox(c, tk, f.err)
}

// pguiSourceOK says exactly one source is set and it is usable.
func (w *pguiImport) sourceOK() bool {
	_, msg := w.source()
	return msg == ""
}

func (a *App) pguiImportFooter(c *ui.Context, tk *Tokens, f *pguiImport) {
	ui.Column(c.Key("pg-imp-foot")).Padding(10, 18, 12, 18).Gap(8).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		pv := f.prev
		if f.step == 2 && pv != nil && pv.Dangerous && !pv.Builtin {
			ui.Checkbox(c.Key("pg-trust"), &f.trust, tr("我已了解风险并信任这个来源"))
		}
		ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Wrap().Children(func() {
			switch f.step {
			case 0:
				if smallButton(c, tk, tr("取消"), nil).Height(30).Clicked() {
					a.pguiCloseImport()
				}
				ok := f.sourceOK()
				if ui.PrimaryButton(c.Key("pg-imp-next"), tr("下一步")).Disabled(!ok).Clicked() && ok {
					a.pguiInspect(f)
				}
			case 2:
				if smallButton(c, tk, tr("取消"), nil).Height(30).Clicked() {
					a.pguiCloseImport()
					return
				}
				label := tr("导入")
				if pv.Update != nil {
					label = tr("更新")
				}
				ok := !pv.Builtin && (!pv.Dangerous || f.trust)
				btn := ui.PrimaryButton(c.Key("pg-imp-go"), label).Disabled(!ok)
				if btn.Clicked() && ok {
					a.pguiInstall(f)
				}
			case 4:
				if smallButton(c, tk, tr("完成"), nil).Height(30).Clicked() {
					a.pguiCloseImport()
					return
				}
				if in := f.done; in != nil && ui.PrimaryButton(c.Key("pg-imp-open"), tr("去设置里启用")).Clicked() {
					a.pguiCloseImport()
					a.pguiGoSettings(in.ID)
				}
			}
		})
	})
}

// pguiGoSettings opens the detail page of a plug-in in the settings.
func (a *App) pguiGoSettings(id string) {
	a.openSettings(tr("插件"))
	if a.Win != nil {
		a.Win.Focus()
	}
	if pg, ok := a.settingsPguiPage(); ok {
		pg.reload(a)
		if pg.find(id) != nil {
			a.pguiOpenDetail(pg, id)
		}
	}
}

// pguiRiskWindow asks the question of a pguiRisk.
func (a *App) pguiRiskWindow(c *ui.Context, tk *Tokens, w, h float32) {
	r := a.pg.risk
	w, h = safeSize(c) // the room the bars and the keyboard leave (the caller's size is the whole window)
	ui.Overlay(c, func() {
		back := ui.Column(c.Key("pg-risk-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.pg.risk = nil
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("pg-risk-win")).Width(min(500, w-32)).MaxHeight(h-32).Radius(14), tk).Border(1, tk.Line).Clip().
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Row(c).Padding(12, 18, 10, 18).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
					ui.Icon(c, iShield).FontSize(16).TextColor(tk.Bad)
					ui.Text(c, r.title).FontWeight(650).FontSize(15).Grow(1).MinWidth(0)
				})
				ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).Padding(12, 18, 12, 18).Gap(8).Children(func() {
						ui.Text(c, r.body).FontSize(12.5).TextColor(tk.Bad).Selectable()
						if r.tick != "" {
							ui.Checkbox(c.Key("pg-risk-tick"), &r.ticked, r.tick)
						}
					})
				})
				ui.Row(c).Padding(10, 18, 12, 18).Gap(8).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
					if smallButton(c, tk, tr("取消"), nil).Height(30).Clicked() {
						a.pg.risk = nil
						return
					}
					ok := r.tick == "" || r.ticked
					if ui.PrimaryButton(c.Key("pg-risk-yes"), r.yes).Disabled(!ok).Clicked() && ok {
						a.pg.risk = nil
						r.onYes()
					}
				})
			})
		})
	})
}

// ---- the preview ----

// pguiKV is a row of a preview: a quiet label and the value.
func pguiKV(c *ui.Context, tk *Tokens, key, label string, value func()) {
	ui.Row(c.Key("pgkv-" + key)).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(tk.Muted).Width(92).Shrink(0)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(value)
	})
}

// pguiSHALines splits a hash into two lines so that it wraps in a narrow window.
func pguiSHALines(s string) string {
	if len(s) == 64 {
		return s[:32] + "\n" + s[32:]
	}
	return s
}

// pguiPreviewBody is what the confirmation shows. compact is the card in the chat: the same facts, less room.
func (a *App) pguiPreviewBody(c *ui.Context, tk *Tokens, pv *pguiPreview, compact bool) {
	if pv == nil {
		return
	}
	mono := func(s string) { ui.Text(c, s).Font(fontMono).FontSize(11.5).Selectable() }
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		a.pguiAvatar(c, tk, pv.Name, 34)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, pv.Name).FontWeight(650).FontSize(14)
				ui.Text(c, "v"+pv.Version).FontSize(12).TextColor(tk.Faint)
				ui.Text(c, pv.ID).Font(fontMono).FontSize(11).TextColor(tk.Faint)
			})
			if pv.Desc != "" {
				ui.Text(c, pv.Desc).FontSize(12).TextColor(tk.Muted)
			}
		})
	})
	if pv.Builtin {
		errorBox(c, tk, tr("这个插件和内置的官方插件同名，不能导入来覆盖它。请改一个 id。"))
	}
	for _, w := range pv.Warnings {
		ui.Text(c, w).FontSize(12).TextColor(tk.Warn).Padding(6, 9).Radius(7).Background(tk.WarnWeak)
	}
	if d := pv.Update; d != nil {
		a.pguiDiffBox(c, tk, pv, d)
	}
	if pv.Dangerous {
		ui.Column(c.Key("pg-pv-danger")).Padding(10, 12).Radius(9).Background(tk.BadWeak).Border(1, tk.Bad.Alpha(0.45)).Gap(4).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iShield).FontSize(15).TextColor(tk.Bad)
				ui.Text(c, tr("危险：这个插件包含会运行的代码")).FontWeight(650).FontSize(13).TextColor(tk.Bad)
			})
			for _, r := range pv.DangerReasons {
				ui.Text(c, "· "+r).FontSize(12).TextColor(tk.Bad)
			}
			ui.Text(c, pguiDangerText()).FontSize(12.5).TextColor(tk.Bad).FontWeight(600).Selectable()
		})
	}

	pguiKV(c, tk, "src", tr("来源"), func() {
		s := pv.Source
		switch s.Kind {
		case pguiSrcGit:
			ui.Text(c, s.URL).FontSize(12.5).Selectable()
			if s.Ref != "" {
				ui.Text(c, tr("分支/标签：")+s.Ref).FontSize(11.5).TextColor(tk.Muted)
			}
			if s.Commit != "" {
				ui.Text(c, tr("提交 ")).FontSize(11.5).TextColor(tk.Muted)
				mono(s.Commit)
			}
		case pguiSrcAI:
			ui.Text(c, tr("AI 助手生成")).FontSize(12.5).FontWeight(600)
			ui.Text(c, tr("内容在对话里，还没有写到磁盘上；你确认后才会安装。")).FontSize(11.5).TextColor(tk.Muted)
		default:
			ui.Text(c, firstNonEmpty(s.Name, tr("压缩包"))).FontSize(12.5).Selectable()
			if s.SHA256 != "" {
				ui.Text(c, "SHA-256").FontSize(11).TextColor(tk.Muted)
				mono(pguiSHALines(s.SHA256))
			}
		}
	})
	if pv.Author != "" || pv.Homepage != "" {
		pguiKV(c, tk, "author", tr("作者与主页"), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				if pv.Author != "" {
					ui.Text(c, pv.Author).FontSize(12.5).Selectable()
				}
				pill(c, tr("未验证"), tk.Warn, tk.WarnWeak)
			})
			if pv.Homepage != "" {
				ui.Text(c, pv.Homepage).FontSize(12).TextColor(tk.Muted).Selectable()
			}
			ui.Text(c, tr("这是插件清单里自己写的，应用没有核实。")).FontSize(11).TextColor(tk.Faint)
		})
	}
	if len(pv.Execs) > 0 {
		pguiKV(c, tk, "exec", tr("会运行的程序或脚本"), func() {
			for _, e := range pv.Execs {
				ui.Text(c, e.Path).Font(fontMono).FontSize(12).FontWeight(600).Selectable()
				if e.SHA256 != "" {
					mono("sha256 " + pguiSHALines(e.SHA256))
				}
			}
		})
	}
	if len(pv.ThirdParty) > 0 {
		pguiKV(c, tk, "third", tr("声明的第三方代码"), func() {
			for _, t := range pv.ThirdParty {
				if t.Name != "" && t.Name != t.URL {
					ui.Text(c, t.Name).FontSize(12.5).FontWeight(600)
				}
				mono(t.URL)
			}
			ui.Text(c, tr("运行时会从这些地址下载代码。")).FontSize(11).TextColor(tk.Faint)
		})
	}
	pguiKV(c, tk, "hosts", tr("访问的主机"), func() {
		if len(pv.Hosts) == 0 {
			ui.Text(c, tr("无")).FontSize(12.5).TextColor(tk.Faint)
		}
		for _, h := range pv.Hosts {
			mono(h)
		}
	})
	pguiKV(c, tk, "secrets", tr("使用的密钥"), func() {
		if len(pv.Secrets) == 0 {
			ui.Text(c, tr("无")).FontSize(12.5).TextColor(tk.Faint)
		}
		for _, s := range pv.Secrets {
			mono(s)
		}
		if len(pv.Secrets) > 0 {
			ui.Text(c, tr("密钥由你在设置里填，只存在系统钥匙串。")).FontSize(11).TextColor(tk.Faint)
		}
	})
	pguiKV(c, tk, "actions", fmt.Sprintf(tr("动作（%d）"), len(pv.Actions)), func() {
		shown := pv.Actions
		if compact && len(shown) > 8 {
			shown = shown[:8]
		}
		for _, ac := range shown {
			ac := ac
			ui.Row(c.Key("pgact-" + ac.Name)).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, ac.Name).Font(fontMono).FontSize(12)
				l, fg, bg := pguiRiskLabel(tk, ac.Risk)
				pill(c, l, fg, bg)
				if ac.Summary != "" && !compact {
					ui.Text(c, ac.Summary).FontSize(11.5).TextColor(tk.Muted)
				}
			})
		}
		if compact && len(pv.Actions) > len(shown) {
			ui.Text(c, fmt.Sprintf(tr("…另有 %d 个"), len(pv.Actions)-len(shown))).FontSize(11.5).TextColor(tk.Faint)
		}
	})
	if len(pv.Files) > 0 {
		pguiKV(c, tk, "files", fmt.Sprintf(tr("文件（%d）"), len(pv.Files)), func() {
			for _, f := range pv.Files {
				mono(f)
			}
		})
	}
}

// pguiDiffBox shows what an update changes in the permissions.
func (a *App) pguiDiffBox(c *ui.Context, tk *Tokens, pv *pguiPreview, d *pguiDiff) {
	bigger := len(d.Hosts)+len(d.Secrets)+len(d.Actions)+len(d.Raised) > 0 || d.NewExec || d.NewDanger
	fg, bg := tk.Muted, tk.Sunken
	if bigger {
		fg, bg = tk.Warn, tk.WarnWeak
	}
	ui.Column(c.Key("pg-diff")).Padding(9, 12).Radius(9).Background(bg).Gap(3).Children(func() {
		ui.Text(c, fmt.Sprintf(tr("更新：v%s → v%s"), d.From, pv.Version)).FontWeight(650).FontSize(12.5).TextColor(fg)
		if !bigger {
			ui.Text(c, tr("权限没有变化。")).FontSize(12).TextColor(tk.Muted)
			return
		}
		ui.Text(c, tr("新版要的权限比旧版多，请看清再确认：")).FontSize(12).TextColor(fg)
		line := func(label string, l []string) {
			if len(l) > 0 {
				ui.Text(c, label+strings.Join(l, tr("、"))).FontSize(12).Selectable()
			}
		}
		line(tr("新增主机："), d.Hosts)
		line(tr("新增密钥："), d.Secrets)
		line(tr("新增动作："), d.Actions)
		line(tr("风险升高："), d.Raised)
		if d.NewExec {
			ui.Text(c, tr("新增了会运行的程序或脚本。")).FontSize(12).TextColor(tk.Bad)
		}
		if d.NewDanger {
			ui.Text(c, tr("旧版不含代码，这一版会运行代码。")).FontSize(12).TextColor(tk.Bad)
		}
	})
}

var _ = filepath.Base
