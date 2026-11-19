package gui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/agent"
)

// agentDialog is the window of the service's confirmations: install or upgrade (what will be created, where it will
// probe), uninstall (with the choice to delete the recorded data), applying the configuration to the hosts, and the
// configuration of one host.
type agentDialog struct {
	kind       string // install | upgrade | uninstall | push | config
	ids        []string
	cfg        agent.Config // install and upgrade: the effective configuration of the first host, with the targets of the others added
	linux      bool         // some of the hosts run Linux / Windows
	windows    bool
	deleteData bool
	armed      bool // uninstall: the second click confirms
	running    bool
	err        string
	form       *agentForm // config
}

// openAgentDialog opens the window for an operation on hosts.
func (a *App) openAgentDialog(kind string, ids []string) {
	if a.denyView() {
		return
	}
	if len(ids) == 0 {
		return
	}
	d := &agentDialog{kind: kind, ids: append([]string(nil), ids...)}
	for _, id := range ids {
		if sv, ok := a.Core.Server(id); ok && sv.OSFamily == "windows" {
			d.windows = true
		} else {
			d.linux = true
		}
	}
	switch kind {
	case "install", "upgrade":
		d.cfg = a.effectiveConfigs(ids)
	case "config":
		d.form = a.newAgentForm(ids[0])
	}
	a.agt.dlg = d
}

// effectiveConfigs is the configuration the hosts will get; with several hosts the targets of all are listed.
func (a *App) effectiveConfigs(ids []string) agent.Config {
	var out agent.Config
	for i, id := range ids {
		windows := false
		if sv, ok := a.Core.Server(id); ok {
			windows = sv.OSFamily == "windows"
		}
		cfg := agent.Default(windows)
		if api := a.api(); api != nil {
			if c, _, err := api.AgentConfig(context.Background(), id); err == nil {
				cfg = fillDefaults(c, windows)
			}
		}
		if i == 0 {
			out = cfg
			continue
		}
		out.InternetTargets = union(out.InternetTargets, cfg.InternetTargets)
		out.CustomTargets = union(out.CustomTargets, cfg.CustomTargets)
		out.RouteTargets = union(out.RouteTargets, cfg.RouteTargets)
		out.NetIntervalS = min(out.NetIntervalS, cfg.NetIntervalS)
	}
	return out
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func (a *App) closeAgentDialog() { a.agt.dlg = nil }

// agentDialogWindow draws the open window (above everything, like the other confirmations).
func (a *App) agentDialogWindow(c *ui.Context, tk *Tokens, w, h float32) {
	d := a.agt.dlg
	w, h = safeSize(c) // the room the bars and the keyboard leave (the caller's size is the whole window)
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.closeAgentDialog()
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("agent-dlg")).Width(min(500, w-32)).MaxHeight(h-32).Radius(14), tk).Border(1, tk.Line).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Row(c).Padding(14, 14, 10, 18).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, a.agentDialogTitle(d)).FontWeight(650).FontSize(15).Grow(1).Basis(0).MinWidth(0)
					if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
						a.closeAgentDialog()
					}
				})
				ui.Scroll(c).MaxHeight(max(h-160, 120)).Children(func() {
					ui.Column(c).Padding(0, 18, 14, 18).Gap(12).Children(func() {
						switch d.kind {
						case "config":
							a.agentConfigBody(c, tk, d)
						case "uninstall":
							a.agentUninstallBody(c, tk, d)
						case "push":
							a.agentPushBody(c, tk, d)
						default:
							a.agentInstallBody(c, tk, d)
						}
					})
				})
				if a.agt.dlg == nil {
					return
				}
				errorBox(c, tk, d.err)
				ui.Row(c).Padding(10, 18, 16, 18).Gap(8).Justify(ui.End).Wrap().Shrink(0).Children(func() {
					a.agentDialogButtons(c, tk, d)
				})
			})
		})
	})
}

func (a *App) agentDialogTitle(d *agentDialog) string {
	switch d.kind {
	case "config":
		sv, _ := a.Core.Server(d.ids[0])
		return fmt.Sprintf(tr("主机监控配置 · %s"), firstNonEmpty(sv.Alias, d.ids[0]))
	case "install", "upgrade", "uninstall", "push":
		return agentOpTitle(d.kind)
	}
	return tr("主机监控服务")
}

