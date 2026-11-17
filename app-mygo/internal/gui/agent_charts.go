package gui

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"github.com/vpsmaster/app-mygo/internal/agent"
)

// The charts of the history log: connectivity, CPU, memory, disk and traffic over the chosen range, read from the
// local cache in the background (agent.History) and drawn in the style of the detail page.

// loadCharts reads the figures of the panel's range in the background. An answer that arrives after the range
// changed again is dropped.
func (p *agentLogPanel) loadCharts(a *App) {
	api := a.api()
	if api == nil {
		return
	}
	p.chSeq++
	seq, id, from := p.chSeq, p.id, p.since(a)
	p.chBusy = true
	go func() {
		h, err := api.AgentHistory(context.Background(), id, from, time.Time{}, 0)
		a.update(func() {
			if p.chSeq != seq {
				return
			}
			p.chBusy = false
			if err != nil {
				p.chErr = shortErr(err.Error())
				return
			}
			p.chErr, p.hist, p.chLoaded = "", h, true
		})
	}()
}

func (a *App) agentCharts(c *ui.Context, tk *Tokens, p *agentLogPanel) {
	if !p.chLoaded {
		ui.Column(c.Key("alog-charts")).Padding(14, 8).Gap(4).AlignItems(ui.Center).Children(func() {
			if p.chErr != "" {
				errorBox(c, tk, p.chErr)
			} else {
				ui.Text(c, tr("正在读取曲线…")).FontSize(12).TextColor(tk.Muted)
			}
		})
		return
	}
	h := p.hist
	ui.Column(c.Key("alog-charts")).Gap(14).Children(func() {
		errorBox(c, tk, p.chErr)
		a.chartNet(c, tk, h)
		a.chartPercent(c, tk, h, "cpu", tr("CPU"), h.CPU, h.CPUMax, h.ThCPU)
		a.chartPercent(c, tk, h, "mem", tr("内存"), h.Mem, h.MemMax, h.ThMem)
		a.chartPercent(c, tk, h, "disk", tr("硬盘"), h.Disk, h.DiskMax, h.ThDisk)
		a.chartTraffic(c, tk, h)
	})
}

// chartHead is a section with its headline figure on the right.
func chartHead(c *ui.Context, tk *Tokens, title, headline string, col ui.Color, body func()) {
	ui.Column(c.Key("ch-" + title)).Gap(6).Children(func() {
		ui.Row(c.Key("ch-h")).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, title).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).LetterSpacing(0.3).Grow(1).MinWidth(0).SingleLine()
			if headline != "" {
				ui.Text(c, headline).FontSize(13).FontWeight(650).FontFeatures("tnum").TextColor(col).SingleLine().Shrink(0)
			}
		})
		body()
	})
}

func chartEmpty(c *ui.Context, tk *Tokens) {
	ui.Column(c.Key("ch-empty")).Height(48).FillWidth().Radius(8).Background(tk.Sunken).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, tr("该时间段没有记录")).FontSize(12).TextColor(tk.Faint)
	})
}

func chartCaption(c *ui.Context, tk *Tokens, s string) {
	ui.Text(c, s).FontSize(11).TextColor(tk.Muted).FontFeatures("tnum").Wrap()
}

// timeLabel formats a time on the axis: clock time for a day or less, the date for longer.
func (h histView) timeLabel(t time.Time) string {
	if h.To.Sub(h.From) <= 36*time.Hour {
		return t.Local().Format("15:04")
	}
	if h.To.Sub(h.From) <= 400*24*time.Hour && h.To.Sub(h.From) > 0 {
		return t.Local().Format("01-02")
	}
	return t.Local().Format("2006-01-02")
}

type histView struct{ agent.History }

// bucketTime is the start of bucket i of a series cut by step.
func (h histView) bucketTime(i int, step time.Duration) time.Time {
	s := int64(step / time.Second)
	b0 := h.From.Unix() / s * s
	return time.Unix(b0+int64(i)*s, 0)
}

// axisX draws the time ticks under a plot: first, middle and last bucket.
func (h histView) axisX(p *ui.Painter, tk *Tokens, pr ui.Rect, n int, step time.Duration) {
	y := pr.Y + pr.H + 3
	at := func(i int) string {
		t := h.bucketTime(i, step)
		if t.Before(h.From) {
			t = h.From
		}
		return h.timeLabel(t)
	}
	p.Text(pr.X, y, at(0), 10, tk.Faint)
	if n >= 3 {
		s := at(n / 2)
		p.Text(pr.X+pr.W/2-float32(len(s))*2.8, y, s, 10, tk.Faint)
	}
	s := h.timeLabel(h.To)
	p.Text(pr.X+pr.W-float32(len(s))*5.6, y, s, 10, tk.Faint)
}

