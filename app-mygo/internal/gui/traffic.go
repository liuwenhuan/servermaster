package gui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/traffic"
)

// refreshTraffic re-reads the usage of the given servers (all when none are named) into the cache
// the cards paint from. It runs when snapshots arrive, never inside the view.
func (a *App) refreshTraffic(ids ...string) {
	a.refreshAgentStates() // the cards say whether a host has the monitoring service next to where its traffic comes from
	if a.svc.traffic == nil {
		return
	}
	if a.trafficCache == nil {
		a.trafficCache = map[string]trafficInfo{}
	}
	if len(ids) == 0 {
		for _, s := range a.servers {
			ids = append(ids, s.ID)
		}
	}
	for _, id := range ids {
		if ti, ok := a.svc.traffic.Traffic(id); ok {
			a.trafficCache[id] = ti
		} else {
			delete(a.trafficCache, id)
		}
	}
}

func (t trafficInfo) pct() float64 {
	if t.Quota <= 0 {
		return 0
	}
	return float64(t.Used) / float64(t.Quota) * 100
}

func (t trafficInfo) projPct() float64 {
	if t.Quota <= 0 || t.Projected <= 0 {
		return 0
	}
	return float64(t.Projected) / float64(t.Quota) * 100
}

// trafficTip is what hovering a usage figure says: the used amount against the quota, the month-end projection when it
// nears the quota, and what the host's monitoring service adds.
func (a *App) trafficTip(id string, ti trafficInfo) string {
	pct, proj := ti.pct(), ti.projPct()
	tip := fmt.Sprintf(tr("本月流量 %s / %s · %.0f%%"), traffic.FormatBytes(ti.Used), traffic.FormatBytes(ti.Quota), pct)
	if proj >= 90 {
		tip += fmt.Sprintf(tr(" · 按当前速度月底约 %.0f%%"), proj)
	}
	return tip + a.agentTipSuffix(id, ti)
}

// trafficBar is the card's small usage bar with its percentage. When the month-end projection
// reaches 90% of the quota or more, the projected part is striped after the filled part.
func (a *App) trafficBar(c *ui.Context, tk *Tokens, id string, ti trafficInfo) {
	pct, proj := ti.pct(), ti.projPct()
	warn := pct >= thresholds.TrafficWarn
	col := tk.Accent
	if warn {
		col = tk.Warn
	}
	tq := ui.Row(c.Key("tq-" + id)).Gap(6).AlignItems(ui.Center).Shrink(0).Tooltip(a.trafficTip(id, ti)).Label(tr("本月流量 ") + fmt.Sprintf("%.0f%%", pct))
	tq.Children(func() {
		track := ui.Row(c).Width(64).Height(4).Radius(2).Background(tk.Sunken).Clip()
		track.Children(func() {
			shown := held(tq, "fill", pct, motion.Calm.TrafficMoveMin)
			fill := min(max(shown, 1), 100)
			if shown <= 0 {
				fill = 0
			}
			ui.Box(c.Key("f")).Height(4).WidthPercent(float32(fill)).Background(col).
				Transition(ui.ElementTransition{Duration: motion.ms("barGrow"), Ease: ease(), Width: true, Colors: true})
			if proj >= 90 && proj > pct {
				seg := float32(min(proj, 100) - min(pct, 100))
				ui.Box(c.Key("p")).Height(4).WidthPercent(seg).Draw(func(p *ui.Painter, r ui.Rect) {
					p.Fill(r, tk.Warn.Alpha(0.18), 0)
					for x := r.X; x < r.X+r.W; x += 3 {
						p.Line(x, r.Y+r.H, x+3, r.Y, 1, tk.Warn.Alpha(0.75))
					}
				})
			}
		})
		ui.Textf(c, "%.0f%%", pct).FontSize(11.5).FontFeatures("tnum").TextColor(map[bool]ui.Color{true: tk.Warn, false: tk.Muted}[warn])
	})
}

