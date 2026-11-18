package gui

import (
	"log"
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// Settings tabs, in display order.
const (
	tabLook = iota
	tabMonitor
	tabGroups
	tabHistory
	tabAIChats
	tabTemplates
	tabTransfer
	tabModels
	tabTests
	tabBilling
	tabExternal
	tabAgent
	tabPlugins
	tabProxy
	tabUpdate
)

type settingsTab struct {
	id    int
	label string
	group string
	icon  *ui.SVG
	build func(a *App, c *ui.Context, tk *Tokens)
}

func settingsTabs() []settingsTab {
	return []settingsTab{
		{tabLook, "外观", "通用", iTheme, (*App).pageLook},
		{tabProxy, "代理", "通用", iGlobe, (*App).pageProxy},
		{tabMonitor, "监控与告警", "通用", iBell, (*App).pageMonitor},
		{tabGroups, "分组", "通用", iFolder, (*App).pageGroups},
		{tabUpdate, "关于与更新", "通用", iRefresh, (*App).pageUpdate},
		{tabModels, "模型", "助手与指令", iChat, (*App).pageModels},
		{tabTemplates, "指令", "助手与指令", iSnip, (*App).pageTemplates},
		{tabPlugins, "插件", "助手与指令", iPlug, (*App).pagePlugins},
		{tabExternal, "AI 与自动化", "助手与指令", iShield, (*App).pageExternal},
		{tabHistory, "执行记录", "助手与指令", iList, (*App).pageHistory},
		{tabAIChats, "助手对话记录", "助手与指令", iChat, (*App).pageAIChats},
		{tabTests, "测试", "服务与费用", iRoute, (*App).pageTests},
		{tabBilling, "费用", "服务与费用", iWallet, (*App).pageBilling},
		{tabAgent, "主机监控", "服务与费用", iPulse, (*App).pageAgent},
		{tabTransfer, "导入与导出", "数据", iSave, (*App).pageTransfer},
	}
}

// settingsSheet is the state of the settings panel.
type settingsSheet struct {
	tab int // index into settingsTabs()

	cpu, mem, disk float64 // threshold inputs
	aiSteps        float64 // assistant tool rounds per turn

	newGroup  string
	renaming  string
	renameTo  string
	deleting  string
	groupErr  string
	themeIdx  int
	glassIdx  int
	langIdx   int
	fontSel   [2]string    // the font pickers' text: interface, monospaced
	fontSync  [2][2]string // the "system default" label and the family fontSel was last filled from
	pageState map[string]any
	hist      *histState
	tpl       *tplState
	xf        *xferState
	mdl       *modelState
	tst       *testSetState
	bil       *billSetState
	agf       *agentForm
	rep       *repSetState
}

// openSettings opens the panel; tab is a label like "分组" or "" for the first page.
func (a *App) openSettings(tab string) {
	s := &settingsSheet{cpu: a.th.CPU, mem: a.th.Mem, disk: a.th.Disk, aiSteps: float64(a.aiSteps()), pageState: map[string]any{}}
	for i, t := range settingsTabs() {
		if t.label == tab {
			s.tab = i
		}
	}
	a.takeSlot()
	a.settings = s
}

// settingsPage is the settings: the whole window below the title bar, not a sheet beside the servers. On the
// left a navigation panel with the pages in groups; on the right the page, in a column no wider than reads well
// whose cards stand out from the window's background. A narrow window gets a strip of tabs instead.
func (a *App) settingsPage(c *ui.Context, tk *Tokens, w float32) {
	s := a.settings
	tabs := settingsTabs()
	labels := make([]string, len(tabs))
	for i, t := range tabs {
		labels[i] = tr(t.label)
	}
	wide := w >= settingsNavBreakpoint
	page := func() {
		if a.settings == nil {
			return
		}
		ui.Scroll(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ui.Row(c).Justify(ui.Center).Children(func() {
				pad := float32(32)
				if !wide {
					pad = 14
				}
				top := float32(26)
				if wide {
					top = 0 // the close bar above already gives the page its space
				}
				ui.Column(c.Key(tabs[s.tab].label)).Grow(1).Basis(0).MinWidth(0).MaxWidth(880).Padding(top, pad, 36, pad).Gap(16).Children(func() {
					tabs[s.tab].build(a, c, tk)
				})
			})
		})
	}
	ui.Column(c.Key("settings")).Grow(1).Basis(0).MinHeight(0).Background(tk.Win).Transition(dockIn(false)).Children(func() {
		if !wide {
			a.surface(ui.Row(c).Height(48).Shrink(0).Padding(0, 8, 0, 6).Gap(6).AlignItems(ui.Center), tk).
				BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
				ui.Text(c, tr("设置")).FontWeight(650).FontSize(14).SingleLine().Padding(0, 0, 0, 8)
				ui.Spacer(c)
				a.settingsClose(c, tk)
			})
			if a.settings == nil {
				return
			}
			if i := pillTabs(c, tk, labels, s.tab); i >= 0 {
				s.tab = i
			}
			page()
			return
		}
		ui.Row(c).Grow(1).Basis(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.surface(ui.Column(c.Key("nav")).Width(232).Shrink(0), tk).BorderWidth(0, 1, 0, 0).BorderColor(tk.Line).Children(func() {
				ui.Row(c).Height(56).Shrink(0).Padding(0, 12, 0, 20).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tr("设置")).FontWeight(650).FontSize(16).SingleLine()
				})
				if a.settings == nil {
					return
				}
				ui.Scroll(c).Grow(1).Basis(0).Children(func() {
					ui.Column(c).Padding(0, 10, 14, 10).Gap(2).Children(func() {
						group := ""
						for i, t := range tabs {
							if t.group != group {
								group = t.group
								ui.Text(c.Key("g-"+group), tr(group)).FontSize(11).FontWeight(650).TextColor(tk.Faint).LetterSpacing(0.3).Padding(14, 10, 4, 10)
							}
							on := i == s.tab
							b := ui.ButtonBase(c.Key("nv"+t.label)).Height(36).Padding(0, 10).Radius(8).Row().AlignItems(ui.Center).Gap(10).Justify(ui.Start).Cursor(ui.CursorPointer)
							bg, fg := ui.Transparent, tk.Muted
							if on {
								bg, fg = tk.AccentWeak, tk.Accent
							} else if b.Hovered() {
								bg = tk.Sunken
							}
							b.Background(bg)
							b.Children(func() {
								ui.Icon(c, t.icon).FontSize(16).TextColor(fg)
								tt := ui.Text(c, tr(t.label)).TextColor(fg).FontSize(13).SingleLine()
								if on {
									tt.FontWeight(600)
								}
							})
							if b.Clicked() {
								s.tab = i
							}
						}
					})
				})
			})
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				// Closed like every other page: an X at the top right, not a back arrow on the left. It has its own bar,
				// level with the "设置" title, so no page's own top-right controls (a plug-in's switch) can sit under it.
				ui.Row(c.Key("close")).Height(56).Shrink(0).Padding(0, 14, 0, 0).AlignItems(ui.Center).Justify(ui.End).Children(func() {
					a.settingsClose(c, tk)
				})
				page()
			})
		})
	})
}