// segments splits a series at its gaps (NaN) into runs of normalized points.
func plotRuns(vals []float64, top float64) (runs [][2][]float32) {
	n := len(vals)
	var xs, ys []float32
	flush := func() {
		if len(xs) > 0 {
			runs = append(runs, [2][]float32{xs, ys})
		}
		xs, ys = nil, nil
	}
	for i, v := range vals {
		if math.IsNaN(v) {
			flush()
			continue
		}
		x := float32(0.5)
		if n > 1 {
			x = float32(i) / float32(n-1)
		}
		xs = append(xs, x)
		ys = append(ys, float32(min(max(v/top, 0), 1)))
	}
	flush()
	return runs
}

// rangeChart draws one or two series over the whole width: the first with an area under it when it is alone, an
// optional dashed threshold, the tick labels of the value axis and the time axis.
func (h histView) rangeChart(c *ui.Context, tk *Tokens, key string, step time.Duration, s1, s2 []float64, top, thr float64, label func(float64) string, col1, col2 ui.Color) {
	ui.Box(c.Key(key)).Height(92).FillWidth().Radius(8).Background(tk.Sunken).Draw(func(p *ui.Painter, r ui.Rect) {
		pr := ui.Rect{X: r.X + 44, Y: r.Y + 8, W: r.W - 54, H: r.H - 28}
		if pr.W < 20 {
			return
		}
		for _, g := range []float32{0, 0.5, 1} {
			y := chart.Y(pr, g)
			p.Line(pr.X, y, pr.X+pr.W, y, 1, tk.Line)
			p.Text(r.X+6, y-7, label(top*float64(g)), 10, tk.Faint)
		}
		h.axisX(p, tk, pr, len(s1), step)
		if thr > 0 && thr <= top {
			ty := chart.Y(pr, float32(thr/top))
			p.StrokePath((&ui.Path{}).MoveTo(pr.X, ty).LineTo(pr.X+pr.W, ty).Dash(0, 4, 4), 1, tk.Warn.Alpha(0.8))
		}
		draw := func(vals []float64, col ui.Color, fill bool) {
			for _, run := range plotRuns(vals, top) {
				xs, ys := run[0], run[1]
				if len(xs) < 2 {
					p.FillPath((&ui.Path{}).Circle(chart.X(pr, xs[0]), chart.Y(pr, ys[0]), 2.2), col)
					continue
				}
				if fill {
					p.FillPathGradient(chart.Area(pr, xs, nil, ys, chart.CurveMonotone), ui.LinearGradient{Angle: 180,
						Stops: []ui.GradientStop{{Color: col.Alpha(0.22), At: 0}, {Color: col.Alpha(0), At: 1}}})
				}
				p.StrokePath(chart.Line(pr, xs, ys, chart.CurveMonotone), 1.6, col)
			}
		}
		draw(s1, col1, s2 == nil)
		draw(s2, col2, false)
	})
}

func pctF(v float64) string { return fmt.Sprintf("%.1f%%", v) }

// chartPercent is the CPU, memory or disk chart: the mean per bucket as a line with an area, the threshold dashed,
// and the mean, peak (with its time) and last figures below.
func (a *App) chartPercent(c *ui.Context, tk *Tokens, hist agent.History, key, title string, vals, peaks []float64, thr float64) {
	h := histView{hist}
	avg, peak, last, peakAt, ok := agent.SeriesStats(vals, peaks)
	if !hist.HasSys || !ok {
		chartHead(c, tk, title, "", tk.Muted, func() { chartEmpty(c, tk) })
		return
	}
	chartHead(c, tk, title, pctF(last), tk.Accent, func() {
		h.rangeChart(c, tk, "rc-"+key, hist.Step, vals, nil, 100, thr, func(v float64) string { return fmt.Sprintf("%d%%", int(v)) }, tk.Accent, tk.Accent)
		s := fmt.Sprintf(tr("平均 %s · 峰值 %s（%s）"), pctF(avg), pctF(peak), h.timeLabelFull(h.bucketTime(peakAt, hist.Step)))
		if thr > 0 {
			s += fmt.Sprintf(tr(" · 告警线 %d%%"), int(thr))
		}
		chartCaption(c, tk, s)
	})
}

// timeLabelFull is a time with its date when the range is longer than a day.
func (h histView) timeLabelFull(t time.Time) string {
	if t.Before(h.From) {
		t = h.From
	}
	if h.To.Sub(h.From) <= 36*time.Hour {
		return t.Local().Format("15:04")
	}
	return t.Local().Format("01-02 15:04")
}

