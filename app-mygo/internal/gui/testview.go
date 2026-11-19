package gui

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

var kindLabel = map[string]string{kindLatency: tr("延迟"), kindRoute: tr("回程路由"), kindSpeed: tr("下载"), kindBench: tr("基准"), kindRep: tr("IP 纯净度"), kindMedia: tr("流媒体解锁")}

// testSheet is the network-test sidebar (design: testSheet / liveTestHTML).
func (a *App) testSheet(c *ui.Context, tk *Tokens, width float32, docked bool) {
	p := a.test
	sub := ""
	if len(p.ids) == 1 {
		if s, ok := a.Core.Server(p.ids[0]); ok {
			sub = s.Alias
		}
	} else {
		sub = fmt.Sprintf(tr("%d 台"), len(p.ids))
	}
	a.sheetFrame(c, tk, "tests", width, docked, a.closeTest,
		func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, tr("网络测试")).FontWeight(650).FontSize(14).SingleLine()
				ui.Text(c, sub).FontSize(11.5).TextColor(tk.Muted).SingleLine()
			})
		}, nil,
		func() {
			if a.test == nil { // closed from the header this frame
				return
			}
			ui.Scroll(c).Grow(1).Basis(0).Children(func() {
				ui.Column(c).Padding(14).Gap(14).Children(func() {
					switch p.phase {
					case "run":
						a.testLive(c, tk, p)
					case "done":
						a.testDone(c, tk, p)
					default:
						a.testSetup(c, tk, p)
					}
				})
			})
			a.testFooter(c, tk, p)
		})
}

func (a *App) testFooter(c *ui.Context, tk *Tokens, p *testPanel) {
	ui.Row(c).Padding(10, 14).Gap(8).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		rs := p.results(p.focus)
		hasAny := rs.Lat != nil || len(rs.Routes) > 0 || rs.Speed != nil || rs.Bench != nil
		if p.phase != "run" && hasAny {
			if ui.Button(c, tr("分享")).Tooltip(tr("分享结果")).Clicked() {
				a.openShare(p, p.focus)
			}
		}
		switch p.phase {
		case "run":
			ui.PrimaryButton(c, tr("测试中…")).Grow(1).Disabled(true)
			if ui.Button(c, tr("取消")).Clicked() && p.cancel != nil {
				p.cancel()
			}
		case "done":
			if ui.PrimaryButton(c, tr("再测一次")).Grow(1).Clicked() {
				p.phase = "setup"
			}
		default:
			label := tr("开始测试")
			if len(p.ids) > 1 {
				label = fmt.Sprintf(tr("对 %d 台开始测试"), len(p.ids))
			}
			if ui.PrimaryButton(c, label).Grow(1).Clicked() {
				a.startTests(p)
			}
		}
	})
}

// checkRow is the design's .topt: a bordered option with a check box, a title and a line of consequences.
func checkRow(c *ui.Context, tk *Tokens, key, title, desc string, on *bool) ui.Element {
	row := ui.ButtonBase(c.Key("opt-"+key)).Row().AlignItems(ui.Start).Gap(10).Padding(9, 10).Radius(8).Border(1, tk.Line).Cursor(ui.CursorPointer)
	if *on {
		row.BorderColor(tk.Accent.Alpha(0.45))
	}
	row.Label(title)
	row.Children(func() {
		box := ui.Box(c).Size(16, 16).Radius(4).Margin(2, 0, 0, 0).Shrink(0).Center()
		if *on {
			box.Background(tk.Accent).Children(func() { ui.Icon(c, iCheck).FontSize(11).TextColor(tk.AccentFg) })
		} else {
			box.Border(1.5, tk.Line2)
		}
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, title).FontWeight(600).FontSize(13)
			ui.Text(c, desc).FontSize(11.5).TextColor(tk.Faint)
		})
	})
	if row.Clicked() {
		*on = !*on
	}
	return row
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	return u
}

// testSetup is the idle sidebar: what can run, what it will cost, and the last stored results.
func (a *App) testSetup(c *ui.Context, tk *Tokens, p *testPanel) {
	cfg := &p.cfg
	n := len(p.ids)
	if n > 1 {
		ui.Row(c).Wrap().Gap(6).Children(func() {
			for _, id := range p.ids {
				if s, ok := a.Core.Server(id); ok {
					ui.Text(c.Key(id), s.Alias).FontSize(12).Padding(2, 8).Radius(999).Background(tk.Sunken).TextColor(tk.Muted)
				}
			}
		})
	}
	section(c, tk, tr("测试项目"), func() {
		ui.Column(c).Gap(8).Children(func() {
			checkRow(c, tk, "lat", tr("延迟与丢包"), fmt.Sprintf(tr("本机 TCP 连接 SSH 端口 %d 次，不经跳板机"), cfg.Count), &cfg.Latency)
			checkRow(c, tk, "route", tr("回程路由"), fmt.Sprintf(tr("在服务器上到 %d 个节点（电信、联通、移动）各跑一次路由"), len(a.routeTargets())), &cfg.Route)
			speed := tr("未设置测速地址，请先到设置的「网络测试参数」页填写")
			if cfg.SpeedURL != "" {
				speed = fmt.Sprintf(tr("服务器从 %s 下载，约 %d 秒，最多 %d MB 流量"), hostOf(cfg.SpeedURL), cfg.SpeedSeconds, cfg.SpeedMaxMB)
			}
			checkRow(c, tk, "speed", tr("带宽测速"), speed, &cfg.Speed)
			checkRow(c, tk, "bench", tr("性能基准"), tr("CPU、磁盘和内存，约 1–2 分钟，期间负载升高"), &cfg.Bench)
			checkRow(c, tk, "rep", tr("IP 纯净度"), tr("把主机的公网 IP 发给第三方信誉服务；默认不勾选，也不会随其他测试自动运行"), &cfg.Rep)
			checkRow(c, tk, "media", tr("流媒体解锁"), tr("在主机上用 curl 访问各服务的公开页面，不登录、不注册；默认不勾选"), &cfg.Media)
		})
	})
	a.consent(c, tk, p)
	if p.err != "" {
		errorBox(c, tk, p.err)
	}
	if n == 1 {
		a.testResults(c, tk, p, p.ids[0])
	}
}

