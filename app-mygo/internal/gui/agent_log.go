package gui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/geoip"
)

// The 历史运行日志 sidebar: what the host monitoring service recorded on one host (design section 5.4). It shows the
// local cache at once and reads the host in the background when the cache is older than syncAfter.

const (
	logPageSize = 50
	syncAfter   = 5 * time.Minute
)

var iNetOff = icon(`<path d="M2 6.2a8.5 8.5 0 0 1 12 0M4.4 8.7a5 5 0 0 1 7.2 0M7 11.2a2 2 0 0 1 2 0"/><path d="m2.5 2.5 11 11"/>`, ``)

var logRangeDur = []time.Duration{24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour, 0}

func logRangeLabel(i int) string {
	switch i {
	case 0:
		return tr("24 小时")
	case 1:
		return tr("7 天")
	case 2:
		return tr("30 天")
	}
	return tr("安装以来")
}

func logKindLabel(i int) string {
	switch i {
	case 0:
		return tr("全部")
	case 1:
		return tr("告警")
	case 2:
		return tr("网络中断")
	}
	return tr("路由变化")
}

// agentLogPanel is the state of the sidebar.
type agentLogPanel struct {
	id       string
	rangeIdx int // logRangeDur
	kindIdx  int // 0 all, 1 alerts, 2 outages, 3 routes
	search   string
	applied  string // the search the list was loaded with
	showAll  bool   // information level too
	page     int

	events  []agent.Event
	total   int
	closers map[string]*agent.Event // the event that ended an outage or an alert, by the key of the one that began it
	ov      agent.Overview
	err     string

	syncing  bool
	syncErr  string
	expanded map[string]bool

	samples       []agent.SysPoint
	samplesLoaded bool

	hist     agent.History // the charts of the range (agent_charts.go)
	chLoaded bool
	chBusy   bool
	chErr    string
	chSeq    int

	geo     map[string]string
	geoPend map[string]bool
}

// openAgentLog opens the sidebar on a host: the cache is shown at once, and the host is read when the cache is old.
func (a *App) openAgentLog(id string) {
	a.takeSlot()
	p := &agentLogPanel{id: id, rangeIdx: 1, expanded: map[string]bool{}, geo: map[string]string{}, geoPend: map[string]bool{}}
	a.agt.log = p
	p.reload(a)
	p.loadCharts(a)
	st := a.agentState(id)
	if st.LastSync.IsZero() || time.Since(st.LastSync) > syncAfter {
		a.syncAgentLog(p)
	}
}

// since is the start of the chosen range.
func (p *agentLogPanel) since(a *App) time.Time {
	if d := logRangeDur[p.rangeIdx]; d > 0 {
		return time.Now().Add(-d)
	}
	return a.agentState(p.id).InstalledAt
}

// query is the events query for the page the panel shows.
func (p *agentLogPanel) query(a *App) agent.Query {
	q := agent.Query{Since: p.since(a), Text: strings.TrimSpace(p.search), Limit: logPageSize, Offset: p.page * logPageSize}
	switch p.kindIdx {
	case 1:
		q.Kinds = kindsAlert
	case 2:
		q.Kinds = kindsNet
	case 3:
		q.Kinds = kindsRoute
	}
	if !p.showAll {
		q.MinLevel = agent.LevelWarn
	}
	return q
}

// reload reads the page, the overview and the ends of the shown outages from the local cache.
func (p *agentLogPanel) reload(a *App) {
	api := a.api()
	if api == nil {
		return
	}
	ctx := context.Background()
	p.applied = p.search
	p.err = ""
	evs, total, err := api.AgentEvents(ctx, p.id, p.query(a))
	if err != nil {
		p.err = shortErr(err.Error())
		p.events, p.total, p.closers = nil, 0, nil
	} else {
		p.events, p.total = evs, total
		p.closers = nil
		if len(evs) > 0 {
			oldest := evs[len(evs)-1].TS
			if ends, _, err := api.AgentEvents(ctx, p.id, agent.Query{Since: oldest, Kinds: kindsClosing, Limit: 1000}); err == nil {
				p.closers = pairEvents(evs, ends)
			}
		}
	}
	if ov, err := api.AgentOverview(ctx, p.id, p.since(a)); err == nil {
		p.ov = ov
	} else if p.err == "" {
		p.err = shortErr(err.Error())
	}
	if maxPage := max((p.total-1)/logPageSize, 0); p.page > maxPage {
		p.page = maxPage
		p.reload(a)
	}
}

