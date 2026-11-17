package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/traffic"
)

var (
	fgIClip    = icon(`<path d="M12.5 7.2 7.3 12.4a3 3 0 0 1-4.2-4.2l5.4-5.4a2 2 0 0 1 2.8 2.8L6 11a1 1 0 0 1-1.4-1.4l4.8-4.8"/>`, ``)
	fgIFile    = icon(`<path d="M4 2h5l3 3v9H4z"/><path d="M9 2v3h3M6 8.5h4M6 11h4"/>`, ``)
	fgIScript  = icon(`<path d="M4 2h5l3 3v9H4z"/><path d="m6 8.5 1.5 1.2L6 11M8.5 11.5H10"/>`, ``)
	fgIArchive = icon(`<rect x="2.5" y="3" width="11" height="3" rx="1"/><path d="M3.5 6v7h9V6M6.5 9h3"/>`, ``)
	fgIImage   = icon(`<rect x="2" y="3" width="12" height="10" rx="1.5"/><circle cx="6" cy="6.5" r="1.1"/><path d="m3 12 3.5-3.5 2.5 2.5 2-2 2.5 2.5"/>`, ``)
	fgIUpload  = icon(`<path d="M8 11V3M4.5 6.5 8 3l3.5 3.5M3 13h10"/>`, ``)
)

// fgIcon is the icon of a kind of file.
func fgIcon(a fgAttachment) *ui.SVG {
	switch {
	case a.HardDeny:
		return iLock
	case a.Kind == fgFolder:
		return iFolder
	}
	switch a.Kind {
	case fgScript:
		return fgIScript
	case fgArchive, fgPackage, fgBackup:
		return fgIArchive
	case fgImage:
		return fgIImage
	case fgSSHConfig, fgHostList:
		return iList
	}
	return fgIFile
}

func fgSize(n int64) string { return traffic.FormatBytes(n) }

func fgShort(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// fgBody wraps the conversation so that the whole of it takes dropped files, and shows the veil while files are
// dragged over it.
func (a *App) fgBody(c *ui.Context, tk *Tokens, p *aiPanel, body func()) {
	if p.fx == nil {
		body()
		return
	}
	wrap := ui.Column(c.Key("fgbody")).Grow(1).Basis(0).MinWidth(0).MinHeight(0)
	if fs := wrap.DroppedFiles(); fs != nil {
		p.fgAdd(fs)
	}
	over := wrap.FileDragOver() || p.fx.showVeil
	wrap.Children(func() {
		body()
		if over {
			a.fgVeil(c, tk, tr("松开即添加到对话"), tr("文件只在这台电脑上读取，助手只能按附件编号使用"))
		}
	})
}

// fgVeil covers its parent while files are dragged over it.
func (a *App) fgVeil(c *ui.Context, tk *Tokens, title, sub string) {
	ui.Column(c.Key("fgveil")).Absolute().Left(6).Right(6).Top(6).Bottom(6).Radius(12).Background(tk.AccentWeak.Alpha(0.92)).
		Border(2, tk.Accent).Gap(6).AlignItems(ui.Center).Justify(ui.Center).PassThrough().Children(func() {
		ui.Icon(c, fgIClip).FontSize(26).TextColor(tk.Accent)
		ui.Text(c, title).FontSize(14).FontWeight(650).TextColor(tk.Accent)
		if sub != "" {
			ui.Text(c, sub).FontSize(11.5).TextColor(tk.Muted).Padding(0, 16).TextAlign(ui.Center)
		}
	})
}

// fgChips is the attachments above the input.
func (a *App) fgChips(c *ui.Context, tk *Tokens, p *aiPanel) {
	fx := p.fx
	if fx == nil || len(fx.atts) == 0 && fx.adding == 0 && len(fx.errs) == 0 {
		return
	}
	ui.Column(c.Key("fgchips")).Gap(6).Children(func() {
		if len(fx.atts) > 0 {
			ui.Scroll(c.Key("fgscroll")).MaxHeight(fgScrollMax).Shrink(0).Children(func() { // many files scroll instead of covering the conversation
				ui.Row(c.Key("fgrow")).Gap(6).Wrap().Children(func() {
					for _, att := range fx.atts {
						a.fgChip(c.Key(att.ID), tk, p, att)
					}
				})
			})
		}
		if fx.adding > 0 {
			ui.Row(c.Key("fgadding")).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(12, 12)
				ui.Textf(c, tr("正在读取 %d 个文件…"), fx.adding).FontSize(11.5).TextColor(tk.Muted)
			})
		}
		if len(fx.errs) > 0 {
			ui.Row(c.Key("fgerrs")).Gap(8).Padding(6, 9).Radius(8).Background(tk.WarnWeak).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, iInfo).FontSize(13).TextColor(tk.Warn).Shrink(0)
				ui.Text(c, tr("没有添加：")+strings.Join(fx.errs, tr("；"))).FontSize(11.5).TextColor(tk.Fg).Grow(1).Basis(0).MinWidth(0)
				if ui.ButtonBase(c.Key("fgerrx")).Size(18, 18).Radius(5).Center().Cursor(ui.CursorPointer).Label(tr("知道了")).Children(func() {
					ui.Icon(c, iX).FontSize(11).TextColor(tk.Muted)
				}).Clicked() {
					fx.errs = nil
				}
			})
		}
		if fx.askL4 != "" {
			if att := fx.find(fx.askL4); att != nil {
				a.fgAskL4(c, tk, p, *att)
			}
		}
		if fx.askL3 != "" {
			if att := fx.find(fx.askL3); att != nil {
				a.fgAskL3(c, tk, p, *att)
			}
		}
	})
}