// consent says plainly what will happen, how much traffic it makes and what gets downloaded.
func (a *App) consent(c *ui.Context, tk *Tokens, p *testPanel) {
	cfg := &p.cfg
	n := len(p.ids)
	var lines []string
	if cfg.Latency {
		lines = append(lines, fmt.Sprintf(tr("延迟：从本机连接 %d 次，几乎没有流量。"), cfg.Count))
	}
	if cfg.Route {
		lines = append(lines, tr("路由：在服务器上运行 mtr / traceroute，每个节点只有几 KB 流量。"))
	}
	if cfg.Speed {
		lines = append(lines, fmt.Sprintf(tr("测速：每台服务器最多下载 %d MB（%s）。"), cfg.SpeedMaxMB, hostOf(cfg.SpeedURL)))
	}
	if cfg.Bench {
		lines = append(lines, tr("基准：写入并读回 256 MB 临时文件，测完删除；CPU 会满载一会儿。"))
	}
	if cfg.Rep {
		lines = append(lines, tr("IP 纯净度：主机的公网 IP 会发给设置里启用的第三方信誉服务，只发 IP，不发其他信息。"))
	}
	if cfg.Media {
		lines = append(lines, tr("流媒体：在主机上用 curl 访问各服务的公开页面，每项只有几 KB 流量，不登录、不注册。"))
	}
	if len(lines) == 0 {
		return
	}
	ui.Column(c.Key("consent")).Gap(6).Padding(10, 12).Radius(8).Background(tk.Sunken.Alpha(0.6)).Children(func() {
		head := tr("将要做什么")
		if n > 1 {
			head = fmt.Sprintf(tr("将要做什么（%d 台逐台进行）"), n)
		}
		ui.Text(c, head).FontSize(12).FontWeight(650)
		for i, l := range lines {
			ui.Text(c.Key(i), l).FontSize(11.5).TextColor(tk.Muted)
		}
		dl := tr("不会下载任何工具，也不会在服务器上安装软件。")
		if cfg.AllowDownload {
			dl = tr("服务器缺少路由工具时，会临时下载 nexttrace（约 10 MB）到临时目录，测完删除。")
		}
		ui.Text(c, dl).FontSize(11.5).TextColor(tk.Muted)
		if cfg.Route {
			checkRowSmall(c, tk, "dl", tr("允许下载 nexttrace（默认关闭）"), &cfg.AllowDownload)
		}
		for _, id := range p.ids {
			if s, ok := a.Core.Server(id); ok && s.JumpID != "" {
				ui.Text(c.Key("jump-"+id), s.Alias+tr(" 设了跳板机：延迟是本机直连的结果，未经跳板机。")).FontSize(11.5).TextColor(tk.Warn)
			}
		}
	})
}

func checkRowSmall(c *ui.Context, tk *Tokens, key, label string, on *bool) {
	row := ui.ButtonBase(c.Key("cs-"+key)).Row().AlignSelf(ui.Start).AlignItems(ui.Center).Gap(8).Padding(2, 0).Cursor(ui.CursorPointer).Label(label)
	row.Children(func() {
		box := ui.Box(c).Size(14, 14).Radius(4).Shrink(0).Center()
		if *on {
			box.Background(tk.Accent).Children(func() { ui.Icon(c, iCheck).FontSize(10).TextColor(tk.AccentFg) })
		} else {
			box.Border(1.5, tk.Line2)
		}
		ui.Text(c, label).FontSize(12)
	})
	if row.Clicked() {
		*on = !*on
	}
}

// ---- live ----

// liveRun is the server whose card is shown while running: the first one still working.
func (p *testPanel) liveRun() *serverRun {
	for _, id := range p.ids {
		if r := p.runs[id]; r != nil && r.stage != "done" && r.stage != "cancelled" && r.stage != "queued" {
			return r
		}
	}
	if r := p.runs[p.focus]; r != nil {
		return r
	}
	return p.runs[p.ids[0]]
}

func (a *App) testLive(c *ui.Context, tk *Tokens, p *testPanel) {
	if len(p.ids) > 1 {
		a.queueList(c, tk, p)
	}
	if p.cardRun { // only IP purity / streaming: the cards stay where they are and show the progress themselves
		a.testResults(c, tk, p, p.focus)
		return
	}
	r := p.liveRun()
	if r == nil {
		return
	}
	a.liveCard(c, tk, p, r)
}

