package gui

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

// netFullSample is how many pings a sample normally sends (core.samplePings); fewer means the host could not space them.
const netFullSample = 10

// Sizes of the 三网 block.
const (
	netColName    = 44 // the carrier and its backbone
	netColLabel   = 26 // 延迟 / 丢包 in front of a strip
	netColValue   = 40 // the figure after a strip
	netStripH     = 7
	netStripGap   = 1.5
	netStripRound = 1.5
)

// carrierColor is the dot in front of a carrier's name.
func carrierColor(tk *Tokens, car string) ui.Color {
	switch car {
	case localCarrier:
		return tk.Accent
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
		a.ops(b)
		b.Children(func() { ui.Text(c, tr("立即进行测试")).FontSize(11.5).FontWeight(500).SingleLine() })
		if b.Clicked() && !running {
			a.runCarrierTest(id)
		}
	})
}

// netRunButton is the phone's own 立即测试 button in the header of the block: a touch screen has no right-click, and the
// long-press menu is not something to find by chance.
func (a *App) netRunButton(c *ui.Context, tk *Tokens, id string) {
	b := ui.ButtonBase(c.Key("net-now-"+id)).Height(touchSize(24)).Padding(0, 10).Radius(7).Border(1, tk.Line).Row().AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Shrink(0).Label(tr("立即测试"))
	if b.Hovered() {
		b.Background(tk.Panel)
	}
	a.ops(b)
	b.Children(func() { ui.Text(c, tr("立即测试")).FontSize(11.5).FontWeight(500).SingleLine() })
	if b.Clicked() {
		a.runCarrierTest(id)
	}
}

// netMenu is the right-click menu of the block (the long-press menu on a phone).
func (a *App) netMenu(m *ui.Menu, id string, running bool) {
	if m.Item(tr("立即进行测试")).Disabled(running || a.viewOnly()).Chosen() {
		a.runCarrierTest(id)
	}
	if m.Item(tr("打开测试面板")).Disabled(a.viewOnly() || a.test != nil && a.test.cancel != nil).Chosen() {
		a.openTests([]string{id})
	}
}

// runCarrierTest runs the three-carrier tests of a host now, through the same action the assistant uses. It returns at
// once; the rows are read again when the run ends.
func (a *App) runCarrierTest(id string) {
	if a.denyView() {
		return
	}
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

// netTable is the card's 三网 block. With nothing measured yet it is a line with a 立即进行测试 button. Clicking the block
// opens the tests of this host; right-clicking it offers 立即进行测试.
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
	tip := tr("延迟和丢包每次采集测一次，回程线路每天追踪一次；点击打开测试，右键可立即测试")
	if a.isPhone() { // there is no right button on a touch screen
		tip = tr("延迟和丢包每次采集测一次，回程线路每天追踪一次；点击打开测试，长按可立即测试")
	}
	b := ui.ButtonBase(c.Key("net-"+id)).FillWidth().Radius(9).Background(tk.Sunken).Padding(5, 10, 4, 10).Cursor(ui.CursorPointer).
		Tooltip(tip).Label(tr("三网回程与延迟"))
	if running {
		b.Opacity(0.6)
	}
	b.ContextMenu(func(m *ui.Menu) { a.netMenu(m, id, running) })
	b.Children(func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c.Key("nh")).FillWidth().Padding(0, 0, 2, 0).Children(func() {
				ui.Text(c, tr("三网 · 回程")).FontSize(10).LineHeight(1.1).TextColor(tk.Faint).SingleLine().Grow(1).MinWidth(0)
				if a.isPhone() && !running && !a.viewOnly() {
					a.netRunButton(c, tk, id)
				}
				ui.Text(c, fmt.Sprintf(tr("最近 %d 次 · 现在 / 平均"), netSampleN)).FontSize(10).LineHeight(1.1).TextColor(tk.Faint).SingleLine().Shrink(0)
			})
			for _, r := range rows {
				a.netCarrier(c, tk, id, r)
			}
		})
	})
	// A test that is running is left alone: opening another panel would cancel it.
	if b.Clicked() && !a.viewOnly() && (a.test == nil || a.test.cancel == nil) {
		a.openTests([]string{id})
	}
}

