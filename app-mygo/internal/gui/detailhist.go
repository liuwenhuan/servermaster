package gui

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"github.com/vpsmaster/app-mygo/internal/monitor"
)

// detailSeries is what the detail page has seen since it was opened: memory use and the network rates, one point
// per new sample of the server. It starts over when another server's detail is opened.
type detailSeries struct {
	id       string
	lastSeen time.Time
	mem      []float64 // percent
	rx, tx   []float64 // bytes per second
}

const detailSeriesLen = 120

// feed adds the snapshot's point when it is a new sample.
func (d *detailSeries) feed(sn monitor.Snapshot) {
	if sn.LastSeen.IsZero() || sn.LastSeen.Equal(d.lastSeen) {
		return
	}
	d.lastSeen = sn.LastSeen
	if sn.MemTotal > 0 {
		d.mem = capTail(append(d.mem, float64(sn.MemUsed)/float64(sn.MemTotal)*100))
	}
	if sn.HasRates {
		d.rx, d.tx = capTail(append(d.rx, sn.RXBps)), capTail(append(d.tx, sn.TXBps))
	}
}

func capTail(v []float64) []float64 {
	if len(v) > detailSeriesLen {
		return v[len(v)-detailSeriesLen:]
	}
	return v
}

// series returns the history of the open detail, starting a new one when the server changed.
func (a *App) series(sn monitor.Snapshot) *detailSeries {
	if a.dseries == nil || a.dseries.id != a.detail {
		a.dseries = &detailSeries{id: a.detail}
	}
	a.dseries.feed(sn)
	return a.dseries
}

// seriesChart draws up to two lines (the second may be nil) over the width of the box. top is the value of the
// upper grid line, label formats a grid value.
func seriesChart(c *ui.Context, tk *Tokens, vals1, vals2 []float64, top float64, label func(float64) string, col1, col2 ui.Color) {
	box := ui.Box(c).Height(75).FillWidth().Radius(8).Background(tk.Sunken)
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		pr := ui.Rect{X: r.X + 44, Y: r.Y + 10, W: r.W - 54, H: r.H - 22}
		for _, g := range []float32{0, 0.5, 1} {
			y := chart.Y(pr, g)
			p.Line(pr.X, y, pr.X+pr.W, y, 1, tk.Line)
			p.Text(r.X+6, y-7, label(top*float64(g)), 10, tk.Faint)
		}
		if len(vals1) < 2 {
			p.Text(pr.X+pr.W/2-40, pr.Y+pr.H/2-8, tr("等待第二次采样…"), 12, tk.Faint)
			return
		}
		line := func(vals []float64, col ui.Color, fill bool) {
			if len(vals) < 2 {
				return
			}
			xs, ys := make([]float32, len(vals)), make([]float32, len(vals))
			for i, v := range vals {
				xs[i] = float32(i) / float32(len(vals)-1)
				ys[i] = float32(min(max(v/top, 0), 1))
			}
			if fill {
				p.FillPathGradient(chart.Area(pr, xs, nil, ys, chart.CurveMonotone), ui.LinearGradient{Angle: 180,
					Stops: []ui.GradientStop{{Color: col.Alpha(0.22), At: 0}, {Color: col.Alpha(0), At: 1}}})
			}
			p.StrokePath(chart.Line(pr, xs, ys, chart.CurveMonotone), 1.6, col)
			hx, hy := chart.X(pr, xs[len(xs)-1]), chart.Y(pr, ys[len(ys)-1])
			p.FillPath((&ui.Path{}).Circle(hx, hy, 3), col)
		}
		line(vals1, col1, vals2 == nil)
		line(vals2, col2, false)
	})
}

// memChart is the memory use since the detail was opened.
func (a *App) memChart(c *ui.Context, tk *Tokens, sn monitor.Snapshot, d *detailSeries) {
	section(c, tk, tr("内存 · 打开详情后"), func() {
		seriesChart(c, tk, d.mem, nil, 100, func(v float64) string { return fmt.Sprintf("%d%%", int(v)) }, tk.Accent, tk.Accent)
		ui.Row(c).Gap(16).Children(func() {
			ui.Column(c.Key("mem-now")).Gap(1).Children(func() {
				ui.Text(c, tr("当前")).FontSize(11).TextColor(tk.Faint)
				v := "—"
				if sn.MemTotal > 0 {
					v = fmt.Sprintf("%.1f%%  %s / %s", float64(sn.MemUsed)/float64(sn.MemTotal)*100, bytesH(sn.MemUsed), bytesH(sn.MemTotal))
				}
				ui.Text(c, v).FontSize(13).FontWeight(600).Font(fontMono).FontFeatures("tnum")
			})
		})
	})
}

// netChart is the download and upload rates since the detail was opened, in Mbps on one shared scale.
func (a *App) netChart(c *ui.Context, tk *Tokens, sn monitor.Snapshot, d *detailSeries) {
	section(c, tk, tr("网速 · 打开详情后"), func() {
		peak := 1.0 // Mbps; never a flat scale
		for _, v := range append(append([]float64(nil), d.rx...), d.tx...) {
			peak = max(peak, v*8/1e6)
		}
		peak = niceCeil(peak)
		mb := func(v []float64) []float64 {
			o := make([]float64, len(v))
			for i, x := range v {
				o[i] = x * 8 / 1e6
			}
			return o
		}
		up := tk.OK
		seriesChart(c, tk, mb(d.rx), mb(d.tx), peak, func(v float64) string { return fmt.Sprintf("%.4g", v) }, tk.Accent, up)
		ui.Row(c).Gap(16).Children(func() {
			kv := func(k, v string, col ui.Color) {
				ui.Column(c.Key(k)).Gap(1).Children(func() {
					ui.Text(c, k).FontSize(11).TextColor(col)
					ui.Text(c, v).FontSize(13).FontWeight(600).Font(fontMono).FontFeatures("tnum")
				})
			}
			if sn.HasRates {
				kv(tr("↓ 下载"), mbps(sn.RXBps)+" Mbps", tk.Accent)
				kv(tr("↑ 上传"), mbps(sn.TXBps)+" Mbps", up)
			} else {
				kv(tr("↓ 下载"), "—", tk.Accent)
				kv(tr("↑ 上传"), "—", up)
			}
		})
	})
}

// niceCeil rounds a scale up to 1, 2, 5 × 10ⁿ so the grid labels read well.
func niceCeil(v float64) float64 {
	p := 1.0
	for p*10 <= v {
		p *= 10
	}
	for p > v*10 {
		p /= 10
	}
	for _, m := range []float64{1, 2, 5, 10} {
		if m*p >= v {
			return m * p
		}
	}
	return 10 * p
}
