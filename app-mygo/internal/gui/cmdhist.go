package gui

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// The command panel keeps its state per set of servers for the session, and shows the execution history of those
// servers (spec/design/cmd-history.md): the header's clock button (the assistant's history icon) lists the runs that
// touched them, newest first, read from the job tables; a running one opens its live panel, a finished one shows its
// command, its servers' results and output, and can be run again.

// maxBatches is how many command panels the session keeps; running ones are never dropped.
const maxBatches = 12

// cmdHistPage is how many runs the history lists at a time.
const cmdHistPage = 50

// cmdHist is the history of a panel's servers.
type cmdHist struct {
	list     []store.ServerJobs
	limit    int
	err      string
	loaded   bool // list is up to date
	open     string
	job      store.Job
	runs     []store.JobRun
	expanded map[string]bool
}

func (b *batchSheet) running() bool { return b.run != nil && b.phase != "done" }

func sameTargets(x, y []string) bool {
	if len(x) != len(y) {
		return false
	}
	a, b := slices.Clone(x), slices.Clone(y)
	sort.Strings(a)
	sort.Strings(b)
	return slices.Equal(a, b)
}

// liveBatch is the newest panel of exactly these servers.
func (a *App) liveBatch(ids []string) *batchSheet {
	for i := len(a.batches) - 1; i >= 0; i-- {
		if sameTargets(a.batches[i].targets, ids) {
			return a.batches[i]
		}
	}
	return nil
}

// newBatch makes a panel in the setup state and keeps it in a.batches.
func (a *App) newBatch(ids []string) *batchSheet {
	tpls, err := templates.All(context.Background(), a.Core.Store)
	b := &batchSheet{targets: ids, tpls: tpls, concurrency: 3, canary: len(ids) > 1, pauseOnFail: true,
		strVals: map[string]*string{}, boolVal: map[string]*bool{}, expanded: map[string]bool{}}
	if err != nil {
		b.err = err.Error()
	}
	a.batches = append(a.batches, b)
	a.trimBatches()
	return b
}

// freshBatch shows a new setup panel for these servers (to run something again): a finished or unsubmitted panel of
// the same servers gives way, a running one stays (the run bar and the history still reach it).
func (a *App) freshBatch(ids []string) {
	a.batches = slices.DeleteFunc(a.batches, func(b *batchSheet) bool { return !b.running() && sameTargets(b.targets, ids) })
	if a.batch != nil && !slices.Contains(a.batches, a.batch) {
		a.batch = nil
	}
	a.showBatch(a.newBatch(ids))
}

// showBatch puts the panel in the side slot.
func (a *App) showBatch(b *batchSheet) {
	a.takeSlot()
	b.minimized, b.unseen = false, false
	if b.view == "hist" {
		b.hist.loaded = false
	}
	a.batch = b
}

// trimBatches drops the oldest panels beyond maxBatches that are neither running nor shown.
func (a *App) trimBatches() {
	for len(a.batches) > maxBatches {
		i := slices.IndexFunc(a.batches, func(b *batchSheet) bool { return !b.running() && b != a.batch && !b.unseen })
		if i < 0 {
			i = slices.IndexFunc(a.batches, func(b *batchSheet) bool { return !b.running() && b != a.batch })
		}
		if i < 0 {
			return
		}
		a.batches = slices.Delete(a.batches, i, i+1)
	}
}

// barBatch is the run the overview's bottom bar shows: the newest one that is not on screen and is running, waiting
// for the user, or finished unseen.
func (a *App) barBatch() *batchSheet {
	shown := func(b *batchSheet) bool { return a.batch == b && !b.minimized }
	if b := a.batch; b != nil && b.minimized && (b.running() || b.unseen) {
		return b
	}
	for i := len(a.batches) - 1; i >= 0; i-- {
		if b := a.batches[i]; !shown(b) && (b.running() || b.unseen) {
			return b
		}
	}
	return nil
}

// cardBatch is the run whose line a server's card shows: the panel on screen or else a running one, but only while
// it runs. A finished run (done, failed, cancelled) leaves the footer to the card's buttons, whatever happens to its
// panel (shown, minimized, or pushed away by another one): its result is in the panel and the run bar.
func (a *App) cardBatch(id string) *batchSheet {
	if b := a.batch; b != nil && b.running() && b.items[id] != nil {
		return b
	}
	for i := len(a.batches) - 1; i >= 0; i-- {
		if b := a.batches[i]; b.running() && b.items[id] != nil {
			return b
		}
	}
	return nil
}

// histChanged makes every panel read its history again (a run started or ended).
func (a *App) histChanged() {
	for _, b := range a.batches {
		b.hist.loaded = false
	}
	if a.batch != nil {
		a.batch.hist.loaded = false
	}
}

