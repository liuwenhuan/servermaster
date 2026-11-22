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
	tabAI
	tabTests
	tabBilling
	tabPlugins
	tabNetwork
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
		{tabNetwork, "网络", "通用", iGlobe, (*App).pageNetwork},
		{tabAI, "AI助手", "通用", iChat, (*App).pageAI},
		{tabMonitor, "监控与告警", "服务器运维", iBell, (*App).pageMonitor},
		{tabTests, "网络测试参数", "服务器运维", iRoute, (*App).pageTests},
		{tabTemplates, "指令", "服务器运维", iSnip, (*App).pageTemplates},
		{tabPlugins, "插件", "服务器运维", iPlug, (*App).pagePlugins},
		{tabBilling, "费用", "数据", iWallet, (*App).pageBilling},
		{tabHistory, "指令执行记录", "数据", iList, (*App).pageHistory},
		{tabAIChats, "助手对话记录", "数据", iChat, (*App).pageAIChats},
		{tabTransfer, "导入与导出", "数据", iSave, (*App).pageTransfer},
		{tabUpdate, "关于与更新", "关于", iRefresh, (*App).pageUpdate},
	}
}

// settingsMoved maps the labels of pages that became part of another page to that page, so a link (or a test) that
// opens the old page lands where its settings are now.
var settingsMoved = map[string]string{
	"分组":     "外观",
	"代理":     "网络",
	"终端":     "网络",
	"执行记录":   "指令执行记录",
	"主机监控代理": "监控与告警",
}

// settingsSheet is the state of the settings panel.
type settingsSheet struct {
	tab    int    // index into settingsTabs()
	reveal string // the part of the page to scroll to (a page merged into this one was asked for), "" for none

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
	if a.denyView() {
		return
	}
	s := &settingsSheet{cpu: a.th.CPU, mem: a.th.Mem, disk: a.th.Disk, aiSteps: float64(a.aiSteps()), pageState: map[string]any{}}
	for old, now := range settingsMoved {
		if tab == old || tab == tr(old) {
			tab, s.reveal = now, old
		}
	}
	for i, t := range settingsTabs() {
		// the label as written in the source, or as the interface says it now (callers pass tr("费用") and the like)
		if t.label == tab || tr(t.label) == tab {
			s.tab = i
		}
	}
	a.takeSlot()
	a.settings = s
}

// settingsPage is the settings: the whole window below the title bar, not a sheet beside the servers. On the
// left a navigation panel with the pages in groups (a divider between them, no group names); on the right the page, in a column no wider than reads well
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
						for i, t := range tabs {
							if i == 0 {
								ui.Box(c.Key("g-top")).Height(6).Shrink(0)
							} else if t.group != tabs[i-1].group {
								ui.Box(c.Key("g-"+t.group)).Height(1).Shrink(0).Margin(8, 10, 8, 10).Background(tk.Line)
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
				ui.Row(c.Key("close")).Height(56).Shrink(0).Padding(0, 8, 0, 0).AlignItems(ui.Center).Justify(ui.End).Children(func() {
					a.settingsClose(c, tk)
				})
				page()
			})
		})
	})
}

// settingsRowWidth is the width a control has in a row of a settings page: the page's column less its padding, the
// block's border and the row's padding.
func (a *App) settingsRowWidth() float32 {
	w, pad := a.sizes().winW, float32(14)
	if w >= settingsNavBreakpoint {
		w, pad = w-232, 32
	}
	return min(w, 880) - 2*pad - 2 - 24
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
	pageTitle(c, tk, tr("外观"), "")
	a.block(c, tk, tr("语言"), nil, func() {
		rowi(c, tk, "lang", tr("界面语言"), "", func() {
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
			a.segmentedFit(c, tk, "lang-seg", &s.langIdx, a.settingsRowWidth(), false, opts...)
			if codes[s.langIdx] != a.langMode() {
				a.setLang(codes[s.langIdx])
			}
		})
	})
	a.block(c, tk, tr("主题"), nil, func() {
		rowi(c, tk, "theme", tr("界面主题"), "", func() {
			s.themeIdx = int(a.themeMode)
			ui.Segmented(c, &s.themeIdx, tr("跟随系统"), tr("浅色"), tr("深色"))
			if s.themeIdx != int(a.themeMode) {
				a.setTheme(ThemeMode(s.themeIdx))
			}
		})
	})
	a.block(c, tk, tr("液态玻璃"), nil, func() {
		rowi(c, tk, "glass", tr("玻璃效果"), "", func() {
			s.glassIdx = a.glass
			ui.Segmented(c, &s.glassIdx, tr("关"), tr("标准"), tr("清透"))
			if s.glassIdx != a.glass {
				a.setGlass(s.glassIdx)
			}
		})
	})
	a.block(c, tk, tr("主机卡片"), nil, func() {
		rowi(c, tk, "cardnet", tr("主机卡片显示三网信息"), tr("会登录每台主机：每次采集测延迟和丢包，每天追踪回程"), func() {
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
			a.cardNetInterval(c, tk, "cardnet-route", tr("回程线路测试间隔"), "",
				nettest.KeyCardNetRouteHours, nettest.DefaultRouteHours,
				[]intervalChoice{{6, tr("6 小时")}, {12, tr("12 小时")}, {24, tr("每天")}, {168, tr("每周")}})
		}
	})
	a.modeBlock(c, tk)
	a.fontBlock(c, tk)
	a.groupsSection(c, tk) // 分组 is part of the page, at its end
}

var pollChoices = []struct {
	sec   int
	label string
}{{10, tr("10 秒")}, {30, tr("30 秒")}, {60, tr("1 分钟")}, {300, tr("5 分钟")}}

func (a *App) pageMonitor(c *ui.Context, tk *Tokens) {
	s := a.settings
	pageTitle(c, tk, tr("监控与告警"), "")
	cur := a.pollSec
	if cur == 0 {
		cur = defaultPollSec
	}
	a.block(c, tk, tr("轮询间隔"), nil, func() {
		rowi(c, tk, "poll", tr("采集频率"), tr("打开详情的服务器固定每 5 秒采集"), func() {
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
		num("cpu", "CPU", "", &s.cpu)
		num("mem", tr("内存"), "", &s.mem)
		num("disk", tr("磁盘"), "", &s.disk)
	})
	a.setThresholds(monitor.Thresholds{CPU: clampPct(s.cpu), Mem: clampPct(s.mem), Disk: clampPct(s.disk)})
	// The banner goes when nothing is open, so ignored prompts are also restored here.
	if ignored := a.attnState().IgnoredList(); len(ignored) > 0 {
		a.block(c, tk, tr("已忽略的提示"), nil, func() { a.attnIgnored(c, tk, ignored) })
	}
	a.agentSection(c, tk)
}

func clampPct(v float64) float64 { return min(max(float64(int(v+0.5)), 1), 100) }

// groupsSection is the 分组 part of the 外观 page.
func (a *App) groupsSection(c *ui.Context, tk *Tokens) {
	s := a.settings
	a.sectionTitle(c, tk, "分组", "")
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