// chartNet is the connectivity: the share over the whole range and one bar per bucket, red from the bottom by the
// share of the bucket the internet was down.
func (a *App) chartNet(c *ui.Context, tk *Tokens, hist agent.History) {
	title := tr("网络联通率")
	if !hist.HasNet {
		chartHead(c, tk, title, "", tk.Muted, func() { chartEmpty(c, tk) })
		return
	}
	h := histView{hist}
	col := tk.OK
	switch {
	case hist.Availability < 0.99:
		col = tk.Bad
	case hist.Availability < 0.9995:
		col = tk.Warn
	}
	chartHead(c, tk, title, fmt.Sprintf("%.2f%%", hist.Availability*100), col, func() {
		n := len(hist.Net)
		ui.Box(c.Key("rc-net")).Height(46).FillWidth().Radius(8).Background(tk.Sunken).Draw(func(p *ui.Painter, r ui.Rect) {
			pr := ui.Rect{X: r.X + 8, Y: r.Y + 7, W: r.W - 16, H: r.H - 26}
			if pr.W < 20 || n == 0 {
				return
			}
			slot := pr.W / float32(n)
			w := max(slot-1, 1)
			for i, v := range hist.Net {
				x := pr.X + slot*float32(i)
				if v < 0 {
					p.Fill(ui.Rect{X: x, Y: pr.Y + pr.H - 2, W: w, H: 2}, tk.Line, 0)
					continue
				}
				p.Fill(ui.Rect{X: x, Y: pr.Y, W: w, H: pr.H}, tk.OK.Alpha(0.5), 1)
				if v < 1 {
					dh := max(pr.H*float32(1-v), 3)
					p.Fill(ui.Rect{X: x, Y: pr.Y + pr.H - dh, W: w, H: dh}, tk.Bad, 1)
				}
			}
			h.axisX(p, tk, pr, n, hist.CoarseStep)
		})
		out := tr("无中断")
		if hist.Outages > 0 || hist.OutageSec > 0 {
			out = fmt.Sprintf(tr("中断 %d 次，共 %s"), hist.Outages, humanDur(hist.OutageSec))
		}
		chartCaption(c, tk, fmt.Sprintf(tr("记录了 %s · %s"), humanDur(int64(hist.Recorded.Seconds())), out))
	})
}

// chartTraffic is the download and upload rate per bucket (mean over the bucket), with the totals of the range.
func (a *App) chartTraffic(c *ui.Context, tk *Tokens, hist agent.History) {
	title := tr("进出流量")
	if !hist.HasTraffic {
		chartHead(c, tk, title, "", tk.Muted, func() { chartEmpty(c, tk) })
		return
	}
	h := histView{hist}
	peakBps := 0.0
	for _, s := range [][]float64{hist.RX, hist.TX} {
		for _, v := range s {
			if !math.IsNaN(v) {
				peakBps = max(peakBps, v)
			}
		}
	}
	unit, mul := "Mbps", 8/1e6
	if peakBps*8/1e6 < 1 {
		unit, mul = "Kbps", 8/1e3
	}
	top := niceCeil(max(peakBps*mul, 0.001))
	scale := func(v []float64) []float64 {
		o := make([]float64, len(v))
		for i, x := range v {
			o[i] = x * mul
		}
		return o
	}
	chartHead(c, tk, title+" · "+unit, "", tk.Muted, func() {
		h.rangeChart(c, tk, "rc-traffic", hist.CoarseStep, scale(hist.RX), scale(hist.TX), top, 0, func(v float64) string { return fmt.Sprintf("%.4g", v) }, tk.Accent, tk.OK)
		ui.Row(c.Key("ch-tr")).Gap(16).Wrap().Children(func() {
			kv := func(k, v string, col ui.Color) {
				ui.Column(c.Key(k)).Gap(1).Children(func() {
					ui.Text(c, k).FontSize(11).TextColor(col)
					ui.Text(c, v).FontSize(12.5).FontWeight(600).Font(fontMono).FontFeatures("tnum")
				})
			}
			kv(tr("↓ 下载"), bytesH(hist.RXTotal), tk.Accent)
			kv(tr("↑ 上传"), bytesH(hist.TXTotal), tk.OK)
		})
		peak := func(v []float64) float64 {
			m := 0.0
			for _, x := range v {
				if !math.IsNaN(x) {
					m = max(m, x)
				}
			}
			return m * mul
		}
		chartCaption(c, tk, fmt.Sprintf(tr("每桶平均速率 · 峰值 ↓ %.4g / ↑ %.4g %s"), peak(hist.RX), peak(hist.TX), unit))
	})
}
