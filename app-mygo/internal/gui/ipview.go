package gui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// The IP purity card and the streaming-unlock card of the network-test sidebar.

// badge is a pill with an icon and a word: state is never told by colour alone.
func badge(c *ui.Context, key string, svg *ui.SVG, text string, fg, bg ui.Color) {
	ui.Row(c.Key(key)).Gap(4).Padding(1, 7).Radius(999).Background(bg).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, svg).FontSize(11).TextColor(fg)
		ui.Text(c, text).FontSize(11).FontWeight(600).TextColor(fg).SingleLine()
	})
}

func levelStyle(tk *Tokens, level string) (label string, fg, bg ui.Color, svg *ui.SVG) {
	switch level {
	case "clean":
		return tr("干净"), tk.OK, tk.OKWeak, iCheck
	case "fair":
		return tr("一般"), tk.Accent, tk.AccentWeak, iInfo
	case "risky":
		return tr("有风险"), tk.Warn, tk.WarnWeak, iInfo
	case "bad":
		return tr("较差"), tk.Bad, tk.BadWeak, iX
	}
	return tr("未知"), tk.Faint, tk.Sunken, iMore
}

func ipKindLabel(k string) string {
	switch k {
	case "idc":
		return tr("数据中心")
	case "residential":
		return tr("住宅")
	case "mobile":
		return tr("移动网络")
	case "business":
		return tr("商业")
	}
	return ""
}

var flagLabels = map[string]func() string{
	nettest.RepFlagProxy:       func() string { return tr("代理") },
	nettest.RepFlagVPN:         func() string { return "VPN" },
	nettest.RepFlagHosting:     func() string { return tr("数据中心") },
	nettest.RepFlagResidential: func() string { return tr("住宅") },
	nettest.RepFlagMobile:      func() string { return tr("移动网络") },
	nettest.RepFlagAbuse:       func() string { return tr("滥用") },
	nettest.RepFlagSpam:        func() string { return tr("垃圾邮件") },
	nettest.RepFlagAttack:      func() string { return tr("攻击") },
	nettest.RepFlagBot:         func() string { return tr("机器人") },
}

func flagLabel(f string) string {
	if fn, ok := flagLabels[f]; ok {
		return fn()
	}
	return f
}

// flagBad marks the tags that count against an IP; hosting and residential are only descriptions.
func flagBad(f string) bool {
	switch f {
	case nettest.RepFlagResidential, nettest.RepFlagMobile, nettest.RepFlagHosting:
		return false
	}
	return true
}

func flagChips(c *ui.Context, tk *Tokens, key string, flags []string) {
	if len(flags) == 0 {
		return
	}
	ui.Row(c.Key(key)).Wrap().Gap(5).Children(func() {
		for _, f := range flags {
			t := ui.Text(c.Key(f), flagLabel(f)).FontSize(11).FontWeight(600).Padding(1, 8).Radius(999).Shrink(0).SingleLine()
			if flagBad(f) {
				t.Background(tk.WarnWeak).TextColor(tk.Warn)
			} else {
				t.Background(tk.Sunken).TextColor(tk.Muted)
			}
		}
	})
}

func repStatus(tk *Tokens, st nettest.RepSourceStatus) (string, *ui.SVG, ui.Color, ui.Color) {
	switch st {
	case nettest.RepOK:
		return tr("正常"), iCheck, tk.OK, tk.OKWeak
	case nettest.RepDisabled:
		return tr("已禁用"), iMin, tk.Faint, tk.Sunken
	case nettest.RepLimited:
		return tr("已限流"), iInfo, tk.Warn, tk.WarnWeak
	}
	return tr("不可用"), iX, tk.Bad, tk.BadWeak
}

// safeURL lets only web links through to the system browser.
func safeURL(u string) bool {
	return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")
}

// ipVersionBar is the IPv4 / IPv6 switch and the card's own run button. While this card's test runs the button
// says so, turns and cannot be pressed again; while another test runs it is only disabled.
func (a *App) ipVersionBar(c *ui.Context, tk *Tokens, p *testPanel, key, runLabel string, busy bool, run func()) {
	ui.Row(c.Key(key)).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Segmented(c.Key(key+"-ver"), &p.ipVer, "IPv4", "IPv6").Grow(1).MinWidth(0)
		if busy {
			ui.Row(c.Key(key+"-busy")).Gap(6).Padding(0, 10).Height(28).Radius(6).Border(1, tk.Line).AlignItems(ui.Center).Shrink(0).Label(tr("检测中…")).Children(func() {
				ui.Spinner(c).Size(13, 13).Shrink(0)
				ui.Text(c, tr("检测中…")).FontSize(12.5).FontWeight(600).TextColor(tk.Muted).SingleLine()
			})
			return
		}
		btn := smallButton(c.Key(key+"-run"), tk, runLabel, iRefresh)
		if p.phase == "run" {
			btn.Disabled(true)
		}
		if btn.Clicked() && p.phase != "run" {
			run()
		}
	})
}