// syncAgentLog reads the host in the background, then shows what is new.
func (a *App) syncAgentLog(p *agentLogPanel) {
	api := a.api()
	if api == nil || p.syncing {
		return
	}
	p.syncing, p.syncErr = true, ""
	go func() {
		_, err := api.AgentSync(context.Background(), p.id)
		a.update(func() {
			p.syncing = false
			if err != nil {
				p.syncErr = shortErr(err.Error())
			}
			a.refreshAgentStates()
			if a.agt.log == p {
				p.reload(a)
				p.loadCharts(a)
			}
		})
	}()
}

// toggle opens or closes one entry; what an entry needs (samples, places of the hops) is fetched when it opens.
func (p *agentLogPanel) toggle(a *App, e agent.Event) {
	k := eventKey(e)
	p.expanded[k] = !p.expanded[k]
	if !p.expanded[k] {
		return
	}
	switch e.Kind {
	case agent.EvThresholdStart, agent.EvThresholdEnd:
		if !p.samplesLoaded {
			p.samplesLoaded = true
			if api := a.api(); api != nil {
				if s, err := api.AgentSamples(context.Background(), p.id, time.Now().Add(-14*24*time.Hour)); err == nil {
					p.samples = s
				}
			}
		}
	case agent.EvRouteChange, agent.EvRouteBaseline:
		var d evRoute
		if detailOf(e, &d) {
			var ips []string
			for _, h := range d.Hops {
				ips = append(ips, h.IP)
			}
			for _, h := range d.Old {
				ips = append(ips, h.IP)
			}
			a.lookupHops(p, ips)
		}
	}
}

// lookupHops asks the IP database where the public hops are, one after the other in the background.
func (a *App) lookupHops(p *agentLogPanel, ips []string) {
	var todo []string
	for _, ip := range ips {
		if ip == "" || ip == "*" || !geoip.Lookupable(ip) || p.geoPend[ip] {
			continue
		}
		if _, ok := p.geo[ip]; ok {
			continue
		}
		p.geoPend[ip] = true
		todo = append(todo, ip)
	}
	if len(todo) == 0 {
		return
	}
	lookup := a.geoLookup
	if lookup == nil {
		lookup = geoip.Lookup
	}
	go func() {
		for _, ip := range todo {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			info, err := lookup(ctx, ip)
			cancel()
			txt := ""
			if err == nil {
				txt = strings.TrimSpace(info.Country + " " + info.City)
			}
			ip := ip
			a.update(func() { p.geo[ip] = txt })
		}
	}()
}

// ---- view ----

func (a *App) agentLogSheet(c *ui.Context, tk *Tokens, width float32, docked bool) {
	p := a.agt.log
	if p == nil {
		return
	}
	sv, ok := a.Core.Server(p.id)
	if !ok {
		a.agt.log = nil
		return
	}
	if p.search != p.applied { // typing in the search box
		p.page = 0
		p.reload(a)
	}
	a.sheetFrame(c, tk, "agentlog", width, docked, func() { a.agt.log = nil },
		func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				ui.Text(c, tr("历史运行日志")).FontWeight(650).FontSize(14).SingleLine()
				ui.Text(c, sv.Alias).FontSize(11.5).TextColor(tk.Muted).SingleLine()
			})
		},
		func() {
			if p.syncing {
				ui.Text(c, tr("同步中…")).FontSize(11.5).TextColor(tk.Muted).AlignSelf(ui.Center)
			} else if a.iconButton(c, tk, iRefresh, "", tr("重新同步"), false, 0).Clicked() {
				a.syncAgentLog(p)
			}
		},
		func() {
			if a.agt.log == nil {
				return
			}
			ui.Scroll(c).Grow(1).Basis(0).Children(func() {
				ui.Column(c).Padding(14).Gap(12).Children(func() {
					a.agentLogHead(c, tk, p)
					a.agentOverview(c, tk, p)
					a.agentCharts(c, tk, p)
					errorBox(c, tk, p.err)
					a.agentTimeline(c, tk, p)
				})
			})
		})
}