func (a *App) fgAskL3(c *ui.Context, tk *Tokens, p *aiPanel, att fgAttachment) {
	ui.Column(c.Key("fgl3")).Gap(6).Padding(8, 10).Radius(8).Background(tk.WarnWeak).Children(func() {
		ui.Text(c, fmt.Sprintf(tr("要让助手读取 %s 的全文吗？"), fgEscName(att.Name))).FontSize(12.5).FontWeight(650)
		ui.Text(c, tr("全文（有大小上限）会先在本机脱敏，再发给模型，每次发送都会在对话里留一行记录。文件里的密码、密钥可能不是都能识别出来。")).
			FontSize(11.5).TextColor(tk.Muted).LineHeight(1.45)
		ui.Row(c).Gap(6).Children(func() {
			if accentButton(c, tk, tr("允许读取全文"), nil).Height(26).Clicked() {
				p.fgSetLevel(att.ID, fgL3, true)
			}
			if smallButton(c, tk, tr("取消"), nil).Clicked() {
				p.fx.askL3 = ""
			}
		})
	})
}

// fgChip is one attachment: icon, name, size, reading level, remove, and its recommended actions.
func (a *App) fgChip(c *ui.Context, tk *Tokens, p *aiPanel, att fgAttachment) {
	fx := p.fx
	dim := att.Invalid
	fg := tk.Fg
	if dim {
		fg = tk.Faint
	}
	card := ui.Column(c).Radius(9).Border(1, tk.Line).Background(tk.Sunken.Alpha(0.5)).MinWidth(0).Shrink(1)
	if dim {
		card.Opacity(0.7)
	}
	card.Children(func() {
		ui.Row(c.Key("top")).Padding(2, 4, 2, 8).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
			ic := tk.Muted
			if att.HardDeny {
				ic = tk.Warn
			}
			ui.Icon(c, fgIcon(att)).FontSize(14).TextColor(ic).Shrink(0)
			ui.Text(c, fgEscName(att.Name)).FontSize(12).FontWeight(600).TextColor(fg).SingleLine().Shrink(1).MinWidth(0).MaxWidth(180).
				Tooltip(fgEscName(att.Name) + sha(att))
			size := fgSize(att.Size)
			if att.Kind == fgFolder {
				size = fmt.Sprintf(tr("%d 个文件"), att.Files)
			}
			ui.Text(c, size).FontSize(11).TextColor(tk.Faint).FontFeatures("tnum").SingleLine().Shrink(0)
			switch {
			case att.Invalid:
				pillLabel(c, tr("已失效"), tk.Muted, tk.Sunken)
			case att.HardDeny:
				pillLabel(c, tr("不会发给 AI"), tk.Warn, tk.WarnWeak)
			case att.Kind == fgImage:
				a.fgImageButton(c, tk, p, att)
			case att.Kind.readable():
				a.fgLevelButton(c, tk, p, att)
			}
			a.fgActionsButton(c, tk, p, att)
			if ui.ButtonBase(c.Key("x")).Size(20, 20).Radius(6).Center().Cursor(ui.CursorPointer).Shrink(0).Label(tr("移除") + " " + fgEscName(att.Name)).Children(func() {
				ui.Icon(c, iX).FontSize(11).TextColor(tk.Muted)
			}).Clicked() {
				p.fgRemove(att.ID)
			}
		})
		if att.Why != "" && att.Invalid {
			ui.Text(c, att.Why).FontSize(11).TextColor(tk.Faint).Padding(0, 8, 4, 8)
		}
		if msg := fx.lvErr[att.ID]; msg != "" {
			ui.Text(c, msg).FontSize(11).TextColor(tk.Bad).Padding(0, 8, 4, 8)
		}
	})
}

