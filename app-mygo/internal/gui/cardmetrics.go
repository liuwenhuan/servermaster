package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

// metricCell is one of the four figures of a card (CPU, 内存, 硬盘, 流量): a label with its number, a meter and a line
// of detail.
type metricCell struct {
	key, label string
	icon       *ui.SVG
	tint       ui.Color
	v          float64 // 0..100, what the number and the meter show
	have       bool    // false: a dash
	warn       bool
	big        string // replaces the number ("∞" for traffic without a quota)
	meter      bool   // draw the meter
	sub        string // the line of detail
	tip        string
	access     string // the name assistive technology reads, when the figure needs more than its label
	right      bool   // the line of detail is right-aligned (the right-hand column)
}

// metrics is the card's 2×2 block: CPU and 内存 over 硬盘 and 流量.
func (a *App) metrics(c *ui.Context, tk *Tokens, card ui.Element, id string, sn monitor.Snapshot) {
	memP, diskP := pct(sn.MemUsed, sn.MemTotal), pct(sn.DiskUsed, sn.DiskTotal)
	cpuWarn := sn.HasRates && sn.CPU >= a.th.CPU
	cpuSub := "—"
	if sn.HasRates {
		cpuSub = fmt.Sprintf(tr("负载 %.2f %.2f %.2f"), sn.Load[0], sn.Load[1], sn.Load[2])
		if a.isPhone() { // half a phone's card is too narrow for three: the one- and five-minute loads
			cpuSub = fmt.Sprintf(tr("负载 %.2f %.2f"), sn.Load[0], sn.Load[1])
		}
	}
	cells := []metricCell{
		{key: "cpu", label: "CPU", icon: iCpu, tint: ui.Hex("#3B8EE8"), v: sn.CPU, have: sn.HasRates, warn: cpuWarn, meter: true, sub: cpuSub},
		{key: "mem", label: tr("内存"), icon: iMem, tint: tk.OK, v: memP, have: sn.MemTotal > 0, warn: memP >= a.th.Mem, meter: true, right: true,
			sub: bytesPair(sn.MemUsed, sn.MemTotal)},
		{key: "disk", label: tr("硬盘"), icon: iDisk, tint: ui.Hex("#E07B2A"), v: diskP, have: sn.DiskTotal > 0, warn: diskP >= a.th.Disk, meter: true,
			sub: bytesPair(sn.DiskUsed, sn.DiskTotal)},
		a.trafficCell(tk, id),
	}
	ui.Grid(c).Columns(2).Gap(12).Children(func() {
		for _, m := range cells {
			a.metricCell(c, tk, card, m)
		}
	})
}

func bytesPair(used, total int64) string {
	if total <= 0 {
		return "—"
	}
	return bytesH(used) + " / " + bytesH(total)
}

// trafficCell is the 流量 figure: the period's usage against the quota, or just the usage and ∞ without a quota.
func (a *App) trafficCell(tk *Tokens, id string) metricCell {
	m := metricCell{key: "traffic", label: tr("流量"), icon: iNet, tint: ui.Hex("#9B6BE0"), sub: tr("暂无数据"), right: true}
	ti, ok := a.trafficCache[id]
	if !ok {
		return m
	}
	m.have, m.sub = true, tr("已用 ")+traffic.FormatBytes(ti.Used)+" / "
	if ti.Quota > 0 {
		m.v, m.meter = ti.pct(), true
		m.warn = m.v >= thresholds.TrafficWarn
		m.sub += traffic.FormatBytes(ti.Quota)
		m.tip = a.trafficTip(id, ti)
		m.access = tr("本月流量 ") + fmt.Sprintf("%.0f%%", m.v)
	} else {
		m.big = "∞"
		m.sub += "∞"
	}
	return m
}

func (a *App) metricCell(c *ui.Context, tk *Tokens, card ui.Element, m metricCell) {
	col := tk.Fg
	if m.warn {
		col = tk.Warn
	}
	cell := ui.Column(c.Key(m.key)).Gap(5).MinWidth(0)
	if m.tip != "" {
		cell.Tooltip(m.tip)
	}
	if m.access != "" {
		cell.Label(m.access)
	}
	cell.Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, m.icon).FontSize(14).TextColor(m.tint)
			ui.Text(c, m.label).FontSize(12.5).FontWeight(500).SingleLine().Grow(1).MinWidth(0)
			switch {
			case !m.have:
				ui.Text(c, "—").FontSize(14).TextColor(tk.Faint)
			case m.big != "":
				ui.Text(c, m.big).FontSize(14).FontWeight(600).Font(fontMono).TextColor(col)
			default:
				// Numeric content transition rolls changed digits in paint-only frames (no view rebuild).
				ui.Row(c).AlignItems(ui.Baseline).Gap(1).Children(func() {
					prev := prevOf(card, m.key, m.v)
					vt := ui.Text(c.Key("v-"+m.key), fmt.Sprintf("%.1f", m.v)).FontSize(14).FontWeight(600).TextColor(col).
						FontFeatures("tnum").Font(fontMono)
					if bigMove(card, "num-"+m.key, m.v, motion.Calm.NumberMoveMin) {
						vt.ContentTransition(ui.ContentTransition{Numeric: m.v < prev, Animation: &ui.Animation{Duration: motion.ms("numberTween"), Ease: ease()}})
					}
					ui.Text(c, "%").FontSize(10.5).TextColor(tk.Faint).Font(fontMono)
				})
			}
		})
		// A figure with nothing to measure (unlimited traffic, no data yet) still has its meter, empty, so the rows keep
		// their shape.
		v := 0.0
		if m.meter && m.have {
			v = m.v
		}
		bar(c, card, m.key, tk, v, m.warn && m.meter && m.have).Margin(0)
		sub := ui.Text(c, m.sub).FontSize(11.5).TextColor(tk.Muted).Font(fontMono).FontFeatures("tnum").SingleLine()
		if m.right {
			sub.FillWidth().TextAlign(ui.End)
		}
	})
}