// ---- IP purity ----

func (a *App) repCard(c *ui.Context, tk *Tokens, p *testPanel, rs *resultSet) {
	res := rs.Rep[p.repVersion()]
	title := tr("IP 纯净度")
	r := p.runs[p.focus]
	active, queued := repRunning(r, kindRep)
	busy := p.phase == "run" && (active || queued)
	stale := p.phase == "done" && !p.runCfg.Rep && res != nil
	if res != nil {
		title += " · " + clock(res.At)
		if stale {
			title += tr("（上次结果，本次未测）")
		}
	}
	ui.Column(c.Key("repcard")).Gap(8).Children(func() {
		ui.Text(c, title).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).LetterSpacing(0.3)
		label := tr("检测纯净度")
		if res != nil {
			label = tr("重新检测纯净度")
		}
		a.ipVersionBar(c, tk, p, "rep", label, busy, func() { a.startKind(p, kindRep, nil) })
		if busy {
			a.repRunBlock(c, tk, r)
			return
		}
		if r != nil && p.phase == "done" && r.errs[kindRep] != "" {
			errorBox(c, tk, tr("IP 纯净度检测失败：")+r.errs[kindRep])
		}
		if res == nil {
			ui.Text(c, fmt.Sprintf(tr("还没有测过 %s 的纯净度。会把主机的公网 IP 发给第三方信誉服务（见设置的「网络测试参数」页），不会登录任何账号。"), fmt.Sprintf("IPv%d", p.repVersion()))).
				FontSize(12).TextColor(tk.Muted)
			return
		}
		if stale && !p.prevOpen[kindRep] {
			a.prevToggle(c, tk, p, kindRep)
			return
		}
		a.repResult(c, tk, p, res)
	})
}

func (a *App) repResult(c *ui.Context, tk *Tokens, p *testPanel, res *nettest.RepResult) {
	lv, fg, bg, ic := levelStyle(tk, res.Level)
	ui.Row(c.Key("rep-top")).Gap(14).AlignItems(ui.Center).Padding(12).Radius(10).Background(tk.Sunken.Alpha(0.6)).Children(func() {
		num := "—"
		if res.Score >= 0 {
			num = fmt.Sprint(res.Score)
		}
		ui.Column(c).Shrink(0).Gap(0).Children(func() {
			ui.Text(c.Key("score"), num).FontSize(40).FontWeight(700).Font(fontMono).FontFeatures("tnum").TextColor(fg).SingleLine().
				Label(fmt.Sprintf(tr("IP 信誉值 %s"), num))
			ui.Text(c, tr("信誉值 / 100")).FontSize(10.5).TextColor(tk.Faint).SingleLine()
		})
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c.Key("badges")).Wrap().Gap(6).Children(func() {
				badge(c, "lvl", ic, lv, fg, bg)
				a.natureBadge(c, tk, res)
			})
			ui.Text(c, res.IP).Font(fontMono).FontSize(13).FontWeight(600).Selectable()
			if where := strings.TrimSpace(res.Country + " " + res.City); where != "" {
				ui.Text(c.Key("where"), where).FontSize(11.5).TextColor(tk.Muted)
			}
		})
	})
	flagChips(c, tk, "rep-flags", res.Flags)
	a.natureWhy(c, tk, p, res)
	a.networkBlock(c, tk, res)
	if scored := scoredSources(res.Sources); len(scored) > 0 {
		ui.Text(c, tr("来源明细")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
		ui.Column(c.Key("rep-src")).Radius(8).Border(1, tk.Line).Clip().Children(func() {
			for i, s := range scored {
				a.repSourceRow(c, tk, s, i)
			}
		})
	}
	if len(res.Notes) > 0 {
		head := ui.ButtonBase(c.Key("rep-notes-btn")).Row().Gap(6).AlignSelf(ui.Start).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tr("评分依据"))
		head.Children(func() {
			ic := iChev
			if p.repNotes {
				ic = iDown
			}
			ui.Icon(c, ic).FontSize(12).TextColor(tk.Faint)
			ui.Text(c, tr("评分依据")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
		})
		if head.Clicked() {
			p.repNotes = !p.repNotes
		}
		if p.repNotes {
			ui.Column(c.Key("rep-notes")).Gap(4).Padding(9, 11).Radius(8).Background(tk.Sunken.Alpha(0.6)).Children(func() {
				for i, n := range res.Notes {
					ui.Text(c.Key(i), "· "+n).FontSize(11.5).TextColor(tk.Muted).Selectable()
				}
			})
		}
	}
}