// netCarrier is one carrier: its name and backbone, and under each other the strip of reply times and the strip of
// losses, each with its figure.
func (a *App) netCarrier(c *ui.Context, tk *Tokens, id string, r carrierStat) {
	row := ui.Row(c.Key("nc-"+r.Carrier)).FillWidth().Gap(6).AlignItems(ui.Center).Padding(3, 0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
	if tip := a.netRowTip(id, r); tip != "" {
		row.Tooltip(tip)
	}
	row.Children(func() {
		ui.Column(c).Width(netColName).Shrink(0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(carrierColor(tk, r.Carrier)).Shrink(0)
				ui.Text(c, carrierName[r.Carrier]).FontSize(12).LineHeight(1.1).FontWeight(500).SingleLine()
			})
			route := r.Route
			switch {
			case r.Carrier == localCarrier:
				route = tr("到主机")
			case route == "":
				route = "—"
			}
			ui.Text(c, route).FontSize(9.5).LineHeight(1.1).TextColor(tk.Faint).SingleLine().Padding(0, 0, 0, 10)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			cur, have := r.Cur()
			latCols := make([]ui.Color, len(r.Lat))
			for i, ms := range r.Lat {
				latCols[i] = sampleLatencyColor(ms, tk.Dark)
			}
			lossCols := make([]ui.Color, len(r.Loss))
			for i, l := range r.Loss {
				lossCols[i] = sampleLossColor(l, tk.Dark)
			}
			text, col := "—", tk.Faint
			switch {
			case r.Silent: // the target drops pings: not a loss on the line, so no color to alarm
				text = tr("不响应")
				for i := range latCols {
					latCols[i], lossCols[i] = tk.Faint.Alpha(0.4), tk.Faint.Alpha(0.4)
				}
			case have && cur <= 0:
				text, col = tr("无回应"), sampleLatencyColor(0, tk.Dark)
			case have:
				text, col = fmt.Sprintf("%.0fms", cur), latencyColor(cur, tk.Dark)
			}
			a.netStripRow(c, tk, "lat-"+r.Carrier, tr("延迟"), latCols, text, col)
			text, col = "—", tk.Faint
			if have && !r.Silent {
				text, col = fmt.Sprintf("%.1f%%", r.AvgLoss()), lossColor(r.AvgLoss(), tk.Dark)
			}
			a.netStripRow(c, tk, "loss-"+r.Carrier, tr("丢包"), lossCols, text, col)
		})
	})
}

// netStripRow is a label, a strip of squares and a figure.
func (a *App) netStripRow(c *ui.Context, tk *Tokens, key, label string, cols []ui.Color, text string, col ui.Color) {
	ui.Row(c.Key(key)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(9.5).LineHeight(1.1).TextColor(tk.Faint).Width(netColLabel).Shrink(0).SingleLine()
		netStrip(c, cols, tk)
		ui.Text(c, text).Width(netColValue).Shrink(0).TextAlign(ui.End).Font(fontMono).FontSize(11.5).LineHeight(1.1).FontWeight(650).FontFeatures("tnum").TextColor(col).SingleLine()
	})
}

// netStrip draws the samples as equal squares, the oldest at the left and the newest ringed; where there is no sample yet
// a faint square stands. Only the color tells one sample from another.
func netStrip(c *ui.Context, cols []ui.Color, tk *Tokens) ui.Element {
	return ui.Box(c).Height(netStripH).Grow(1).MinWidth(0).Draw(func(p *ui.Painter, r ui.Rect) {
		n := netSampleN
		w := (r.W - netStripGap*float32(n-1)) / float32(n)
		if w <= 0 {
			return
		}
		pad := n - len(cols)
		square := func(i int) ui.Rect { return ui.Rect{X: r.X + float32(i)*(w+netStripGap), Y: r.Y, W: w, H: r.H} }
		for i := 0; i < n; i++ {
			col := tk.Line2.Alpha(0.5)
			if i >= pad {
				col = cols[i-pad]
			}
			p.Fill(square(i), col, netStripRound)
		}
		if len(cols) > 0 {
			q := square(n - 1)
			p.Stroke(ui.Rect{X: q.X - 1, Y: q.Y - 1, W: q.W + 2, H: q.H + 2}, cols[len(cols)-1], netStripRound+1, 1)
		}
	})
}

// netRowTip is the tooltip of a row: what it measures and when, and what to know about the figures.
func (a *App) netRowTip(id string, r carrierStat) string {
	if r.Carrier == localCarrier {
		if sv, ok := a.Core.Server(id); ok && (sv.JumpID != "" || sv.ProxyID != "") {
			return tr("经跳板机或代理的主机，不测本机到主机的延迟")
		}
		tip := tr("你的电脑到这台主机 SSH 端口的 TCP 连接，每次采集测 10 次")
		if r.Has && !r.At.IsZero() {
			tip += "\n" + fmt.Sprintf(tr("%s前测试"), ago(time.Since(r.At)))
		}
		return tip
	}
	if !r.Has || r.At.IsZero() {
		return ""
	}
	return netTip(r)
}

// netTip is the tooltip of a carrier: when it was last measured, how many pings the mean loss is over, and a note when
// the host sends fewer pings per sample than usual or the target does not answer pings.
func netTip(r carrierStat) string {
	tip := fmt.Sprintf(tr("%s · %s前测试"), r.Target, ago(time.Since(r.At)))
	if r.Silent {
		return tip + "\n" + fmt.Sprintf(tr("这个节点不回应 ping（最近 %d 次一次都没有应答），所以不显示延迟和丢包"), len(r.Lat))
	}
	if r.Sent > 0 {
		tip += "\n" + fmt.Sprintf(tr("平均丢包按最近 %d 个包计算"), r.Sent)
	}
	if r.MinSent > 0 && r.MinSent < netFullSample {
		tip += "\n" + fmt.Sprintf(tr("这台主机每次只发 %d 个包，丢包的估算较粗"), r.MinSent)
	}
	return tip
}
