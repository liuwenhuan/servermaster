package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/cmdspec"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// agentAPI is what the interface asks of the host monitoring service: exactly the methods of core.Core (the
// contract is spec/design/host-agent-contract.md section 8). Tests put a stand-in in App.agent.
type agentAPI interface {
	AgentConfig(ctx context.Context, serverID string) (cfg agent.Config, override bool, err error)
	SetAgentConfig(ctx context.Context, serverID string, cfg *agent.Config) error
	AgentState(ctx context.Context, serverID string) agent.State
	AgentStates(ctx context.Context) map[string]agent.State
	AgentSync(ctx context.Context, serverID string) (agent.State, error)
	AgentEvents(ctx context.Context, serverID string, q agent.Query) ([]agent.Event, int, error)
	AgentOverview(ctx context.Context, serverID string, since time.Time) (agent.Overview, error)
	AgentSamples(ctx context.Context, serverID string, since time.Time) ([]agent.SysPoint, error)
	AgentHistory(ctx context.Context, serverID string, from, to time.Time, maxBuckets int) (agent.History, error)
	AgentInstall(ctx context.Context, ids []string) ([]agent.OpResult, error)
	AgentPushConfig(ctx context.Context, ids []string) ([]agent.OpResult, error)
	AgentUninstall(ctx context.Context, ids []string, deleteData bool) ([]agent.OpResult, error)
}

var _ agentAPI = (*core.Core)(nil)

// agentUI is everything the interface keeps about the service: the cached states the menus and cards paint
// from, the open panel and the open window.
type agentUI struct {
	states map[string]agent.State
	log    *agentLogPanel // the 历史运行日志 sidebar
	dlg    *agentDialog   // the confirmation / configuration window
}

// api is the service backend, or nil when there is none (tests without a core).
func (a *App) api() agentAPI {
	if a.agent != nil {
		return a.agent
	}
	if a.Core != nil {
		return a.Core
	}
	return nil
}

// refreshAgentStates re-reads the cached states of all hosts. Like refreshTraffic it runs when snapshots arrive and
// after an operation, never inside the view.
func (a *App) refreshAgentStates() {
	api := a.api()
	if api == nil {
		return
	}
	a.agt.states = api.AgentStates(context.Background())
}

// agentState is the cached state of the service on a host.
func (a *App) agentState(id string) agent.State { return a.agt.states[id] }

// agentSupported: the service runs on Linux and Windows hosts.
func agentSupported(s store.Server) bool {
	return s.OSFamily == "" || s.OSFamily == "linux" || s.OSFamily == "windows"
}

// agentNeedsHint is whether the host's traffic is still estimated from the network card counters although the
// service could be installed: no service and no vnstat.
func (a *App) agentNeedsHint(id string, ti trafficInfo) bool {
	s, ok := a.Core.Server(id)
	if !ok || !agentSupported(s) {
		return false
	}
	if a.agentState(id).Installed {
		return false
	}
	return ti.Source != "vnstat" && ti.Source != "agent"
}

// agentTipSuffix is the sentence added to the traffic tooltips of hosts that would count better with the service.
func (a *App) agentTipSuffix(id string, ti trafficInfo) string {
	if !a.agentNeedsHint(id, ti) {
		return ""
	}
	return "\n" + tr("未安装主机监控服务：应用没运行的时间不会计入流量。")
}

// agentHint is the strip of the detail's traffic card that offers to install the service.
func (a *App) agentHint(c *ui.Context, tk *Tokens, id string, ti trafficInfo) {
	if !a.agentNeedsHint(id, ti) {
		return
	}
	ui.Row(c.Key("agent-hint")).Gap(8).Padding(8, 10).Radius(8).Background(tk.WarnWeak).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iInfo).FontSize(14).TextColor(tk.Warn).Shrink(0)
		ui.Text(c, tr("未安装主机监控服务：流量由网卡计数估算，应用没运行的时间不会计入。建议在「…」菜单里安装主机监控服务。")).
			FontSize(11.5).TextColor(tk.Fg).Grow(1).Basis(0).MinWidth(0)
		if smallButton(c, tk, tr("安装"), nil).Clicked() {
			a.openAgentDialog("install", []string{id})
		}
	})
}

// ---- running an operation ----

// agentOpTitle is the title of the result window of an operation.
func agentOpTitle(kind string) string {
	switch kind {
	case "upgrade":
		return tr("升级主机监控服务")
	case "uninstall":
		return tr("卸载主机监控服务")
	case "push":
		return tr("下发监控配置")
	}
	return tr("安装主机监控服务")
}