// queueList is the multi-server queue with each server's state.
func (a *App) queueList(c *ui.Context, tk *Tokens, p *testPanel) {
	ui.Column(c.Key("queue")).Radius(10).Border(1, tk.Line).Clip().Children(func() {
		for i, id := range p.ids {
			r := p.runs[id]
			s, _ := a.Core.Server(id)
			row := ui.Row(c.Key(id)).Padding(8, 12).Gap(10)
			if i > 0 {
				row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
			}
			row.Children(func() {
				ui.Text(c, s.Alias).FontWeight(600).Grow(1).MinWidth(0).SingleLine()
				st, col, weak := tr("排队中"), tk.Faint, tk.Sunken
				if r != nil {
					switch r.stage {
					case "done":
						st, col, weak = tr("完成"), tk.OK, tk.OKWeak
					case "cancelled":
						st, col, weak = tr("已取消"), tk.Faint, tk.Sunken
					case "queued":
					default:
						st, col, weak = tr("正在测")+kindLabel[r.stage], tk.Accent, tk.AccentWeak
					}
				}
				ui.Text(c, st).FontSize(11).FontWeight(600).Padding(1, 8).Radius(999).Background(weak).TextColor(col)
			})
		}
	})
}

// liveCard is one server's running test: steps, the running step's line, pings, throughput, numbers and hops.
func (a *App) liveCard(c *ui.Context, tk *Tokens, p *testPanel, r *serverRun) {
	now := c.Now()
	card := ui.Column(c.Key("live-"+r.id)).Gap(12).Padding(12).Radius(12).Border(1, tk.Line).Background(tk.Panel)
	card.Children(func() {
		a.stepsRow(c, tk, r)
		switch r.stage {
		case kindRep:
			a.repRunBlock(c, tk, r)
		case kindMedia:
			a.mediaRunBlock(c, tk, p, r)
		default:
			a.liveStatus(c, tk, p, r, now)
		}
		if len(r.pings) > 0 && r.stage != kindSpeed {
			pingBars(c, tk, r.pings)
		}
		if len(r.live) > 0 {
			throughput(c, tk, r.live)
		}
		if slices.Contains(r.steps, kindLatency) || slices.Contains(r.steps, kindSpeed) {
			a.liveSummary(c, tk, r)
		}
		if r.stage == kindRoute || r.stage == kindSpeed || r.stage == kindBench || r.stage == kindRep || r.stage == kindMedia || r.stage == "done" {
			a.liveHops(c, tk, r, now)
		}
		for k, m := range r.errs {
			errorBox(c, tk, kindLabel[k]+tr("：")+m)
		}
	})
}

// liveStatus is the running step in one line (spinner, what and how far, elapsed time) over a thin bar when the
// step's progress is known. It replaced a speedometer dial that repeated the numbers of the summary below.
func (a *App) liveStatus(c *ui.Context, tk *Tokens, p *testPanel, r *serverRun, now time.Time) {
	caption, frac := kindLabel[r.stage], float32(-1) // frac < 0: no bar
	switch r.stage {
	case kindLatency:
		n, total := len(r.pings)+r.lost, max(p.runCfg.Count, 1)
		caption, frac = fmt.Sprintf(tr("延迟 · %d/%d"), n, total), float32(n)/float32(total)
	case kindRoute:
		total := max(r.routeN, len(r.routes), 1)
		caption, frac = fmt.Sprintf(tr("回程路由 · %d/%d"), len(r.routes), total), float32(len(r.routes))/float32(total)
	case kindSpeed:
		caption = tr("下载")
		if n := len(r.live); n > 0 {
			caption = fmt.Sprintf(tr("下载 · %.0f Mbps"), r.live[n-1])
		}
		if secs := p.runCfg.SpeedSeconds; secs > 0 {
			frac = min(float32(now.Sub(r.stageAt).Seconds())/float32(secs), 0.98)
		}
	case kindBench:
		caption = tr("性能基准 · 约 1–2 分钟")
	case "queued":
		caption = tr("排队中")
	case "done":
		caption = tr("完成")
	case "cancelled":
		caption = tr("已取消")
	}
	running := r.stage != "done" && r.stage != "cancelled" && r.stage != "queued"
	ui.Column(c.Key("lstatus")).Gap(7).Children(func() {
		ui.Row(c.Key("lstatus-row")).Gap(8).AlignItems(ui.Center).Label(caption).Children(func() {
			switch {
			case running:
				ui.Spinner(c).Size(13, 13).Shrink(0)
			case r.stage == "done":
				ui.Icon(c, iCheck).FontSize(13).TextColor(tk.OK).Shrink(0)
			}
			ui.Text(c.Key("lstatus-t"), caption).FontSize(12.5).FontWeight(600).FontFeatures("tnum").
				Grow(1).MinWidth(0).SingleLine()
			if running && !r.stageAt.IsZero() {
				secs := int(now.Sub(r.stageAt).Seconds())
				ui.Text(c.Key("lstatus-s"), fmt.Sprintf(tr("%d 秒"), secs)).FontSize(11.5).Font(fontMono).FontFeatures("tnum").
					TextColor(tk.Faint).Shrink(0)
				c.After(time.Second - now.Sub(r.stageAt)%time.Second)
			}
		})
		if running && frac >= 0 {
			box := ui.Box(c.Key("lstatus-bar-" + r.stage)).Height(3).FillWidth().Radius(2).Background(tk.Sunken)
			v := box.AnimateTo("v", min(max(frac, 0), 1), ui.Animation{Duration: motion.ms("progress"), Ease: ease()})
			box.Draw(func(pt *ui.Painter, rc ui.Rect) {
				pt.Clip(rc, 2, func() { pt.Fill(ui.Rect{X: rc.X, Y: rc.Y, W: rc.W * v, H: rc.H}, tk.Accent, 0) })
			})
		}
	})
}

