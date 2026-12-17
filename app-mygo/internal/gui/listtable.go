package gui

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

// The list view: one table per group. After the name come the columns below, as many as the width allows (the last
// ones go first); a click on a column title sorts the group by it (again: the other way, once more: back to the
// saved order). Each row ends with the buttons that ask the assistant, open the terminal and open the host menu.

type listSort struct {
	col  string
	desc bool
}

type listColumn struct {
	key   string
	label string
	w     float32
}

func listColumns() []listColumn {
	return []listColumn{
		{"cpu", "CPU", 84}, {"mem", tr("内存"), 64}, {"disk", tr("磁盘"), 64}, {"net", tr("网络 Mbps"), 78},
		{"traffic", tr("流量"), 100}, {"due", tr("到期"), 92},
	}
}

const (
	listGap     = 8
	listNameMin = 90
	listButtons = 90 // 3 icon buttons
)

// shownColumns are the columns that fit in a table of the given width.
func shownColumns(w, extra float32) []listColumn {
	rem := w - 28 - 24 - 18 - listButtons - extra - 2*listGap
	var out []listColumn
	for i, col := range listColumns() {
		keep := float32(listNameMin) // CPU stays down to the narrowest window; the rest only while the name keeps room
		if i > 0 {
			keep = 160
		}
		if rem-(col.w+listGap) < keep {
			break
		}
		rem -= col.w + listGap
		out = append(out, col)
	}
	return out
}

// sortRows returns rows in the order of the group's sort (the saved order when none).
func (a *App) sortRows(g string, rows []store.Server) []store.Server {
	ls, ok := a.listSort[g]
	if !ok || ls.col == "" {
		return rows
	}
	val := func(s store.Server) float64 {
		sn := a.snap(s.ID)
		off := sn.Status == monitor.Offline || sn.Status == monitor.NoCred || !sn.HasRates
		switch ls.col {
		case "cpu":
			return sn.CPU
		case "mem":
			return pct(sn.MemUsed, sn.MemTotal)
		case "disk":
			return pct(sn.DiskUsed, sn.DiskTotal)
		case "net":
			if off {
				return 0
			}
			return sn.RXBps + sn.TXBps
		case "traffic":
			if ti, ok := a.trafficCache[s.ID]; ok {
				if ti.Quota > 0 {
					return ti.pct()
				}
				return float64(ti.Used) / 1e15
			}
		case "due":
			if r, ok := a.billByID[s.ID]; ok && !r.Due.IsZero() {
				return float64(r.Due.Unix())
			}
			return 1e18 // no date: last when ascending
		}
		return 0
	}
	out := slices.Clone(rows)
	slices.SortStableFunc(out, func(x, y store.Server) int {
		var r int
		if ls.col == "name" {
			r = cmp.Compare(x.Alias, y.Alias)
		} else {
			r = cmp.Compare(val(x), val(y))
		}
		if ls.desc {
			r = -r
		}
		return r
	})
	return out
}

// clickSort is a click on a column title: first sort (name up, numbers high first), then reversed, then off.
func (a *App) clickSort(g, col string) {
	if a.listSort == nil {
		a.listSort = map[string]listSort{}
	}
	cur, ok := a.listSort[g]
	switch {
	case !ok || cur.col != col:
		a.listSort[g] = listSort{col: col, desc: col != "name" && col != "due"}
	case cur.desc == (col != "name" && col != "due"):
		a.listSort[g] = listSort{col: col, desc: !cur.desc}
	default:
		delete(a.listSort, g)
	}
}

func (a *App) listTitle(c *ui.Context, tk *Tokens, g, key, label string, w float32) {
	if w <= 0 && a.sectioned() {
		// The growing first column: its name alone is the sort button, the room after it belongs to the row, which
		// is the section's drag handle (grab cursor).
		ui.Row(c.Key("thw-" + key)).Grow(1).Basis(0).MinWidth(0).Children(func() { a.listTitleButton(c, tk, g, key, label, -1) })
		return
	}
	a.listTitleButton(c, tk, g, key, label, w)
}

