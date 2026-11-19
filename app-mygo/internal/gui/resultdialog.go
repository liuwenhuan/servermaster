package gui

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	qrcode "github.com/skip2/go-qrcode"

	"github.com/vpsmaster/app-mygo/internal/cmdspec"
	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/xray"
)

// resultEntry is what a command reported on one server (see docs/commands-spec.md: the result protocol).
type resultEntry struct {
	alias string
	ok    bool
	res   cmdspec.Result // with {{host}} and {{name}} filled in
	err   string         // why it failed
	log   string         // the end of the output of a failed run
	qr    map[int]*ui.Bitmap
}

// firstQR is the QR code of the first link block that has one.
func (e *resultEntry) firstQR() *ui.Bitmap {
	for i := range e.res.Blocks {
		if q := e.qr[i]; q != nil {
			return q
		}
	}
	return nil
}

// resultDialog is the window that opens when a command that reports a result has run: its blocks (links with a QR
// code, facts, tables, text, logs) when it worked, the error and the log when it did not.
type resultDialog struct {
	title   string
	entries []*resultEntry
}

// qrBitmap draws text as a QR code (black on white, with the quiet zone around it).
func qrBitmap(text string) *ui.Bitmap {
	q, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		return nil
	}
	return ui.NewBitmap(q.Image(256)).Pixelated()
}

// checkResult opens the result window once a run of a command is over, when the command reports results: any
// server printed a result line, or the command declares `result: true`, or it is the Xray command (whose older
// result line is converted).
func (a *App) checkResult(b *batchSheet) {
	if b.phase != "done" || b.resultShown {
		return
	}
	t, ok := b.template()
	if !ok {
		return
	}
	reports := t.Result || t.ID == xray.TemplateID
	for _, id := range b.targets {
		if it := b.items[id]; it != nil && cmdspec.Has(it.output) {
			reports = true
		}
	}
	b.resultShown = true
	if !reports {
		return
	}
	d := &resultDialog{title: t.Name}
	for _, id := range b.targets {
		it := b.items[id]
		if it == nil || it.status == jobs.Skipped {
			continue
		}
		sv, _ := a.Core.Server(id)
		e := &resultEntry{alias: sv.Alias, qr: map[int]*ui.Bitmap{}}
		r, found := cmdspec.Parse(it.output, sv.Host, sv.Alias)
		switch {
		case found:
			e.res, e.ok = r, r.OK
			if r.Title != "" && len(d.entries) == 0 {
				d.title = r.Title
			}
			if r.OK {
				for i, bl := range r.Blocks {
					if bl.Kind == cmdspec.KindLink && bl.QR && bl.URL != "" {
						e.qr[i] = qrBitmap(bl.URL)
					}
				}
			} else {
				e.err, e.log = r.Error, cmdspec.LogTail(it.output)
			}
		case it.status == jobs.OK && !t.Result && t.ID != xray.TemplateID:
			continue // this server printed no result: nothing to show for it
		default:
			msg := tr("没有给出结果")
			if t.ID == xray.TemplateID {
				msg = tr("没有走完安装流程")
			}
			e.err, e.log = firstNonEmpty(it.err, msg), cmdspec.LogTail(it.output)
		}
		d.entries = append(d.entries, e)
	}
	if len(d.entries) > 0 {
		a.result = d
	}
}

func (a *App) resultWindow(c *ui.Context, tk *Tokens, w, h float32) {
	d := a.result
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.result = nil
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("result")).Width(min(540, w-32)).MaxHeight(h-32).Radius(14), tk).Border(1, tk.Line).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Row(c).Padding(14, 14, 10, 18).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tr(d.title)).FontWeight(650).FontSize(15).Grow(1)
					if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
						a.result = nil
					}
				})
				ui.Scroll(c).MaxHeight(h - 96).Children(func() {
					ui.Column(c).Padding(0, 18, 18, 18).Gap(18).Children(func() {
						for i, e := range d.entries {
							a.resultEntryView(c.Key(fmt.Sprintf("re%d", i)), tk, e, len(d.entries) > 1)
						}
					})
				})
			})
		})
	})
}

