package gui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func (a *App) overview(c *ui.Context, tk *Tokens, w float32) {
	if pending := a.scrollHost; pending != "" {
		// a request made in the last frame: the cards ask for it as they are built; one that nobody took (the host is
		// not on screen) is dropped at the end of this frame
		defer func() {
			if a.scrollHost == pending {
				a.scrollHost = ""
			}
		}()
	}
	a.rectsPrev, a.rects = a.rects, map[string]ui.Rect{} // where the cards were last frame, for the drop
	a.headPrev, a.heads = a.heads, map[string]ui.Rect{}
	a.bodyPrev, a.bodies = a.bodies, map[string]ui.Rect{}
	vis := a.visible()
	groups := a.sortedGroups(vis)
	_, winH := c.Size()
	a.centerID = a.centerTarget(a.mainWidth(w), winH)
	ui.Column(c).Shrink(0).Children(func() {
		a.attentionBar(c, tk)
		a.toolRow(c, tk, a.mainWidth(w))
	})
	sc := ui.Scroll(c).Grow(1).Basis(0)
	a.ovView = sc.Bounds()          // where the list scrolls (tests check the docked host's card is in its middle)
	a.attn.listHover = sc.Hovered() // the 需要处理 banner holds back while the user points here
	sc.Children(func() {
		col := ui.Column(c).Padding(4, 14, 18, 14).Gap(8)
		col.Children(func() {
			if len(a.servers) == 0 {
				a.emptyState(c, tk)
				return
			}
			if a.listView {
				for _, g := range groups {
					if a.sectioned() {
						a.groupHeader(c.Key("gh-"+g), tk, g, vis[g])
					}
					a.table(c.Key("tbl-"+g), tk, g, vis[g], w)
				}
			} else {
				a.cardFlow(c, tk, groups, vis, w)
			}
		})
	})
	switch {
	case a.barBatch() != nil:
		a.runBar(c, tk, a.barBatch())
	case len(a.sel) > 0 && (!a.panelOpen() || a.docks(w)):
		// With a panel beside the list (detail, assistant, forms …) the list stays usable: so does its batch bar. Only a
		// panel that covers the whole window hides it.
		a.selectionBar(c, tk, a.mainWidth(w))
	}
}

func (a *App) emptyState(c *ui.Context, tk *Tokens) {
	ui.Column(c).AlignItems(ui.Center).Gap(10).Padding(80, 20).Children(func() {
		ui.Icon(c, iRdp).FontSize(40).TextColor(tk.Faint)
		ui.Text(c, tr("还没有服务器")).FontSize(17).FontWeight(600)
		ui.Text(c, tr("添加第一台服务器后，这里会显示它的状态、流量和到期时间。")).TextColor(tk.Muted)
		if ui.PrimaryButton(c, tr("添加服务器")).Clicked() {
			a.openForm("")
		}
	})
}

// groupPicker is the dropdown that chooses which group the home page shows: all, each group with its server
// count, and at the end "new group", which asks for a name.
func (a *App) groupPicker(c *ui.Context, tk *Tokens, compact bool) {
	cur := tr("全部")
	on, n := a.groupStat("", true)
	if k, ok := a.catCurrent(); ok {
		cur = a.catShort(k)
		on, n = a.groupStat(k, false)
	}
	tip := fmt.Sprintf(tr("按%s筛选"), a.curGroupBy().Label())
	// The picker gives way when the row is tight (long group names are cut short), so the buttons after it always fit.
	pad, gap := float32(10), float32(6)
	if compact { // a narrow window: the touch-sized buttons beside the picker leave it so little room that two characters were cut to "…"
		pad, gap = 7, 3
	}
	b := ui.ButtonBase(c.Key("group-pick")).Height(30).Padding(0, pad-2, 0, pad).Radius(8).Row().AlignItems(ui.Center).Gap(gap).
		Background(tk.Panel).Border(1, tk.Line).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0).MaxWidth(240).
		Tooltip(tip).Label(tr("按分组筛选"))
	if b.Hovered() {
		b.Background(tk.Sunken)
	}
	b.Children(func() {
		if !compact { // in a narrow window the name gets the room
			ui.Icon(c, iFolder).FontSize(14).TextColor(tk.Muted).Shrink(0)
		}
		ui.Text(c, cur).FontWeight(600).SingleLine().Shrink(1).MinWidth(0)
		ui.Textf(c, "%d/%d", on, n).FontSize(11.5).TextColor(tk.Muted).FontFeatures("tnum").Shrink(0).SingleLine()
		ui.Icon(c, iDown).FontSize(13).TextColor(tk.Faint).Shrink(0)
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		k, picked := a.catCurrent()
		on, n := a.groupStat("", true)
		if m.Item(fmt.Sprintf("%s  %d/%d", tr("全部"), on, n)).Checked(!picked).Chosen() {
			a.pickCat("", false)
		}
		for _, g := range a.catList() {
			if !a.sectioned() { // 不分组: there is only 全部
				break
			}
			on, n := a.groupStat(g, false)
			if m.Item(fmt.Sprintf("%s  %d/%d", a.catLabel(g), on, n)).Checked(picked && k == g).Chosen() {
				a.pickCat(g, true)
			}
		}
		if a.byGroup() { // countries and providers come from the hosts: there is nothing to create
			m.Separator()
			if m.Item(tr("新建分组")).Icon(menuIcon(iPlus)).Disabled(a.viewOnly()).Chosen() {
				a.newGrp = &newGroupDialog{}
			}
		}
	}, a.menuLook(tk))
}