func sha(att fgAttachment) string {
	if att.SHA256 == "" {
		return ""
	}
	return "\nSHA-256 " + fgShort(att.SHA256)
}

// fgLevelButton is the reading level drop-down of a text file.
func (a *App) fgLevelButton(c *ui.Context, tk *Tokens, p *aiPanel, att fgAttachment) {
	on := att.Level >= fgL2
	b := ui.ButtonBase(c.Key("lv")).Height(20).Padding(0, 6).Radius(6).Row().AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Shrink(0).
		Tooltip(tr("助手能读这个文件的多少内容")).Label(fmt.Sprintf(tr("%s 的读取等级"), fgEscName(att.Name)))
	if on {
		b.Background(tk.WarnWeak)
	} else if b.Hovered() {
		b.Background(tk.Sunken)
	}
	b.Children(func() {
		col := tk.Muted
		if on {
			col = tk.Warn
		}
		ui.Text(c, att.Level.String()).FontSize(11).FontWeight(650).TextColor(col).Font(fontMono)
		ui.Icon(c, iDown).FontSize(10).TextColor(tk.Faint)
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(tr("L0 只看文件名、大小和结构摘要")).Checked(att.Level == fgL0).Chosen() {
			p.fgSetLevel(att.ID, fgL0, false)
		}
		if m.Item(tr("L2 头部、尾部和关键行（脱敏）")).Checked(att.Level == fgL2).Chosen() {
			p.fgSetLevel(att.ID, fgL2, false)
		}
		if m.Item(tr("L3 全文（脱敏，需再确认）")).Checked(att.Level == fgL3).Chosen() {
			p.fgSetLevel(att.ID, fgL3, false)
		}
	}, a.menuLook(tk))
}

// fgClipButton is the paperclip next to the input.
func (a *App) fgClipButton(c *ui.Context, tk *Tokens, p *aiPanel) {
	if p.fx == nil {
		return
	}
	b := ui.ButtonBase(c.Key("fgclip")).Size(34, 34).Radius(9).Center().Shrink(0).Cursor(ui.CursorPointer).Label(tr("添加文件")).Tooltip(tr("添加文件（也可以直接把文件拖进来）"))
	if b.Hovered() {
		b.Background(tk.Sunken)
	}
	b.Children(func() { ui.Icon(c, fgIClip).FontSize(17).TextColor(tk.Muted) })
	if b.Clicked() {
		a.pickOpenMulti(tr("添加文件到对话"), func(paths []string) { p.fgAdd(paths) })
	}
}