// settingsClose is the settings page's X: it closes the page as the X of the other pages and dialogs does.
func (a *App) settingsClose(c *ui.Context, tk *Tokens) {
	if a.iconButton(c, tk, iX, "", tr("关闭设置"), false, 0).Clicked() {
		a.settings = nil
	}
}

// settingsNavBreakpoint is the window width from which the settings show their page list at the side.
const settingsNavBreakpoint = 640

func (a *App) pageLook(c *ui.Context, tk *Tokens) {
	s := a.settings
	pageTitle(c, tk, tr("外观"), tr("浅色、深色或跟随系统；切换时有一次短暂的渐变过渡。"))
	a.block(c, tk, tr("主题"), nil, func() {
		rowi(c, tk, "theme", tr("界面主题"), tr("跟随系统会在系统切换深浅色时自动变化"), func() {
			s.themeIdx = int(a.themeMode)
			ui.Segmented(c, &s.themeIdx, tr("跟随系统"), tr("浅色"), tr("深色"))
			if s.themeIdx != int(a.themeMode) {
				a.setTheme(ThemeMode(s.themeIdx))
			}
		})
	})
	a.block(c, tk, tr("液态玻璃"), nil, func() {
		rowi(c, tk, "glass", tr("玻璃效果"), tr("标题栏、侧栏、卡片和对话框变成半透明的玻璃，透出后面的柔和色彩；标题栏上的外观按钮会在浅色、浅色·玻璃、深色、深色·玻璃之间轮换"), func() {
			s.glassIdx = a.glass
			ui.Segmented(c, &s.glassIdx, tr("关"), tr("标准"), tr("清透"))
			if s.glassIdx != a.glass {
				a.setGlass(s.glassIdx)
			}
		})
	})
	a.block(c, tk, tr("主机卡片"), nil, func() {
		rowi(c, tk, "cardnet", tr("主机卡片显示三网信息"), tr("在卡片底部显示电信、联通、移动的回程线路、延迟和丢包。打开后，应用会定时从每台主机测试到三网的情况；在这个区域右键可以立即测试"), func() {
			on := a.cardNetOn()
			v := on
			ui.Switch(c.Key("on"), &v).Label(tr("显示三网信息"))
			if v && !on {
				a.netConfirm = true // turning it on logs in to the hosts and installs a tool: ask first
			} else if !v && on {
				a.setCardNet(false)
			}
		})
		if a.cardNetOn() {
			a.cardNetInterval(c, tk, "cardnet-route", tr("回程线路测试间隔"), tr("多久追踪一次从主机到三网的回程路由"),
				nettest.KeyCardNetRouteHours, nettest.DefaultRouteHours,
				[]intervalChoice{{6, tr("6 小时")}, {12, tr("12 小时")}, {24, tr("每天")}, {168, tr("每周")}})
			a.cardNetInterval(c, tk, "cardnet-ping", tr("延迟和丢包测试间隔"), tr("多久测一次从主机到三网的延迟和丢包"),
				nettest.KeyCardNetPingMinutes, nettest.DefaultPingMinutes,
				[]intervalChoice{{15, tr("15 分钟")}, {30, tr("30 分钟")}, {60, tr("1 小时")}, {360, tr("6 小时")}})
		}
	})
	a.fontBlock(c, tk)
	a.block(c, tk, tr("语言"), nil, func() {
		rowi(c, tk, "lang", tr("界面语言"), tr("跟随系统会按系统语言选择；助手也会用这里的语言回答"), func() {
			opts := []string{tr("跟随系统")}
			codes := []string{"auto"}
			for _, l := range i18n.Languages() {
				opts = append(opts, l.Name)
				codes = append(codes, string(l.Lang))
			}
			s.langIdx = 0
			for i, code := range codes {
				if code == a.langMode() {
					s.langIdx = i
				}
			}
			ui.Segmented(c, &s.langIdx, opts...)
			if codes[s.langIdx] != a.langMode() {
				a.setLang(codes[s.langIdx])
			}
		})
	})
}

