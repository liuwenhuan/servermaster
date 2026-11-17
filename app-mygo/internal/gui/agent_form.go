package gui

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/agent"
)

// iPulse is the page's icon: a heartbeat line.
var iPulse = icon(`<path d="M1.5 8.5h3l1.8-4.5 3 8 1.9-3.5h3.3"/>`, ``)

// Choices of the frequencies the user can pick. Values are what agent.Config holds.
var netIntervals = []int{60, 120, 300}

// routeCycles are the route check periods in minutes: 10 minutes to 7 days, 12 hours by default.
var routeCycles = []int{10, 30, 60, 120, 360, 720, 1440, 4320, 10080}

func netIntervalLabel(s int) string { return fmt.Sprintf(tr("%d 分钟"), s/60) }

func routeCycleLabel(m int) string {
	switch {
	case m < 60:
		return fmt.Sprintf(tr("%d 分钟"), m)
	case m < 1440:
		return fmt.Sprintf(tr("%d 小时"), m/60)
	}
	return fmt.Sprintf(tr("%d 天"), m/1440)
}

const (
	maxInternetTargets = 6
	maxCustomTargets   = 10
	maxRouteTargets    = 5
)

// agentForm edits one agent.Config: the global default (scope "") or the override of one host (scope = its id).
type agentForm struct {
	scope    string
	windows  bool
	override bool // the host has a configuration of its own
	saved    agent.Config
	base     agent.Config // what the fields not on the form (thresholds) start from

	internet, custom, route       []string
	inInternet, inCustom, inRoute string
	sysMin, thLoad, thMin         float64
	netInterval, routeCycle       int
	err, note                     string
}

// newAgentForm loads the configuration of scope into a form.
func (a *App) newAgentForm(scope string) *agentForm {
	f := &agentForm{scope: scope}
	if sv, ok := a.Core.Server(scope); ok && sv.OSFamily == "windows" {
		f.windows = true
	}
	f.load(a)
	return f
}

func (f *agentForm) load(a *App) {
	cfg := agent.Default(f.windows)
	if api := a.api(); api != nil {
		if c, ov, err := api.AgentConfig(context.Background(), f.scope); err == nil {
			cfg, f.override = fillDefaults(c, f.windows), ov
		}
	}
	f.setConfig(cfg)
	f.saved = cfg
	f.err = ""
}

// fillDefaults replaces the zero values of a configuration by the defaults.
func fillDefaults(c agent.Config, windows bool) agent.Config {
	d := agent.Default(windows)
	if c.NetIntervalS == 0 {
		c.NetIntervalS = d.NetIntervalS
	}
	if c.SysIntervalS == 0 {
		c.SysIntervalS = d.SysIntervalS
	}
	if c.RouteIntervalMin == 0 {
		c.RouteIntervalMin = d.RouteIntervalMin
	}
	if c.ThCPU == 0 {
		c.ThCPU = d.ThCPU
	}
	if c.ThMem == 0 {
		c.ThMem = d.ThMem
	}
	if c.ThDisk == 0 {
		c.ThDisk = d.ThDisk
	}
	if c.ThLoad == 0 {
		c.ThLoad = d.ThLoad
	}
	if c.ThMinutes == 0 {
		c.ThMinutes = d.ThMinutes
	}
	return c
}

func (f *agentForm) setConfig(c agent.Config) {
	f.base = c
	f.internet = slices.Clone(c.InternetTargets)
	f.custom = slices.Clone(c.CustomTargets)
	f.route = slices.Clone(c.RouteTargets)
	f.netInterval, f.routeCycle = c.NetIntervalS, c.RouteIntervalMin
	f.sysMin = float64(c.SysIntervalS) / 60
	f.thLoad, f.thMin = c.ThLoad, float64(c.ThMinutes)
}

