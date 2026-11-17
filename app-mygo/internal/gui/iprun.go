package gui

import (
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// What the IP purity and streaming tests show while they run: a spinner, what is being done, how long it has been
// going, a progress bar (filled when the backend reports each source / service, else of unknown length) and the
// rows that are still waiting, each with its own spinner. Used by the cards and by the live card.

func elapsedText(d time.Duration) string {
	s := int(d.Seconds())
	if s < 0 {
		s = 0
	}
	if s < 60 {
		return fmt.Sprintf(tr("%d 秒"), s)
	}
	return fmt.Sprintf(tr("%d 分 %d 秒"), s/60, s%60)
}

// spinnerRow is a spinner with a line of text. Without motion the spinner stands still, so the line ends in …
// which is also what tells the story to a screen reader.
func spinnerRow(c *ui.Context, tk *Tokens, key, text string, size float32, col ui.Color) {
	ui.Row(c.Key(key)).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Spinner(c).Size(size, size).Shrink(0)
		ui.Text(c, text).FontSize(12).TextColor(col).MinWidth(0).Grow(1).Basis(0)
	})
}

// repRunning says whether server run r is checking reputation right now (or is queued to).
func repRunning(r *serverRun, kind string) (active, queued bool) {
	if r == nil || !slices.Contains(r.steps, kind) || r.done[kind] || r.stage == "done" || r.stage == "cancelled" {
		return false, false
	}
	return r.stage == kind, r.stage != kind
}

func (a *App) repRunBlock(c *ui.Context, tk *Tokens, r *serverRun) {
	ip := a.ipSvc()
	var enabled []repSourceInfo // the sources that count towards the score
	info := map[string]bool{}   // network-information sources, enabled: cymru, rdns
	if ip != nil {
		for _, s := range ip.RepSources() {
			switch {
			case !ip.RepEnabled(s.ID):
			case s.InfoOnly:
				info[s.ID] = true
			default:
				enabled = append(enabled, s)
			}
		}
	}
	active, queued := repRunning(r, kindRep)
	arrived := map[string]nettest.RepSource{}
	infoWait := len(info) // network sources that have not answered yet
	for _, s := range r.repRows {
		if s.InfoOnly || s.ID == "cymru" || s.ID == "rdns" || info[s.ID] {
			if info[s.ID] {
				infoWait--
				info[s.ID] = false
			}
			continue // not a row of its own; they fill the network block
		}
		arrived[s.ID] = s
	}
	total, got := len(enabled), 0
	for _, s := range enabled {
		if _, ok := arrived[s.ID]; ok {
			got++
		}
	}
	ui.Column(c.Key("rep-run")).Gap(8).Padding(10, 12).Radius(10).Background(tk.Sunken.Alpha(0.6)).Children(func() {
		switch {
		case queued:
			spinnerRow(c, tk, "hd", tr("排队中，等前面的测试完成后开始…"), 14, tk.Muted)
		case active:
			c.After(time.Second)
			el := elapsedText(c.Now().Sub(r.stageAt))
			txt := fmt.Sprintf(tr("正在查询 %d 个信誉来源 · 已用 %s"), total, el)
			frac := -1.0
			if total > 0 && got > 0 {
				txt = fmt.Sprintf(tr("正在查询信誉来源 · 已完成 %d/%d · 已用 %s"), got, total, el)
				frac = float64(got) / float64(total)
			}
			spinnerRow(c, tk, "hd", txt, 14, tk.Fg)
			ui.Progress(c.Key("pg"), frac).Label(tr("信誉查询进度"))
			ui.Row(c.Key("sc")).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "—").FontSize(30).FontWeight(700).Font(fontMono).TextColor(tk.Faint)
				ui.Text(c, tr("汇总中…")).FontSize(12).TextColor(tk.Muted)
			})
			ui.Text(c, tr("每个来源最多等 8 秒，同时查询。")).FontSize(11).TextColor(tk.Faint)
		}
		if infoWait > 0 && active {
			spinnerRow(c, tk, "net", tr("所在网络：查询中…"), 12, tk.Muted)
		}
		if total == 0 {
			return
		}
		ui.Column(c.Key("rep-src-run")).Radius(8).Border(1, tk.Line).Clip().Children(func() {
			for i, s := range enabled {
				if got, ok := arrived[s.ID]; ok {
					a.repSourceRow(c, tk, got, i)
					continue
				}
				row := ui.Row(c.Key("w-"+s.ID)).Gap(8).Padding(8, 10).AlignItems(ui.Center)
				if i > 0 {
					row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
				}
				row.Children(func() {
					ui.Text(c, s.Name).FontSize(12.5).FontWeight(600).Grow(1).Basis(0).MinWidth(0).SingleLine()
					if active {
						ui.Spinner(c).Size(12, 12).Shrink(0)
						ui.Text(c, tr("查询中…")).FontSize(11.5).TextColor(tk.Muted).Shrink(0)
					} else {
						ui.Text(c, tr("等待")).FontSize(11.5).TextColor(tk.Faint).Shrink(0)
					}
				})
			}
		})
	})
}