// trafficLine is the card's speed line: the rates on the left and, on the right, what went in and out during the
// billing period (the calendar month when the host has no billing day). When the two do not fit side by side the totals
// drop to a line of their own.
func (a *App) trafficLine(c *ui.Context, tk *Tokens, id string, sn monitor.Snapshot, off bool) {
	// One line at any width: no arrow is followed by a space and the size is a little smaller, so even large rates and
	// totals fit in the narrowest card; if they still do not, the totals are cut, never moved to a second line.
	ui.Row(c.Key("tl-" + id)).Gap(8).AlignItems(ui.Center).Children(func() {
		if !sn.HasRates || off {
			ui.Text(c, "↑— ↓—").FontSize(netLineSize).TextColor(tk.Faint).Font(fontMono).SingleLine().Shrink(0)
		} else {
			ui.RichText(c,
				ui.Span{Text: "↑" + rateH(sn.TXBps), Weight: 600, Color: tk.OK},
				ui.Span{Text: " "},
				ui.Span{Text: "↓" + rateH(sn.RXBps), Weight: 600, Color: tk.Accent},
			).FontSize(netLineSize).FontFeatures("tnum").Font(fontMono).Shrink(0)
		}
		ui.Spacer(c)
		ti, ok := a.trafficCache[id]
		cyc := ui.Text(c.Key("cyc-"+id), a.cycleTextFor(ti, ok)).FontSize(netLineSize).TextColor(tk.Muted).Font(fontMono).FontFeatures("tnum").SingleLine().Shrink(1).MinWidth(0)
		if tip := cycleTip(ti, ok); tip != "" {
			cyc.Tooltip(tip)
		}
	})
}

// netLineSize is the size of the speed line's text.
const netLineSize = 11

// cycleText is "本周期 ↑183.1G ↓155.2G": what the host sent and received in the current billing period.
func cycleText(ti trafficInfo, ok bool) string {
	if !ok {
		return tr("本周期 ↑— ↓—")
	}
	return fmt.Sprintf(tr("本周期 ↑%s ↓%s"), compactBytes(ti.TX), compactBytes(ti.RX))
}

// cycleTextFor is cycleText for the platform: a phone's card is too narrow for the label next to the speeds, so it shows
// the two totals alone (the speeds before them end in /s, these in K, M or G, and the tooltip says which period).
func (a *App) cycleTextFor(ti trafficInfo, ok bool) string {
	if !a.isPhone() {
		return cycleText(ti, ok)
	}
	if !ok {
		return "↑— ↓—"
	}
	return fmt.Sprintf("↑%s ↓%s", compactBytes(ti.TX), compactBytes(ti.RX))
}

// cycleTip tells which days the period covers; the period is the calendar month for a host with no billing day.
func cycleTip(ti trafficInfo, ok bool) string {
	if !ok || ti.Start.IsZero() || ti.End.IsZero() {
		return ""
	}
	return fmt.Sprintf(tr("计费周期 %s – %s（没设置账单周期时按自然月）"), ti.Start.Format("1/2"), ti.End.AddDate(0, 0, -1).Format("1/2"))
}

// rateH is a transfer rate for the card in the same short form as the period totals next to it: 68K/s, 1.2M/s, 700B/s
// (decimal units).
func rateH(bps float64) string {
	return compactBytes(int64(max(bps, 0))) + "/s"
}

// compactBytes is a total in the shortest form: 183.1G, 512M, 7K (decimal units, like the providers' panels).
func compactBytes(n int64) string {
	s := strings.ReplaceAll(traffic.FormatBytes(n), " ", "")
	if l := len(s); l > 2 && s[l-1] == 'B' && s[l-2] >= 'A' && s[l-2] <= 'Z' {
		s = s[:l-1]
	}
	return s
}

// cardLocation is the right end of the address line: the country code and the city ("US · 洛杉矶"), whichever are set.
func cardLocation(s store.Server) string {
	cc := strings.ToUpper(strings.TrimSpace(s.Country))
	city := strings.TrimSpace(s.City)
	switch {
	case cc != "" && city != "":
		return cc + " · " + city
	case cc != "":
		return cc
	}
	return city
}