// groupStat is how many hosts of a section (or of all, when all) are online, and how many there are.
func (a *App) groupStat(g string, all bool) (online, total int) {
	for _, s := range a.servers {
		if !all && a.catOf(s) != g {
			continue
		}
		total++
		if st := a.snap(s.ID).Status; st == monitor.OK || st == monitor.Warn {
			online++
		}
	}
	return
}

// mainWidth is the width the overview itself gets: the window less the docked panel and the docked terminals.
func (a *App) mainWidth(w float32) float32 {
	out := w
	if a.panelOpen() && a.docks(w) {
		out -= a.sheetWidth()
	}
	if t := a.terms; a.termsBeside() {
		out -= t.dockWidth(w) + 7
	}
	if a.fmBeside() {
		out -= a.fmDockWidth(w)
	}
	return out
}

func (a *App) toolRow(c *ui.Context, tk *Tokens, mw float32) {
	// One line at any width: the group picker (with the online count of each group) shrinks, the buttons do not.
	compact := mw < groupByCompactWidth
	gap := float32(10)
	if compact { // a narrow window: the picker keeps its name in full down to the minimum width
		gap = 6
	}
	// The buttons at the right sit on the title bar's grid (its right margin, its button size and gaps, its divider), so
	// each column of icons stands under the one above it: the window controls over 添加, the theme and settings buttons
	// over the view switch and the mode button.
	ui.Row(c).Padding(10, 8, 6, 14).Gap(gap).AlignItems(ui.Center).Children(func() {
		a.groupByPicker(c, tk, compact)
		a.groupPicker(c, tk, compact)
		ui.Spacer(c)
		ui.Row(c).Gap(titleBarGap).Shrink(0).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(titleBarGap).Shrink(0).AlignItems(ui.Center).Children(func() {
				// the tips of this row show below the buttons: above, they covered the window buttons of the title bar
				a.modeButton(c, tk) // before the view switch
				// One button for both views: its picture is the view showing now, a click shows the other.
				viewIcon, viewTip := iCards, tr("卡片视图，点击切换到列表视图")
				if a.listView {
					viewIcon, viewTip = iList, tr("列表视图，点击切换到卡片视图")
				}
				if a.iconButtonCore(c, tk, viewIcon, "", viewTip, false, 0, false, true).Clicked() {
					a.listView = !a.listView
				}
			})
			ui.Box(c).Size(1, 16).Shrink(0).Background(tk.Line).Margin(0, 4) // the title bar's divider, again
			// 添加 is as wide as the three window controls above it (minimize, maximize, close); in a narrow window, where
			// the group picker needs the room, it is a square with the plus alone
			addW := float32(3*titleBtnSize + 2*titleBarGap)
			if compact {
				addW = titleBtnSize
			}
			add := ui.ButtonBase(c).Size(addW, titleBtnSize).Radius(7).Row().AlignItems(ui.Center).Justify(ui.Center).Gap(5).
				Background(tk.Accent).TextColor(tk.AccentFg).Cursor(ui.CursorPointer).Shrink(0).Label(tr("添加"))
			add.Children(func() {
				ui.Icon(c, iPlus).FontSize(14)
				if !compact {
					ui.Text(c, tr("添加")).FontWeight(600).SingleLine()
				}
			})
			a.tipBelow(c, tk, add, tr("添加服务器 (Ctrl N)"))
			if a.viewOnly() {
				add.Disabled(true).Opacity(0.4)
			}
			if add.Clicked() {
				a.openForm("")
			}
		})
	})
}