func (a *App) stepsRow(c *ui.Context, tk *Tokens, r *serverRun) {
	ui.Row(c.Key("steps")).Gap(6).AlignItems(ui.Center).Children(func() {
		for i, k := range r.steps {
			if i > 0 {
				ui.Box(c.Key("l" + k)).Grow(1).Height(1).MinWidth(6).Background(tk.Line)
			}
			done := r.done[k] || r.stage == "done"
			act := r.stage == k
			dot := ui.Box(c.Key("d"+k)).Size(17, 17).Radius(9).Center().Shrink(0)
			col := tk.Faint
			switch {
			case done:
				dot.Background(tk.OK)
				col = tk.OK
			case act:
				dot.Border(1.5, tk.Accent).Shadow(0, 0, 0, 3, tk.AccentWeak)
				col = tk.Fg
			default:
				dot.Border(1.5, tk.Line2)
			}
			dot.Children(func() {
				if done {
					ui.Icon(c, iCheck).FontSize(10).TextColor(tk.Panel)
				} else {
					ui.Textf(c, "%d", i+1).FontSize(10).Font(fontMono).TextColor(map[bool]ui.Color{true: tk.Accent, false: tk.Faint}[act])
				}
			})
			t := ui.Text(c.Key("t"+k), kindLabel[k]).FontSize(11.5).TextColor(col).Shrink(0)
			if act {
				t.FontWeight(600)
			}
		}
	})
}

func (a *App) liveSummary(c *ui.Context, tk *Tokens, r *serverRun) {
	avg, have := 0.0, len(r.pings) > 0
	for _, v := range r.pings {
		avg += v
	}
	if have {
		avg /= float64(len(r.pings))
	}
	lost := fmt.Sprintf("%d / %d", r.lost, r.lost+len(r.pings))
	if r.lat != nil {
		avg, have = r.lat.Avg, true
		lost = fmt.Sprintf("%d / %d", r.lat.Lost, r.lat.Sent)
	}
	down := "—"
	switch {
	case r.speed != nil:
		down = fmt.Sprintf("%.0f Mbps", r.speed.Mbps)
	case len(r.live) > 0:
		down = fmt.Sprintf("%.0f Mbps", r.live[len(r.live)-1])
	}
	lat := "—"
	if have {
		lat = fmt.Sprintf("%.1f ms", avg)
	}
	ui.Row(c.Key("sum")).Radius(9).Border(1, tk.Line).Clip().Children(func() {
		cell := func(i int, key, label, val string, col ui.Color) {
			cl := ui.Column(c.Key(key)).Grow(1).Basis(0).Padding(7, 10).Gap(1)
			if i > 0 {
				cl.BorderWidth(0, 0, 0, 1).BorderColor(tk.Line)
			}
			cl.Children(func() {
				ui.Text(c, label).FontSize(11).TextColor(tk.Faint)
				ui.Text(c.Key("v"+key), val).FontSize(15).FontWeight(600).Font(fontMono).FontFeatures("tnum").TextColor(col).
					ContentTransition(ui.ContentTransition{Numeric: true})
			})
		}
		cell(0, "lat", tr("延迟"), lat, tk.Fg)
		cell(1, "loss", tr("丢包"), lost, tk.Fg)
		cell(2, "down", tr("下载"), down, tk.Accent)
	})
}

// liveHops shows the newest route's hops appearing one by one (hopStep apart) and the earlier verdicts.
func (a *App) liveHops(c *ui.Context, tk *Tokens, r *serverRun, now time.Time) {
	if len(r.routes) == 0 {
		return
	}
	ui.Column(c.Key("lhops")).Gap(0).Children(func() {
		for i := range r.routes[:len(r.routes)-1] {
			rt := r.routes[i]
			ui.Row(c.Key("v"+rt.Carrier)).Gap(8).Padding(4, 0).Children(func() {
				ui.Icon(c, iCheck).FontSize(12).TextColor(tk.OK)
				ui.Text(c, rt.Name+"  "+rt.Verdict).FontSize(11.5).TextColor(tk.Muted).SingleLine().MinWidth(0)
			})
		}
		rt := r.routes[len(r.routes)-1]
		hops, omitted := trimHops(rt.Hops)
		shown := r.hopsShown(now)
		if shown < len(hops) {
			c.After(hopStep)
		}
		ui.Text(c.Key("hl"), rt.Name).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).Padding(2, 0)
		for i := 0; i < shown; i++ {
			hopRow(c, tk, hops[i], i == shown-1 && shown < len(hops))
		}
		if shown >= len(hops) {
			omittedNote(c, tk, len(hops), omitted)
			if rt.Verdict != "" {
				verdictBox(c, tk, rt)
			}
		}
	})
}

// omittedNote is the faint line under a trace whose trailing no-reply hops were cut by trimHops.
func omittedNote(c *ui.Context, tk *Tokens, kept, omitted int) {
	if omitted == 0 {
		return
	}
	msg := fmt.Sprintf(tr("之后 %d 跳无响应，已省略"), omitted)
	if kept == 0 {
		msg = fmt.Sprintf(tr("%d 跳都无响应"), omitted)
	}
	ui.Text(c.Key("hops-omitted"), msg).FontSize(11.5).TextColor(tk.Faint).Padding(5, 2).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
}

func verdictBox(c *ui.Context, tk *Tokens, rt routeRes) {
	ui.Row(c.Key("verdict")).Gap(8).Padding(9, 11).Radius(8).Background(tk.OKWeak).AlignItems(ui.Start).Margin(6, 0, 0, 0).Children(func() {
		ui.Icon(c, iShield).FontSize(16).TextColor(tk.OK).Shrink(0)
		ui.Text(c, rt.Verdict).FontSize(12.5).Grow(1).MinWidth(0)
	})
}

