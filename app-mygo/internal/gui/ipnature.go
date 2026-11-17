package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// natureStyle tells the three kinds of address apart at a glance: a data-center IP, a data-center IP announced as
// home broadband (a "broadcast" IP) and a native home-broadband IP. Word, icon and colour all differ.
func natureStyle(tk *Tokens, nature string) (label string, svg *ui.SVG, fg, bg ui.Color) {
	switch nature {
	case "idc":
		return tr("机房 IP"), iTerm, tk.Accent, tk.AccentWeak
	case "idc-resi":
		return tr("机房广播家宽 IP"), iShare, tk.Warn, tk.WarnWeak
	case "resi":
		return tr("纯家宽 IP"), iCheck, tk.OK, tk.OKWeak
	case "mobile":
		return tr("移动网络"), iBolt, tk.C2, tk.Sunken
	case "business":
		return tr("商业专线"), iFolder, tk.Muted, tk.Sunken
	}
	return tr("性质未知"), iMore, tk.Faint, tk.Sunken
}

// repNature is the nature of a result; results stored before the field existed fall back to Kind.
func repNature(r *nettest.RepResult) string {
	if r.Nature != "" {
		return r.Nature
	}
	switch r.Kind {
	case "idc", "mobile", "business":
		return r.Kind
	case "residential":
		return "resi"
	}
	return "unknown"
}

func repNatureLabel(r *nettest.RepResult) string {
	l, _, _, _ := natureStyle(&Tokens{}, repNature(r))
	return l
}

func netTypeLabel(t string) string {
	switch t {
	case "isp":
		return tr("运营商 / ISP")
	case "hosting":
		return tr("机房 / 托管")
	case "business":
		return tr("企业")
	case "education":
		return tr("教育")
	case "government":
		return tr("政府")
	}
	return ""
}

// netRow is one line of the network block: label, selectable value, optional copy button.
type netRow struct {
	key, label, value string
	mono, copy        bool
	from              string // where the value comes from, shown small under it
}

func (a *App) netRows(res *nettest.RepResult) []netRow {
	n := res.Network
	var rows []netRow
	add := func(key, label, v string, mono, cp bool) {
		if v = strings.TrimSpace(v); v != "" {
			rows = append(rows, netRow{key: key, label: label, value: v, mono: mono, copy: cp})
		}
	}
	has := func(id string) bool {
		for _, s := range res.Sources {
			if s.ID == id && s.Status == nettest.RepOK {
				return true
			}
		}
		return false
	}
	defer func() {
		for i := range rows {
			switch {
			case (rows[i].key == "asn" || rows[i].key == "cidr") && has("cymru"):
				rows[i].from = tr("来源：Team Cymru")
			case rows[i].key == "rdns" && has("rdns"):
				rows[i].from = tr("来源：反向解析")
			}
		}
	}()
	ver := n.Version
	if ver == 0 {
		ver = res.Version
	}
	asn := strings.TrimSpace(n.ASN)
	if asn == "" {
		asn = strings.TrimSpace(res.ASN)
	}
	name := n.ASName
	if name == "" {
		name = res.Org
	}
	add("ver", tr("IP 版本"), map[bool]string{true: fmt.Sprintf("IPv%d", ver), false: ""}[ver != 0], false, false)
	add("asn", "ASN", strings.TrimSpace(asn+" "+name), true, true)
	if n.Org != "" && n.Org != name {
		add("org", tr("组织 / ISP"), n.Org, false, false)
	} else if n.Org == "" && res.Org != "" && res.Org != name {
		add("org", tr("组织 / ISP"), res.Org, false, false)
	}
	add("cidr", tr("网段"), n.Prefix, true, true)
	add("type", tr("网络类型"), netTypeLabel(n.Type), false, false)
	loc := strings.Join(nonEmpty(firstNonEmpty(n.Country, res.Country), n.Region, firstNonEmpty(n.City, res.City)), " · ")
	add("loc", tr("位置"), loc, false, false)
	add("tz", tr("时区"), n.Timezone, false, false)
	add("rdns", tr("反向解析"), n.RDNS, true, true)
	return rows
}

func nonEmpty(l ...string) []string {
	var out []string
	for _, s := range l {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func (a *App) networkBlock(c *ui.Context, tk *Tokens, res *nettest.RepResult) {
	rows := a.netRows(res)
	if len(rows) == 0 {
		return
	}
	ui.Text(c, tr("所在网络")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
	ui.Column(c.Key("rep-net")).Radius(8).Border(1, tk.Line).Clip().Children(func() {
		for i, r := range rows {
			row := ui.Row(c.Key("n-"+r.key)).Gap(8).Padding(6, 10).AlignItems(ui.Start)
			if i > 0 {
				row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
			}
			row.Children(func() {
				ui.Text(c, r.label).FontSize(11.5).TextColor(tk.Muted).Width(84).Shrink(0)
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
					v := ui.Text(c, r.value).FontSize(12).MinWidth(0).Selectable()
					if r.mono {
						v.Font(fontMono).FontSize(11.5)
					}
					if r.from != "" {
						ui.Text(c.Key("from"), r.from).FontSize(10.5).TextColor(tk.Faint)
					}
				})
				if r.copy && a.iconButton(c.Key("cp-"+r.key), tk, iCopy, "", tr("复制")+" "+r.label, false, 0).Clicked() {
					c.WriteClipboard(r.value)
				}
			})
		}
	})
}

// natureRow is the nature badge beside the level badge, and the fold with the evidence.
func (a *App) natureBadge(c *ui.Context, tk *Tokens, res *nettest.RepResult) {
	l, ic, fg, bg := natureStyle(tk, repNature(res))
	ui.Row(c.Key("nat")).Gap(4).Padding(1, 7).Radius(999).Background(bg).AlignItems(ui.Center).MinWidth(0).Tooltip(strings.Join(res.NatureWhy, "\n")).Children(func() {
		ui.Icon(c, ic).FontSize(11).TextColor(fg).Shrink(0)
		ui.Text(c, l).FontSize(11).FontWeight(600).TextColor(fg).MinWidth(0)
	})
}

func (a *App) natureWhy(c *ui.Context, tk *Tokens, p *testPanel, res *nettest.RepResult) {
	if len(res.NatureWhy) == 0 {
		return
	}
	head := ui.ButtonBase(c.Key("why-btn")).Row().Gap(6).AlignSelf(ui.Start).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tr("判定依据"))
	head.Children(func() {
		ic := iChev
		if p.natureWhy {
			ic = iDown
		}
		ui.Icon(c, ic).FontSize(12).TextColor(tk.Faint)
		ui.Text(c, tr("判定依据")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
	})
	if head.Clicked() {
		p.natureWhy = !p.natureWhy
	}
	if p.natureWhy {
		ui.Column(c.Key("why")).Gap(4).Padding(9, 11).Radius(8).Background(tk.Sunken.Alpha(0.6)).Children(func() {
			for i, n := range res.NatureWhy {
				ui.Text(c.Key(i), "· "+n).FontSize(11.5).TextColor(tk.Muted).Selectable()
			}
		})
	}
}