func (a *App) repSourceRow(c *ui.Context, tk *Tokens, s nettest.RepSource, i int) {
	st, ic, fg, bg := repStatus(tk, s.Status)
	row := ui.Column(c.Key("src-"+s.ID)).Gap(4).Padding(8, 10)
	if i > 0 {
		row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
	}
	row.Children(func() {
		ui.Row(c.Key("h")).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, s.Name).FontSize(12.5).FontWeight(600).Grow(1).Basis(0).MinWidth(0).SingleLine()
			badge(c, "st", ic, st, fg, bg)
			sc := "—"
			if s.Score != nil {
				sc = fmt.Sprint(*s.Score)
			}
			ui.Text(c, sc).Font(fontMono).FontSize(12.5).FontWeight(600).FontFeatures("tnum").Width(30).TextAlign(ui.End).Shrink(0).
				Label(fmt.Sprintf(tr("%s 折算分 %s"), s.Name, sc))
		})
		if s.Detail != "" {
			ui.Text(c.Key("d"), s.Detail).FontSize(11.5).TextColor(tk.Muted).Selectable()
		}
		if s.Total > 0 || len(s.Flags) > 0 || safeURL(s.URL) {
			ui.Row(c.Key("x")).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				if s.Total > 0 {
					col, bgc := tk.OK, tk.OKWeak
					if s.Listed > 0 {
						col, bgc = tk.Warn, tk.WarnWeak
					}
					ui.Text(c.Key("bl"), fmt.Sprintf(tr("DNSBL 命中 %d/%d"), s.Listed, s.Total)).FontSize(11).FontWeight(600).
						Padding(1, 7).Radius(999).Background(bgc).TextColor(col).Shrink(0)
				}
				flagChips(c, tk, "fl", s.Flags)
				if safeURL(s.URL) {
					if smallButton(c.Key("url"), tk, tr("打开来源页"), iExternal).Tooltip(s.URL).Clicked() {
						a.open(s.URL)
					}
				}
			})
		}
	})
}

// ---- streaming unlock ----

var mediaGroups = []string{"video", "music", "ai", "social", "other"}

func mediaGroupName(g string) string {
	switch g {
	case "video":
		return tr("视频")
	case "music":
		return tr("音乐")
	case "ai":
		return "AI"
	case "social":
		return tr("社交")
	}
	return tr("其他")
}

func mediaStatus(tk *Tokens, st nettest.MediaStatus) (string, *ui.SVG, ui.Color, ui.Color) {
	switch st {
	case nettest.MediaUnlocked:
		return tr("完整解锁"), iCheck, tk.OK, tk.OKWeak
	case nettest.MediaPartial:
		return tr("仅部分"), iMin, tk.Warn, tk.WarnWeak
	case nettest.MediaBlocked:
		return tr("不可用"), iX, tk.Bad, tk.BadWeak
	case nettest.MediaFailed:
		return tr("失败"), iInfo, tk.Warn, tk.WarnWeak
	}
	return tr("未执行"), iMore, tk.Faint, tk.Sunken
}

// mediaItems is what the card lists: the result's items, then the catalogued services it has no word on.
func (a *App) mediaItems(res *nettest.MediaResult) []nettest.MediaItem {
	var out []nettest.MediaItem
	seen := map[string]bool{}
	if res != nil {
		for _, it := range res.Items {
			seen[it.ID] = true
			out = append(out, it)
		}
	}
	if ip := a.ipSvc(); ip != nil && res != nil {
		for _, it := range ip.MediaCatalog() {
			if !seen[it.ID] {
				it.Status = nettest.MediaSkipped
				out = append(out, it)
			}
		}
	}
	return out
}

