package gui

import (
	"fmt"
	"sort"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/agent"
)

// pageAgent is the 主机监控 page of the settings: the configuration every host gets unless it has one of its own.
// Changes are saved as they are made; the hosts get them at their next contact or when the button below is pressed.
func (a *App) pageAgent(c *ui.Context, tk *Tokens) {
	s := a.settings
	if s.agf == nil {
		s.agf = a.newAgentForm("")
	}
	f := s.agf
	pageTitle(c, tk, tr("主机监控"), tr("在主机上装一个很小的后台服务，长期记录流量、CPU/内存/磁盘、联网是否中断和路由变化；应用没开着也照常记录。这里是所有主机的默认配置，单台主机可以在它的「…」菜单 → 主机监控服务 →「配置…」里单独改。"))
	f.view(a, c, tk, func() {
		for i, t := range settingsTabs() {
			if t.id == tabMonitor {
				s.tab = i
			}
		}
	})
	a.agentSyncBlock(c, tk, f)
	f.autosave(a)
}

// installedIDs lists the hosts that have the service, in display order.
func (a *App) installedIDs() []string {
	var ids []string
	for _, sv := range a.servers {
		if a.agentState(sv.ID).Installed {
			ids = append(ids, sv.ID)
		}
	}
	return ids
}

// agentSyncBlock shows which hosts still have an older configuration and sends it to all of them on request.
func (a *App) agentSyncBlock(c *ui.Context, tk *Tokens, f *agentForm) {
	installed := a.installedIDs()
	var pending []string
	for _, id := range installed {
		if a.agentState(id).ConfPending {
			pending = append(pending, id)
		}
	}
	sort.Strings(pending)
	a.block(c, tk, tr("下发到主机"), nil, func() {
		agentRow(c, tk, "as-state", tr("已安装的主机"), "", func() {
			switch {
			case len(installed) == 0:
				ui.Text(c, tr("还没有主机装了主机监控服务。在主机卡片的「…」菜单里安装。")).FontSize(12).TextColor(tk.Muted)
			case len(pending) == 0:
				ui.Text(c, fmt.Sprintf(tr("%d 台已安装，配置都已同步。"), len(installed))).FontSize(12).TextColor(tk.Muted)
			default:
				ui.Text(c, fmt.Sprintf(tr("%d 台已安装，其中 %d 台的配置待同步：%s。下次连上时会自动下发。"), len(installed), len(pending), a.hostNames(pending))).
					FontSize(12).TextColor(tk.Warn)
			}
			ui.Row(c).Gap(8).Wrap().Children(func() {
				if len(installed) > 0 && accentButton(c, tk, tr("应用到所有已安装的主机"), iSave).Clicked() {
					a.openAgentDialog("push", installed)
				}
				if smallButton(c, tk, tr("恢复默认值"), iRefresh).Clicked() {
					f.setConfig(agent.Default(false))
				}
			})
		})
	})
}