func (a *App) groupHeader(c *ui.Context, tk *Tokens, g string, rows []store.Server) {
	all := true
	for _, s := range rows {
		if !a.sel[s.ID] {
			all = false
		}
	}
	head := ui.Row(c).Padding(10, 2, 2, 2).Gap(8)
	a.heads[g] = head.Bounds()
	if _, tg, _ := a.dropTarget(); tg == g && a.dnd != nil && a.dnd.whole {
		head.BorderWidth(0, 0, 2, 0).BorderColor(tk.Accent)
	}
	head.Children(func() {
		// The name is the handle that moves the whole section among the others (grip, grab cursor).
		grip := ui.ButtonBase(c.Key("grip")).Row().Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Cursor(ui.CursorGrab).
			Label(fmt.Sprintf(tr("拖动调整「%s」的位置"), a.catLabel(g)))
		if d := a.dnd; d != nil && d.started && d.head == g {
			grip.Cursor(ui.CursorGrabbing)
		}
		a.tipBelow(c, tk, grip, tr("拖动可调整顺序"))
		a.headDragStep(c, grip, g, "grip")
		grip.Children(func() {
			col := tk.Faint
			if grip.Hovered() {
				col = tk.Muted
			}
			ui.Icon(c, iGrip).FontSize(12).TextColor(col).Shrink(0)
			ui.Text(c, a.catLabel(g)).FontWeight(650).FontSize(12.5).SingleLine().Shrink(1).MinWidth(0)
			ui.Textf(c, tr("%d 台"), len(rows)).FontSize(11.5).TextColor(tk.Faint).Shrink(0)
		})
		ui.Box(c).Grow(1).Height(1).Background(tk.Line)
		label := tr("选择本组")
		if all {
			label = tr("取消选择")
		}
		l := ui.ButtonBase(c).Padding(2, 4).Cursor(ui.CursorPointer)
		l.Children(func() {
			col := tk.Faint
			if l.Hovered() {
				col = tk.Accent
			}
			ui.Text(c, label).FontSize(11.5).TextColor(col)
		})
		a.ops(l)
		if l.Clicked() && !a.viewOnly() {
			for _, s := range rows {
				if all {
					delete(a.sel, s.ID)
				} else {
					a.sel[s.ID] = true
				}
			}
		}
	})
}

// cardColumns is how many cards go in a row of the given width: as many as fit at their minimum width, but at
// most layout.CardMaxColumns (4). The grid then shares the whole width between them, so 3, 2 or 1 cards grow to
// fill the row.
func cardColumns(inner float32) int {
	cols := max(1, int((inner+layout.CardGap)/(layout.CardMinWidth+layout.CardGap)))
	if m := int(layout.CardMaxColumns); m > 0 {
		cols = min(cols, m)
	}
	return cols
}

// osLabel is the short OS name shown under the alias.
func osLabel(sn monitor.Snapshot, s store.Server) string {
	if sn.Sysinfo != nil {
		n := sn.Sysinfo.OS.Name
		if n == "" {
			n = sn.Sysinfo.OS.ID + " " + sn.Sysinfo.OS.Version
		}
		n = strings.TrimSuffix(n, " (Blue Onyx)")
		return n
	}
	if s.OSFamily == "windows" {
		return "Windows"
	}
	return "Linux"
}

func pct(a, b int64) float64 {
	if b <= 0 {
		return 0
	}
	return float64(a) / float64(b) * 100
}

