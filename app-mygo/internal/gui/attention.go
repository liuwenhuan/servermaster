package gui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/attention"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

// The overview's 需要处理: what needs a look right now, from the monitor, the traffic usage and the
// renewal dates (design: .attn).

type attnItem struct {
	level  int // 0 bad, 1 warn, 2 info
	key    string
	title  string
	detail string
	act    func()
	kind   string // attention.Kind…
	server string
}

func (it attnItem) event() attention.Event {
	return attention.Event{Key: it.key, Kind: it.kind, Server: it.server, Title: it.title, Detail: it.detail}
}

// dueSoon reports whether a server's renewal needs the user: within the week and not renewing itself.
func (a *App) dueSoon(id string) bool {
	r, ok := a.billByID[id]
	return ok && !r.Due.IsZero() && r.DaysLeft <= int(thresholds.DueSoonDays) && !r.Auto
}

// trafficHigh reports whether this period's usage passed the warning share of the quota.
func (a *App) trafficHigh(id string) (trafficInfo, bool) {
	ti, ok := a.trafficCache[id]
	return ti, ok && ti.Quota > 0 && ti.pct() >= thresholds.TrafficWarn
}

// needsAttention is the filter of 只看需关注.
func (a *App) needsAttention(id string) bool {
	if a.snap(id).Status != monitor.OK {
		return true
	}
	_, hi := a.trafficHigh(id)
	return hi || a.dueSoon(id)
}

// attentionAll is every event happening now, whatever the user decided about it.
func (a *App) attentionAll() []attnItem {
	var items []attnItem
	for _, s := range a.servers {
		sn := a.snap(s.ID)
		id := s.ID
		open := func() { a.openDetail(id) }
		switch sn.Status {
		case monitor.Offline:
			d := shortErr(sn.Err)
			if !sn.LastSeen.IsZero() {
				d = fmt.Sprintf(tr("%s无响应 · %s"), ago(time.Since(sn.LastSeen)), d)
			}
			title := s.Alias + tr(" 离线")
			if sn.AuthFail {
				title = s.Alias + tr(" 认证失败")
			}
			items = append(items, attnItem{0, attention.MakeKey(attention.KindOffline, id, ""), title, d, open, attention.KindOffline, id})
		case monitor.NoCred:
			fill := func() { a.openFormCred(id) }
			items = append(items, attnItem{1, attention.MakeKey(attention.KindCred, id, sn.Cred), s.Alias + " " + credMissingText(sn) + tr("，无法连接"), tr("补上后会马上连接"), fill, attention.KindCred, id})
		case monitor.Warn:
			items = append(items, attnItem{1, attention.MakeKey(attention.KindWarn, id, ""), s.Alias + " " + strings.Join(sn.Reasons, " · "), tr("看详情，或问助手"), open, attention.KindWarn, id})
		}
		if ti, hi := a.trafficHigh(id); hi {
			d := fmt.Sprintf(tr("已用 %s / %s"), traffic.FormatBytes(ti.Used), traffic.FormatBytes(ti.Quota))
			if p := ti.projPct(); p >= 100 {
				d += fmt.Sprintf(tr(" · 按当前速度月底约 %.0f%%"), p)
			}
			items = append(items, attnItem{1, attention.MakeKey(attention.KindTraffic, id, ""), fmt.Sprintf(tr("%s 流量 %.0f%%"), s.Alias, ti.pct()), d, open, attention.KindTraffic, id})
		}
	}
	// One event per server: a renewal date that moves (renewed) is a new event, so it is part of the key.
	for _, s := range a.servers {
		if a.dueSoon(s.ID) {
			r := a.billByID[s.ID]
			d := fmt.Sprintf(tr("还有 %d 天到期"), r.DaysLeft)
			if r.DaysLeft < 0 {
				d = fmt.Sprintf(tr("已过期 %d 天"), -r.DaysLeft)
			}
			items = append(items, attnItem{2, attention.MakeKey(attention.KindDue, s.ID, r.Due.Format("2006-01-02")), s.Alias + tr(" 即将到期"), d, a.openBilling, attention.KindDue, s.ID})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].level < items[j].level }) // offline first, renewals last
	return items
}