// agentLogHead: the range, the kind filter, the search box and the sync line.
func (a *App) agentLogHead(c *ui.Context, tk *Tokens, p *agentLogPanel) {
	ui.Column(c.Key("alog-head")).Gap(8).Children(func() {
		changed, rangeChanged := false, false
		ui.Row(c.Key("alog-range")).Gap(6).Wrap().Children(func() {
			for i := range logRangeDur {
				if chip(c, tk, "range"+fmt.Sprint(i), logRangeLabel(i), p.rangeIdx == i).Clicked() && p.rangeIdx != i {
					p.rangeIdx, changed, rangeChanged = i, true, true
				}
			}
		})
		ui.Row(c.Key("alog-kind")).Gap(6).Wrap().Children(func() {
			for i := 0; i < 4; i++ {
				if chip(c, tk, "kind"+fmt.Sprint(i), logKindLabel(i), p.kindIdx == i).Clicked() && p.kindIdx != i {
					p.kindIdx, changed = i, true
				}
			}
			if chip(c, tk, "showall", tr("显示全部"), p.showAll).Clicked() {
				p.showAll, changed = !p.showAll, true
			}
		})
		ui.TextInput(c.Key("alog-search"), &p.search).Placeholder(tr("搜索目标或说明")).FillWidth()
		if changed {
			p.page = 0
			p.reload(a)
		}
		if rangeChanged {
			p.loadCharts(a)
		}
		line := ""
		st := a.agentState(p.id)
		switch {
		case p.syncing:
			line = tr("正在从主机读取最新记录…")
		case p.syncErr != "":
		case !st.LastSync.IsZero():
			line = fmt.Sprintf(tr("上次同步 %s"), agoText(st.LastSync, time.Now()))
		}
		if line != "" {
			ui.Text(c, line).FontSize(11.5).TextColor(tk.Faint)
		}
		if p.syncErr != "" {
			ui.Text(c, fmt.Sprintf(tr("没能从主机同步：%s（下面显示的是本地缓存）"), p.syncErr)).FontSize(11.5).TextColor(tk.Warn)
		}
	})
}

func tile(c *ui.Context, tk *Tokens, label, value string) {
	ui.Column(c.Key("tile-"+label)).Padding(7, 10).Radius(8).Background(tk.Sunken).Gap(1).Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(10.5).TextColor(tk.Faint).SingleLine()
		ui.Text(c, value).FontSize(13).FontWeight(600).FontFeatures("tnum").SingleLine()
	})
}

// agentOverview is the one-line summary: from the daily roll-ups of the range.
func (a *App) agentOverview(c *ui.Context, tk *Tokens, p *agentLogPanel) {
	ov, st := p.ov, a.agentState(p.id)
	installed := "—"
	if !st.InstalledAt.IsZero() {
		installed = st.InstalledAt.Local().Format("2006-01-02")
	}
	avail := "—"
	if ov.Recorded > 0 {
		avail = fmt.Sprintf("%.2f%%", ov.Availability*100)
	}
	outage := tr("0 次")
	if ov.Outages > 0 {
		outage = fmt.Sprintf(tr("%d 次 · %s"), ov.Outages, humanDur(ov.OutageSec))
	}
	recorded := "—"
	if ov.Recorded > 0 {
		recorded = humanDur(int64(ov.Recorded.Seconds()))
	}
	ui.Row(c.Key("alog-ov")).Gap(8).Wrap().Children(func() {
		tile(c, tk, tr("安装时间"), installed)
		tile(c, tk, tr("已记录"), recorded)
		tile(c, tk, tr("联网可用率"), avail)
		tile(c, tk, tr("网络中断"), outage)
		tile(c, tk, tr("路由变化"), fmt.Sprintf(tr("%d 次"), ov.RouteChanges))
		tile(c, tk, tr("告警"), fmt.Sprintf(tr("%d 次"), ov.Alerts))
		tile(c, tk, tr("重启"), fmt.Sprintf(tr("%d 次"), ov.Boots))
	})
}

// dayLabel names a day: 今天 / 昨天 and the date.
func dayLabel(t, now time.Time) string {
	d := t.Local().Format("2006-01-02")
	switch d {
	case now.Format("2006-01-02"):
		return tr("今天") + " · " + d
	case now.AddDate(0, 0, -1).Format("2006-01-02"):
		return tr("昨天") + " · " + d
	}
	return d
}

