package gui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/share"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// histState is the "执行记录" page: a list, or one job's detail when open != "".
type histState struct {
	loaded   bool
	list     []store.JobSummary
	err      string
	open     string
	job      store.Job
	runs     []store.JobRun
	expanded map[string]bool
	confirm  bool // armed delete
}

func (s *settingsSheet) history() *histState {
	if s.hist == nil {
		s.hist = &histState{expanded: map[string]bool{}}
	}
	return s.hist
}

func (h *histState) reload(a *App) {
	h.loaded = true
	list, err := a.Core.Store.ListJobs(context.Background(), 100, 0)
	h.list, h.err = list, errText(err)
	if h.open != "" {
		j, runs, err := a.Core.Store.GetJob(context.Background(), h.open)
		if err != nil {
			h.open, h.err = "", err.Error()
			return
		}
		h.job, h.runs = j, runs
	}
}

func (h *histState) openJob(a *App, id string) {
	h.open, h.expanded, h.confirm = id, map[string]bool{}, false
	h.reload(a)
}

func (a *App) pageHistory(c *ui.Context, tk *Tokens) {
	h := a.settings.history()
	if !h.loaded {
		h.reload(a)
	}
	if h.open != "" {
		a.historyDetail(c, tk, h)
		return
	}
	pageTitle(c, tk, tr("执行记录"), tr("每次批量执行都会记在这里：命令、目标、结果和输出的头尾。"))
	errorBox(c, tk, h.err)
	if len(h.list) == 0 && h.err == "" {
		ui.Column(c).Padding(24, 12).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("还没有执行记录")).FontWeight(600)
			ui.Text(c, tr("选中服务器后点「执行指令」，结果会出现在这里。")).FontSize(12).TextColor(tk.Muted)
		})
		return
	}
	a.block(c, tk, fmt.Sprintf(tr("最近 %d 次"), len(h.list)), nil, func() {
		for _, j := range h.list {
			j := j
			row := ui.ButtonBase(c.Key("job-"+j.ID)).Row().AlignItems(ui.Center).Gap(10).Padding(9, 12).
				BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(tk.Sunken)
			}
			row.Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, j.Title).FontSize(13).FontWeight(600).SingleLine()
					sub := time.Unix(j.CreatedAt, 0).Format("01-02 15:04") + " · " + fmt.Sprintf(tr("%d 台"), j.Total)
					if j.Source == "assistant" {
						sub += tr(" · 助手")
					}
					ui.Text(c, sub).FontSize(11.5).TextColor(tk.Muted).SingleLine()
				})
				switch {
				case j.Failed > 0:
					pill(c, fmt.Sprintf(tr("%d 失败"), j.Failed), tk.Bad, tk.BadWeak)
				case j.Cancelled > 0:
					pill(c, tr("已停止"), tk.Muted, tk.Sunken)
				case j.OK == j.Total && j.Total > 0:
					pill(c, tr("全部成功"), tk.OK, tk.OKWeak)
				default:
					pill(c, tr("无结果"), tk.Muted, tk.Sunken)
				}
				ui.Icon(c, iChev).FontSize(12).TextColor(tk.Faint)
			})
			if row.Clicked() {
				h.openJob(a, j.ID)
			}
		}
	})
}

func runStatusItem(r store.JobRun) *batchItem {
	it := &batchItem{status: jobs.Status(r.Status), output: []byte(r.Output)}
	if r.ExitCode != nil {
		it.exit = *r.ExitCode
	}
	if r.StartedAt > 0 && r.EndedAt >= r.StartedAt {
		it.dur = time.Duration(r.EndedAt-r.StartedAt) * time.Second
	}
	return it
}

func runAlias(r store.JobRun) string {
	if r.Alias != "" {
		return r.Alias
	}
	return r.ServerID + tr("（已删除）")
}