// runAgentOp runs an operation on the hosts in the background and shows its result window when it is over.
func (a *App) runAgentOp(d *agentDialog) {
	api := a.api()
	if api == nil || d.running {
		return
	}
	d.running, d.err = true, ""
	ids, kind, del := append([]string(nil), d.ids...), d.kind, d.deleteData
	go func() {
		var res []agent.OpResult
		var err error
		ctx := context.Background()
		switch kind {
		case "uninstall":
			res, err = api.AgentUninstall(ctx, ids, del)
		case "push":
			res, err = api.AgentPushConfig(ctx, ids)
		default:
			res, err = api.AgentInstall(ctx, ids)
		}
		a.update(func() {
			a.refreshAgentStates()
			if a.agt.dlg == d {
				a.agt.dlg = nil
			}
			if err != nil && len(res) == 0 {
				for _, id := range ids {
					sv, _ := a.Core.Server(id)
					res = append(res, agent.OpResult{ServerID: id, Alias: sv.Alias, Err: err.Error()})
				}
			}
			if kind == "uninstall" {
				if l := a.agt.log; l != nil && containsStr(ids, l.id) {
					a.agt.log = nil // its host has no log any more
				}
			}
			a.showAgentResult(agentOpTitle(kind), res)
		})
	}()
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// showAgentResult opens the result window for the outcome of an operation on hosts.
func (a *App) showAgentResult(title string, res []agent.OpResult) {
	d := &resultDialog{title: title}
	for _, r := range res {
		sv, _ := a.Core.Server(r.ServerID)
		alias := firstNonEmpty(r.Alias, sv.Alias, r.ServerID)
		e := &resultEntry{alias: alias, ok: r.OK, err: r.Err, log: r.Log, qr: map[int]*ui.Bitmap{}}
		if len(r.Result) > 0 {
			var rr cmdspec.Result
			if json.Unmarshal(r.Result, &rr) == nil {
				e.res = rr.Resolve(sv.Host, alias)
				if r.OK {
					e.ok = rr.OK
				}
				if !e.ok {
					e.err = firstNonEmpty(e.err, rr.Error)
				}
			}
		}
		if !e.ok && e.err == "" {
			e.err = tr("没有给出结果")
		}
		d.entries = append(d.entries, e)
	}
	if len(d.entries) > 0 {
		a.result = d
	}
}

// ---- small helpers shared by the service's windows ----

var targetRx = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,253}$`)

// validAgentTarget: a domain name or an IP address, written with the characters the host's config file allows.
func validAgentTarget(s string) bool { return targetRx.MatchString(s) }

// hostNames lists the aliases of hosts, for the sentence of a confirmation.
func (a *App) hostNames(ids []string) string {
	var out string
	for i, id := range ids {
		if i == 3 {
			out += fmt.Sprintf(tr(" 等 %d 台"), len(ids))
			break
		}
		if i > 0 {
			out += "、"
		}
		sv, _ := a.Core.Server(id)
		out += firstNonEmpty(sv.Alias, id)
	}
	return out
}

// agoText is "3 分钟前" for a past time.
func agoText(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	return ago(d) + tr("前")
}

// agentMenu adds the host monitoring service to a host's "…" menu: install when it is not there, its log and its own
// submenu (status, configuration, upgrade, uninstall) when it is.
func (a *App) agentMenu(m *ui.Menu, s store.Server) {
	if !agentSupported(s) {
		return
	}
	m.Separator()
	st := a.agentState(s.ID)
	if !st.Installed {
		if m.Item(tr("安装主机监控服务…")).Icon(menuIcon(iPulse)).Disabled(a.viewOnly()).Chosen() {
			a.openAgentDialog("install", []string{s.ID})
		}
		return
	}
	if m.Item(tr("历史运行日志")).Icon(menuIcon(iList)).Chosen() {
		a.openAgentLog(s.ID)
	}
	m.Submenu(tr("主机监控服务"), func(sub *ui.Menu) {
		sub.Item(agentStatusText(st, time.Now())).Disabled(true)
		sub.Separator()
		if sub.Item(tr("配置…")).Disabled(a.viewOnly()).Chosen() {
			a.openAgentDialog("config", []string{s.ID})
		}
		up := sub.Item(tr("升级…")).Disabled(!st.Outdated || a.viewOnly())
		if !st.Outdated {
			up.Subtitle(tr("已是最新"))
		}
		if up.Chosen() {
			a.openAgentDialog("upgrade", []string{s.ID})
		}
		sub.Separator()
		if sub.Item(tr("卸载…")).Disabled(a.viewOnly()).Chosen() {
			a.openAgentDialog("uninstall", []string{s.ID})
		}
	})
}

// agentStatusText is the one line the submenu opens with.
func agentStatusText(st agent.State, now time.Time) string {
	s := fmt.Sprintf(tr("已安装 · 版本 %d"), st.Version)
	switch {
	case st.Err != "":
		s += " · " + shortErr(st.Err)
	case st.ConfPending:
		s += tr(" · 配置待同步")
	case !st.LastSample.IsZero():
		s += tr(" · 最近采样 ") + agoText(st.LastSample, now)
	}
	return s
}