func (a *App) agentTimeline(c *ui.Context, tk *Tokens, p *agentLogPanel) {
	if len(p.events) == 0 {
		ui.Column(c.Key("alog-empty")).Padding(22, 8).Gap(4).AlignItems(ui.Center).Children(func() {
			switch {
			case p.err != "":
			case p.syncing:
				ui.Text(c, tr("正在读取…")).FontWeight(600)
			case !p.showAll:
				ui.Text(c, tr("这段时间没有告警、网络中断或路由变化")).FontWeight(600)
				ui.Text(c, tr("点「显示全部」可以看到信息级的记录（恢复、启动、基线路径等）。")).FontSize(12).TextColor(tk.Muted)
			default:
				ui.Text(c, tr("这段时间没有记录")).FontWeight(600)
			}
		})
		return
	}
	now := time.Now()
	day := ""
	ui.Column(c.Key("alog-list")).Gap(6).Children(func() {
		for _, e := range p.events {
			if d := e.TS.Local().Format("2006-01-02"); d != day {
				day = d
				ui.Text(c.Key("day-"+d), dayLabel(e.TS, now)).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).LetterSpacing(0.3).Margin(6, 0, 0, 0)
			}
			a.agentEntry(c, tk, p, e)
		}
	})
	if p.total > logPageSize {
		pages := (p.total + logPageSize - 1) / logPageSize
		ui.Row(c.Key("alog-pager")).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Wrap().Children(func() {
			if smallButton(c, tk, tr("上一页"), iLeft).Clicked() && p.page > 0 {
				p.page--
				p.reload(a)
			}
			ui.Textf(c, tr("第 %d / %d 页 · 共 %d 条"), p.page+1, pages, p.total).FontSize(11.5).TextColor(tk.Muted)
			if smallButton(c, tk, tr("下一页"), iChev).Clicked() && p.page+1 < pages {
				p.page++
				p.reload(a)
			}
		})
	}
}

func kindIcon(kind string) *ui.SVG {
	switch kind {
	case agent.EvNetDown, agent.EvNetUp, agent.EvTargetDown, agent.EvTargetUp, agent.EvNetToolMissing:
		return iNetOff
	case agent.EvRouteChange, agent.EvRouteBaseline:
		return iRoute
	case agent.EvThresholdStart, agent.EvThresholdEnd:
		return iBell
	case agent.EvBoot:
		return iRefresh
	}
	return iInfo
}

// levelColors: the strong and the weak color of an event's level.
func levelColors(tk *Tokens, level string) (fg, weak ui.Color) {
	switch level {
	case agent.LevelCritical:
		return tk.Bad, tk.BadWeak
	case agent.LevelWarn:
		return tk.Warn, tk.WarnWeak
	}
	return tk.Muted, tk.Sunken
}

// agentEntry is one line of the timeline; a click opens what is known about it.
func (a *App) agentEntry(c *ui.Context, tk *Tokens, p *agentLogPanel, e agent.Event) {
	key := eventKey(e)
	open := p.expanded[key]
	end := p.closers[key]
	fg, weak := levelColors(tk, e.Level)
	ui.Column(c.Key("ev-"+key)).Radius(10).Border(1, tk.Line).Clip().Children(func() {
		head := ui.ButtonBase(c.Key("evh-"+key)).Row().AlignItems(ui.Start).Gap(10).Padding(9, 10).Cursor(ui.CursorPointer)
		if head.Hovered() {
			head.Background(tk.Sunken)
		}
		if e.Summary != "" {
			head.Tooltip(e.Summary)
		}
		head.Label(eventTitle(e, end))
		head.Children(func() {
			ui.Row(c).Size(26, 26).Shrink(0).Radius(7).Background(weak).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, kindIcon(e.Kind)).FontSize(14).TextColor(fg)
			})
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, eventTitle(e, end)).FontSize(13).FontWeight(600).MaxLines(3)
				sub := e.TS.Local().Format("15:04:05")
				if dur := eventDuration(e, end); dur != "" {
					sub += " · " + dur
				}
				ui.Text(c, sub).FontSize(11.5).TextColor(tk.Muted).FontFeatures("tnum").SingleLine()
			})
			ui.Icon(c, iDown).FontSize(12).TextColor(tk.Faint).Rotate(map[bool]float32{true: 0, false: -90}[open]).Margin(6, 0, 0, 0)
		})
		if head.Clicked() {
			p.toggle(a, e)
		}
		if open {
			ui.Column(c.Key("evb-"+key)).Padding(2, 12, 12, 12).Gap(8).Children(func() {
				a.agentEntryBody(c, tk, p, e, end)
			})
		}
	})
}

func fullTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04:05") }

func (a *App) agentEntryBody(c *ui.Context, tk *Tokens, p *agentLogPanel, e agent.Event, end *agent.Event) {
	switch e.Kind {
	case agent.EvNetDown, agent.EvTargetDown, agent.EvNetUp, agent.EvTargetUp:
		var d evNet
		detailOf(e, &d)
		start, recovered := e.TS, tr("尚未恢复")
		isUp := e.Kind == agent.EvNetUp || e.Kind == agent.EvTargetUp
		if d.Started > 0 {
			start = time.Unix(d.Started, 0)
		}
		dur := ""
		switch {
		case isUp:
			recovered = fullTime(e.TS)
			if d.DurationS > 0 {
				dur = humanDur(d.DurationS)
			}
		case end != nil:
			recovered = fullTime(end.TS)
			dur = eventDuration(e, end)
		}
		rows := [][2]string{{tr("开始"), fullTime(start)}, {tr("恢复"), recovered}}
		if dur != "" {
			rows = append(rows, [2]string{tr("持续"), dur})
		}
		if !isUp && len(d.Targets) > 0 {
			for _, t := range sortedStrKeys(d.Targets) {
				rows = append(rows, [2]string{t, failReason(d.Targets[t])})
			}
		}
		if d.Tool != "" {
			rows = append(rows, [2]string{tr("探测方式"), d.Tool})
		}
		facts(c, tk, "nf", rows)
	case agent.EvRouteChange, agent.EvRouteBaseline:
		var d evRoute
		if !detailOf(e, &d) {
			para(c, tk, tr("这条记录没有逐跳信息。"))
			return
		}
		a.routeTable(c, tk, p, d)
		if e.Kind == agent.EvRouteChange {
			ui.Column(c.Key("rexp")).Padding(8, 10).Radius(8).Background(tk.Sunken).Gap(2).Children(func() {
				ui.Text(c, tr("变化说明")).FontSize(11).FontWeight(650).TextColor(tk.Faint)
				ui.Text(c, routeExplanation(d)).FontSize(12).Selectable()
			})
		} else if d.Reached != nil {
			para(c, tk, map[bool]string{true: tr("目标可达。"), false: tr("目标当时没有到达。")}[*d.Reached])
		}
	case agent.EvThresholdStart, agent.EvThresholdEnd:
		a.thresholdBody(c, tk, p, e, end)
	case agent.EvBoot:
		var d evBoot
		detailOf(e, &d)
		rows := [][2]string{{tr("重启时间"), fullTime(e.TS)}}
		if d.PrevUptimeS > 0 {
			rows = append(rows, [2]string{tr("上次运行了"), humanDur(d.PrevUptimeS)})
		}
		if d.GapS > 0 {
			rows = append(rows, [2]string{tr("监控空档"), humanDur(d.GapS)})
		}
		if d.Unclean {
			rows = append(rows, [2]string{tr("异常重启"), tr("疑似：没有看到正常关机的迹象，可能是断电或系统崩溃")})
		} else {
			rows = append(rows, [2]string{tr("异常重启"), tr("否")})
		}
		facts(c, tk, "bf", rows)
	default:
		var d evStart
		rows := [][2]string{{tr("时间"), fullTime(e.TS)}}
		if detailOf(e, &d) && d.Scheduler != "" {
			rows = append(rows, [2]string{tr("调度方式"), schedulerName(d.Scheduler)})
		}
		facts(c, tk, "gf", rows)
	}
}

func sortedStrKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// routeTable lays the old path next to the new one, hop by hop; hops that differ are marked.
func (a *App) routeTable(c *ui.Context, tk *Tokens, p *agentLogPanel, d evRoute) {
	both := len(d.Old) > 0
	n := len(d.Hops)
	if both {
		n = max(len(d.Hops), len(d.Old))
		for _, h := range d.Old {
			n = max(n, h.N)
		}
	}
	for _, h := range d.Hops {
		n = max(n, h.N)
	}
	cell := func(h *evHop, changed bool, mark ui.Color) {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
			if h == nil {
				ui.Text(c, "—").FontSize(12).TextColor(tk.Faint)
				return
			}
			col := tk.Fg
			w := 400
			if h.IP == "*" || h.IP == "" {
				col = tk.Faint
			} else if changed {
				col, w = mark, 650
			}
			ui.Text(c, hopIPText(h.IP)).Font(fontMono).FontSize(11.5).TextColor(col).FontWeight(w).SingleLine()
			var sub []string
			if h.RTT != nil {
				sub = append(sub, fmt.Sprintf("%.1f ms", *h.RTT))
			}
			if g := p.geo[h.IP]; g != "" {
				sub = append(sub, g)
			}
			if len(sub) > 0 {
				ui.Text(c, strings.Join(sub, " · ")).FontSize(10.5).TextColor(tk.Muted).SingleLine()
			}
		})
	}
	ui.Column(c.Key("rtab")).Radius(8).Border(1, tk.Line).Clip().Children(func() {
		ui.Row(c).Padding(5, 8).Gap(8).Background(tk.Sunken).Children(func() {
			ui.Text(c, tr("跳")).FontSize(11).FontWeight(650).TextColor(tk.Muted).Width(24).Shrink(0)
			if both {
				ui.Text(c, tr("变化前")).FontSize(11).FontWeight(650).TextColor(tk.Muted).Grow(1).Basis(0)
				ui.Text(c, tr("变化后")).FontSize(11).FontWeight(650).TextColor(tk.Muted).Grow(1).Basis(0)
			} else {
				ui.Text(c, tr("节点")).FontSize(11).FontWeight(650).TextColor(tk.Muted).Grow(1).Basis(0)
			}
		})
		for i := 1; i <= n; i++ {
			nh, oh := hopAt(d.Hops, i), hopAt(d.Old, i)
			changed := both && hopChanged(oh, nh)
			row := ui.Row(c.Key(fmt.Sprintf("hop%d", i))).Padding(5, 8).Gap(8).AlignItems(ui.Start).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
			if changed {
				row.Background(tk.WarnWeak)
			}
			row.Children(func() {
				ui.Textf(c, "%d", i).FontSize(11.5).TextColor(tk.Muted).Width(24).Shrink(0).FontFeatures("tnum")
				if both {
					cell(oh, false, tk.Fg)
				}
				cell(nh, changed, tk.Warn)
			})
		}
	})
}

// thresholdBody: the numbers of an alert and, when the cache has the samples of that time, its curve.
func (a *App) thresholdBody(c *ui.Context, tk *Tokens, p *agentLogPanel, e agent.Event, end *agent.Event) {
	start, stop := e, end
	var th evThreshold
	detailOf(e, &th)
	var endD evThreshold
	if e.Kind == agent.EvThresholdEnd {
		endD = th
		start, stop = e, &e
	} else if end != nil {
		detailOf(*end, &endD)
	}
	thr := th.Threshold
	if thr == 0 {
		thr = endD.Threshold
	}
	rows := [][2]string{{tr("指标"), metricName(e.Target)}, {tr("阈值"), fmtMetric(e.Target, thr)}}
	if e.Kind == agent.EvThresholdStart {
		rows = append(rows, [2]string{tr("开始时的值"), fmtMetric(e.Target, th.Value)})
	}
	if endD.Peak > 0 {
		rows = append(rows, [2]string{tr("峰值"), fmtMetric(e.Target, endD.Peak)})
	}
	if endD.DurationS > 0 {
		rows = append(rows, [2]string{tr("持续"), humanDur(endD.DurationS)})
	}
	if e.Kind == agent.EvThresholdStart {
		rows = append(rows, [2]string{tr("开始"), fullTime(e.TS)})
		if stop != nil {
			rows = append(rows, [2]string{tr("回落"), fullTime(stop.TS)})
		} else {
			rows = append(rows, [2]string{tr("回落"), tr("尚未回落")})
		}
	} else {
		rows = append(rows, [2]string{tr("回落"), fullTime(e.TS)})
	}
	facts(c, tk, "tf", rows)

	// The curve: the samples from a little before the start to a little after the end (the host keeps 14 days).
	from := start.TS
	to := start.TS.Add(30 * time.Minute)
	switch {
	case e.Kind == agent.EvThresholdEnd:
		from = e.TS.Add(-time.Duration(endD.DurationS) * time.Second)
		to = e.TS
	case stop != nil:
		to = stop.TS
	}
	pad := max(to.Sub(from)/4, 10*time.Minute)
	if time.Since(from) > 14*24*time.Hour {
		para(c, tk, tr("这次告警已超过 14 天，没有保留当时的采样曲线。"))
		return
	}
	var pts []agent.SysPoint
	for _, s := range p.samples {
		if !s.TS.Before(from.Add(-pad)) && !s.TS.After(to.Add(pad)) {
			pts = append(pts, s)
		}
	}
	if len(pts) < 2 {
		para(c, tk, tr("缓存里没有这段时间的采样，画不出曲线。"))
		return
	}
	sysCurve(c, tk, pts, e.Target, thr, from, to)
}

