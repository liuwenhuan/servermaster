package gui

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

// Column widths of the 三网 table; the route column takes what is left.
const (
	netColCarrier = 40
	netColSpark   = 36
	netColRTT     = 48
	netColLoss    = 40
)

// carrierColor is the dot in front of a carrier's name.
func carrierColor(tk *Tokens, car string) ui.Color {
	switch car {
	case "cu":
		return pick(tk.Dark, ui.Hex("#F06B60"), ui.Hex("#D9453B"))
	case "ct":
		return pick(tk.Dark, ui.Hex("#6C9BFF"), ui.Hex("#2F6FDB"))
	}
	return pick(tk.Dark, ui.Hex("#3CC386"), ui.Hex("#1C955C"))
}

func pick(dark bool, d, l ui.Color) ui.Color {
	if dark {
		return d
	}
	return l
}

// levelColor colors a netLevel.
func levelColor(tk *Tokens, lvl int) ui.Color {
	switch lvl {
	case 0:
		return tk.OK
	case 1:
		return tk.Warn
	}
	return tk.Bad
}

// lossLevel grades a loss: none is fine, under 5% is a warning.
func lossLevel(loss float64) int {
	switch {
	case loss <= 0:
		return 0
	case loss < 5:
		return 1
	}
	return 2
}

// netSpark is a carrier's reply times over its last runs as a small line scaled to its own range.
func netSpark(c *ui.Context, vals []float64, col ui.Color) ui.Element {
	return ui.Box(c).Size(netColSpark, 14).Draw(func(p *ui.Painter, r ui.Rect) {
		if len(vals) < 2 {
			return
		}
		lo, hi := vals[0], vals[0]
		for _, v := range vals {
			lo, hi = min(lo, v), max(hi, v)
		}
		xs, ys := make([]float32, len(vals)), make([]float32, len(vals))
		for i, v := range vals {
			xs[i] = float32(i) / float32(len(vals)-1)
			ys[i] = 0.5
			if hi > lo {
				ys[i] = float32((v-lo)/(hi-lo))*0.8 + 0.1
			}
		}
		p.StrokePath(chart.Line(r, xs, ys, chart.CurveMonotone), 1.4, col)
	})
}

// netTable is the card's 三网 block: a row per carrier with its backbone, trend, reply time and loss. With nothing
// measured yet it is a line with a 立即进行测试 button. Clicking the table opens the tests of this host; right-clicking
// it offers 立即进行测试.
func (a *App) netTable(c *ui.Context, tk *Tokens, id string) {
	rows := a.netStats(id)
	tested := false
	for _, r := range rows {
		tested = tested || r.Has
	}
	running := a.netRun[id]
	if !tested {
		a.netEmpty(c, tk, id, running)
		return
	}
	b := ui.ButtonBase(c.Key("net-"+id)).FillWidth().Radius(9).Background(tk.Sunken).Padding(8, 10).Cursor(ui.CursorPointer).
		Tooltip(tr("三网回程、延迟和丢包来自定时测试；点击打开测试，右键可立即测试")).Label(tr("三网回程与延迟"))
	if running {
		b.Opacity(0.6)
	}
	b.ContextMenu(func(m *ui.Menu) { a.netMenu(m, id, running) })
	b.Children(func() {
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			head := func(key, s string, w float32, right bool) {
				t := ui.Text(c.Key(key), s).FontSize(10.5).TextColor(tk.Faint).SingleLine()
				switch {
				case w > 0 && right:
					t.Width(w).TextAlign(ui.End)
				case w > 0:
					t.Width(w)
				default:
					t.Grow(1).MinWidth(0)
				}
			}
			ui.Row(c.Key("nh")).Gap(8).Children(func() {
				head("h1", tr("三网"), netColCarrier, false)
				head("h2", tr("回程"), 0, false)
				head("h3", tr("走势"), netColSpark, true)
				head("h4", tr("延迟"), netColRTT, true)
				head("h5", tr("丢包"), netColLoss, true)
			})
			for _, r := range rows {
				a.netRow(c, tk, r)
			}
		})
	})
	// A test that is running is left alone: opening another panel would cancel it.
	if b.Clicked() && (a.test == nil || a.test.cancel == nil) {
		a.openTests([]string{id})
	}
}