// dueLine is the card footer's expiry: a warning pill within a week for servers that do not renew
// themselves, a quiet "11/15 到期" otherwise.
func (a *App) dueLine(c *ui.Context, tk *Tokens, id string) {
	r, ok := a.billByID[id]
	if !ok || r.Due.IsZero() {
		return
	}
	soon := r.DaysLeft <= 7 && !r.Auto
	switch {
	case soon:
		text := fmt.Sprintf(tr("%d 天后到期"), r.DaysLeft)
		switch {
		case r.DaysLeft < 0:
			text = fmt.Sprintf(tr("已过期 %d 天"), -r.DaysLeft)
		case r.DaysLeft == 0:
			text = tr("今天到期")
		}
		b := ui.ButtonBase(c.Key("due-"+id)).Padding(1, 8).Radius(999).Background(tk.WarnWeak).Cursor(ui.CursorPointer).Shrink(0).
			Tooltip(tr("点击去续费")).Label(text)
		b.Children(func() { ui.Text(c, text).FontSize(11).FontWeight(600).TextColor(tk.Warn) })
		if b.Clicked() {
			a.renew(id, r.RenewURL)
		}
	default:
		ui.Text(c.Key("due-"+id), dueText(r)).FontSize(11.5).TextColor(tk.Faint).SingleLine().Shrink(0).Tooltip(dueTip(r))
	}
}

// dueText is the quiet footer line of a card: the days left and the price, "剩 336 天 · $102 / 年". A host past its
// due date says how long ago, a one-off purchase has no cycle.
func dueText(r billRow) string {
	var s string
	if r.DaysLeft < 0 {
		s = fmt.Sprintf(tr("已过期 %d 天"), -r.DaysLeft)
	} else {
		s = fmt.Sprintf(tr("剩 %d 天"), r.DaysLeft)
	}
	if r.Price <= 0 {
		return s
	}
	p := price(r.Currency, r.Price)
	if r.CycleMonths > 0 {
		p += " / " + cycleLabel(r.CycleMonths)
	}
	return s + " · " + p
}

// dueTip is the due date, and whether the host renews itself.
func dueTip(r billRow) string {
	s := r.Due.Format("2006/01/02") + tr(" 到期")
	if r.Auto {
		s += tr(" · 自动续费")
	}
	return s
}

// ---- detail ----

// The units of the calibration field: MB, GB (the one it starts on) and TB, in the order of the picker.
const calUnitGB = 1

var calUnits = [...]int64{mbyte, gbyte, tbyte}

// calState is the calibration input of the detail traffic card.
type calState struct {
	id     string
	text   string // what is typed in the field
	shown  string // the text val was last read from
	val    float64
	unit   int // 0 MB, 1 GB, 2 TB
	err    string
	opened bool
}

// trafficCard is the detail sheet's 本月流量: usage, projection, reset day, data source and calibration.
func (a *App) trafficCard(c *ui.Context, tk *Tokens, id string) {
	ti, ok := a.trafficCache[id]
	if !ok || a.svc.traffic == nil {
		return
	}
	section(c, tk, tr("本月流量"), func() {
		ui.Column(c.Key("tcard")).Gap(8).Padding(12).Radius(10).Border(1, tk.Line).Children(func() {
			// One line: the figure on the left, the source on the right in a few words (the tooltip has the rest).
			ui.Row(c).Gap(8).AlignItems(ui.End).Children(func() {
				ui.RichText(c,
					ui.Span{Text: traffic.FormatBytes(ti.Used), Size: 20, Weight: 650, Color: tk.Fg},
					ui.Span{Text: map[bool]string{true: " / " + traffic.FormatBytes(ti.Quota), false: ""}[ti.Quota > 0], Size: 13, Color: tk.Faint},
				).FontFeatures("tnum").SingleLine().Grow(1).MinWidth(0)
				ui.Text(c, sourceLabel(ti)).FontSize(11).TextColor(tk.Faint).SingleLine().Shrink(0).Tooltip(sourceTip(ti))
			})
			if ti.Quota > 0 {
				pct, proj := ti.pct(), ti.projPct()
				col := tk.Accent
				if pct >= thresholds.TrafficWarn {
					col = tk.Warn
				}
				bar := ui.Row(c.Key("tbar")).FillWidth().Height(8).Radius(4).Background(tk.Sunken).Clip()
				bar.Children(func() {
					ui.Box(c.Key("f")).Height(8).WidthPercent(float32(min(max(held(bar, "fill", pct, motion.Calm.TrafficMoveMin), 0.5), 100))).Background(col).
						Transition(ui.ElementTransition{Duration: motion.ms("barGrow"), Ease: ease(), Width: true, Colors: true})
					if proj > pct {
						ui.Box(c.Key("p")).Height(8).WidthPercent(float32(min(proj, 100) - min(pct, 100))).Draw(func(p *ui.Painter, r ui.Rect) {
							p.Fill(r, tk.Warn.Alpha(0.16), 0)
							for x := r.X; x < r.X+r.W; x += 4 {
								p.Line(x, r.Y+r.H, x+4, r.Y, 1.2, tk.Warn.Alpha(0.7))
							}
						})
					}
				})
				ui.Row(c).Gap(8).Children(func() {
					ui.Textf(c, tr("已用 %.0f%%"), pct).FontSize(11.5).TextColor(tk.Muted)
					ui.Spacer(c)
					if ti.Projected > 0 {
						msg := fmt.Sprintf(tr("月底预计 %s（%.0f%%）"), traffic.FormatBytes(ti.Projected), proj)
						col := tk.Muted
						if proj >= 100 {
							msg, col = fmt.Sprintf(tr("按当前速度月底会超出额度（预计 %s）"), traffic.FormatBytes(ti.Projected)), tk.Warn
						}
						ui.Text(c, msg).FontSize(11.5).TextColor(col)
					} else {
						ui.Text(c, tr("离周期结束不足 1 小时或还没有用量，不做预测")).FontSize(11.5).TextColor(tk.Faint)
					}
				})
			} else {
				ui.Text(c, tr("还没有设置每月额度。在编辑页的「费用」里填写后，这里会显示百分比和月底预测。")).FontSize(11.5).TextColor(tk.Muted)
			}
			ui.Row(c).Gap(8).Children(func() {
				if !ti.Start.IsZero() {
					ui.Textf(c, tr("每月 %d 日重置 · %s 起"), ti.Start.Day(), ti.Start.Format("01/02")).FontSize(11.5).TextColor(tk.Faint)
				}
				ui.Spacer(c)
				ui.Text(c, modeText(ti.Mode)).FontSize(11.5).TextColor(tk.Faint)
			})
			a.agentHint(c, tk, id, ti)
			a.calibrateRow(c, tk, id)
		})
	})
}

