package gui

import (
	"fmt"
	"sort"

	"github.com/egoist/mygo/ui"
)

// queueView is the transfer queue at the bottom of the file window.
func (fw *fmWin) queueView(c *ui.Context, tk *Tokens, w float32) {
	q := &fw.queue
	if len(q.tasks) == 0 {
		return
	}
	running, queued, failed, done := q.counts()
	panel := ui.Column(c.Key("fm-queue")).Shrink(0).Margin(0, 12, 10, 12).Radius(10).Border(1, tk.Line).Clip().Transition(dockIn(false))
	fw.app.surface(panel, tk)
	panel.Children(func() {
		ui.Row(c.Key("qh")).Height(34).Padding(0, 6, 0, 12).Gap(8).AlignItems(ui.Center).Background(tk.Sunken.Alpha(0.35)).Children(func() {
			ui.Icon(c, iXfer).FontSize(14).TextColor(tk.Accent)
			ui.Text(c, tr("传输")).FontWeight(650).FontSize(12.5)
			sum := ""
			switch {
			case running+queued > 0:
				sum = fmt.Sprintf(tr("%d 进行中 · %d 排队"), running, queued)
			default:
				sum = fmt.Sprintf(tr("%d 完成"), done)
			}
			if failed > 0 {
				sum += fmt.Sprintf(tr(" · %d 失败"), failed)
			}
			ui.Text(c, sum).FontSize(12).TextColor(tk.Muted).SingleLine().Shrink(1).MinWidth(0)
			ui.Spacer(c)
			if done > 0 || len(q.tasks) > running+queued+failed {
				if smallButton(c, tk, tr("清除已完成"), nil).Clicked() {
					fw.clearFinished()
				}
			}
			if failed > 0 {
				if smallButton(c, tk, tr("清除失败项"), nil).Clicked() {
					fw.clearFailed()
				}
			}
			chev, tip := iDown, tr("收起")
			if q.hidden {
				chev, tip = iChevUp, tr("展开")
			}
			if fw.app.iconButton(c, tk, chev, "", tip, false, 0).Clicked() {
				q.hidden = !q.hidden
			}
		})
		if q.hidden {
			return
		}
		ui.Scroll(c.Key("qs")).MaxHeight(172).Children(func() {
			for i, t := range q.tasks {
				fw.taskRow(c.Key(fmt.Sprintf("t%d", t.id)), tk, t, i, w)
			}
		})
	})
}

func (fw *fmWin) taskRow(c *ui.Context, tk *Tokens, t *fmTask, i int, w float32) {
	row := ui.Row(c).Padding(7, 8, 7, 12).Gap(10).AlignItems(ui.Center)
	if i > 0 {
		row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
	}
	row.Children(func() {
		svg := iArrU
		switch t.op {
		case "download":
			svg = iArrD
		case "copy":
			svg = iXfer
		}
		ui.Icon(c, svg).FontSize(14).TextColor(tk.Muted).Shrink(0)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
				n := t.name
				if t.dir {
					n += "/"
				}
				ui.Text(c, n).FontWeight(600).FontSize(12.5).SingleLine().Shrink(1).MinWidth(0)
				if t.direct {
					ui.Text(c, tr("直连")).FontSize(11).TextColor(tk.Accent).Padding(1, 6, 1, 6).Radius(6).Background(tk.AccentWeak).Shrink(0)
				}
				if w >= 640 {
					ui.Text(c, t.from+"  →  "+t.to).FontSize(11.5).TextColor(tk.Faint).SingleLine().Shrink(3).MinWidth(0)
				}
			})
			switch t.state {
			case "running", "queued":
				frac := 0.0
				if t.total > 0 {
					frac = min(1, float64(t.done)/float64(t.total))
				}
				ui.Progress(c, frac).Height(4).Label(t.name)
				line := tr("排队中")
				if t.state == "running" {
					line = fmSize(t.done)
					if t.total > 0 {
						line += " / " + fmSize(t.total)
					}
					if t.speed > 0 {
						line += " · " + fmSize(int64(t.speed)) + "/s"
					}
					if eta := fmEta(t); eta != "" {
						line += " · " + eta
					}
				}
				ui.Text(c, line).FontSize(11.5).FontFeatures("tnum").TextColor(tk.Muted).SingleLine()
			case "done":
				msg := tr("完成")
				if t.total > 0 {
					msg += " · " + fmSize(t.total)
				}
				if s := t.ended.Sub(t.started).Seconds(); s > 0.5 && t.total > 0 {
					msg += fmt.Sprintf(" · %s/s", fmSize(int64(float64(t.total)/s)))
				}
				ui.Text(c, msg).FontSize(11.5).TextColor(tk.OK).SingleLine()
			case "cancelled":
				msg := tr("已取消")
				if t.err != "" {
					msg = t.err
				}
				ui.Text(c, msg).FontSize(11.5).TextColor(tk.Faint).SingleLine()
			case "failed":
				ui.Text(c, tr("失败：")+t.err).FontSize(11.5).TextColor(tk.Bad).MaxLines(2).Selectable()
			}
		})
		switch t.state {
		case "running", "queued":
			if fw.app.iconButton(c, tk, iX, "", tr("取消"), false, 0).Clicked() {
				fw.cancelTask(t)
			}
		case "failed", "cancelled":
			if smallButton(c, tk, tr("重试"), iRefresh).Clicked() {
				fw.retry(t)
			}
		}
	})
}

// fmStatus is the transfers in the main window's status bar: shown while any file window has transfers.
func (a *App) fmStatus(c *ui.Context, tk *Tokens) {
	var ids []string
	running, queued, failed := 0, 0, 0
	var done, total int64
	for id, fw := range a.fm.wins {
		r, q, f, _ := fw.queue.counts()
		if r+q+f == 0 {
			continue
		}
		ids = append(ids, id)
		running, queued, failed = running+r, queued+q, failed+f
		for _, t := range fw.queue.tasks {
			if t.state == "running" || t.state == "queued" {
				done += t.done
				total += t.total
			}
		}
	}
	if len(ids) == 0 {
		return
	}
	sort.Strings(ids)
	label := fmt.Sprintf(tr("传输 %d"), running+queued)
	if running+queued == 0 {
		label = fmt.Sprintf(tr("传输失败 %d"), failed)
	} else if total > 0 {
		label += fmt.Sprintf(" · %d%%", int(float64(done)*100/float64(total)))
	}
	b := a.iconButtonTone(c, tk, iXfer, label, tr("文件传输队列"), running+queued > 0, 0, failed > 0 && running+queued == 0)
	if len(ids) == 1 {
		if b.Clicked() {
			a.fmOpen(a.fm.wins[ids[0]])
		}
		return
	}
	b.PopoverMenuButton(func(m *ui.Menu) {
		for _, id := range ids {
			fw := a.fm.wins[id]
			r, q, f, _ := fw.queue.counts()
			sub := fmt.Sprintf(tr("%d 进行中 · %d 排队"), r, q)
			if f > 0 {
				sub += fmt.Sprintf(tr(" · %d 失败"), f)
			}
			if m.Item(a.fmAlias(id)).Subtitle(sub).Chosen() {
				a.fmOpen(fw)
			}
		}
	}, a.menuLook(tk))
}