// hopRow is one hop with its ASN label; the newest hop of a running route keeps a pulsing end on the rail.
func hopRow(c *ui.Context, tk *Tokens, h hopRes, last bool) {
	row := ui.Row(c.Key(fmt.Sprintf("hop%d", h.N))).Gap(8).Padding(5, 2).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).AlignItems(ui.Center)
	entered := ui.Local(row, "in", func() bool { return false })
	pose := ui.Pose{}
	if !*entered {
		hi := motion.from("hopIn")
		pose, *entered = ui.Pose{X: hi.X, Fade: 1}, true
		c.Invalidate()
	}
	row.AnimatePose(pose, ui.Animation{Duration: motion.ms("hopIn"), Ease: ease()})
	row.Children(func() {
		dot := ui.Box(c).Size(7, 7).Radius(4).Shrink(0).Background(tk.Line2)
		if last {
			dot.Background(tk.Accent)
		}
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ip := h.IP
			if ip == "" {
				ip = "*"
			}
			ui.Text(c, ip).Font(fontMono).FontSize(12).SingleLine()
			switch {
			case h.Loc != "":
				ui.Text(c, h.Loc).FontSize(11).TextColor(tk.Faint).SingleLine()
			case h.IP == "" && h.RTT <= 0:
				ui.Text(c, tr("无响应")).FontSize(11).TextColor(tk.Faint).SingleLine()
			}
		})
		tagChip(c, tk, h)
		rtt := "—"
		if h.RTT > 0 {
			rtt = fmt.Sprintf("%.1f ms", h.RTT)
		}
		ui.Text(c, rtt).Font(fontMono).FontSize(11.5).FontFeatures("tnum").Width(58).TextAlign(ui.End).Shrink(0)
	})
}

// tagChip shows the ASN label of a hop in the design's colours.
func tagChip(c *ui.Context, tk *Tokens, h hopRes) {
	label := h.Tag
	if label == "" {
		label = h.ASN
	}
	if label == "" {
		return
	}
	t := ui.Text(c, label).FontSize(10.5).FontWeight(600).Font(fontMono).Padding(1, 5).Radius(4).Shrink(0).SingleLine()
	switch h.TagKind {
	case "cn2":
		t.Background(tk.OKWeak).TextColor(tk.OK)
	case "ct":
		t.Background(tk.AccentWeak).TextColor(tk.Accent)
	case "cu":
		t.Background(tk.WarnWeak).TextColor(tk.Warn)
	case "cm":
		t.Background(tk.Sunken).TextColor(tk.Muted).Border(1, tk.Line)
	default:
		t.TextColor(tk.Faint).Border(1, tk.Line)
	}
}

// pingBars are the latency probes as small bars; slow ones turn warm.
func pingBars(c *ui.Context, tk *Tokens, v []float64) ui.Element {
	return ui.Box(c.Key("pings")).Height(26).FillWidth().Draw(func(p *ui.Painter, r ui.Rect) {
		lo, hi := v[0], v[0]
		sum := 0.0
		for _, x := range v {
			lo, hi = min(lo, x), max(hi, x)
			sum += x
		}
		avg := sum / float64(len(v))
		span := max(hi-lo, 1)
		const bw, gap = 7, 3
		x0 := r.X + r.W/2 - float32(len(v))*(bw+gap)/2
		for i, x := range v {
			h := float32((x-lo)/span)*20 + 3
			col := tk.Accent.Alpha(0.8)
			if x > avg*1.12 && x > lo+span*0.5 {
				col = tk.Warn
			}
			p.Fill(ui.Rect{X: x0 + float32(i)*(bw+gap), Y: r.Y + r.H - h, W: bw, H: h}, col, 2)
		}
	})
}

// throughput is the live download curve (paint only; the samples are replaced once a second).
func throughput(c *ui.Context, tk *Tokens, v []float64) ui.Element {
	return ui.Box(c.Key("tput")).Height(56).FillWidth().Draw(func(p *ui.Painter, r ui.Rect) {
		hi := 100.0
		for _, x := range v {
			hi = max(hi, x*1.15)
		}
		n := max(len(v), 12)
		xs, ys := make([]float32, len(v)), make([]float32, len(v))
		for i, x := range v {
			xs[i] = float32(i) / float32(n-1)
			ys[i] = float32(x / hi)
		}
		if len(v) == 1 {
			xs, ys = append(xs, 0.04), append(ys, ys[0])
		}
		p.FillPathGradient(chart.Area(r, xs, nil, ys, chart.CurveMonotone), ui.LinearGradient{Angle: 180,
			Stops: []ui.GradientStop{{Color: tk.Accent.Alpha(0.3), At: 0}, {Color: tk.Accent.Alpha(0), At: 1}}})
		p.StrokePath(chart.Line(r, xs, ys, chart.CurveMonotone), 1.6, tk.Accent)
	})
}

// ---- results ----

func (a *App) testDone(c *ui.Context, tk *Tokens, p *testPanel) {
	if len(p.ids) > 1 {
		a.summaryTable(c, tk, p)
	}
	// A server that failed or was cancelled shows why.
	if r := p.runs[p.focus]; r != nil {
		for k, m := range r.errs {
			if k == kindRep || k == kindMedia { // their cards say so
				continue
			}
			errorBox(c, tk, kindLabel[k]+tr("失败：")+m)
		}
		if r.stage == "cancelled" {
			ui.Text(c, tr("这台的测试被取消，下面是已完成的部分。")).FontSize(12).TextColor(tk.Muted)
		}
	}
	a.testResults(c, tk, p, p.focus)
}