func (a *App) agentDialogButtons(c *ui.Context, tk *Tokens, d *agentDialog) {
	if d.running {
		ui.Text(c, tr("正在执行，请稍候…")).FontSize(12.5).TextColor(tk.Muted).AlignSelf(ui.Center)
		return
	}
	cancel := func() {
		if smallButton(c, tk, tr("取消"), nil).Clicked() {
			a.closeAgentDialog()
		}
	}
	switch d.kind {
	case "config":
		if d.form.override && smallButton(c, tk, tr("恢复默认"), iRefresh).Clicked() {
			a.resetHostConfig(d)
		}
		cancel()
		installed := a.agentState(d.ids[0]).Installed
		if installed && smallButton(c, tk, tr("保存并下发"), nil).Clicked() {
			if a.saveHostConfig(d) {
				a.agt.dlg = nil
				a.openAgentDialog("push", d.ids)
				a.runAgentOp(a.agt.dlg)
			}
		}
		if accentButton(c, tk, tr("保存"), nil).Clicked() {
			if a.saveHostConfig(d) {
				a.agt.dlg = nil
				a.toastMsg = tr("已保存；下次连上这台主机时会自动下发")
			}
		}
	case "uninstall":
		cancel()
		label := tr("卸载")
		if d.armed {
			label = tr("确认卸载")
		}
		if dangerButton(c, tk, label, d.armed).Clicked() {
			if d.armed {
				a.runAgentOp(d)
			} else {
				d.armed = true
			}
		}
	case "push":
		cancel()
		if accentButton(c, tk, tr("下发"), nil).Clicked() {
			a.runAgentOp(d)
		}
	default:
		cancel()
		label := tr("安装")
		if d.kind == "upgrade" {
			label = tr("升级")
		}
		if accentButton(c, tk, label, nil).Clicked() {
			a.runAgentOp(d)
		}
	}
}

// saveHostConfig stores the form as the override of the host.
func (a *App) saveHostConfig(d *agentDialog) bool {
	f := d.form
	cfg := f.config(a)
	api := a.api()
	if api == nil {
		return false
	}
	if err := api.SetAgentConfig(context.Background(), f.scope, &cfg); err != nil {
		d.err = err.Error()
		return false
	}
	f.saved, f.override = cfg, true
	a.refreshAgentStates()
	return true
}

// resetHostConfig removes the override: the host follows the global default again.
func (a *App) resetHostConfig(d *agentDialog) {
	api := a.api()
	if api == nil {
		return
	}
	if err := api.SetAgentConfig(context.Background(), d.form.scope, nil); err != nil {
		d.err = err.Error()
		return
	}
	d.err = ""
	d.form.load(a)
	a.refreshAgentStates()
}

func (a *App) agentConfigBody(c *ui.Context, tk *Tokens, d *agentDialog) {
	f := d.form
	msg := tr("这台主机现在用全局默认配置。改动后保存，就成了它自己的配置。")
	if f.override {
		msg = tr("这台主机有自己的配置，不随全局默认变化。「恢复默认」会去掉它。")
	}
	ui.Text(c, msg).FontSize(12).TextColor(tk.Muted)
	f.view(a, c, tk, nil)
}

func para(c *ui.Context, tk *Tokens, s string) {
	ui.Text(c, s).FontSize(12.5).TextColor(tk.Muted)
}

// facts is a short bordered list of "what: how".
func facts(c *ui.Context, tk *Tokens, key string, rows [][2]string) {
	ui.Column(c.Key(key)).Radius(8).Border(1, tk.Line).Clip().Children(func() {
		for i, r := range rows {
			row := ui.Row(c.Key(fmt.Sprintf("%s%d", key, i))).Padding(7, 10).Gap(10).AlignItems(ui.Start)
			if i > 0 {
				row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
			}
			row.Children(func() {
				ui.Text(c, r[0]).Width(84).Shrink(0).FontSize(12).TextColor(tk.Muted)
				ui.Text(c, r[1]).FontSize(12).Grow(1).Basis(0).MinWidth(0).Selectable()
			})
		}
	})
}

func joinOrNone(l []string) string {
	if len(l) == 0 {
		return tr("（无）")
	}
	return strings.Join(l, "  ")
}