func (a *App) mediaCard(c *ui.Context, tk *Tokens, p *testPanel, rs *resultSet) {
	res := rs.Media[p.repVersion()]
	title := tr("流媒体解锁")
	r := p.runs[p.focus]
	active, queued := repRunning(r, kindMedia)
	busy := p.phase == "run" && (active || queued)
	stale := p.phase == "done" && !p.runCfg.Media && res != nil
	if res != nil {
		title += " · " + clock(res.At)
		if stale {
			title += tr("（上次结果，本次未测）")
		}
	}
	ui.Column(c.Key("mediacard")).Gap(8).Children(func() {
		ui.Text(c, title).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).LetterSpacing(0.3)
		label := tr("检测解锁")
		if res != nil {
			label = tr("重新检测解锁")
		}
		a.ipVersionBar(c, tk, p, "media", label, busy, func() { a.startKind(p, kindMedia, nil) })
		if busy {
			a.mediaRunBlock(c, tk, p, r)
			return
		}
		if r != nil && p.phase == "done" && r.errs[kindMedia] != "" {
			errorBox(c, tk, tr("流媒体解锁检测失败：")+r.errs[kindMedia])
		}
		if res == nil {
			ui.Text(c, tr("还没有测过。会在主机上用 curl 访问这些服务的公开页面，不登录、不注册。")).FontSize(12).TextColor(tk.Muted)
			return
		}
		if stale && !p.prevOpen[kindMedia] {
			a.prevToggle(c, tk, p, kindMedia)
			return
		}
		items := a.mediaItems(res)
		cnt := res.Summary
		if len(items) > 0 {
			cnt = mediaCount(items)
		}
		ui.Row(c.Key("msum")).Wrap().Gap(6).Children(func() {
			badge(c, "u", iCheck, fmt.Sprintf(tr("解锁 %d"), cnt.Unlocked), tk.OK, tk.OKWeak)
			badge(c, "p", iMin, fmt.Sprintf(tr("部分 %d"), cnt.Partial), tk.Warn, tk.WarnWeak)
			badge(c, "b", iX, fmt.Sprintf(tr("不可用 %d"), cnt.Blocked), tk.Bad, tk.BadWeak)
			badge(c, "f", iInfo, fmt.Sprintf(tr("失败 %d"), cnt.Failed), tk.Warn, tk.WarnWeak)
		})
		for i, n := range res.Notes {
			ui.Text(c.Key(fmt.Sprint("mn", i)), n).FontSize(11.5).TextColor(tk.Warn)
		}
		if p.mediaSel == nil {
			p.mediaSel = map[string]bool{}
		}
		if n := len(p.mediaSel); n > 0 {
			ui.Row(c.Key("msel")).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				only := make([]string, 0, n)
				for id := range p.mediaSel {
					only = append(only, id)
				}
				sort.Strings(only)
				btn := accentButton(c.Key("msel-run"), tk, fmt.Sprintf(tr("只重测选中的 %d 项"), n), iRefresh)
				if p.phase == "run" {
					btn.Disabled(true)
				}
				if btn.Clicked() && p.phase != "run" {
					p.mediaSel = map[string]bool{}
					a.startKind(p, kindMedia, only)
				}
				if smallButton(c.Key("msel-clear"), tk, tr("清除选择"), nil).Clicked() {
					p.mediaSel = map[string]bool{}
				}
			})
		}
		now := time.Now()
		for _, g := range mediaGroups {
			var in []nettest.MediaItem
			for _, it := range items {
				gg := it.Group
				if !contains(mediaGroups, gg) {
					gg = "other"
				}
				if gg == g {
					in = append(in, it)
				}
			}
			if len(in) == 0 {
				continue
			}
			ui.Text(c.Key("g"+g), mediaGroupName(g)).FontSize(11.5).FontWeight(650).TextColor(tk.Muted).Margin(4, 0, 0, 0)
			ui.Row(c.Key("grid-" + g)).Wrap().Gap(8).Children(func() {
				for _, it := range in {
					a.mediaCell(c, tk, p, it, now)
				}
			})
		}
	})
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (a *App) mediaCell(c *ui.Context, tk *Tokens, p *testPanel, it nettest.MediaItem, now time.Time) {
	st, ic, fg, bg := mediaStatus(tk, it.Status)
	on := p.mediaSel[it.ID]
	cell := ui.Column(c.Key("mi-"+it.ID)).Basis(168).Grow(1).Shrink(1).MinWidth(0).Gap(4).Padding(8, 10).Radius(8).Border(1, tk.Line)
	if on {
		cell.BorderColor(tk.Accent.Alpha(0.5))
	}
	age, hasAge := ruleAgeDays(it.Checked, now)
	if it.Checked != "" {
		tip := fmt.Sprintf(tr("规则核对于 %s"), it.Checked)
		if hasAge && age > ruleStaleDays {
			tip += tr("，规则可能已过期")
		}
		cell.Tooltip(tip)
	}
	cell.Children(func() {
		ui.Row(c.Key("t")).Gap(6).AlignItems(ui.Center).Children(func() {
			pick := ui.ButtonBase(c.Key("pick")).Size(18, 18).Radius(4).Shrink(0).Center().Cursor(ui.CursorPointer).Label(tr("选择 ") + it.Name)
			if on {
				pick.Background(tk.Accent).Children(func() { ui.Icon(c, iCheck).FontSize(11).TextColor(tk.AccentFg) })
			} else {
				pick.Border(1.5, tk.Line2)
			}
			if pick.Clicked() {
				if on {
					delete(p.mediaSel, it.ID)
				} else {
					p.mediaSel[it.ID] = true
				}
			}
			ui.Text(c, it.Name).FontSize(12.5).FontWeight(600).Grow(1).Basis(0).MinWidth(0).SingleLine()
		})
		ui.Row(c.Key("s")).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			badge(c, "b", ic, st, fg, bg)
			if it.Region != "" {
				ui.Text(c, strings.ToUpper(it.Region)).Font(fontMono).FontSize(11).FontWeight(600).Padding(1, 6).Radius(4).Border(1, tk.Line).TextColor(tk.Muted).Shrink(0).SingleLine().
					Label(fmt.Sprintf(tr("地区 %s"), strings.ToUpper(it.Region)))
			}
		})
		if it.Detail != "" {
			ui.Text(c.Key("d"), it.Detail).FontSize(11).TextColor(tk.Muted)
		}
		foot := []string{}
		if it.Ms > 0 {
			foot = append(foot, fmt.Sprintf("%d ms", it.Ms))
		}
		if it.Checked != "" {
			foot = append(foot, fmt.Sprintf(tr("核对 %s"), it.Checked))
		}
		if len(foot) > 0 {
			ui.Text(c.Key("f"), strings.Join(foot, " · ")).FontSize(10.5).TextColor(tk.Faint)
		}
		if it.Status == nettest.MediaFailed && it.Diag != "" {
			if smallButton(c.Key("diag"), tk, tr("复制诊断信息"), iCopy).AlignSelf(ui.Start).Tooltip(tr("复制脱敏的诊断信息，不含 IP 和 Cookie")).Clicked() {
				c.WriteClipboard(it.Diag)
			}
		}
		if hasAge && age > ruleStaleDays {
			ui.Text(c.Key("old"), tr("规则可能已过期")).FontSize(10.5).FontWeight(600).TextColor(tk.Warn)
		}
	})
}