// summaryTable is the multi-server result: one row per server, click to see its full result below.
func (a *App) summaryTable(c *ui.Context, tk *Tokens, p *testPanel) {
	ui.Column(c.Key("sumtbl")).Radius(10).Border(1, tk.Line).Clip().Children(func() {
		ui.Row(c).Padding(6, 12).Gap(8).Background(tk.Sunken.Alpha(0.5)).FontSize(11).TextColor(tk.Faint).Children(func() {
			ui.Text(c, tr("服务器")).Grow(1).Basis(0)
			ui.Text(c, tr("延迟")).Width(54).TextAlign(ui.End)
			ui.Text(c, tr("丢包")).Width(44).TextAlign(ui.End)
			ui.Text(c, tr("下载")).Width(62).TextAlign(ui.End)
		})
		for _, id := range p.ids {
			s, _ := a.Core.Server(id)
			rs := p.results(id)
			r := p.runs[id]
			row := ui.Row(c.Key(id)).Padding(8, 12).Gap(8).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Cursor(ui.CursorPointer).Label(tr("查看 ") + s.Alias + tr(" 的结果"))
			if id == p.focus {
				row.Background(tk.AccentWeak)
			}
			row.Children(func() {
				ui.Text(c, s.Alias).FontWeight(600).Grow(1).Basis(0).MinWidth(0).SingleLine()
				lat, loss, down := "—", "—", "—"
				if rs.Lat != nil {
					lat, loss = fmt.Sprintf("%.1f", rs.Lat.Avg), fmt.Sprintf("%d/%d", rs.Lat.Lost, rs.Lat.Sent)
				}
				if rs.Speed != nil {
					down = fmt.Sprintf("%.0f", rs.Speed.Mbps)
				}
				if r != nil && r.stage == "cancelled" && rs.Lat == nil {
					lat = tr("取消")
				}
				m := func(w float32, s string) {
					ui.Text(c, s).Width(w).TextAlign(ui.End).Font(fontMono).FontSize(12).FontFeatures("tnum")
				}
				m(54, lat)
				m(44, loss)
				m(62, down)
			})
			if row.Clicked() {
				p.focus, p.tab = id, 0
				a.loadHistory(p, id)
			}
		}
	})
}

// testResults is one server's result: route tabs with verdict and hops, latency, speed, benchmark,
// the comparison with the previous run and the history.
func (a *App) testResults(c *ui.Context, tk *Tokens, p *testPanel, id string) {
	rs := p.results(id)
	// After a run only what that run tested is its result; the other kinds' newest stored results stay on the page
	// but folded and marked as earlier ones, so they cannot be taken for something the run just did.
	done := p.phase == "done"
	block := func(kind string, ran bool, name string, at time.Time, body func()) {
		if done && !ran {
			a.prevBlock(c, tk, p, kind, name, at, body)
			return
		}
		section(c, tk, name+" · "+clock(at), body)
	}
	if rs.Lat != nil {
		block(kindLatency, p.runCfg.Latency, tr("延迟与丢包"), rs.Lat.At, func() {
			kvList(c, tk, [][2]string{
				{tr("本机 → 服务器"), fmt.Sprintf("%.1f ms", rs.Lat.Avg)},
				{tr("最小 / 最大"), fmt.Sprintf("%.1f / %.1f ms", rs.Lat.Min, rs.Lat.Max)},
				{tr("抖动"), fmt.Sprintf("%.1f ms", rs.Lat.Jitter)},
				{tr("丢包"), fmt.Sprintf("%d / %d", rs.Lat.Lost, rs.Lat.Sent)},
			})
		})
	}
	// Fixed order, the one of the setup list: 延迟, 回程路由, 测速, 基准, IP 纯净度, 流媒体.
	if len(rs.Routes) > 0 || (p.runCfg.Route && done) {
		a.routeResult(c, tk, p, rs, done && !p.runCfg.Route)
	}
	if rs.Speed != nil {
		block(kindSpeed, p.runCfg.Speed, tr("测速"), rs.Speed.At, func() {
			kvList(c, tk, [][2]string{
				{tr("下载"), fmt.Sprintf("%.0f Mbps", rs.Speed.Mbps)},
				{tr("测速点"), hostOf(rs.Speed.URL)},
				{tr("用时 / 流量"), fmt.Sprintf(tr("%.0f 秒 / %s"), rs.Speed.Seconds, bytesH(rs.Speed.Bytes))},
			})
		})
	}
	if rs.Bench != nil {
		block(kindBench, p.runCfg.Bench, tr("性能基准"), rs.Bench.At, func() {
			kvList(c, tk, [][2]string{
				{tr("CPU 单核 / 多核"), fmt.Sprintf("%d / %d", rs.Bench.CPUSingle, rs.Bench.CPUMulti)},
				{tr("磁盘顺序写 / 读"), fmt.Sprintf("%.0f / %.0f MB/s", rs.Bench.DiskWrite, rs.Bench.DiskRead)},
				{tr("磁盘 4K"), orDash(rs.Bench.Disk4K)},
				{tr("内存"), fmt.Sprintf("%.0f MB/s", rs.Bench.MemMBps)},
			})
		})
	}
	if len(p.ids) == 1 || p.phase == "done" {
		a.repCard(c, tk, p, rs)
		a.mediaCard(c, tk, p, rs)
	}
	if r := p.runs[id]; r != nil && p.phase == "done" {
		a.compareCard(c, tk, rs, r.prev)
	}
	a.historyBlock(c, tk, p, id)
}

func clock(t time.Time) string {
	if t.IsZero() {
		return tr("刚刚")
	}
	now := time.Now()
	switch {
	case t.Format("2006-01-02") == now.Format("2006-01-02"):
		return tr("今天 ") + t.Format("15:04")
	case t.Format("2006-01-02") == now.AddDate(0, 0, -1).Format("2006-01-02"):
		return tr("昨天 ") + t.Format("15:04")
	}
	return t.Format("01/02 15:04")
}