// attention is what the bar shows: the events the user has not marked 已处理 or 忽略.
func (a *App) attention() []attnItem {
	all := a.attentionAll()
	evs := make([]attention.Event, len(all))
	for i, it := range all {
		evs[i] = it.event()
	}
	a.attn.mu.Lock()
	a.attn.last = evs
	a.attn.mu.Unlock()
	a.attnPrune(evs)
	st := a.attnState()
	var items []attnItem
	for _, it := range all {
		if !st.Hidden(it.key) {
			items = append(items, it)
		}
	}
	return items
}

// attnAllDecided reports whether every one of items has been handled or ignored (rather than gone by itself).
func (a *App) attnAllDecided(items []attnItem) bool {
	st := a.attnState()
	for _, it := range items {
		if !st.Hidden(it.key) {
			return false
		}
	}
	return true
}

// attentionBar is the collapsible summary above the toolbar.
func (a *App) attentionBar(c *ui.Context, tk *Tokens) {
	items := a.attention()
	ignored := a.attnState().IgnoredList()
	// Only open events keep the banner (ignored ones alone do not; they are restored from 设置 › 监控与告警 then).
	// When the user handles or ignores the last one it slides away at once (attnDecide); when the last one goes by
	// itself the banner waits attnHideAfter against flapping, still showing what it showed - never a 都处理好了 note.
	if len(items) == 0 && len(a.attn.lastItems) > 0 && a.attnAllDecided(a.attn.lastItems) {
		a.attn.banner.urgent = true // decided elsewhere (the assistant): go at once as well
	}
	shown, wait := a.attn.banner.step(c.Now(), len(items) > 0, a.attn.listHover)
	if wait > 0 {
		c.After(wait)
	}
	// The slot slides open and shut so the page below glides instead of jumping (at once with reduced motion).
	slot := ui.Column(c.Key("attn-slot")).Shrink(0).Clip()
	var target float32
	if shown {
		target = 1
	}
	p := slot.Animate("open", target, attnSlide)
	if p <= 0 {
		return
	}
	if len(items) > 0 {
		a.attn.lastItems, a.attn.lastIgnored = items, ignored
	} else {
		// waiting to go or sliding away: keep what it showed rather than an empty box
		items, ignored = a.attn.lastItems, a.attn.lastIgnored
	}
	if p < 1 {
		full := a.attn.fullH
		if full <= 0 {
			full = 46
		}
		slot.MaxHeight(p * full)
	}
	slot.Children(func() { a.attentionBox(c, tk, items, ignored) })
}

func (a *App) attentionBox(c *ui.Context, tk *Tokens, items []attnItem, ignored []attention.IgnoredItem) {
	box := a.surface(ui.Column(c.Key("attn")).Margin(2, 14, 4, 14).Radius(10).Border(1, tk.Line), tk).Clip().Shrink(0)
	if r := box.Bounds(); r.H > 0 {
		a.attn.fullH = r.H + 6 // its margins
	}
	box.Children(func() {
		head := ui.ButtonBase(c.Key("attn-t")).Row().AlignItems(ui.Center).Gap(10).Padding(8, 12).Cursor(ui.CursorPointer).Label(tr("需要处理"))
		head.Children(func() {
			{
				ui.Row(c).Gap(3).Children(func() {
					for i, it := range items {
						if i >= 6 {
							break
						}
						col := []ui.Color{tk.Bad, tk.Warn, tk.Accent}[it.level]
						ui.Box(c.Key(i)).Size(8, 8).Radius(4).Background(col)
					}
				})
				ui.Textf(c, tr("%d 件事需要处理"), len(items)).FontWeight(650).FontSize(12.5).Grow(1)
			}
			ic := iDown
			if !a.attnOpen {
				ic = iChev
			}
			ui.Icon(c, ic).FontSize(13).TextColor(tk.Faint)
		})
		if head.Clicked() {
			a.attnOpen = !a.attnOpen
		}
		if !a.attnOpen {
			return
		}
		// The list scrolls when there are many events; the ignored part stays below it.
		list := ui.Scroll(c.Key("attn-list")).MaxHeight(8 * 52).Shrink(0)
		list.Children(func() {
			for _, it := range items {
				a.attnRow(c, tk, it)
			}
		})
		if len(ignored) > 0 {
			a.attnIgnored(c, tk, ignored)
		}
	})
}