// config is the configuration the fields stand for. The CPU, memory and disk thresholds of the global
// configuration follow the 监控与告警 page (they are not set twice).
func (f *agentForm) config(a *App) agent.Config {
	c := f.base
	c.InternetTargets = slices.Clone(f.internet)
	c.CustomTargets = slices.Clone(f.custom)
	c.RouteTargets = slices.Clone(f.route)
	c.NetIntervalS, c.RouteIntervalMin = f.netInterval, f.routeCycle
	c.SysIntervalS = int(min(max(f.sysMin, 1), 60)+0.5) * 60
	c.ThLoad = min(max(f.thLoad, 0.1), 64)
	c.ThMinutes = int(min(max(f.thMin, 1), 120) + 0.5)
	if f.scope == "" {
		c.ThCPU, c.ThMem, c.ThDisk = a.th.CPU, a.th.Mem, a.th.Disk
	}
	return c
}

// add puts a typed target into a list after checking it.
func (f *agentForm) add(list *[]string, in *string, limit int) {
	t := strings.TrimSpace(*in)
	switch {
	case t == "":
		return
	case !validAgentTarget(t):
		f.err = tr("目标只能是域名或 IP 地址（字母、数字和 . : _ - ）")
		return
	case slices.Contains(*list, t):
		*in = ""
		return
	case len(*list) >= limit:
		f.err = fmt.Sprintf(tr("最多 %d 个目标"), limit)
		return
	}
	*list = append(*list, t)
	*in, f.err = "", ""
}

// agentRow is one row of the form: the title and its explanation above, the controls under them. Wide controls wrap
// instead of pushing the page sideways, which keeps the form usable down to the narrowest window.
func agentRow(c *ui.Context, tk *Tokens, key, title, hint string, body func()) {
	ui.Column(c.Key(key)).Padding(9, 12).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		ui.Text(c, title).FontSize(13)
		if hint != "" {
			ui.Text(c, hint).FontSize(11.5).TextColor(tk.Muted)
		}
		body()
	})
}

// targetEditor shows a list of targets as removable chips and an input to add one.
func (f *agentForm) targetEditor(c *ui.Context, tk *Tokens, key string, list *[]string, in *string, limit int, placeholder string) {
	if len(*list) > 0 {
		ui.Row(c.Key(key + "-chips")).Gap(6).Wrap().Children(func() {
			for i, t := range *list {
				b := ui.ButtonBase(c.Key(key+"-"+t)).Height(26).Padding(0, 6, 0, 10).Radius(999).Row().AlignItems(ui.Center).Gap(4).Border(1, tk.Line).
					Background(tk.Sunken).Cursor(ui.CursorPointer).Shrink(0).Tooltip(tr("移除")).Label(tr("移除 ") + t)
				b.Children(func() {
					ui.Text(c, t).Font(fontMono).FontSize(12)
					ui.Icon(c, iX).FontSize(11).TextColor(tk.Faint)
				})
				if b.Clicked() {
					*list = slices.Delete(slices.Clone(*list), i, i+1)
					break
				}
			}
		})
	}
	ui.Row(c.Key(key + "-add")).Gap(8).AlignItems(ui.Center).Children(func() {
		sub := ui.TextInput(c, in).Placeholder(placeholder).Grow(1).Basis(0).MinWidth(0).Submitted()
		if smallButton(c, tk, tr("添加"), iPlus).Clicked() || sub {
			f.add(list, in, limit)
		}
	})
}

// chips picks one of a few values.
func chips[T comparable](c *ui.Context, tk *Tokens, key string, vals []T, cur *T, label func(T) string) {
	ui.Row(c.Key(key)).Gap(6).Wrap().Children(func() {
		for _, v := range vals {
			if chip(c, tk, key+label(v), label(v), *cur == v).Clicked() {
				*cur = v
			}
		}
	})
}