// ---- in the stream ----

// fgFilesCard is what the user attached to a message: one small card per file.
func (a *App) fgFilesCard(c *ui.Context, tk *Tokens, m *aiMsg) {
	ui.Row(c).Justify(ui.End).Children(func() {
		ui.Column(c).Gap(4).AlignItems(ui.End).MaxWidth(340).Children(func() {
			for i, f := range m.files {
				ui.Row(c.Key(i)).Gap(8).Padding(6, 10).Radius(10).Border(1, tk.Line).Background(tk.Panel).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ic := tk.Muted
					if f.HardDeny {
						ic = tk.Warn
					}
					ui.Icon(c, fgIcon(f)).FontSize(15).TextColor(ic).Shrink(0)
					ui.Column(c).Gap(1).Shrink(1).MinWidth(0).Children(func() {
						col := tk.Fg
						if f.Invalid {
							col = tk.Faint
						}
						ui.Text(c, fgEscName(f.Name)).FontSize(12.5).FontWeight(600).TextColor(col).SingleLine()
						meta := fgSize(f.Size)
						if f.Kind == fgFolder {
							meta = fmt.Sprintf(tr("%d 个文件"), f.Files)
						}
						if f.SHA256 != "" {
							meta += " · " + fgShort(f.SHA256)
						}
						ui.Text(c, meta).FontSize(10.5).TextColor(tk.Faint).Font(fontMono).SingleLine()
					})
					switch {
					case f.Invalid:
						pillLabel(c, tr("已失效"), tk.Muted, tk.Sunken)
					case f.HardDeny:
						pillLabel(c, tr("不会发给 AI"), tk.Warn, tk.WarnWeak)
					}
				})
			}
		})
	})
}

// fgNote is a line the conversation keeps about files: a reading level changed, content was sent.
func (a *App) fgNote(c *ui.Context, tk *Tokens, m *aiMsg) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(1, 2).Children(func() {
		ui.Icon(c, iEye).FontSize(12).TextColor(tk.Faint).Shrink(0)
		ui.Text(c, m.text).FontSize(11.5).TextColor(tk.Muted).Grow(1).Basis(0).MinWidth(0)
	})
}

// fgOpLabel names a kind of transfer.
func fgOpLabel(op string) string {
	switch op {
	case "run":
		return tr("运行")
	case "download":
		return tr("取回")
	case "pipe":
		return tr("送入命令")
	case "deploy":
		return tr("部署")
	}
	return tr("上传")
}

// fgProgressLine is an upload, run or download in flight: how much is done, how fast, and a way to cancel.
func (a *App) fgProgressLine(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	pr := m.prog
	if pr == nil {
		return
	}
	ui.Column(c).Gap(5).Padding(7, 10).Radius(9).Border(1, tk.Line).Children(func() {
		ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
			switch pr.State {
			case "done":
				ui.Icon(c, iCheck).FontSize(13).TextColor(tk.OK)
			case "failed":
				ui.Icon(c, iX).FontSize(13).TextColor(tk.Bad)
			case "cancelled":
				ui.Icon(c, iX).FontSize(13).TextColor(tk.Muted)
			default:
				ui.Spinner(c).Size(13, 13)
			}
			head := fgOpLabel(pr.Op) + " " + fgEscName(pr.Name)
			if pr.Target != "" {
				head += " → " + pr.Target
			}
			ui.Text(c, head).FontSize(12).FontWeight(600).SingleLine().Grow(1).Basis(0).MinWidth(0)
			if pr.State == "running" && p != nil && p.fx != nil {
				if smallButton(c, tk, tr("取消"), nil).Height(22).Clicked() {
					p.fgCancel(m)
				}
			}
		})
		frac := float32(0)
		if pr.Total > 0 {
			frac = float32(pr.Done) / float32(pr.Total)
		}
		frac = min(max(frac, 0), 1)
		if pr.State == "done" {
			frac = 1
		}
		ui.Row(c.Key("bar")).Height(4).Radius(2).Background(tk.Sunken).Clip().Children(func() {
			col := tk.Accent
			if pr.State == "failed" {
				col = tk.Bad
			} else if pr.State == "cancelled" {
				col = tk.Faint
			}
			ui.Box(c.Key("fill")).Grow(frac).Basis(0).Background(col)
			ui.Box(c.Key("rest")).Grow(1 - frac).Basis(0)
		})
		var sub string
		switch pr.State {
		case "done":
			sub = tr("已完成") + " · " + fgSize(pr.Total)
		case "failed":
			sub = tr("失败：") + pr.Err
		case "cancelled":
			sub = tr("已取消")
		default:
			sub = fgSize(pr.Done) + " / " + fgSize(pr.Total)
			if pr.Speed > 0 {
				sub += " · " + fgSize(int64(pr.Speed)) + "/s"
			}
		}
		ui.Text(c, sub).FontSize(11).TextColor(tk.Muted).FontFeatures("tnum").Selectable()
	})
}