// netEmpty is the block of a host with no result yet: what it is and a button that runs the tests.
func (a *App) netEmpty(c *ui.Context, tk *Tokens, id string, running bool) {
	box := ui.Row(c.Key("net-"+id)).FillWidth().Radius(9).Background(tk.Sunken).Padding(7, 10).Gap(8).AlignItems(ui.Center)
	box.ContextMenu(func(m *ui.Menu) { a.netMenu(m, id, running) })
	box.Children(func() {
		ui.Text(c, tr("三网")).FontSize(12).FontWeight(600).Shrink(0)
		msg := tr("还没有测试数据")
		if running {
			msg = tr("正在测试…")
		}
		ui.Text(c, msg).FontSize(11.5).TextColor(tk.Faint).SingleLine().Grow(1).MinWidth(0)
		b := ui.ButtonBase(c.Key("net-run-"+id)).Height(24).Padding(0, 9).Radius(7).Border(1, tk.Line).Row().AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0).Label(tr("立即进行测试"))
		if running {
			b.Opacity(0.5)
		} else if b.Hovered() {
			b.Background(tk.Panel)
		}
		b.Children(func() { ui.Text(c, tr("立即进行测试")).FontSize(11.5).FontWeight(500).SingleLine() })
		if b.Clicked() && !running {
			a.runCarrierTest(id)
		}
	})
}

// netMenu is the right-click menu of the block.
func (a *App) netMenu(m *ui.Menu, id string, running bool) {
	if m.Item(tr("立即进行测试")).Disabled(running).Chosen() {
		a.runCarrierTest(id)
	}
	if m.Item(tr("打开测试面板")).Disabled(a.test != nil && a.test.cancel != nil).Chosen() {
		a.openTests([]string{id})
	}
}

// runCarrierTest runs the three-carrier tests of a host now, through the same action the assistant uses. It returns at
// once; the rows are read again when the run ends.
func (a *App) runCarrierTest(id string) {
	if a.netRun[id] {
		return
	}
	s, ok := a.Core.Server(id)
	if !ok {
		return
	}
	if a.netRun == nil {
		a.netRun = map[string]bool{}
	}
	a.netRun[id] = true
	go func() {
		_, err := a.formActionCtx(context.Background(), "nettest.carrier", map[string]any{"server": s.Alias})
		a.update(func() {
			delete(a.netRun, id)
			delete(a.netCache, id)
			if err != nil {
				a.toastMsg = fmt.Sprintf(tr("三网测试失败：%v"), err)
			}
		})
	}()
}

// netRow is one carrier's line.
func (a *App) netRow(c *ui.Context, tk *Tokens, r carrierStat) {
	row := ui.Row(c.Key("nr-" + r.Carrier)).Gap(8).AlignItems(ui.Center)
	if r.Has && !r.At.IsZero() {
		row.Tooltip(fmt.Sprintf(tr("%s · %s前测试"), r.Target, ago(time.Since(r.At))))
	}
	row.Children(func() {
		ui.Row(c).Width(netColCarrier).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(carrierColor(tk, r.Carrier))
			ui.Text(c, carrierName[r.Carrier]).FontSize(12).FontWeight(500).SingleLine()
		})
		route, rc := r.Route, tk.Muted
		if !r.Has || route == "" {
			route, rc = "—", tk.Faint
		}
		ui.Text(c, route).FontSize(11.5).TextColor(rc).SingleLine().Grow(1).MinWidth(0)
		ui.Row(c).Width(netColSpark).Justify(ui.End).Children(func() {
			if r.Has {
				netSpark(c, r.Series, levelColor(tk, netLevel(r.RTT)))
			}
		})
		mono := func(s string, col ui.Color, w float32) {
			ui.Text(c, s).Width(w).TextAlign(ui.End).Font(fontMono).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(col).SingleLine()
		}
		loss := func() {
			if r.LossOK {
				mono(fmt.Sprintf("%.1f%%", r.Loss), levelColor(tk, lossLevel(r.Loss)), netColLoss)
			} else {
				mono("—", tk.Faint, netColLoss)
			}
		}
		switch {
		case !r.Has:
			mono("—", tk.Faint, netColRTT)
			mono("—", tk.Faint, netColLoss)
		case r.RTT <= 0:
			ui.Text(c, tr("无回应")).Width(netColRTT).TextAlign(ui.End).FontSize(11.5).FontWeight(600).TextColor(tk.Bad).SingleLine()
			loss()
		default:
			mono(fmt.Sprintf("%.0f ms", r.RTT), levelColor(tk, netLevel(r.RTT)), netColRTT)
			loss()
		}
	})
}