var pollChoices = []struct {
	sec   int
	label string
}{{10, tr("10 秒")}, {30, tr("30 秒")}, {60, tr("1 分钟")}, {300, tr("5 分钟")}}

func (a *App) pageMonitor(c *ui.Context, tk *Tokens) {
	s := a.settings
	pageTitle(c, tk, tr("监控与告警"), tr("超过阈值的服务器卡片会标为「需关注」，并在状态里写明原因。"))
	cur := a.pollSec
	if cur == 0 {
		cur = defaultPollSec
	}
	a.block(c, tk, tr("轮询间隔"), nil, func() {
		rowi(c, tk, "poll", tr("采集频率"), tr("打开详情的那台服务器始终每 5 秒采集一次"), func() {
			for _, p := range pollChoices {
				if chip(c, tk, tr(p.label), tr(p.label), cur == p.sec).Clicked() {
					a.setPoll(p.sec)
				}
			}
		})
	})
	a.block(c, tk, tr("告警阈值"), nil, func() {
		num := func(key, title, hint string, v *float64) {
			rowi(c, tk, key, title, hint, func() {
				ui.NumberInput(c, v, 1, 100, 5).Width(96)
				ui.Text(c, "%").TextColor(tk.Faint)
			})
		}
		num("cpu", "CPU", tr("持续高于这个值标为偏高"), &s.cpu)
		num("mem", tr("内存"), tr("已用内存占比"), &s.mem)
		num("disk", tr("磁盘"), tr("根分区占用"), &s.disk)
	})
	a.setThresholds(monitor.Thresholds{CPU: clampPct(s.cpu), Mem: clampPct(s.mem), Disk: clampPct(s.disk)})
	// The banner goes when nothing is open, so ignored prompts are also restored here.
	if ignored := a.attnState().IgnoredList(); len(ignored) > 0 {
		a.block(c, tk, tr("已忽略的提示"), nil, func() { a.attnIgnored(c, tk, ignored) })
	}
}