// listTitleButton is a column name that sorts on a click: w wide, growing (w = 0), or as wide as its text (w < 0).
func (a *App) listTitleButton(c *ui.Context, tk *Tokens, g, key, label string, w float32) {
	ls := a.listSort[g]
	b := ui.ButtonBase(c.Key("th-" + key)).Row().AlignItems(ui.Center).Justify(ui.Start).Gap(3).Cursor(ui.CursorPointer).Label(label).MinWidth(0)
	if a.sectioned() {
		// pressed and moved past the drag threshold, a title moves the whole section; a click still sorts
		a.headDragStep(c, b, g, "th-"+key)
	}
	switch {
	case w > 0:
		b.Width(w).Shrink(0)
	case w == 0:
		b.Grow(1).Basis(0)
	default:
		b.Shrink(1)
	}
	b.Children(func() {
		col := tk.Faint
		if ls.col == key {
			col = tk.Fg
		} else if b.Hovered() {
			col = tk.Muted
		}
		ui.Text(c, label).FontSize(11).TextColor(col).SingleLine().Shrink(1).MinWidth(0)
		if ls.col == key {
			ic := iDown
			if !ls.desc {
				ic = iUp
			}
			ui.Icon(c, ic).FontSize(10).TextColor(tk.Accent).Shrink(0)
		}
	})
	if b.Clicked() && a.clickOK() { // not the release of a drag
		a.clickSort(g, key)
	}
}

func (a *App) table(c *ui.Context, tk *Tokens, g string, rows []store.Server, w float32) {
	extra := float32(0)           // a Windows host has one more button: the remote desktop client
	for _, s := range a.servers { // for every table alike, so the columns of all groups line up
		if s.OSFamily == "windows" {
			extra = 30
		}
	}
	// the file-window button only where the list has room for it; a narrow list keeps it in the "…" menu
	files := a.mainWidth(w) >= 560
	if files {
		extra += 30
	}
	cols := shownColumns(a.mainWidth(w), extra)
	rows = a.sortRows(g, rows)
	body := a.surface(ui.Column(c).Radius(11), tk).Border(1, tk.Line).Clip()
	if a.bodies != nil {
		a.bodies[g] = body.Bounds() // a lifted section is dropped anywhere on it
	}
	body.Children(func() {
		titles := ui.Row(c.Key("titles")).Padding(6, 12).Gap(listGap).Background(tk.Sunken.Alpha(0.5))
		if a.sectioned() { // the row is a handle of the section too (the column names sort on a click)
			titles.Cursor(ui.CursorGrab)
			a.headDragStep(c, titles, g, "titles")
			a.tipBelow(c, tk, titles, tr("拖动可调整顺序，点列名排序"))
		}
		titles.Children(func() {
			ui.Box(c).Width(18).Shrink(0)
			a.listTitle(c, tk, g, "name", tr("服务器"), 0)
			for _, col := range cols {
				a.listTitle(c, tk, g, col.key, col.label, col.w)
			}
			ui.Box(c).Width(listButtons + extra).Shrink(0)
		})
		for i, s := range rows {
			a.listRow(c.Key(s.ID), tk, s, i, cols, extra, files)
		}
	})
}

