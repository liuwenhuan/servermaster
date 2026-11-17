package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// The reputation sources on the 测试 settings page: which ones may see the host's IP. None needs an account or
// a key; the switches are the setting net.rep.sources of the nettest.reputation action.

type repSetState struct {
	on map[string]*bool
}

func (s *settingsSheet) repState(ip ipBackend) *repSetState {
	if s.rep == nil {
		st := &repSetState{on: map[string]*bool{}}
		for _, src := range ip.RepSources() {
			v := ip.RepEnabled(src.ID)
			st.on[src.ID] = &v
		}
		s.rep = st
	}
	return s.rep
}

func (a *App) pageReputation(c *ui.Context, tk *Tokens) {
	ip := a.ipSvc()
	if ip == nil {
		return
	}
	srcs := ip.RepSources()
	st := a.settings.repState(ip)
	names := make([]string, 0, len(srcs))
	for _, s := range srcs {
		names = append(names, s.Name)
	}
	a.block(c, tk, tr("IP 纯净度来源"), nil, func() {
		warn := tr("检查 IP 信誉会把主机的公网 IP 发给下列第三方服务")
		if len(names) > 0 {
			warn += "：" + strings.Join(names, "、")
		}
		rowi(c, tk, "rep-warn", "", warn+tr("。只发 IP，不发服务器名称、账号或其他信息；这些来源都不需要账号或 Key。每次都要你在测试面板里勾选才会运行。"), nil)
		for _, src := range srcs {
			on := st.on[src.ID]
			if on == nil {
				continue
			}
			col := ui.Column(c.Key("rep-"+src.ID)).Gap(6).Padding(9, 12).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
			col.Children(func() {
				ui.Row(c.Key("h")).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, src.Name).FontSize(13).FontWeight(600).Grow(1).Basis(0).MinWidth(0).SingleLine()
					ui.Switch(c.Key("on"), on).Label(tr("启用 ") + src.Name)
				})
				if src.InfoOnly {
					ui.Text(c.Key("io"), tr("仅提供网络信息，不参与评分")).FontSize(11.5).FontWeight(600).TextColor(tk.Faint)
				}
				if src.Privacy != "" {
					ui.Text(c.Key("pv"), src.Privacy).FontSize(11.5).TextColor(tk.Muted)
				}
				if safeURL(src.Site) && smallButton(c.Key("site"), tk, fmt.Sprintf(tr("%s 官网"), src.Name), iExternal).AlignSelf(ui.Start).Clicked() {
					a.open(src.Site)
				}
			})
		}
	})
	a.block(c, tk, tr("流媒体解锁"), nil, func() {
		rowi(c, tk, "media-note", "", tr("探测会在主机上用 curl 访问这些服务的公开页面，不登录、不注册，每项只有几 KB 流量。结果只代表测试那一刻的出口 IP。"), nil)
	})
	for id, on := range st.on {
		if *on != ip.RepEnabled(id) {
			ip.SetRepEnabled(id, *on)
		}
	}
}