func clampPct(v float64) float64 { return min(max(float64(int(v+0.5)), 1), 100) }

func (a *App) pageGroups(c *ui.Context, tk *Tokens) {
	s := a.settings
	pageTitle(c, tk, tr("分组"), tr("分组显示为主页顶部的页签。卡片菜单里的「移动到分组」可以把服务器放进来。"))
	add := func() {
		name := s.newGroup
		if err := a.newGroup(name); err != nil {
			s.groupErr = err.Error()
			return
		}
		s.newGroup, s.groupErr = "", ""
	}
	a.block(c, tk, tr("新建分组"), nil, func() {
		rowCustom(c, tk, "new", func() {
			if ui.TextInput(c, &s.newGroup).Placeholder(tr("例如：生产、备份")).Submitted() {
				add()
			}
		}, func() {
			if accentButton(c, tk, tr("添加"), iPlus).Clicked() {
				add()
			}
		})
	})
	errorBox(c, tk, s.groupErr)
	a.block(c, tk, tr("顺序"), nil, func() {
		for i, g := range a.groups {
			a.groupRow(c, tk, s, i, g)
		}
		if len(a.groups) == 0 {
			rowi(c, tk, "none", tr("还没有分组"), "", nil)
		}
	})
}

func (a *App) groupRow(c *ui.Context, tk *Tokens, s *settingsSheet, i int, g string) {
	fixed := g == ungrouped
	rowCustom(c, tk, "g-"+g, func() {
		if s.renaming == g {
			if ui.TextInput(c, &s.renameTo).AutoFocus().Submitted() {
				a.doRename(s)
			}
			return
		}
		ui.Text(c, g).FontWeight(600)
		ui.Textf(c, tr("%d 台"), a.groupCount(g)).FontSize(11.5).TextColor(tk.Muted)
	}, func() {
		if s.renaming == g {
			if accentButton(c, tk, tr("保存"), nil).Clicked() {
				a.doRename(s)
			}
			if smallButton(c, tk, tr("取消"), nil).Clicked() {
				s.renaming, s.groupErr = "", ""
			}
			return
		}
		up := a.iconButton(c, tk, iUp, "", tr("上移"), false, 0)
		down := a.iconButton(c, tk, iDown, "", tr("下移"), false, 0)
		if up.Clicked() && i > 0 {
			a.shiftGroup(g, -1)
		}
		if down.Clicked() && i < len(a.groups)-1 {
			a.shiftGroup(g, 1)
		}
		if fixed {
			return
		}
		if a.iconButton(c, tk, iEdit, "", tr("重命名"), false, 0).Clicked() {
			s.renaming, s.renameTo, s.groupErr = g, g, ""
		}
		armed := s.deleting == g
		label := tr("删除")
		if armed {
			label = tr("确认删除")
		}
		if dangerButton(c, tk, label, armed).Clicked() {
			if armed {
				s.deleting = ""
				if err := a.deleteGroup(g); err != nil {
					s.groupErr = err.Error()
				}
			} else {
				s.deleting = g
			}
		}
	})
}

func (a *App) doRename(s *settingsSheet) {
	if err := a.renameGroup(s.renaming, s.renameTo); err != nil {
		s.groupErr = err.Error()
		return
	}
	s.renaming, s.groupErr = "", ""
}

// intervalChoice is one stop of a test interval picker (the value in the unit of its setting).
type intervalChoice struct {
	v     int
	label string
}

// cardNetInterval is a row of chips that sets how often one of the three-carrier tests runs. A value the assistant set
// that is not one of the stops is shown as a chip of its own, so the page always says what is in force.
func (a *App) cardNetInterval(c *ui.Context, tk *Tokens, key, title, hint, setting string, def int, choices []intervalChoice) {
	cur := int(a.settingFloat(setting, float64(def)))
	if !slices.ContainsFunc(choices, func(x intervalChoice) bool { return x.v == cur }) {
		choices = append(slices.Clone(choices), intervalChoice{cur, strconv.Itoa(cur)})
	}
	rowi(c, tk, key, title, hint, func() {
		for _, x := range choices {
			if chip(c, tk, key+strconv.Itoa(x.v), x.label, cur == x.v).Clicked() && cur != x.v {
				if _, err := a.formAction("settings.set", map[string]any{"key": setting, "value": strconv.Itoa(x.v)}); err != nil {
					log.Printf("save %s: %v", setting, err)
				}
			}
		}
	})
}