// view draws the whole form. onMonitor, when set, is the jump to the 监控与告警 page.
func (f *agentForm) view(a *App, c *ui.Context, tk *Tokens, onMonitor func()) {
	nets := slices.Clone(netIntervals)
	if !slices.Contains(nets, f.netInterval) {
		nets = append(nets, f.netInterval)
	}
	cycles := slices.Clone(routeCycles)
	if !slices.Contains(cycles, f.routeCycle) {
		cycles = append(cycles, f.routeCycle)
		slices.Sort(cycles)
	}
	a.block(c, tk, tr("联网检查"), nil, func() {
		agentRow(c, tk, "af-internet", tr("互联网检查目标"), tr("这些目标全部连续两次不通，才记为「互联网中断」；留空则不做互联网检查。"), func() {
			f.targetEditor(c, tk, "in", &f.internet, &f.inInternet, maxInternetTargets, "1.1.1.1")
		})
		agentRow(c, tk, "af-custom", tr("自定义目标"), tr("业务服务器、网关等，域名或 IP；每个单独判断，连续两次不通才记录。"), func() {
			f.targetEditor(c, tk, "cu", &f.custom, &f.inCustom, maxCustomTargets, "db.example.com")
		})
		agentRow(c, tk, "af-net", tr("检查间隔"), f.netHint(), func() {
			chips(c, tk, "net", nets, &f.netInterval, netIntervalLabel)
		})
	})
	a.block(c, tk, tr("系统采样"), nil, func() {
		agentRow(c, tk, "af-sys", tr("采样间隔"), tr("每隔这么久记录一次 CPU、负载、内存和磁盘；主机上保留 14 天。"), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.NumberInput(c, &f.sysMin, 1, 60, 1).Width(96)
				ui.Text(c, tr("分钟（1–60）")).TextColor(tk.Faint).FontSize(12)
			})
		})
	})
	a.block(c, tk, tr("路由检查"), nil, func() {
		agentRow(c, tk, "af-route", tr("路由检查目标"), tr("最多 5 个。路径变化会记入历史运行日志，没变就不记。"), func() {
			f.targetEditor(c, tk, "ro", &f.route, &f.inRoute, maxRouteTargets, "1.1.1.1")
		})
		agentRow(c, tk, "af-cycle", tr("检查周期"), tr("默认每 12 小时一次；traceroute 每次要二三十秒，不必太频繁。"), func() {
			chips(c, tk, "cycle", cycles, &f.routeCycle, routeCycleLabel)
		})
	})
	a.block(c, tk, tr("阈值告警"), nil, func() {
		agentRow(c, tk, "af-th", tr("CPU、内存、磁盘阈值"), "", func() {
			th := fmt.Sprintf(tr("引用「监控与告警」页：CPU %.0f%%，内存 %.0f%%，磁盘 %.0f%%。"), a.th.CPU, a.th.Mem, a.th.Disk)
			if f.scope != "" {
				th = fmt.Sprintf(tr("这台主机按 CPU %.0f%%，内存 %.0f%%，磁盘 %.0f%% 判断（在「监控与告警」页修改）。"), f.base.ThCPU, f.base.ThMem, f.base.ThDisk)
			}
			ui.Text(c, th).FontSize(12).TextColor(tk.Muted)
			if onMonitor != nil {
				ui.Row(c).Children(func() {
					if smallButton(c, tk, tr("前往「监控与告警」"), iChev).Clicked() {
						onMonitor()
					}
				})
			}
		})
		agentRow(c, tk, "af-load", tr("负载阈值（每核）"), tr("1 分钟平均负载除以核数，超过就算。"), func() {
			ui.NumberInput(c, &f.thLoad, 0.1, 64, 0.5).Width(96)
		})
		agentRow(c, tk, "af-min", tr("持续分钟数"), tr("超过阈值并持续这么久才记录，避免瞬时波动。"), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.NumberInput(c, &f.thMin, 1, 120, 1).Width(96)
				ui.Text(c, tr("分钟")).TextColor(tk.Faint).FontSize(12)
			})
		})
	})
	errorBox(c, tk, f.err)
}

func (f *agentForm) netHint() string {
	if f.windows {
		return tr("Windows 主机默认每 2 分钟一次（PowerShell 启动比较重）；中断的判定会相应晚一些。")
	}
	return tr("每隔这么久检查一次；连续两次不通才算中断，所以最晚约两个间隔后才能发现。")
}

// autosave writes the configuration when the fields hold a valid one that differs from what was saved last.
func (f *agentForm) autosave(a *App) {
	cfg := f.config(a)
	if reflect.DeepEqual(cfg, f.saved) {
		return
	}
	f.saved = cfg // also after a failure: it is retried when the user changes something
	api := a.api()
	if api == nil {
		return
	}
	if err := api.SetAgentConfig(context.Background(), f.scope, &cfg); err != nil {
		f.err = err.Error()
		return
	}
	f.err = ""
	a.refreshAgentStates()
}