// fgGenCard is a file the assistant wrote: a preview, save to this computer, upload.
func (a *App) fgGenCard(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	g := m.gen
	if g == nil {
		return
	}
	ui.Column(c).Radius(10).Border(1, tk.Accent.Alpha(0.4)).Clip().Children(func() {
		ui.Row(c).Padding(7, 10).Gap(7).AlignItems(ui.Center).Background(tk.AccentWeak).Children(func() {
			ui.Icon(c, fgIFile).FontSize(14).TextColor(tk.Accent)
			ui.Text(c, fgEscName(g.Name)).FontSize(12.5).FontWeight(650).TextColor(tk.Accent).SingleLine().Grow(1).Basis(0).MinWidth(0)
			ui.Text(c, fgSize(g.Size)).FontSize(11).TextColor(tk.Muted).FontFeatures("tnum").Shrink(0)
			pillLabel(c, tr("助手生成"), tk.Accent, tk.Panel)
		})
		if g.Preview != "" {
			ui.Text(c, g.Preview).Font(fontMono).FontSize(11.5).Padding(8, 10).Background(tk.Sunken.Alpha(0.5)).Selectable().MaxHeight(180).Clip()
		}
		ui.Row(c).Padding(7, 10).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			if p == nil || p.fx == nil {
				return
			}
			if smallButton(c, tk, tr("保存到本机"), iSave).Clicked() {
				p.fgSaveGen(m)
			}
			if smallButton(c, tk, tr("上传"), fgIUpload).Clicked() && !p.busy && p.sess != nil {
				on := tr("到服务器上（请先问我目标服务器和路径）")
				if h := p.fgHost(); h != "" {
					on = fmt.Sprintf(tr("到 %s 上（请先问我目标路径）"), h)
				}
				p.send(fmt.Sprintf(tr("把助手生成的文件 %s（%s）上传%s"), g.ID, fgEscName(g.Name), on))
			}
			if g.Saved != "" {
				status(c, tk, iCheck, fmt.Sprintf(tr("已保存为 %s"), fgEscName(g.Saved)), tk.OK)
			}
		})
	})
}