func mbps(bps float64) string {
	v := bps * 8 / 1e6
	switch {
	case v >= 100:
		return fmt.Sprintf("%.0f", v)
	case v >= 10:
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

func (a *App) card(c *ui.Context, tk *Tokens, s store.Server, i int) {
	sn := a.snap(s.ID)
	sel := a.sel[s.ID]
	marked := a.picked == s.ID && !a.hostOpen(s.ID) // a host shown at the side is tinted and ringed already
	nocred := sn.Status == monitor.NoCred
	off := sn.Status == monitor.Offline || nocred
	stFg, stWeak := tk.status(string(sn.Status))

	card := a.surface(ui.Column(c).Padding(12, 14, 10, 14).Gap(9).Radius(11).Grow(1), tk).Border(1, tk.Line).
		Clip()
	if a.hostPicking() {
		card.Cursor(ui.CursorPointer)
	}
	switch {
	case sel:
		card.BorderColor(tk.Accent).Shadow(0, 0, 0, 1, tk.Accent)
	case marked:
		card.BorderColor(tk.Accent.Alpha(0.45)).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.04))
	case sn.Status == monitor.Warn || off:
		card.BorderColor(stFg.Alpha(0.45)).Shadow(0, 0, 18, -4, stFg.Alpha(0.35))
	default:
		card.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.04))
	}

	// Staggered entry on first show.
	entered := ui.Local(card, "entered", func() bool { return false })
	pose := ui.Pose{}
	if !*entered {
		ci := motion.from("cardIn")
		pose, *entered = ui.Pose{Y: ci.Y, Scale: ci.Scale, Fade: 1}, true
		c.Invalidate()
	}
	if a.landed[s.ID] { // just dropped: it settles in
		delete(a.landed, s.ID)
		c.Invalidate()
		pose = ui.Pose{Scale: 1.05, Fade: 0.55}
	}
	an := ui.Animation{Duration: motion.ms("cardIn"), Ease: ease(), Delay: time.Duration(min(i, 12)) * motion.ms("cardStagger")}
	card.AnimatePose(pose, an)

	// Hover spotlight follows the pointer; repaint only, no rebuild. Not on a phone: reading the pointer makes the card
	// claim a finger that moves over it, and the list could not be scrolled from there (reorder.go touchHold).
	if !a.isPhone() {
		card.Draw(func(p *ui.Painter, r ui.Rect) {
			if x, y, ok := card.PointerPosition(); ok {
				p.FillRadialGradient(r, ui.RadialGradient{Center: ui.Point{X: max(x/r.W, 0.001), Y: max(y/r.H, 0.001)}, Radius: 180,
					Stops: []ui.GradientStop{{Color: tk.Spot, At: 0}, {Color: ui.Transparent, At: 1}}}, 11)
				p.Stroke(r, tk.Line2, 11, 1)
			}
		})
	}

	lifted := a.dragStep(c, card, s)
	a.keepCentered(card, s.ID)
	th, tg, after := a.dropTarget()
	mark := th == s.ID && !a.dnd.whole // a host is dropped here
	if lifted {
		card.Opacity(0) // picked up: gone from where it was (it keeps its room, and the pointer)
	} else if mark {
		card.BorderColor(tk.Accent).Shadow(0, 0, 0, 2, tk.Accent.Alpha(0.45))
		bar := ui.Box(c.Key("ins")).Absolute().Top(10).Bottom(10).Width(4).Radius(2).Background(tk.Accent).PassThrough()
		if after {
			bar.Right(0)
		} else {
			bar.Left(0)
		}
	} else if a.dnd != nil && a.dnd.whole && tg == a.catOf(s) {
		card.BorderColor(tk.Accent.Alpha(0.6))
	}

	open := a.hostOpen(s.ID) // its detail or its log is showing at the side: tinted, and ringed like a selected card
	if open && !lifted && !mark {
		card.Background(tk.AccentWeak)
		if !sel {
			card.BorderColor(tk.Accent).Shadow(0, 0, 0, 1, tk.Accent) // the same width on all four sides
		}
	}
	a.scrollToHost(card, s.ID)
	if fs := card.DroppedFiles(); fs != nil { // files dropped on the card: ask which folder of this host they go to
		a.fmDropped(s.ID, fs)
	}
	dropOver := card.FileDragOver()
	if dropOver {
		card.BorderColor(tk.Accent).Shadow(0, 0, 0, 2, tk.Accent.Alpha(0.45))
	}
	card.Children(func() {
		if marked {
			markBar(c, tk)
		}
		if dropOver {
			a.fmDropHint(c, tk, s.ID)
		}
		// Header: the name, how long it has been up, and the OS as a picture (its full name is the tooltip).
		ui.Row(c).Gap(8).Children(func() {
			a.lead(c, tk, s.ID, sn, sel, (card.Hovered() && !a.isPhone()) || len(a.sel) > 0)
			ui.Text(c, s.Alias).FontWeight(650).FontSize(14).SingleLine().Grow(1).Shrink(1).MinWidth(0).Tooltip(s.Alias) // the whole name when it is cut
			// The warning (or the reason it is down) takes the place of the uptime: with both the host's name would be cut.
			if sn.Status == monitor.Warn || off {
				why := strings.Join(sn.Reasons, " · ")
				pill := ui.Text(c, why).FontSize(11).FontWeight(600).Padding(1, 7).Radius(999).Background(stWeak).TextColor(stFg).Shrink(0)
				if sn.Uptime > 0 && !off {
					pill.Tooltip(tr("在线 ") + uptime(sn.Uptime))
				}
			} else if sn.Uptime > 0 {
				up := tr("在线 ") + uptime(sn.Uptime)
				if a.isPhone() { // the touch-sized menu button leaves the name too little room: the days alone, the word "online" would cut the name
					up = uptime(sn.Uptime)
				}
				ui.Text(c.Key("up-"+s.ID), up).FontSize(11.5).TextColor(tk.Faint).SingleLine().Shrink(0).Label(tr("在线 ") + uptime(sn.Uptime))
			}
			name := osLabel(sn, s)
			ui.Image(c.Key("os-"+s.ID), osIcon(osOf(sn, s))).Size(18, 18).Shrink(0).Tooltip(name).Label(name)
			a.moreMenu(c, tk, s)
		})
		// Where it is: the address on the left, the country code and city on the right.
		ui.Row(c).Gap(8).Margin(-6, 0, 0, 0).Children(func() {
			ui.Text(c, hostPort(s)).Font(fontMono).FontSize(11.5).TextColor(tk.Muted).SingleLine().Shrink(1).MinWidth(0)
			if loc := cardLocation(s); loc != "" {
				ui.Text(c, loc).FontSize(11.5).TextColor(tk.Muted).SingleLine().Grow(1).Shrink(4).MinWidth(0).TextAlign(ui.End).Tooltip(loc)
			}
		})
		if nocred {
			a.credNotice(c, tk, s, sn)
		} else if off {
			busy := a.reconnecting(s.ID)
			ui.Row(c).Gap(8).Padding(10).Radius(8).Background(tk.BadWeak).Children(func() {
				if busy {
					runIndicator(c, tk)
				} else {
					ui.Icon(c, iInfo).FontSize(14).TextColor(tk.Bad)
				}
				msg := tr("无法连接")
				if !sn.LastSeen.IsZero() {
					msg = fmt.Sprintf(tr("%s无响应"), ago(time.Since(sn.LastSeen)))
				}
				if sn.AuthFail {
					msg = tr("服务器拒绝了登录")
				}
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					if busy { // the state of the click, in the place of the old verdict; the reason it went down stays below
						ui.Text(c, tr("正在重连…")).FontSize(12.5).TextColor(tk.Warn).FontWeight(600)
					} else {
						ui.Text(c, msg).FontSize(12.5).TextColor(tk.Bad).FontWeight(600)
					}
					ui.Text(c, shortErr(sn.Err)).FontSize(11).TextColor(tk.Muted).MaxLines(2)
				})
				rb := a.ops(ui.Button(c, tr("重连")).Height(26).Shrink(0))
				if busy {
					rb.Disabled(true)
				}
				if rb.Clicked() && !busy && !a.viewOnly() {
					a.reconnect(c, s.ID)
				}
			})
		} else {
			a.metrics(c, tk, card, s.ID, sn)
		}
		a.trafficLine(c, tk, s.ID, sn, off)
		if a.cardNetOn() && !nocred {
			a.netTable(c, tk, s.ID)
		}
		// Footer: the batch line while this server is part of a run.
		if a.cardRunLine(c, tk, s.ID) {
			return
		}
		ui.Row(c).Gap(2).Padding(8, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
			foot := s.Provider
			if foot == "" {
				foot = s.Host
			}
			ui.Text(c, foot).FontSize(11.5).TextColor(tk.Faint).SingleLine().Grow(1).MinWidth(0)
			a.dueLine(c, tk, s.ID)
			if a.ops(a.iconButton(c, tk, iChat, "", tr("问助手（只操作这台）"), false, 0)).Clicked() {
				a.askServer(s.ID)
			}
			if a.ops(a.iconButton(c, tk, iTerm, "", tr("打开终端"), false, 0)).Clicked() {
				a.openTerminalOn(s.ID)
			}
			a.fmButton(c, tk, s.ID)
			if s.OSFamily == "windows" && a.ops(a.iconButton(c, tk, iRdp, "", tr("用远程桌面客户端打开"), false, 0)).Clicked() {
				a.openRDP(s)
			}
		})
	})
	if card.Clicked() && a.clickOK() { // a click on the card selects nothing and opens nothing
		a.clickHost(s.ID)
	}
}