func (b *batchSheet) toggleHist() {
	if b.view != "" {
		b.view = ""
		return
	}
	b.view, b.hist.loaded, b.hist.open = "hist", false, ""
}

func (h *cmdHist) load(a *App, ids []string) {
	if h.loaded {
		return
	}
	h.loaded = true
	if h.limit == 0 {
		h.limit = cmdHistPage
	}
	list, err := a.Core.Store.ListJobsFor(context.Background(), ids, h.limit, 0)
	h.list, h.err = list, errText(err)
}

// liveFor is the panel of this session that ran the job, if it is still kept.
func (a *App) liveFor(jobID string) *batchSheet {
	for _, b := range a.batches {
		if b.jobID == jobID && b.run != nil {
			return b
		}
	}
	return nil
}

// openRun shows a run from the history: its live panel when this session still has it, else the stored record.
func (a *App) openRun(b *batchSheet, id string) {
	if live := a.liveFor(id); live != nil {
		live.view = ""
		a.showBatch(live)
		return
	}
	j, runs, err := a.Core.Store.GetJob(context.Background(), id)
	if err != nil {
		b.hist.err = err.Error()
		return
	}
	h := &b.hist
	h.open, h.job, h.runs, h.expanded = id, j, runs, map[string]bool{}
	for _, r := range runs {
		h.expanded[r.ServerID] = slices.Contains(b.targets, r.ServerID)
	}
	b.view = "job"
}

// cmdHistBody is the panel's body while its history is shown.
func (a *App) cmdHistBody(c *ui.Context, tk *Tokens, b *batchSheet) {
	if b.view == "job" {
		a.cmdHistJob(c, tk, b)
		return
	}
	h := &b.hist
	h.load(a, b.targets)
	ui.Row(c.Key("hh")).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("执行历史")).FontSize(13).FontWeight(650).Grow(1)
		if menuLink(c, tk, "back", tr("返回")) {
			b.view = ""
		}
	})
	errorBox(c, tk, h.err)
	if len(h.list) == 0 && h.err == "" {
		ui.Column(c).Padding(24, 12).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("还没有执行记录")).FontWeight(600)
			ui.Text(c, tr("在这里执行的指令和助手执行的命令都会记下来。")).FontSize(12).TextColor(tk.Muted)
		})
		return
	}
	now := time.Now()
	ui.Column(c.Key("hl")).Gap(2).Children(func() {
		for _, j := range h.list {
			a.cmdHistRow(c.Key("r-"+j.ID), tk, b, j, now)
		}
	})
	if len(h.list) >= h.limit {
		ui.Row(c.Key("more")).Children(func() {
			if smallButton(c, tk, tr("更多"), iDown).Clicked() {
				h.limit += cmdHistPage
				h.loaded = false
			}
		})
	}
}

// recentRuns is the bottom of the setup page: the newest three runs of these servers.
func (a *App) recentRuns(c *ui.Context, tk *Tokens, b *batchSheet) {
	h := &b.hist
	h.load(a, b.targets)
	if len(h.list) == 0 {
		return
	}
	now := time.Now()
	ui.Column(c.Key("recent")).Gap(6).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("最近执行")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).Grow(1)
			if menuLink(c, tk, "all", tr("全部")) {
				b.toggleHist()
			}
		})
		ui.Column(c).Gap(2).Children(func() {
			for i, j := range h.list {
				if i == 3 {
					break
				}
				a.cmdHistRow(c.Key("r-"+j.ID), tk, b, j, now)
			}
		})
	})
}

// cmdHistRow is a run in the list: title, when and how, and the servers' result.
func (a *App) cmdHistRow(c *ui.Context, tk *Tokens, b *batchSheet, j store.ServerJobs, now time.Time) {
	r := ui.ButtonBase(c).Row().Gap(8).AlignItems(ui.Center).Padding(6, 8).Radius(7).Cursor(ui.CursorPointer).Label(j.Title)
	if r.Hovered() {
		r.Background(tk.Sunken)
	}
	r.Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, j.Title).FontSize(12.5).FontWeight(600).SingleLine()
			t := time.Unix(j.CreatedAt, 0)
			meta := t.Format("15:04")
			if t.Year() != now.Year() || t.YearDay() != now.YearDay() {
				meta = t.Format("01-02 15:04")
			}
			if j.Source == "assistant" {
				meta += tr(" · 助手")
			}
			if j.Servers > 1 {
				meta += fmt.Sprintf(tr(" · %d 台"), j.Servers)
			}
			ui.Text(c, meta).FontSize(11).TextColor(tk.Faint).SingleLine()
		})
		a.cmdHistPill(c, tk, j)
		if j.Started > 0 && j.Ended >= j.Started && j.Pending() == 0 {
			ui.Text(c, fmtDur(time.Duration(j.Ended-j.Started)*time.Second)).FontSize(11).TextColor(tk.Faint).FontFeatures("tnum").Width(44).TextAlign(ui.End)
		}
	})
	if r.Clicked() {
		a.openRun(b, j.ID)
	}
}