func (a *App) agentInstallBody(c *ui.Context, tk *Tokens, d *agentDialog) {
	intro := tr("将在 %s 上安装主机监控服务。它只做记录：流量、CPU/内存/磁盘、联网是否中断、到指定目标的路由是否变化；不监听端口、不接受外部连接、不常驻。")
	if d.kind == "upgrade" {
		intro = tr("将在 %s 上升级主机监控服务。它只做记录：流量、CPU/内存/磁盘、联网是否中断、到指定目标的路由是否变化；不监听端口、不接受外部连接、不常驻。")
	}
	ui.Text(c, fmt.Sprintf(intro, a.hostNames(d.ids))).FontSize(12.5)
	if d.kind == "upgrade" {
		para(c, tk, tr("升级只替换脚本，已记录的数据和 install_id 保持不变。"))
	}
	var rows [][2]string
	if d.linux {
		rows = append(rows,
			[2]string{tr("脚本"), "/usr/local/lib/vpsmaster/agent.sh、agent-route.sh"},
			[2]string{tr("配置"), "/etc/vpsmaster/agent.conf"},
			[2]string{tr("数据"), "/var/lib/vpsmaster/"},
			[2]string{tr("定时器"), tr("systemd 定时器 vpsmaster-agent.timer、vpsmaster-agent-route.timer；没有 systemd 时写 /etc/cron.d/vpsmaster-agent")},
		)
	}
	if d.windows {
		rows = append(rows,
			[2]string{tr("脚本（Windows）"), `C:\ProgramData\VPSMaster\agent.ps1、agent-route.ps1`},
			[2]string{tr("配置和数据"), `C:\ProgramData\VPSMaster\agent.conf、data\`},
			[2]string{tr("计划任务"), "VPSMaster Agent、VPSMaster Agent Route"},
		)
	}
	ui.Text(c, tr("将创建")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
	facts(c, tk, "ag-files", rows)

	ui.Text(c, tr("占用估算")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
	var est []string
	if d.linux {
		est = append(est, tr("Linux：每次约 5–15 毫秒 CPU，不常驻、内存 0，磁盘稳态不到 5 MB，每天写盘不到 1 MB。"))
	}
	if d.windows {
		est = append(est, tr("Windows：每次启动 PowerShell 约 0.2–0.4 秒 CPU，平均约 0.2% CPU，内存不常驻。"))
	}
	para(c, tk, strings.Join(est, "\n"))

	ui.Text(c, tr("将探测的目标")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
	cfg := d.cfg
	facts(c, tk, "ag-targets", [][2]string{
		{tr("联网检查"), joinOrNone(cfg.InternetTargets) + "\n" + fmt.Sprintf(tr("每 %s 一次"), netIntervalLabel(cfg.NetIntervalS))},
		{tr("自定义目标"), joinOrNone(cfg.CustomTargets)},
		{tr("路由检查"), joinOrNone(cfg.RouteTargets) + "\n" + fmt.Sprintf(tr("每 %s 一次"), routeCycleLabel(cfg.RouteIntervalMin))},
	})
	ui.Text(c, tr("安装后会向这些地址发少量 ping / traceroute（流量极小），不发送任何主机数据。目标可以在设置的「主机监控代理」页修改。")).FontSize(12).TextColor(tk.Fg)

	ui.Text(c, tr("需要的权限")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
	var root []string
	if d.linux {
		root = append(root, tr("Linux 需要 root：应用会自动用 sudo 执行（用这台主机保存的登录密码）。密钥登录又没有免密 sudo 时会失败，并说明原因。"))
	}
	if d.windows {
		root = append(root, tr("Windows 需要用管理员账户登录；不会尝试绕过 UAC。"))
	}
	para(c, tk, strings.Join(root, "\n"))
}

func (a *App) agentUninstallBody(c *ui.Context, tk *Tokens, d *agentDialog) {
	ui.Text(c, fmt.Sprintf(tr("将从 %s 卸载主机监控服务：停用定时器，删除脚本。"), a.hostNames(d.ids))).FontSize(12.5)
	para(c, tk, tr("应用里已缓存的历史记录不受影响。卸载后这台主机的流量会回到由网卡计数或 vnstat 估算。"))
	ui.Switch(c, &d.deleteData).Label(tr("同时删除主机上的历史数据"))
	if d.deleteData {
		ui.Text(c, tr("主机上的流量、系统采样和事件记录会被删除，无法恢复。")).FontSize(12).TextColor(tk.Bad)
	} else {
		para(c, tk, tr("不勾选时，数据留在主机上，以后重装可以接着用。"))
	}
	if d.armed {
		ui.Text(c, tr("再点一次「确认卸载」才会执行。")).FontSize(12).TextColor(tk.Warn)
	}
}

func (a *App) agentPushBody(c *ui.Context, tk *Tokens, d *agentDialog) {
	ui.Text(c, fmt.Sprintf(tr("将把当前配置下发到 %d 台已安装主机监控服务的主机：%s。"), len(d.ids), a.hostNames(d.ids))).FontSize(12.5)
	para(c, tk, tr("会写主机上的配置文件（需要 root，自动用 sudo）；失败的主机保持旧配置，并在结果里写明原因。"))
}