func (a *App) toggleSel(id string) {
	if a.viewOnly() { // selecting hosts is for running something on them
		return
	}
	if a.sel[id] {
		delete(a.sel, id)
	} else {
		a.sel[id] = true
	}
}

// openTerminalOn opens a terminal from one host's card or row. It does not select the host: only the box does.
func (a *App) openTerminalOn(id string) {
	a.picked = id
	a.openTerminal(id)
}

func (a *App) openDetail(id string) {
	a.picked = id
	a.stowTerminals() // docked terminals make room: the detail shows in their place, not as a third column beside them
	a.takeSlot()
	a.detail = id
	a.scrollHost = id // the list brings the host to its middle
	a.Core.Monitor.SetFocus(id)
}

func (a *App) closeDetail() {
	a.detail = ""
	a.Core.Monitor.SetFocus("")
}

// lead is the status dot that turns into a checkbox on hover or in selection mode.
func (a *App) lead(c *ui.Context, tk *Tokens, id string, sn monitor.Snapshot, sel, showChk bool) {
	fg, _ := tk.status(string(sn.Status))
	// On a phone the dot is drawn in an 18x18 box, the middle of a 36x36 button that floats (absolute) in an 18x18 slot of
	// the header row: the hit area reaches 9 beyond the dot on each side and takes no room there, so the dot lines up with
	// the text below it. On a desktop the button is the dot. (An element joins its parent when it is created, so the
	// slot, the button and the box are made one inside the other.)
	const dot, hit = 18, 2 * 18
	phone := a.isPhone()
	inner := func() {
		d := ui.Box(c).Size(8, 8).Radius(4).Background(fg)
		if sn.Status == monitor.OK {
			// Status halo: a soft static ring (a breathing loop costs a repaint per frame).
			d.Draw(func(p *ui.Painter, r ui.Rect) {
				p.FillPath((&ui.Path{}).Circle(r.X+r.W/2, r.Y+r.H/2, 7), fg.Alpha(0.16))
			})
		}
	}
	look := func(el ui.Element) {} // the checkbox look, when there is one
	if a.viewOnly() {              // nothing to select in view mode: the dot only says how the host is, so it keeps its color
		sel, showChk = false, false
	}
	if sel || showChk {
		bg, bd := tk.Panel, tk.Line2
		if sel {
			bg, bd = tk.Accent, tk.Accent
		}
		look = func(el ui.Element) { el.Background(bg).Border(1.5, bd) }
		inner = func() {
			if sel {
				ui.Icon(c, iCheck).FontSize(12).TextColor(tk.AccentFg)
			}
		}
	}
	var b ui.Element
	button := func() ui.Element {
		if phone {
			b = ui.ButtonBase(c).Absolute().Left(-(hit-dot)/2).Top(-(hit-dot)/2).Size(hit, hit).Center().Cursor(ui.CursorPointer).Label(tr("选择"))
		} else {
			b = ui.ButtonBase(c).Size(dot, dot).Center().Radius(5).Cursor(ui.CursorPointer).Label(tr("选择"))
		}
		if a.viewOnly() {
			b.Disabled(true).DimDisabled(false)
		}
		return b
	}
	if !phone {
		button()
		look(b)
		b.Children(inner)
	} else {
		ui.Box(c.Key("lead-slot")).Size(dot, dot).Shrink(0).Children(func() {
			button().Children(func() {
				v := ui.Box(c.Key("lead-vis")).Size(dot, dot).Center().Radius(5)
				look(v)
				v.Children(inner)
			})
		})
	}
	if b.Clicked() {
		a.toggleSel(id)
	}
}