func metricOf(s agent.SysPoint, m string) float64 {
	switch m {
	case "mem":
		return s.Mem
	case "disk":
		return s.Disk
	case "load":
		return s.Load
	}
	return s.CPU
}

// sysCurve is a small line of one metric with the threshold dashed and the alert's time shaded.
func sysCurve(c *ui.Context, tk *Tokens, pts []agent.SysPoint, metric string, thr float64, from, to time.Time) {
	top := 100.0
	if metric == "load" {
		top = max(thr*1.3, 0.5)
		for _, s := range pts {
			top = max(top, s.Load*1.1)
		}
	}
	t0, t1 := pts[0].TS, pts[len(pts)-1].TS
	span := float32(t1.Sub(t0).Seconds())
	if span <= 0 {
		span = 1
	}
	ui.Box(c.Key("curve")).Height(72).FillWidth().Radius(8).Background(tk.Sunken).Draw(func(p *ui.Painter, r ui.Rect) {
		pr := ui.Rect{X: r.X + 8, Y: r.Y + 8, W: r.W - 16, H: r.H - 16}
		fx := func(t time.Time) float32 {
			return min(max(float32(t.Sub(t0).Seconds())/span, 0), 1)
		}
		x0, x1 := chart.X(pr, fx(from)), chart.X(pr, fx(to))
		p.Fill(ui.Rect{X: x0, Y: pr.Y, W: max(x1-x0, 2), H: pr.H}, tk.Warn.Alpha(0.12), 0)
		if thr > 0 {
			ty := chart.Y(pr, float32(min(thr/top, 1)))
			p.StrokePath((&ui.Path{}).MoveTo(pr.X, ty).LineTo(pr.X+pr.W, ty).Dash(0, 4, 4), 1, tk.Warn.Alpha(0.8))
		}
		xs, ys := make([]float32, len(pts)), make([]float32, len(pts))
		for i, s := range pts {
			xs[i] = fx(s.TS)
			ys[i] = float32(min(max(metricOf(s, metric)/top, 0), 1))
		}
		p.StrokePath(chart.Line(pr, xs, ys, chart.CurveMonotone), 1.5, tk.Accent)
	})
}

// hostOpen says the host is one a side panel is about, so its card is marked: its detail, its history log, the
// assistant of that host (or of a selection holding it), the command run or network test on it, or the terminal tab
// shown beside the overview.
func (a *App) hostOpen(id string) bool {
	if a.detail == id || a.agt.log != nil && a.agt.log.id == id {
		return true
	}
	if p := a.ai; p != nil && p.scope.Kind != assistant.ScopeAll && slices.Contains(p.scope.IDs, id) {
		return true
	}
	if b := a.batch; b != nil && !b.minimized && slices.Contains(b.targets, id) {
		return true
	}
	if t := a.test; t != nil && slices.Contains(t.ids, id) {
		return true
	}
	if tw := a.terms; tw != nil && tw.docked && !tw.hidden && tw.active >= 0 && tw.active < len(tw.tabs) && tw.tabs[tw.active].serverID == id {
		return true
	}
	return false
}