func (a *App) historyDetail(c *ui.Context, tk *Tokens, h *histState) {
	j := h.job
	back := false
	ui.Row(c).Children(func() { back = smallButton(c, tk, tr("返回列表"), iLeft).Clicked() })
	if back {
		h.open = ""
		h.reload(a)
		return
	}
	pageTitle(c, tk, j.Title, time.Unix(j.CreatedAt, 0).Format("2006-01-02 15:04:05"))
	if j.Command != "" {
		ui.Text(c, j.Command).Font(fontMono).FontSize(11.5).Padding(8, 10).Radius(8).Background(tk.Sunken).Selectable()
	} else if j.TemplateID != "" {
		ui.Text(c, tr("指令：")+j.TemplateID).FontSize(12).TextColor(tk.Muted)
	}
	var failed []string
	for _, r := range h.runs {
		if r.Status == string(jobs.Failed) || r.Status == string(jobs.Cancelled) {
			failed = append(failed, r.ServerID)
		}
	}
	ui.Row(c).Gap(8).Wrap().Children(func() {
		if accentButton(c, tk, tr("复制结果（Markdown）"), iCopy).Clicked() {
			c.WriteClipboard(historyReport(a, h))
			c.Toast(tr("已复制执行结果（Markdown）"))
		}
		if len(failed) > 0 {
			if smallButton(c, tk, fmt.Sprintf(tr("重跑失败的 %d 台"), len(failed)), iRefresh).Clicked() {
				a.rerun(j, failed)
			}
		}
		armed := h.confirm
		lbl := tr("删除记录")
		if armed {
			lbl = tr("确认删除")
		}
		if dangerButton(c, tk, lbl, armed).Clicked() {
			if armed {
				_ = a.Core.Store.DeleteJob(context.Background(), j.ID)
				h.open = ""
				h.reload(a)
				return
			}
			h.confirm = true
		}
	})
	ui.Column(c).Gap(6).Children(func() {
		for _, r := range h.runs {
			r := r
			it := runStatusItem(r)
			open := h.expanded[r.ServerID] || it.status == jobs.Failed
			ui.Column(c.Key("run-"+r.ServerID)).Radius(8).Border(1, tk.Line).Clip().Children(func() {
				head := ui.ButtonBase(c).Row().AlignItems(ui.Center).Gap(8).Padding(7, 10).Cursor(ui.CursorPointer)
				head.Children(func() {
					ui.Icon(c, iDown).FontSize(12).TextColor(tk.Faint).Rotate(map[bool]float32{true: 0, false: -90}[open])
					ui.Text(c, runAlias(r)).FontSize(12.5).FontWeight(600).Grow(1).SingleLine()
					statusPill(c, tk, it)
					if it.dur > 0 {
						ui.Text(c, fmtDur(it.dur)).FontSize(11).TextColor(tk.Faint).FontFeatures("tnum")
					}
				})
				if head.Clicked() {
					h.expanded[r.ServerID] = !open
				}
				if open {
					out := strings.TrimRight(r.Output, "\n")
					if out == "" {
						out = tr("（没有输出）")
					}
					ui.Column(c.Key("o-"+r.ServerID)).Padding(0, 8, 6, 8).Children(func() {
						a.outputView(c, tk, r.ServerID, runAlias(r), tailLines(cleanOutput(out), 400), 260)
					})
				}
			})
		}
	})
}

// historyReport renders a recorded job as Markdown (failed output only, masked), like a live run's report.
func historyReport(a *App, h *histState) string {
	rep := share.BatchReport{Title: h.job.Title, Time: time.Unix(h.job.CreatedAt, 0).Format("2006-01-02 15:04")}
	for _, r := range h.runs {
		it := runStatusItem(r)
		bi := share.BatchItem{Alias: runAlias(r), Status: r.Status, Seconds: it.dur.Seconds(), Output: r.Output}
		if r.ExitCode != nil {
			bi.ExitCode = r.ExitCode
		}
		rep.Items = append(rep.Items, bi)
	}
	return share.Batch(rep, share.Options{Format: "md", Output: "fail", Mask: true})
}

// rerun opens the batch panel on the given servers with the job's template/command and parameters filled in.
// Nothing runs until the user presses the button.
func (a *App) rerun(j store.Job, ids []string) {
	var live []string
	for _, id := range ids {
		if _, ok := a.Core.Server(id); ok {
			live = append(live, id)
		}
	}
	if len(live) == 0 {
		return
	}
	a.settings = nil
	a.freshBatch(live)
	b := a.batch
	if b == nil {
		return
	}
	if j.TemplateID != "" {
		for i, t := range b.tpls {
			if t.ID == j.TemplateID {
				b.tplIdx = i
				for k, v := range j.Params {
					s := fmt.Sprint(v)
					if bv, ok := v.(bool); ok {
						b.boolVal[k] = &bv
						continue
					}
					b.strVals[k] = &s
				}
				return
			}
		}
		b.err = tr("原来的指令已不存在，请重新选择")
		return
	}
	b.tplIdx, b.custom = len(b.tpls), j.Command
}