// sparkline is a 0..100 series as a gradient area with a dot at its head.
//
// The head does not pulse when a sample arrives: the ring ran 1.3 s per sample per card, and with several
// servers polled every few seconds the rings overlapped into a window that never stopped drawing (measured on a
// real GPU over 15 minutes: 5% of a core on average, 0.8% without). Fresh data shows in the numbers, the line
// and the meters, which move only when they change by something worth seeing.
func sparkline(c *ui.Context, tk *Tokens, vals []float64, col ui.Color) ui.Element {
	return ui.Box(c).Height(22).FillWidth().Margin(4, 0, 0, 0).Draw(func(p *ui.Painter, r ui.Rect) {
		if len(vals) < 2 {
			p.Line(r.X, r.Y+r.H-1, r.X+r.W, r.Y+r.H-1, 1, tk.Line)
			return
		}
		xs, ys := make([]float32, len(vals)), make([]float32, len(vals))
		n := max(len(vals), 12)
		off := n - len(vals)
		for i, v := range vals {
			xs[i] = float32(i+off) / float32(n-1)
			ys[i] = float32(min(max(v, 0), 100)/100)*0.9 + 0.05
		}
		p.FillPathGradient(chart.Area(r, xs, nil, ys, chart.CurveMonotone), ui.LinearGradient{Angle: 180,
			Stops: []ui.GradientStop{{Color: col.Alpha(0.32), At: 0}, {Color: col.Alpha(0), At: 1}}})
		p.StrokePath(chart.Line(r, xs, ys, chart.CurveMonotone), 1.5, col)
		hx, hy := chart.X(r, xs[len(xs)-1]), chart.Y(r, ys[len(ys)-1])
		p.FillPath((&ui.Path{}).Circle(hx, hy, 2.2), col)
	})
}

// bar is a thin meter whose fill tweens to v (0..100).
// The fill's width animates as a layout transition, which the engine runs without rebuilding the view.
func bar(c *ui.Context, owner ui.Element, key string, tk *Tokens, v float64, warn bool) ui.Element {
	col := tk.Accent
	if warn {
		col = tk.Warn
	}
	track := ui.Row(c.Key("bar-"+key)).Height(4).FillWidth().Margin(10, 0, 0, 0).Radius(2).Background(tk.Sunken).Clip()
	track.Children(func() {
		w := float32(0)
		if shown := held(owner, "bar-"+key, v, motion.Calm.BarMoveMin); shown > 0 {
			w = float32(min(max(shown, 2), 100))
		}
		ui.Box(c).Height(4).WidthPercent(w).Radius(2).Background(col).
			Transition(ui.ElementTransition{Duration: motion.ms("barGrow"), Ease: ease(), Width: true, Colors: true})
	})
	return track
}

// prevOf remembers the last value shown for key on el and returns it (to roll digits down when a value falls).
func prevOf(el ui.Element, key string, v float64) float64 {
	p := ui.Local(el, "prev-"+key, func() float64 { return v })
	old := *p
	*p = v
	return old
}