func (a *App) resultEntryView(c *ui.Context, tk *Tokens, e *resultEntry, named bool) {
	ui.Column(c).Gap(10).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if named {
				ui.Text(c, e.alias).FontWeight(600).FontSize(13.5)
			}
			if e.ok {
				pill(c, firstNonEmpty(tr(e.res.Summary), tr("成功")), tk.OK, tk.OKWeak)
			} else {
				pill(c, tr("失败"), tk.Bad, tk.BadWeak)
			}
		})
		if !e.ok {
			ui.Text(c, e.err).FontSize(13).FontWeight(600).TextColor(tk.Bad).Selectable()
		}
		for i, b := range e.res.Blocks {
			a.resultBlock(c.Key(fmt.Sprintf("b%d", i)), tk, e, i, b)
		}
		if e.ok {
			return
		}
		ui.Text(c, tr("错误日志")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
		a.outputView(c, tk, "errlog", tr("错误日志"), e.log, 240)
		ui.Row(c).Children(func() {
			if smallButton(c, tk, tr("复制日志"), nil).Clicked() {
				c.WriteClipboard(e.err + "\n\n" + e.log)
				c.Toast(tr("已复制错误日志"))
			}
		})
	})
}

func blockTitle(c *ui.Context, tk *Tokens, title string) {
	if title != "" {
		ui.Text(c, tr(title)).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
	}
}

func (a *App) resultBlock(c *ui.Context, tk *Tokens, e *resultEntry, i int, b cmdspec.Block) {
	ui.Column(c).Gap(8).Children(func() {
		blockTitle(c, tk, b.Title)
		switch b.Kind {
		case cmdspec.KindLink:
			ui.Text(c, b.URL).Font(fontMono).FontSize(11.5).Padding(10).Radius(8).Background(tk.Sunken).Selectable()
			ui.Row(c).Gap(8).Children(func() {
				if accentButton(c, tk, tr("复制链接"), iCheck).Clicked() {
					c.WriteClipboard(b.URL)
					c.Toast(tr("已复制分享链接"))
				}
			})
			if q := e.qr[i]; q != nil {
				ui.Column(c).AlignItems(ui.Center).Padding(4, 0).Children(func() {
					ui.Image(c.Key("qr"), q).Size(220, 220).Radius(6)
					ui.Text(c, tr("用客户端扫码导入")).FontSize(11.5).TextColor(tk.Faint).Margin(6, 0, 0, 0)
				})
			}
		case cmdspec.KindKV:
			ui.Column(c).Gap(3).Children(func() {
				for j, p := range b.Pairs {
					ui.Row(c.Key(fmt.Sprintf("kv%d", j))).Gap(10).AlignItems(ui.Start).Children(func() {
						ui.Text(c, tr(p.K)).FontSize(12).TextColor(tk.Muted).Width(96).Shrink(0)
						ui.Text(c, p.V).FontSize(12).Grow(1).MinWidth(0).Selectable()
					})
				}
			})
		case cmdspec.KindTable:
			ui.Column(c).Radius(8).Border(1, tk.Line).Clip().Children(func() {
				ui.Row(c).Padding(6, 10).Gap(10).Background(tk.Sunken).Children(func() {
					for _, col := range b.Columns {
						ui.Text(c, tr(col)).FontSize(11.5).FontWeight(650).TextColor(tk.Muted).Grow(1).Basis(0).MinWidth(0)
					}
				})
				for j, row := range b.Rows {
					ui.Row(c.Key(fmt.Sprintf("row%d", j))).Padding(6, 10).Gap(10).AlignItems(ui.Start).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
						for _, cell := range row {
							ui.Text(c, string(cell)).FontSize(12).Grow(1).Basis(0).MinWidth(0).Selectable()
						}
					})
				}
			})
		case cmdspec.KindLog:
			a.outputView(c, tk, fmt.Sprintf("log%d", i), tr("日志"), b.Text, 240)
			ui.Row(c).Children(func() {
				if smallButton(c, tk, tr("复制日志"), nil).Clicked() {
					c.WriteClipboard(b.Text)
					c.Toast(tr("已复制错误日志"))
				}
			})
		default: // text, and any kind this version does not know
			ui.Text(c, b.Text).FontSize(13).Selectable()
		}
	})
}