func kvList(c *ui.Context, tk *Tokens, rows [][2]string) { kvListLinks(c, tk, rows) }

// kvLink is a link at the end of one row of a kvList; Click nil shows it but does nothing (Tip says why).
type kvLink struct {
	Row   int
	Text  string
	Tip   string
	Click func()
}

// kvListLinks is kvList whose rows may end with a link in the accent color, the way a row of text offers one step.
func kvListLinks(c *ui.Context, tk *Tokens, rows [][2]string, links ...kvLink) {
	ui.Column(c).Radius(8).Border(1, tk.Line).Clip().Children(func() {
		for i, r := range rows {
			row := ui.Row(c.Key(r[0])).Padding(7, 10).Gap(10).AlignItems(ui.Center)
			if i > 0 {
				row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
			}
			row.Children(func() {
				ui.Text(c, r[0]).FontSize(12).TextColor(tk.Muted).Grow(1).Basis(0)
				ui.Text(c, r[1]).FontSize(12).Font(fontMono).FontFeatures("tnum").Selectable()
				for _, l := range links {
					if l.Row == i {
						rowLink(c, tk, l)
					}
				}
			})
		}
	})
}

// rowLink is the link of a kvList row: text in the accent color that opens something, faint when there is nothing to open.
func rowLink(c *ui.Context, tk *Tokens, l kvLink) {
	b := ui.ButtonBase(c.Key("rowlink-" + l.Text)).Row().AlignItems(ui.Center).Shrink(0).Label(l.Text)
	col := tk.Faint
	if l.Click != nil {
		col = tk.Accent
		b.Cursor(ui.CursorPointer)
	}
	if l.Tip != "" {
		b.Tooltip(l.Tip)
	}
	b.Children(func() { ui.Text(c, l.Text).FontSize(12).FontWeight(500).TextColor(col).SingleLine() })
	if b.Clicked() && l.Click != nil {
		l.Click()
	}
}

// routeResult: carrier tabs, the verdict sentence and the hops.
// prevBlock is a result from an earlier run: one folded line "name · 上次结果 time（本次未测）", unfolded on click.
func (a *App) prevBlock(c *ui.Context, tk *Tokens, p *testPanel, kind, name string, at time.Time, body func()) {
	ui.Column(c.Key("prevblk-" + kind)).Gap(8).Children(func() {
		title := fmt.Sprintf(tr("%s · 上次结果 %s（本次未测）"), name, clock(at))
		head := ui.ButtonBase(c.Key("prevhd-" + kind)).Row().Gap(6).AlignSelf(ui.Start).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(title)
		head.Children(func() {
			ic := iChev
			if p.prevOpen[kind] {
				ic = iDown
			}
			ui.Icon(c, ic).FontSize(12).TextColor(tk.Faint)
			ui.Text(c, title).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).MinWidth(0)
		})
		if head.Clicked() {
			p.prevOpen[kind] = !p.prevOpen[kind]
		}
		if p.prevOpen[kind] {
			body()
		}
	})
}

func (a *App) routeResult(c *ui.Context, tk *Tokens, p *testPanel, rs *resultSet, earlier bool) {
	cur := carrierOrder[min(max(p.tab, 0), 2)]
	rt := rs.Routes[cur]
	when := ""
	if rt != nil {
		when = " · " + clock(rt.At)
	}
	wrap := func(body func()) { section(c, tk, tr("回程路由")+when, body) }
	if earlier {
		var at time.Time
		for _, r := range rs.Routes {
			if r.At.After(at) {
				at = r.At
			}
		}
		wrap = func(body func()) { a.prevBlock(c, tk, p, kindRoute, tr("回程路由"), at, body) }
	}
	wrap(func() {
		ui.Segmented(c, &p.tab, tr("电信"), tr("联通"), tr("移动")).FillEqually()
		cur = carrierOrder[min(max(p.tab, 0), 2)]
		rt = rs.Routes[cur]
		switch {
		case rt == nil:
			ui.Text(c, tr("还没有")+carrierName[cur]+tr("线路的结果。")).FontSize(12).TextColor(tk.Muted)
		case rt.Tool == "none":
			ui.Column(c).Padding(9, 11).Radius(8).Background(tk.WarnWeak).Gap(2).Children(func() {
				ui.Text(c, tr("服务器上没有路由工具")).FontWeight(600).FontSize(12.5).TextColor(tk.Warn)
				ui.Text(c, tr("需要 mtr、traceroute 或 tracepath 之一。可以在测试前勾选「允许下载 nexttrace」，会临时下载并在测完后删除。")).FontSize(11.5).TextColor(tk.Muted)
			})
		default:
			if rt.Verdict != "" {
				verdictBox(c, tk, *rt)
			}
			ui.Column(c.Key("hops-" + cur)).Children(func() {
				hops, omitted := trimHops(rt.Hops)
				for _, h := range hops {
					hopRow(c, tk, h, false)
				}
				omittedNote(c, tk, len(hops), omitted)
			})
		}
	})
}