func modeText(m string) string {
	switch m {
	case "out":
		return tr("只算出站")
	case "max":
		return tr("取进出较大者")
	}
	return tr("进出合计")
}

// sourceLabel is the few words that say where the usage comes from; sourceTip says it in full.
func sourceLabel(ti trafficInfo) string {
	switch ti.Source {
	case "agent":
		return tr("监控服务")
	case "vnstat":
		return "vnstat"
	case "manual":
		return tr("手动校准")
	}
	return tr("网卡计数")
}

// sourceTip is the tooltip of the source: what it is and, for the counters, what they miss.
func sourceTip(ti trafficInfo) string {
	switch ti.Source {
	case "agent":
		return tr("数据来自主机监控服务")
	case "vnstat":
		return tr("数据来自主机上的 vnstat")
	case "manual":
		if !ti.CalibratedAt.IsZero() {
			return tr("手动校准于 ") + ti.CalibratedAt.Format("01/02 15:04")
		}
		return tr("手动校准")
	}
	return tr("数据来自网卡计数器；软件没运行的时间可能漏计，装上主机监控服务就不会")
}

// parseAmount reads the number typed into the calibration field (a comma may stand for the decimal point); anything
// else, and anything not above zero, is 0.
func parseAmount(s string) float64 {
	v, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(s), ",", "."), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 1e7 {
		return 0
	}
	return v
}

// calibrateRow lets the user type what the provider's panel shows; later traffic adds onto it.
func (a *App) calibrateRow(c *ui.Context, tk *Tokens, id string) {
	cs := a.cal
	if cs == nil || cs.id != id {
		cs = &calState{id: id, unit: calUnitGB}
		a.cal = cs
	}
	ui.Column(c.Key("cal")).Gap(6).Padding(8, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		ui.Text(c, tr("校准：填入服务商面板显示的本月已用量")).FontSize(11.5).TextColor(tk.Muted)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c.Key("cal-val"), &cs.text).Placeholder("0").Grow(1).Basis(0).MinWidth(0)
			if cs.text != cs.shown { // typed: what it says is the value (a value set by the app itself is left alone)
				cs.shown, cs.val = cs.text, parseAmount(cs.text)
			}
			ui.Segmented(c, &cs.unit, "MB", "GB", "TB").Width(138).Shrink(0)
			if a.ops(ui.Button(c, tr("校准")).Disabled(cs.val <= 0).Shrink(0)).Clicked() && !a.viewOnly() {
				if err := a.svc.traffic.Calibrate(id, int64(cs.val*float64(calUnits[cs.unit]))); err != nil {
					cs.err = shortErr(err.Error())
					return
				}
				cs.err, cs.val, cs.text, cs.shown = "", 0, "", ""
				a.refreshTraffic(id)
				a.toastMsg = tr("已按面板读数校准，之后的流量继续累加")
			}
		})
		errorBox(c, tk, cs.err)
	})
}