func (a *App) listRow(c *ui.Context, tk *Tokens, s store.Server, i int, cols []listColumn, extra float32, files bool) {
	sn := a.snap(s.ID)
	sel := a.sel[s.ID]
	marked := a.picked == s.ID && !a.hostOpen(s.ID) // a host shown at the side is tinted and ringed already
	off := sn.Status == monitor.Offline || sn.Status == monitor.NoCred
	r := ui.Row(c).Padding(9, 12).Gap(listGap).AlignItems(ui.Center)
	if a.hostPicking() {
		r.Cursor(ui.CursorPointer)
	}
	if i > 0 {
		r.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
	}
	if sel {
		r.Background(tk.AccentWeak)
	} else if r.Hovered() {
		r.Background(tk.Sunken.Alpha(0.6))
	}
	lifted := a.dragStep(c, r, s)
	a.keepCentered(r, s.ID)
	th, _, after := a.dropTarget()
	if lifted {
		r.Opacity(0)
	} else if th == s.ID && !a.dnd.whole {
		r.Background(tk.AccentWeak)
		if after {
			r.BorderWidth(0, 0, 2, 0).BorderColor(tk.Accent)
		} else {
			r.BorderWidth(2, 0, 0, 0).BorderColor(tk.Accent)
		}
	}
	if a.landed[s.ID] {
		delete(a.landed, s.ID)
		c.Invalidate()
	}
	open := a.hostOpen(s.ID) // its detail or its log is showing at the side
	if open && !sel && !lifted {
		r.Background(tk.AccentWeak)
	}
	a.scrollToHost(r, s.ID)
	if fs := r.DroppedFiles(); fs != nil { // files dropped on the row: ask which folder of this host they go to
		a.fmDropped(s.ID, fs)
	}
	dropOver := r.FileDragOver()
	if dropOver {
		r.Background(tk.AccentWeak).Shadow(0, 0, 0, 2, tk.Accent.Alpha(0.45))
	}
	r.Children(func() {
		if marked {
			markBar(c, tk)
		}
		if open { // a ring of the same width on all four sides, drawn over the row
			ui.Box(c.Key("cur")).Absolute().Top(0).Bottom(0).Left(0).Right(0).PassThrough().Draw(func(p *ui.Painter, rc ui.Rect) {
				p.Stroke(ui.Rect{X: rc.X + 0.75, Y: rc.Y + 0.75, W: rc.W - 1.5, H: rc.H - 1.5}, tk.Accent, 0, 1.5)
			})
		}
		if dropOver {
			a.fmDropHint(c, tk, s.ID)
		}
		a.lead(c, tk, s.ID, sn, sel, r.Hovered() || len(a.sel) > 0)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Clip().Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Clip().Children(func() {
				ui.Text(c, s.Alias).FontWeight(600).SingleLine().Shrink(1).MinWidth(0).Tooltip(s.Alias)
				ui.Text(c, hostPort(s)).Font(fontMono).FontSize(11.5).TextColor(tk.Muted).SingleLine().MinWidth(0)
				if sn.Status == monitor.NoCred && !slices.ContainsFunc(cols, func(l listColumn) bool { return l.key == "cpu" }) {
					a.credPill(c, tk, s, sn) // a narrow list has no status column: the badge goes beside the name
				} else if off && sn.Status != monitor.NoCred && a.reconnecting(s.ID) && !slices.ContainsFunc(cols, func(l listColumn) bool { return l.key == "cpu" }) {
					a.reconnectPill(c, tk)
				}
			})
			sub := osLabel(sn, s)
			if s.City != "" {
				sub = s.City + " · " + sub
			}
			ui.Text(c, sub).FontSize(11.5).TextColor(tk.Muted).SingleLine().MinWidth(0)
		})
		dash := func(key string, w float32) {
			ui.Text(c.Key(key), "—").Width(w).Shrink(0).TextColor(tk.Faint).FontSize(12)
		}
		for _, col := range cols {
			switch col.key {
			case "cpu":
				switch {
				case off:
					ui.Row(c.Key("cpu")).Width(col.w).Shrink(0).Children(func() {
						switch {
						case sn.Status == monitor.NoCred:
							a.credPill(c, tk, s, sn)
						case a.reconnecting(s.ID):
							a.reconnectPill(c, tk)
						case sn.AuthFail:
							ui.Text(c, tr("认证失败")).FontSize(11).FontWeight(600).Padding(1, 7).Radius(999).Background(tk.BadWeak).TextColor(tk.Bad).SingleLine()
						default:
							ui.Text(c, tr("离线")).FontSize(11).FontWeight(600).Padding(1, 7).Radius(999).Background(tk.BadWeak).TextColor(tk.Bad)
						}
					})
				default:
					ui.Row(c.Key("cpu")).Width(col.w).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
						v := "—"
						if sn.HasRates {
							v = fmt.Sprintf("%.0f%%", sn.CPU)
						}
						ui.Text(c, v).Width(34).FontFeatures("tnum").Font(fontMono).FontSize(12)
						ui.Box(c).Grow(1).MinWidth(0).Children(func() { sparkline(c, tk, sn.CPUHist, tk.Accent) })
					})
				}
			case "mem", "disk":
				p, have := pct(sn.MemUsed, sn.MemTotal), sn.MemTotal > 0
				warn := p >= a.th.Mem
				if col.key == "disk" {
					p, have = pct(sn.DiskUsed, sn.DiskTotal), sn.DiskTotal > 0
					warn = p >= a.th.Disk
				}
				if off || !have {
					dash(col.key, col.w)
					break
				}
				ui.Column(c.Key(col.key)).Width(col.w).Shrink(0).Gap(4).Children(func() {
					ui.Textf(c, "%.0f%%", p).FontSize(12).FontFeatures("tnum").Font(fontMono)
					bar(c, r, col.key, tk, p, warn).Margin(0)
				})
			case "net":
				if off || !sn.HasRates {
					dash("net", col.w)
					break
				}
				ui.Column(c.Key("net")).Width(col.w).Shrink(0).Children(func() {
					ui.Textf(c, "↓ %s", mbps(sn.RXBps)).FontSize(11.5).Font(fontMono)
					ui.Textf(c, "↑ %s", mbps(sn.TXBps)).FontSize(11.5).Font(fontMono)
				})
			case "traffic":
				ti, ok := a.trafficCache[s.ID]
				switch {
				case ok && ti.Quota > 0:
					ui.Row(c.Key("traffic")).Width(col.w).Shrink(0).Children(func() { a.trafficBar(c, tk, s.ID, ti) })
				case ok && ti.Used > 0:
					ui.Text(c.Key("traffic"), traffic.FormatBytes(ti.Used)).Width(col.w).Shrink(0).FontSize(11.5).TextColor(tk.Muted).Font(fontMono).SingleLine().
						Tooltip(tr("本月流量（未设额度）") + a.agentTipSuffix(s.ID, ti))
				default:
					dash("traffic", col.w)
				}
			case "due":
				ui.Row(c.Key("due")).Width(col.w).Shrink(0).Children(func() {
					if rb, ok := a.billByID[s.ID]; ok && !rb.Due.IsZero() {
						a.dueCell(c, tk, s.ID, rb)
					} else {
						ui.Text(c, "—").TextColor(tk.Faint).FontSize(12)
					}
				})
			}
		}
		ui.Row(c).Width(listButtons + extra).Shrink(0).Justify(ui.End).Children(func() {
			if a.iconButton(c, tk, iChat, "", tr("问助手（只操作这台）"), false, 0).Clicked() {
				a.askServer(s.ID)
			}
			if a.iconButton(c, tk, iTerm, "", tr("打开终端"), false, 0).Clicked() {
				a.openTerminalOn(s.ID)
			}
			if files {
				a.fmButton(c, tk, s.ID)
			}
			if s.OSFamily == "windows" && a.iconButton(c, tk, iRdp, "", tr("用远程桌面客户端打开"), false, 0).Clicked() {
				a.openRDP(s)
			}
			a.moreMenu(c, tk, s)
		})
	})
	if r.Clicked() && a.clickOK() { // a click on the row selects nothing and opens nothing
		a.clickHost(s.ID)
	}
}

// dueCell is the expiry date of a list row: the date, in the warning color within a week for a host that does not
// renew itself (a click goes to renewing).
func (a *App) dueCell(c *ui.Context, tk *Tokens, id string, r billRow) {
	soon := r.DaysLeft <= 7 && !r.Auto
	tip := fmt.Sprintf(tr("%d 天后到期"), r.DaysLeft)
	if r.DaysLeft < 0 {
		tip = fmt.Sprintf(tr("已过期 %d 天"), -r.DaysLeft)
	}
	if r.Auto {
		tip += tr(" · 自动续费")
	}
	col := tk.Muted
	if soon {
		col = tk.Warn
	}
	ui.Text(c, r.Due.Format("2006/01/02")).FontSize(11.5).TextColor(col).FontFeatures("tnum").SingleLine().Tooltip(tip)
}