func (a *App) moreMenu(c *ui.Context, tk *Tokens, s store.Server) {
	b := a.iconButton(c, tk, iMore, "", tr("更多操作"), false, 0)
	multi := len(a.selectedIDs()) > 1 // with several hosts selected, what belongs to one host alone is not offered
	b.PopoverMenuButton(func(m *ui.Menu) {
		if s.OSFamily == "windows" {
			if m.Item(tr("远程桌面")).Icon(menuIcon(iRdp)).Subtitle(tr("系统客户端")).Disabled(a.viewOnly()).Chosen() {
				a.openRDP(s)
			}
		}
		if m.Item(tr("查看详情")).Icon(menuIcon(iInfo)).Disabled(multi).Chosen() {
			a.openDetail(s.ID)
		}
		if a.isPhone() && m.Item(tr("用外部 SSH 应用打开")).Icon(menuIcon(iExternal)).Subtitle(tr("Termux、ConnectBot 等")).Disabled(multi || a.viewOnly()).Chosen() {
			a.openExternalSSH(s)
		}
		m.Separator()
		fmWhy := a.fmBlocked(s.ID)
		fi := m.Item(tr("文件传输…")).Icon(menuIcon(iFolder)).Disabled(multi || fmWhy != "" || a.viewOnly())
		if fmWhy != "" {
			fi.Subtitle(fmWhy)
		}
		if fi.Chosen() {
			a.openFiles(s.ID)
		}
		if m.Item(tr("执行指令…")).Icon(menuIcon(iPlay)).Disabled(a.viewOnly()).Chosen() {
			a.openBatch([]string{s.ID})
		}
		if m.Item(tr("网络测试…")).Icon(menuIcon(iRoute)).Disabled(a.viewOnly()).Chosen() {
			a.openTests([]string{s.ID})
		}
		if s.ConsoleURL != "" && m.Item(tr("服务商控制台")).Icon(menuIcon(iExt)).Chosen() {
			a.open(s.ConsoleURL)
		}
		a.agentMenu(m, s)
		m.Separator()
		m.Submenu(tr("移动到分组"), func(sub *ui.Menu) {
			for _, g := range a.groups {
				if sub.Item(g).Checked(g == groupOf(s)).Disabled(a.viewOnly()).Chosen() {
					a.moveServers([]string{s.ID}, g)
				}
			}
			if len(a.groups) > 0 {
				sub.Separator()
			}
			if sub.Item(tr("管理分组…")).Disabled(a.viewOnly()).Chosen() {
				a.openSettings(tr("外观"))
			}
		})
		if m.Item(tr("编辑连接信息")).Icon(menuIcon(iEdit)).Disabled(multi || a.viewOnly()).Chosen() {
			a.openForm(s.ID)
		}
		m.Separator()
		if m.Item(tr("删除主机")).Icon(menuIcon(iTrash)).Disabled(multi || a.viewOnly()).Chosen() {
			a.delHost = &delHostDialog{id: s.ID, name: s.Alias}
		}
	}, a.menuLook(tk))
}

// selbarCompactWidth is the window width under which the batch bar shows icons instead of labelled buttons.
const selbarCompactWidth = 760

// selbarTightWidth is the width under which select all, the last labelled button, shrinks to its icon too: in English
// the compact bar needs about 380.
const selbarTightWidth = 420

// selbarReserve is the height the batch bar takes at the bottom of a window w wide: the bar (30 high buttons, 6 padding
// above and below) and its bottom margin. A panel that covers the window leaves this much free while the bar floats.
func selbarReserve(w float32) float32 {
	if w < selbarCompactWidth {
		return 42 + 8
	}
	return 42 + 12
}

// selectionBar is the batch bar of the selection, avail wide: the main area beside a docked panel or terminal, not the
// window (measuring the window left the labelled buttons running under the docked assistant).
func (a *App) selectionBar(c *ui.Context, tk *Tokens, avail float32) {
	// In a narrow area the labelled buttons would run off its edge (and take the clear button with them): the
	// buttons that have an icon shrink to the icon, with the label as tooltip and accessible name.
	compact := avail < selbarCompactWidth
	// At the narrowest (the main area beside a docked sheet keeps only minMainW) even select all gives up its label.
	tight := avail < selbarTightWidth
	bar := ui.Row(c).Shrink(0).Margin(0, 14, 12, 14).Padding(6, 6, 6, 14).Gap(4).Radius(12).
		Shadow(0, 8, 24, -6, ui.RGBA(0, 0, 0, 0.3)).Transition(riseIn())
	ink := tk.Win
	if a.glassOn() {
		bar = a.surface(bar, tk)
		if a.glass == glassClear {
			// Clear glass brings little contrast of its own; a small theme tint keeps the labels readable over cards.
			bar.Material(glass.Glass{Style: glass.Clear, Tint: tk.Panel.Alpha(0.3)})
		}
		ink = tk.Fg
	} else {
		bar.Background(tk.Fg)
	}
	bar.TextColor(ink)
	if compact {
		bar.Padding(6, 6, 6, 10).Margin(0, 8, 8, 8)
	}
	bar.Children(func() {
		ui.Textf(c, tr("%d 台"), len(a.sel)).FontWeight(650).SingleLine().Shrink(0)
		ui.Spacer(c)
		act := func(svg *ui.SVG, label string) bool {
			iconOnly := compact && svg != nil && label != ""
			b := ui.ButtonBase(c.Key(label)).Height(30).Padding(0, 10).Radius(8).Row().AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer)
			if compact {
				b.Padding(0, 7)
			}
			if iconOnly {
				b.Label(label).Tooltip(label)
			}
			if b.Hovered() {
				b.Background(ink.Alpha(0.12))
			}
			b.Children(func() {
				if svg != nil {
					ui.Icon(c, svg).FontSize(15)
				}
				if label != "" && !iconOnly {
					ui.Text(c, label)
				}
			})
			return b.Clicked()
		}
		if act(iPlay, tr("执行指令")) {
			a.openBatch(a.selectedIDs())
		}
		if act(iChat, tr("助手")) {
			a.openAssistant(assistant.Scope{Kind: assistant.ScopeSelection, IDs: a.selectedIDs()})
		}
		if act(iRoute, tr("测试")) {
			a.openTests(a.selectedIDs())
		}
		if act(iTerm, tr("打开终端")) {
			if a.panelOpen() {
				a.takeSlot() // the detail or the assistant that was open gives way
			}
			for _, s := range a.servers {
				if a.sel[s.ID] {
					a.openTerminal(s.ID)
				}
			}
		}
		var all *ui.SVG
		if tight {
			all = iCheck
		}
		if act(all, tr("全选")) {
			for _, s := range a.servers {
				a.sel[s.ID] = true
			}
		}
		cl := ui.ButtonBase(c.Key("selbar-clear")).Height(30).Padding(0, 10).Radius(8).Row().AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Label(tr("清除选择")).Tooltip(tr("清除选择"))
		if compact {
			cl.Padding(0, 7)
		}
		if cl.Hovered() {
			cl.Background(ink.Alpha(0.12))
		}
		cl.Children(func() { ui.Icon(c, iX).FontSize(15) })
		if cl.Clicked() {
			clear(a.sel)
		}
	})
}