// ---- the one-line summary on the host detail ----

func (a *App) ipSummaryLine(c *ui.Context, tk *Tokens, id string) {
	s := a.ipSummaryOf(id)
	if !s.have {
		return
	}
	row := ui.ButtonBase(c.Key("ipsum")).Row().Wrap().Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(8).Background(tk.Sunken).Cursor(ui.CursorPointer).
		Label(tr("IP 纯净度与流媒体解锁，打开网络测试"))
	row.Children(func() {
		ui.Text(c, tr("IP 与流媒体")).FontSize(11.5).TextColor(tk.Faint).Shrink(0)
		if r := s.rep; r != nil {
			lv, fg, bg, ic := levelStyle(tk, r.Level)
			num := "—"
			if r.Score >= 0 {
				num = fmt.Sprint(r.Score)
			}
			badge(c, "r", ic, fmt.Sprintf(tr("信誉 %s · %s · %s"), num, lv, repNatureLabel(r)), fg, bg)
		}
		if m := s.med; m != nil {
			cnt := m.Summary
			if len(m.Items) > 0 {
				cnt = mediaCount(m.Items)
			}
			badge(c, "m", iPlay, fmt.Sprintf(tr("解锁 %d · 不可用 %d"), cnt.Unlocked, cnt.Blocked), tk.Muted, tk.Panel)
		}
	})
	if row.Clicked() {
		a.openTests([]string{id})
	}
}

// prevToggle is the fold of a result from an earlier run (this run did not test that kind).
func (a *App) prevToggle(c *ui.Context, tk *Tokens, p *testPanel, kind string) {
	b := ui.ButtonBase(c.Key("prev-" + kind)).Row().Gap(6).AlignSelf(ui.Start).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tr("显示上次结果"))
	b.Children(func() {
		ui.Icon(c, iChev).FontSize(12).TextColor(tk.Faint)
		ui.Text(c, tr("显示上次结果")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
	})
	if b.Clicked() {
		p.prevOpen[kind] = true
	}
}

// scoredSources are the sources that took part in the score; those that only give network information (Team Cymru,
// reverse DNS) are shown in the network block, not as rows of the table.
func scoredSources(l []nettest.RepSource) []nettest.RepSource {
	var out []nettest.RepSource
	for _, s := range l {
		// results stored before the flag existed carry it as false: the two network sources are known by id as well
		if !s.InfoOnly && s.ID != "cymru" && s.ID != "rdns" {
			out = append(out, s)
		}
	}
	return out
}