func (a *App) mediaRunBlock(c *ui.Context, tk *Tokens, p *testPanel, r *serverRun) {
	if p.mediaSel == nil {
		p.mediaSel = map[string]bool{}
	}
	var catalog []nettest.MediaItem
	if ip := a.ipSvc(); ip != nil {
		for _, it := range ip.MediaCatalog() {
			if len(p.runCfg.MediaOnly) == 0 || slices.Contains(p.runCfg.MediaOnly, it.ID) {
				catalog = append(catalog, it)
			}
		}
	}
	active, queued := repRunning(r, kindMedia)
	done := map[string]nettest.MediaItem{}
	for _, it := range r.mItems {
		done[it.ID] = it
	}
	total := len(catalog)
	if r.mprog[1] > 0 {
		total = r.mprog[1]
	}
	ui.Column(c.Key("media-run")).Gap(8).Children(func() {
		ui.Column(c.Key("mhd")).Gap(8).Padding(10, 12).Radius(10).Background(tk.Sunken.Alpha(0.6)).Children(func() {
			switch {
			case queued:
				spinnerRow(c, tk, "hd", tr("排队中，等前面的测试完成后开始…"), 14, tk.Muted)
			case active:
				c.After(time.Second)
				el := elapsedText(c.Now().Sub(r.stageAt))
				txt := fmt.Sprintf(tr("正在探测流媒体解锁 · 共 %d 项 · 已用 %s"), total, el)
				frac := -1.0
				if r.mprog[1] > 0 {
					txt = fmt.Sprintf(tr("正在探测流媒体解锁 · 已完成 %d/%d · 已用 %s"), r.mprog[0], r.mprog[1], el)
					frac = float64(r.mprog[0]) / float64(r.mprog[1])
				}
				spinnerRow(c, tk, "hd", txt, 14, tk.Fg)
				ui.Progress(c.Key("pg"), frac).Label(tr("流媒体探测进度"))
				if len(r.mItems) == 0 {
					ui.Text(c, fmt.Sprintf(tr("共 %d 项，每项最多 10 秒，多项并行探测，全部完成后一起显示结果。"), total)).FontSize(11).TextColor(tk.Faint)
				}
			}
		})
		now := time.Now()
		for _, g := range mediaGroups {
			var in []nettest.MediaItem
			add := func(it nettest.MediaItem) {
				gg := it.Group
				if !slices.Contains(mediaGroups, gg) {
					gg = "other"
				}
				if gg == g {
					in = append(in, it)
				}
			}
			for _, it := range catalog {
				if got, ok := done[it.ID]; ok {
					add(got)
				} else {
					it.Status = ""
					add(it)
				}
			}
			for _, it := range r.mItems {
				if !slices.ContainsFunc(catalog, func(x nettest.MediaItem) bool { return x.ID == it.ID }) {
					add(it)
				}
			}
			if len(in) == 0 {
				continue
			}
			ui.Text(c.Key("g"+g), mediaGroupName(g)).FontSize(11.5).FontWeight(650).TextColor(tk.Muted).Margin(4, 0, 0, 0)
			ui.Row(c.Key("grid-" + g)).Wrap().Gap(8).Children(func() {
				for _, it := range in {
					if it.Status == "" {
						a.mediaPending(c, tk, it, active)
					} else {
						a.mediaCell(c, tk, p, it, now)
					}
				}
			})
		}
	})
}

// mediaPending is the placeholder of a service that has not answered yet.
func (a *App) mediaPending(c *ui.Context, tk *Tokens, it nettest.MediaItem, active bool) {
	ui.Column(c.Key("mp-"+it.ID)).Basis(168).Grow(1).Shrink(1).MinWidth(0).Gap(6).Padding(8, 10).Radius(8).Border(1, tk.Line).Children(func() {
		ui.Text(c, it.Name).FontSize(12.5).FontWeight(600).SingleLine()
		if active {
			spinnerRow(c, tk, "s", tr("探测中…"), 12, tk.Muted)
		} else {
			ui.Text(c, tr("等待")).FontSize(11.5).TextColor(tk.Faint)
		}
	})
}