// fgConfirmBody is the part of a confirmation card that is about a file: what, how big, which content, where to.
func (a *App) fgConfirmBody(c *ui.Context, tk *Tokens, fc *fgConfirm) {
	row := func(k string, v func()) {
		ui.Row(c.Key("fc-" + k)).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Text(c, k).FontSize(11.5).TextColor(tk.Muted).Width(64).Shrink(0)
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(v)
		})
	}
	mono := func(s string) { ui.Text(c, s).Font(fontMono).FontSize(11.5).Selectable() }
	ui.Column(c.Key("fcbody")).Gap(5).Padding(7, 9).Radius(7).Background(tk.Sunken).Children(func() {
		row(tr("文件"), func() {
			ui.Text(c, fgEscName(fc.Name)+" · "+fgSize(fc.Size)).FontSize(12).FontWeight(600).Selectable()
		})
		if fc.SHA256 != "" {
			row("SHA-256", func() { mono(fc.SHA256) })
		}
		if fc.Target != "" {
			row(tr("目标"), func() { ui.Text(c, fc.Target).FontSize(12).Selectable() })
		}
		if fc.Path != "" {
			row(tr("路径"), func() {
				mono(fc.Path)
				if fc.SysDir {
					ui.Text(c, tr("这是系统目录，写错会影响服务器运行")).FontSize(11.5).TextColor(tk.Bad)
				}
			})
		}
		if fc.Mode != "" {
			row(tr("权限"), func() { mono(fc.Mode) })
		}
		if fc.Overwrite {
			row(tr("覆盖"), func() {
				ui.Text(c, tr("会覆盖已有的同名文件")).FontSize(12).TextColor(tk.Warn)
				if fc.Backup != "" {
					ui.Text(c, tr("旧文件先备份到 ")+fc.Backup).FontSize(11.5).TextColor(tk.Muted).Selectable()
				}
			})
		}
		if fc.Summary != "" {
			row(tr("脚本摘要"), func() { ui.Text(c, fc.Summary).Font(fontMono).FontSize(11.5).Selectable() })
		}
		if len(fc.RiskHits) > 0 {
			row(tr("风险命中"), func() {
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for i, h := range fc.RiskHits {
						ui.Text(c.Key(i), h).Font(fontMono).FontSize(11).Padding(1, 6).Radius(5).Background(tk.WarnWeak).TextColor(tk.Warn)
					}
				})
			})
		}
		if fc.VerifyCmd != "" {
			row(tr("校验命令"), func() { mono(fc.VerifyCmd) })
		} else if fc.Unchecked {
			row(tr("校验"), func() {
				ui.Text(c, tr("没有找到适合这个文件的校验命令，只会上传，不会校验")).FontSize(12).TextColor(tk.Warn)
			})
		}
		if fc.Rollback != "" {
			row(tr("回滚方案"), func() { ui.Text(c, fc.Rollback).FontSize(12).Selectable() })
		}
	})
}

// fgScrollMax is the tallest the attachment strip gets: two rows of chips, then it scrolls.
const fgScrollMax = 2*fgChipHeight + 6

// fgChipHeight is one chip, one line.
const fgChipHeight = 26

// fgActionsButton is the chip's "操作" menu: the recommended actions (upload, run, deploy …) that used to be a second
// row of buttons under every chip.
func (a *App) fgActionsButton(c *ui.Context, tk *Tokens, p *aiPanel, att fgAttachment) {
	if len(att.Actions) == 0 || att.Invalid {
		return
	}
	acts := att.Actions
	if fb := a.fileAPI(); fb != nil { // worded again each frame, so a language switch reaches chips already there
		acts = fb.Suggest(att, p.fgHost())
	}
	if len(acts) == 0 {
		return
	}
	busy := p.busy || p.sess == nil
	b := ui.ButtonBase(c.Key("acts")).Height(20).Padding(0, 6).Radius(6).Row().AlignItems(ui.Center).Gap(3).Shrink(0).Cursor(ui.CursorPointer).
		Border(1, tk.Accent.Alpha(0.35)).Tooltip(tr("对这个文件可以做的事")).Label(fmt.Sprintf(tr("%s 的操作"), fgEscName(att.Name)))
	if b.Hovered() && !busy {
		b.Background(tk.AccentWeak)
	}
	b.Children(func() {
		col := tk.Accent
		if busy {
			col = tk.Faint
		}
		ui.Text(c, tr("操作")).FontSize(11).FontWeight(600).TextColor(col)
		ui.Icon(c, iDown).FontSize(10).TextColor(col)
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		for _, act := range acts {
			if m.Item(act.Label).Tooltip(act.Prompt).Disabled(busy).Chosen() {
				p.fgAct(act, att)
			}
		}
	}, a.menuLook(tk))
}