// attnRow is one event: the text (opens the thing) and the two ways to close it. The buttons wrap under the text in
// a narrow window.
func (a *App) attnRow(c *ui.Context, tk *Tokens, it attnItem) {
	row := ui.Row(c.Key(it.key)).AlignItems(ui.Center).GapX(10).GapY(4).Padding(0, 12, 0, 0).Wrap().BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
	row.Children(func() {
		main := ui.ButtonBase(c.Key("m-"+it.key)).Row().AlignItems(ui.Center).Gap(10).Padding(8, 0, 8, 12).Grow(1).Basis(220).MinWidth(0).Cursor(ui.CursorPointer).Label(it.title)
		if main.Hovered() {
			main.Background(tk.Sunken.Alpha(0.6))
		}
		main.Children(func() {
			col := []ui.Color{tk.Bad, tk.Warn, tk.Accent}[it.level]
			ui.Box(c).Size(8, 8).Radius(4).Background(col).Shrink(0)
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				ui.Text(c, it.title).FontSize(12.5).FontWeight(600).SingleLine()
				ui.Text(c, it.detail).FontSize(11.5).TextColor(tk.Muted).SingleLine()
			})
		})
		if main.Clicked() {
			it.act()
		}
		ui.Row(c.Key("b-"+it.key)).Gap(6).Padding(0, 0, 0, 12).Shrink(0).Children(func() {
			if attnButton(c, tk, "ig-"+it.key, tr("忽略"), tr("以后这类问题再出现也不提示，可在下方“已忽略”里恢复")).Clicked() {
				a.attnDecide(it.event(), "ignore")
			}
			if attnButton(c, tk, "ha-"+it.key, tr("已处理"), tr("我已经处理了；问题恢复后再次出现时会重新提示")).Clicked() {
				a.attnDecide(it.event(), "handled")
			}
		})
	})
}

// attnButton is a small quiet button with a hover note.
func attnButton(c *ui.Context, tk *Tokens, key, label, tip string) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 9).Radius(6).Row().AlignItems(ui.Center).Border(1, tk.Line).Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Label(label)
	if b.Hovered() {
		b.Background(tk.Sunken)
	}
	b.Children(func() { ui.Text(c, label).FontSize(12).TextColor(tk.Muted) })
	return b
}

// attnIgnored is the folded 已忽略 part under the list.
func (a *App) attnIgnored(c *ui.Context, tk *Tokens, ignored []attention.IgnoredItem) {
	h := ui.ButtonBase(c.Key("attn-ig")).Row().AlignItems(ui.Center).Gap(8).Padding(7, 12).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Cursor(ui.CursorPointer).Label(tr("已忽略"))
	h.Children(func() {
		ic := iDown
		if !a.attn.ignOpen {
			ic = iChev
		}
		ui.Icon(c, ic).FontSize(12).TextColor(tk.Faint)
		ui.Textf(c, tr("已忽略 %d 项"), len(ignored)).FontSize(12).TextColor(tk.Muted).Grow(1)
	})
	if h.Clicked() {
		a.attn.ignOpen = !a.attn.ignOpen
	}
	if !a.attn.ignOpen {
		return
	}
	for _, ig := range ignored {
		row := ui.Row(c.Key("ig-"+ig.Key)).AlignItems(ui.Center).GapX(10).GapY(4).Padding(0, 12, 0, 12).Wrap().BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
		row.Children(func() {
			ui.Column(c).Grow(1).Basis(220).MinWidth(0).Padding(7, 0).Children(func() {
				ui.Text(c, ig.Title).FontSize(12).FontWeight(600).TextColor(tk.Muted).SingleLine()
				if ig.Detail != "" {
					ui.Text(c, ig.Detail).FontSize(11).TextColor(tk.Faint).SingleLine()
				}
			})
			if attnButton(c, tk, "rs-"+ig.Key, tr("恢复提示"), tr("重新显示这类提示")).Clicked() {
				a.attnRestore(ig.Key)
			}
		})
	}
}