// cmdHistPill is the result of the listed servers in a run.
func (a *App) cmdHistPill(c *ui.Context, tk *Tokens, j store.ServerJobs) {
	switch {
	case j.Pending() > 0:
		// a run of this session, or the assistant's of the last hour; anything else ended with the app
		if a.liveFor(j.ID) != nil || j.Source == "assistant" && time.Since(time.Unix(j.CreatedAt, 0)) < time.Hour {
			pill(c, tr("执行中"), tk.Accent, tk.AccentWeak)
		} else {
			pill(c, tr("未完成"), tk.Muted, tk.Sunken) // the app closed while it ran
		}
	case j.Failed > 0 && j.Total == 1:
		label := tr("失败")
		if j.ExitCode > 0 {
			label = fmt.Sprintf(tr("失败 · 退出码 %d"), j.ExitCode)
		}
		pill(c, label, tk.Bad, tk.BadWeak)
	case j.Failed > 0:
		pill(c, fmt.Sprintf(tr("%d 失败"), j.Failed), tk.Bad, tk.BadWeak)
	case j.Cancelled > 0:
		pill(c, tr("已停止"), tk.Muted, tk.Sunken)
	case j.OK > 0 && j.OK+j.Skipped == j.Total:
		pill(c, tr("成功"), tk.OK, tk.OKWeak)
	default:
		pill(c, tr("跳过"), tk.Muted, tk.Sunken)
	}
}

// cmdHistJob is a finished run from the history in the panel.
func (a *App) cmdHistJob(c *ui.Context, tk *Tokens, b *batchSheet) {
	h := &b.hist
	j := h.job
	ui.Row(c.Key("jh")).Gap(8).AlignItems(ui.Center).Children(func() {
		if smallButton(c, tk, tr("返回"), iLeft).Clicked() {
			b.view, h.loaded = "hist", false
		}
	})
	ui.Column(c.Key("jt")).Gap(2).Children(func() {
		ui.Text(c, j.Title).FontSize(14).FontWeight(650).Selectable()
		meta := time.Unix(j.CreatedAt, 0).Format("2006-01-02 15:04:05")
		if j.Source == "assistant" {
			meta += tr(" · 助手")
		}
		ui.Text(c, meta).FontSize(11.5).TextColor(tk.Muted)
	})
	if j.Command != "" {
		ui.Text(c, j.Command).Font(fontMono).FontSize(11.5).Padding(8, 10).Radius(8).Background(tk.Sunken).Selectable()
	} else if j.TemplateID != "" && len(j.Params) > 0 {
		keys := make([]string, 0, len(j.Params))
		for k := range j.Params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var sb strings.Builder
		for _, k := range keys {
			fmt.Fprintf(&sb, "%s = %v\n", k, j.Params[k])
		}
		ui.Text(c, strings.TrimRight(sb.String(), "\n")).Font(fontMono).FontSize(11.5).Padding(8, 10).Radius(8).Background(tk.Sunken).Selectable()
	}
	var again []string
	for _, r := range h.runs {
		if slices.Contains(b.targets, r.ServerID) {
			again = append(again, r.ServerID)
		}
	}
	ui.Row(c.Key("jb")).Gap(8).Wrap().Children(func() {
		if len(again) > 0 && accentButton(c, tk, tr("重新执行"), iRefresh).Clicked() {
			a.rerun(j, again)
		}
		if smallButton(c, tk, tr("复制结果"), iCopy).Clicked() {
			c.WriteClipboard(historyReport(a, &histState{job: j, runs: h.runs}))
			c.Toast(tr("已复制执行结果（Markdown）"))
		}
	})
	ui.Column(c.Key("jr")).Gap(6).Children(func() {
		for _, r := range h.runs {
			r := r
			it := runStatusItem(r)
			open := h.expanded[r.ServerID]
			ui.Column(c.Key("run-"+r.ServerID)).Radius(8).Border(1, tk.Line).Clip().Children(func() {
				head := ui.ButtonBase(c).Row().AlignItems(ui.Center).Gap(8).Padding(7, 10).Cursor(ui.CursorPointer)
				head.Children(func() {
					ui.Icon(c, iDown).FontSize(12).TextColor(tk.Faint).Rotate(map[bool]float32{true: 0, false: -90}[open])
					ui.Text(c, runAlias(r)).FontSize(12.5).FontWeight(600).Grow(1).SingleLine()
					if it.status == jobs.Queued || it.status == jobs.Running {
						pill(c, tr("未完成"), tk.Muted, tk.Sunken)
					} else {
						statusPill(c, tk, it)
					}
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