// selectedIDs lists the selection in display order.
func (a *App) selectedIDs() []string {
	var ids []string
	for _, s := range a.servers {
		if a.sel[s.ID] {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf(tr("%d 秒"), int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf(tr("%d 分钟"), int(d.Minutes()))
	}
	return fmt.Sprintf(tr("%.1f 小时"), d.Hours())
}

func uptime(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf(tr("%d 天"), int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf(tr("%d 小时"), int(d.Hours()))
	}
	return fmt.Sprintf(tr("%d 分钟"), int(d.Minutes()))
}

func shortErr(s string) string {
	switch {
	case strings.Contains(s, "connection refused"):
		return tr("SSH 端口拒绝连接")
	case strings.Contains(s, "i/o timeout"), strings.Contains(s, "deadline exceeded"):
		return tr("SSH 超时")
	case strings.Contains(s, "unable to authenticate"):
		return tr("认证失败")
	case strings.Contains(s, "no route to host"):
		return tr("网络不可达")
	case strings.Contains(s, "does not allow forwarding"):
		return tr("跳板机不允许转发（它的 sshd 设了 AllowTcpForwarding no）")
	case strings.Contains(s, "could not connect to the target"):
		return tr("跳板机连不上这台服务器")
	case strings.Contains(s, "waiting to reconnect"):
		return tr("等待重连 · ") + shortErr(strings.TrimPrefix(s, "waiting to reconnect: "))
	}
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}

// hostPicking says whether the terminals are open and waiting for a host: a click on a card or a row then connects.
func (a *App) hostPicking() bool {
	return a.terms != nil && a.terms.waiting && len(a.terms.tabs) == 0
}

// clickHost is a click on a host card or row. It does nothing, but when the terminals are waiting for a host: it
// connects to that host. The details open from the card's 更多操作 menu, not from a click; the selection is the box's.
func (a *App) clickHost(id string) {
	if a.hostPicking() {
		a.openTerminalOn(id)
		return
	}
	a.picked = id
	a.followPanel(id)
}

// followPanel switches the panel at the right of the overview to the host that was clicked: the assistant, the details,
// the network tests and the command panel each show that host then. The panel on top is the one that follows (the order
// of App.panel); an assistant of several or of all hosts, the forms, the bill and the agent log stay as they are.
func (a *App) followPanel(id string) {
	one := func(ids []string) bool { return len(ids) == 1 && ids[0] == id }
	switch {
	case a.test != nil:
		if !one(a.test.ids) {
			a.openTests([]string{id})
		}
	case a.bill != nil, a.agt.log != nil, a.form != nil:
	case a.ai != nil:
		if a.ai.scope.Kind == assistant.ScopeServer && !one(a.ai.scope.IDs) {
			a.openAssistant(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{id}})
		}
	case a.batch != nil && !a.batch.minimized:
		if !one(a.batch.targets) {
			a.openBatch([]string{id})
		}
	case a.detail != "":
		a.openDetail(id)
	}
}

// markBar is the sign on a card or a row that it was clicked (or is the one shown at the right): a bar at its left
// edge. It is not the selection, which is the box, the accent border of a card and the tint of a row.
func markBar(c *ui.Context, tk *Tokens) {
	ui.Box(c.Key("picked")).Absolute().Left(0).Top(8).Bottom(8).Width(3).Radius(2).Background(tk.Accent)
}