// compareCard lists the change against the previous result of the same kind.
func (a *App) compareCard(c *ui.Context, tk *Tokens, cur, prev *resultSet) {
	if prev == nil {
		return
	}
	type row struct {
		label    string
		now, old string
		pct      float64
		better   bool
	}
	var rows []row
	if cur.Lat != nil && prev.Lat != nil && cur.Lat != prev.Lat {
		if p, ok := change(cur.Lat.Avg, prev.Lat.Avg); ok {
			rows = append(rows, row{tr("延迟"), fmt.Sprintf("%.1f ms", cur.Lat.Avg), fmt.Sprintf("%.1f ms", prev.Lat.Avg), p, p <= 0})
		}
	}
	if cur.Speed != nil && prev.Speed != nil && cur.Speed != prev.Speed {
		if p, ok := change(cur.Speed.Mbps, prev.Speed.Mbps); ok {
			rows = append(rows, row{tr("下载"), fmt.Sprintf("%.0f Mbps", cur.Speed.Mbps), fmt.Sprintf("%.0f Mbps", prev.Speed.Mbps), p, p >= 0})
		}
	}
	if cur.Bench != nil && prev.Bench != nil && cur.Bench != prev.Bench {
		if p, ok := change(float64(cur.Bench.CPUSingle), float64(prev.Bench.CPUSingle)); ok {
			rows = append(rows, row{tr("CPU 单核"), fmt.Sprint(cur.Bench.CPUSingle), fmt.Sprint(prev.Bench.CPUSingle), p, p >= 0})
		}
	}
	if len(rows) == 0 {
		return
	}
	section(c, tk, tr("与上次对比"), func() {
		ui.Column(c.Key("cmp")).Radius(8).Border(1, tk.Line).Clip().Children(func() {
			for i, r := range rows {
				row := ui.Row(c.Key(r.label)).Padding(7, 10).Gap(8)
				if i > 0 {
					row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
				}
				row.Children(func() {
					ui.Text(c, r.label).FontSize(12).TextColor(tk.Muted).Width(64).Shrink(0)
					ui.Text(c, r.now+tr("（上次 ")+r.old+tr("）")).FontSize(12).Font(fontMono).Grow(1).Basis(0).MinWidth(0).SingleLine()
					col, arrow := tk.Faint, ""
					switch {
					case r.pct > 0.05:
						arrow = "▲ "
					case r.pct < -0.05:
						arrow = "▼ "
					}
					if arrow != "" {
						col = tk.Bad
						if r.better {
							col = tk.OK
						}
					}
					ui.Text(c, arrow+fmtPct(r.pct)).FontSize(12).FontWeight(600).TextColor(col).Font(fontMono).Shrink(0)
				})
			}
		})
	})
}

// historyBlock is the collapsible list of earlier runs.
func (a *App) historyBlock(c *ui.Context, tk *Tokens, p *testPanel, id string) {
	ui.Column(c.Key("hist")).Gap(6).Children(func() {
		head := ui.ButtonBase(c.Key("histbtn")).Row().Gap(6).AlignSelf(ui.Start).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tr("历史"))
		head.Children(func() {
			ic := iChev
			if p.hist {
				ic = iDown
			}
			ui.Icon(c, ic).FontSize(12).TextColor(tk.Faint)
			ui.Text(c, tr("历史记录")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
		})
		if head.Clicked() {
			p.hist = !p.hist
			if p.hist {
				a.loadHistory(p, id)
			}
		}
		if !p.hist {
			return
		}
		recs := p.recs[id]
		if len(recs) == 0 {
			ui.Text(c, tr("还没有历史记录。")).FontSize(12).TextColor(tk.Muted)
			return
		}
		ui.Column(c).Radius(8).Border(1, tk.Line).Clip().Children(func() {
			for i, rec := range recs {
				row := ui.Row(c.Key(fmt.Sprintf("h%d", i))).Padding(7, 10).Gap(8)
				if i > 0 {
					row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
				}
				row.Children(func() {
					ui.Text(c, rec.At.Format("01/02 15:04")).FontSize(11.5).Font(fontMono).TextColor(tk.Faint).Shrink(0)
					ui.Text(c, kindName(rec.Kind)).FontSize(12).Width(56).Shrink(0)
					ui.Text(c, recordSummary(rec)).FontSize(12).Font(fontMono).Grow(1).Basis(0).MinWidth(0).SingleLine()
				})
			}
		})
	})
}

func kindName(k string) string {
	return map[string]string{kindLatency: tr("延迟"), kindRoute: tr("路由"), kindSpeed: tr("测速"), kindBench: tr("基准"), kindRep: tr("IP 纯净度"), kindMedia: tr("流媒体")}[k]
}

func recordSummary(r testRecord) string {
	switch {
	case r.Lat != nil:
		return fmt.Sprintf(tr("%.1f ms · 丢包 %d/%d"), r.Lat.Avg, r.Lat.Lost, r.Lat.Sent)
	case r.Route != nil:
		return strings.TrimSpace(r.Route.Name + " " + r.Route.Verdict)
	case r.Speed != nil:
		return fmt.Sprintf("%.0f Mbps", r.Speed.Mbps)
	case r.Bench != nil:
		return fmt.Sprintf(tr("单核 %d · 多核 %d"), r.Bench.CPUSingle, r.Bench.CPUMulti)
	case r.Rep != nil:
		lv, _, _, _ := levelStyle(&Tokens{}, r.Rep.Level)
		return fmt.Sprintf(tr("IPv%d 信誉 %d · %s · %s"), r.Rep.Version, r.Rep.Score, lv, repNatureLabel(r.Rep))
	case r.Media != nil:
		cnt := r.Media.Summary
		if len(r.Media.Items) > 0 {
			cnt = mediaCount(r.Media.Items)
		}
		return fmt.Sprintf(tr("IPv%d 解锁 %d · 部分 %d · 不可用 %d · 失败 %d"), r.Media.Version, cnt.Unlocked, cnt.Partial, cnt.Blocked, cnt.Failed)
	}
	return ""
}
