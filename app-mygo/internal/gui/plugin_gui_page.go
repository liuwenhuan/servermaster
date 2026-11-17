package gui

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// pguiPage is the state of the 插件 page of the settings.
type pguiPage struct {
	loaded   bool
	list     []pguiInfo
	gMCP     bool
	gCLI     bool
	err, msg string
	sel      string // the plug-in whose detail is open; "" = the list
	det      *pguiDet
}

// pguiDet is the detail page of one plug-in: the form of the shown profile and what is being done on it.
type pguiDet struct {
	d       pguiDetail
	profile string // the profile whose form is shown
	loaded  string // the profile the form was filled from

	vals    map[string]*string
	bools   map[string]*bool
	secrets map[string]*string // typed, not yet saved
	saved   map[string]bool    // the secret is stored
	clear   map[string]bool    // to be removed on the next save

	adding, renaming bool
	newName, renTo   string
	delProfile       bool

	testing bool
	test    *pguiTest
	helpOpen,
	helpSet bool
	manifest     string
	manifestOpen bool

	err, msg string
	delArmed bool
	rbArmed  bool
}

func (s *settingsSheet) pguiPage() *pguiPage {
	if p, ok := s.pageState["plugins"].(*pguiPage); ok {
		return p
	}
	p := &pguiPage{}
	s.pageState["plugins"] = p
	return p
}

func (p *pguiPage) reload(a *App) {
	b := a.plugAPI()
	if b == nil {
		return
	}
	p.loaded = true
	p.list = b.PluginList()
	p.gMCP, p.gCLI = b.PluginGlobalExpose()
	if p.sel != "" {
		if p.find(p.sel) == nil {
			p.sel, p.det = "", nil
			return
		}
		p.reloadDetail(a, false)
	}
}

func (p *pguiPage) find(id string) *pguiInfo {
	for i := range p.list {
		if p.list[i].ID == id {
			return &p.list[i]
		}
	}
	return nil
}

// reloadDetail re-reads the open plug-in; keepForm leaves what is typed alone.
func (p *pguiPage) reloadDetail(a *App, keepForm bool) {
	b := a.plugAPI()
	d, err := b.PluginDetail(p.sel)
	if err != nil {
		p.err, p.sel, p.det = err.Error(), "", nil
		return
	}
	if p.det == nil {
		p.det = &pguiDet{}
	}
	det := p.det
	det.d = d
	if det.profile == "" || !pguiHas(d.Profiles, det.profile) {
		det.profile = firstNonEmpty(d.Default, firstOf(d.Profiles))
		det.loaded = ""
	}
	if !det.helpSet {
		det.helpOpen, det.helpSet = !d.Configured, true
	}
	if !keepForm || det.loaded != det.profile {
		det.fill(a)
	}
}

func firstOf(l []string) string {
	if len(l) > 0 {
		return l[0]
	}
	return ""
}

func pguiHas(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// fill reads the saved values of the shown profile into the form.
func (det *pguiDet) fill(a *App) {
	det.vals, det.bools, det.secrets = map[string]*string{}, map[string]*bool{}, map[string]*string{}
	det.saved, det.clear = map[string]bool{}, map[string]bool{}
	det.loaded = det.profile
	var v pguiValues
	if det.profile != "" {
		if got, err := a.plugAPI().PluginSettings(det.d.ID, det.profile); err == nil {
			v = got
		} else {
			det.err = err.Error()
		}
	}
	for _, f := range det.d.Fields {
		val, ok := v.Values[f.Key]
		if !ok {
			val = f.Default
		}
		switch f.Type {
		case "bool":
			b := val == "true" || val == "1"
			det.bools[f.Key] = &b
		case "secret":
			s := ""
			det.secrets[f.Key] = &s
			det.saved[f.Key] = v.SecretSet[f.Key]
		default:
			s := val
			det.vals[f.Key] = &s
		}
	}
}

// pagePlugins is the 插件 page: the list, or the detail of one plug-in.
func (a *App) pagePlugins(c *ui.Context, tk *Tokens) {
	pg := a.settings.pguiPage()
	b := a.plugAPI()
	if b == nil {
		pageTitle(c, tk, tr("插件"), tr("插件给助手增加一组受管控的动作，比如管理 Cloudflare。"))
		note(c, tk, tr("这个版本里插件功能还不可用。"))
		return
	}
	if !pg.loaded || a.pg.stale.Swap(false) {
		pg.reload(a)
	}
	if pg.sel != "" && pg.det != nil {
		a.pguiDetailPage(c, tk, pg)
		return
	}
	a.pguiListPage(c, tk, pg)
}

// pguiAvatar is the round-cornered square with the plug-in's initial.
func (a *App) pguiAvatar(c *ui.Context, tk *Tokens, name string, size float32) {
	r := []rune(strings.TrimSpace(name))
	l := "?"
	if len(r) > 0 {
		l = strings.ToUpper(string(r[0]))
		if unicode.IsLetter(r[0]) || unicode.IsDigit(r[0]) {
			l = strings.ToUpper(string(r[0]))
		}
	}
	ui.Column(c).Width(size).Height(size).Radius(size / 4).Background(tk.AccentWeak).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, l).FontWeight(700).FontSize(size * 0.42).TextColor(tk.Accent)
	})
}

func (a *App) pguiListPage(c *ui.Context, tk *Tokens, pg *pguiPage) {
	b := a.plugAPI()
	pageTitle(c, tk, tr("插件"), tr("插件给助手增加一组受管控的动作（比如管理 Cloudflare），走和内置功能同一套审批和审计。安装不等于启用，启用由你来开。"))
	authorHint(c, tk, tr("想接入别的服务？可以让应用自带的 AI 助手帮你写插件：它按规范写好并检查，交给你确认后导入，启用仍由你来开。"))
	ui.Row(c).Wrap().GapY(8).Children(func() { a.authorButton(c, tk, assistant.ScopeAuthorPlugin) })
	errorBox(c, tk, pg.err)
	if pg.msg != "" {
		note(c, tk, pg.msg)
	}

	a.block(c, tk, tr("对外开放"), nil, func() {
		rowi(c, tk, "pg-gmcp", tr("对 MCP 开放"), tr("外部 AI 客户端能不能用插件的动作 = 这个总开关 + 插件自己的开关 + 令牌授权。默认关闭。"), func() {
			on := pg.gMCP
			ui.Switch(c.Key("pg-gmcp-sw"), &on).Label(tr("MCP 总开关"))
			if on != pg.gMCP {
				a.pguiSetGlobal(pg, "mcp", on)
			}
		})
		rowi(c, tk, "pg-gcli", tr("对命令行开放"), tr("命令行（servermaster call …）能不能用插件的动作，规则同上。默认关闭。"), func() {
			on := pg.gCLI
			ui.Switch(c.Key("pg-gcli-sw"), &on).Label(tr("命令行总开关"))
			if on != pg.gCLI {
				a.pguiSetGlobal(pg, "cli", on)
			}
		})
	})

	a.block(c, tk, tr("已安装的插件"), nil, func() {
		if len(pg.list) == 0 {
			rowi(c, tk, "pg-none", tr("还没有插件"), tr("在下面导入压缩包或 git 链接，或让助手帮你写一个。"), nil)
		}
		for _, in := range pg.list {
			in := in
			ui.Row(c.Key("pg-"+in.ID)).Padding(9, 12).Gap(10).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).AlignItems(ui.Center).Children(func() {
				open := ui.ButtonBase(c.Key("pg-open-" + in.ID)).Grow(1).Basis(0).MinWidth(0).Row().AlignItems(ui.Center).Gap(10).Radius(8).Cursor(ui.CursorPointer).
					Label(in.Name)
				if open.Hovered() {
					open.Background(tk.Sunken.Alpha(0.6))
				}
				open.Children(func() {
					a.pguiAvatar(c, tk, in.Name, 34)
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Text(c, in.Name).FontWeight(600).FontSize(13)
							ui.Text(c, "v"+in.Version).FontSize(11.5).TextColor(tk.Faint)
							pill(c, pguiSourceLabel(in.Source), tk.Muted, tk.Sunken)
							if in.Dangerous {
								pill(c, tr("危险"), tk.Bad, tk.BadWeak)
							}
							a.pguiStatusPill(c, tk, in)
						})
						if in.Description != "" {
							ui.Text(c, in.Description).FontSize(11.5).TextColor(tk.Muted)
						}
					})
					ui.Icon(c, iChev).FontSize(12).TextColor(tk.Faint).Shrink(0)
				})
				if open.Clicked() {
					a.pguiOpenDetail(pg, in.ID)
				}
				on := in.Enabled
				ui.Switch(c.Key("pg-sw-"+in.ID), &on).Label(fmt.Sprintf(tr("启用 %s"), in.Name))
				if on != in.Enabled {
					a.pguiToggleEnabled(pg, in, on)
				}
			})
		}
	})

	a.pguiImportBlock(c, tk, pg, b)
}

// pguiStatusPill is the state of a plug-in: 已启用 / 未配置 / 待启用 / 已停用, and 有更新 beside it.
func (a *App) pguiStatusPill(c *ui.Context, tk *Tokens, in pguiInfo) {
	switch {
	case in.Enabled:
		pill(c, tr("已启用"), tk.OK, tk.OKWeak)
	case in.Pending:
		pill(c, tr("已安装 · 待启用"), tk.Accent, tk.AccentWeak)
	case !in.Configured:
		pill(c, tr("未配置"), tk.Warn, tk.WarnWeak)
	default:
		pill(c, tr("已停用"), tk.Muted, tk.Sunken)
	}
	if in.UpdateAvail {
		pill(c, tr("有更新"), tk.Accent, tk.AccentWeak)
	}
}

// pguiImportBlock is the bottom of the list: choose an archive or a git link; files dropped on it open the window.
func (a *App) pguiImportBlock(c *ui.Context, tk *Tokens, pg *pguiPage, b pluginBackend) {
	blk := a.surface(ui.Column(c.Key("blk-"+tr("导入插件"))).Radius(12).Border(1, tk.Line), tk).Clip()
	if fs := blk.DroppedFiles(); len(fs) > 0 {
		a.pguiOpenImport(&pguiSource{Kind: "file", Path: fs[0]})
	}
	if blk.FileDragOver() {
		blk.BorderColor(tk.Accent).Shadow(0, 0, 0, 2, tk.Accent.Alpha(0.45))
	}
	blk.Children(func() {
		ui.Row(c).Padding(10, 14).Gap(8).AlignItems(ui.Center).Background(tk.Sunken.Alpha(0.4)).Children(func() {
			ui.Text(c, tr("导入插件")).FontWeight(650).FontSize(12.5).Grow(1).SingleLine()
		})
		rowi(c, tk, "pg-imp", tr("压缩包或 git 链接"), tr("把 .zip / .tar.gz 拖到这里，或选择文件；也可以填 https 的 git 链接。导入前会先给你看权限和来源，确认后才安装，安装后还要你自己启用。"), func() {
			if accentButton(c, tk, tr("导入…"), iPlus).Clicked() {
				a.pguiOpenImport(nil)
			}
		})
	})
}

func (a *App) pguiOpenDetail(pg *pguiPage, id string) {
	pg.sel, pg.det, pg.err, pg.msg = id, nil, "", ""
	pg.reloadDetail(a, false)
}

func (a *App) pguiSetGlobal(pg *pguiPage, channel string, on bool) {
	b := a.plugAPI()
	if err := b.PluginSetGlobalExpose(channel, on); err != nil {
		pg.err = err.Error()
	} else {
		pg.err = ""
	}
	pg.gMCP, pg.gCLI = b.PluginGlobalExpose()
}

// pguiToggleEnabled switches a plug-in on or off; a dangerous one asks once more before it is switched on.
func (a *App) pguiToggleEnabled(pg *pguiPage, in pguiInfo, on bool) {
	do := func(ack pguiAck) {
		err := a.plugAPI().PluginSetEnabled(in.ID, on, ack)
		pg.err, pg.msg = "", ""
		if err != nil {
			pg.err = err.Error()
			if pg.det != nil {
				pg.det.err = err.Error()
			}
		}
		pg.reload(a)
	}
	if on && in.Dangerous {
		a.pguiAskRisk(&pguiRisk{title: fmt.Sprintf(tr("启用「%s」？"), in.Name), body: pguiDangerText() + "\n\n" + tr("启用后，助手调用它的动作时就会运行这些代码。"),
			yes: tr("启用"), onYes: func() { do(pguiAck{Risk: true, Hash: in.Hash}) }})
		return
	}
	do(pguiAck{Hash: in.Hash})
}

// pguiToggleExpose opens a plug-in to MCP or CLI callers; a dangerous one asks first.
func (a *App) pguiToggleExpose(pg *pguiPage, in pguiInfo, channel string, on bool) {
	do := func(ack pguiAck) {
		if err := a.plugAPI().PluginSetExpose(in.ID, channel, on, ack); err != nil {
			pg.err = err.Error()
		} else {
			pg.err = ""
		}
		pg.reload(a)
	}
	if on && in.Dangerous {
		who := tr("外部 AI 客户端（MCP）")
		if channel == "cli" {
			who = tr("命令行工具")
		}
		a.pguiAskRisk(&pguiRisk{title: fmt.Sprintf(tr("对%s开放「%s」？"), channelName(channel), in.Name),
			body: pguiDangerText() + "\n\n" + fmt.Sprintf(tr("开放后，%s也能间接触发这段代码。"), who),
			yes:  tr("开放"), onYes: func() { do(pguiAck{Risk: true, Hash: in.Hash}) }})
		return
	}
	do(pguiAck{Hash: in.Hash})
}

func channelName(ch string) string {
	if ch == "cli" {
		return tr("命令行工具")
	}
	return "MCP"
}

// ---- detail ----

func (a *App) pguiDetailPage(c *ui.Context, tk *Tokens, pg *pguiPage) {
	det := pg.det
	d := det.d
	b := a.plugAPI()

	ui.Row(c.Key("pg-head")).Gap(10).AlignItems(ui.Center).Children(func() {
		if a.iconButton(c, tk, iLeft, "", tr("返回插件列表"), false, 0).Clicked() {
			pg.sel, pg.det, pg.err, pg.msg = "", nil, "", ""
			pg.reload(a)
			return
		}
		a.pguiAvatar(c, tk, d.Name, 36)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, d.Name).FontSize(16).FontWeight(650)
				ui.Text(c, "v"+d.Version).FontSize(12).TextColor(tk.Faint)
				pill(c, pguiSourceLabel(d.Source), tk.Muted, tk.Sunken)
				if d.Dangerous {
					pill(c, tr("危险"), tk.Bad, tk.BadWeak)
				}
				a.pguiStatusPill(c, tk, d.pguiInfo)
			})
			if d.Description != "" {
				ui.Text(c, d.Description).FontSize(12.5).TextColor(tk.Muted)
			}
		})
		on := d.Enabled
		ui.Switch(c.Key("pg-dsw"), &on).Label(tr("启用这个插件"))
		if on != d.Enabled {
			a.pguiToggleEnabled(pg, d.pguiInfo, on)
		}
	})
	if pg.det == nil { // the back button cleared it
		return
	}
	errorBox(c, tk, firstNonEmpty(det.err, pg.err))
	if det.msg != "" {
		note(c, tk, det.msg)
	}
	if d.Dangerous {
		ui.Column(c.Key("pg-danger")).Padding(9, 12).Radius(9).Background(tk.BadWeak).Border(1, tk.Bad.Alpha(0.4)).Gap(3).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iShield).FontSize(14).TextColor(tk.Bad)
				ui.Text(c, tr("第三方代码")).FontWeight(650).FontSize(12.5).TextColor(tk.Bad)
			})
			ui.Text(c, pguiDangerText()).FontSize(12).TextColor(tk.Bad)
		})
	}
	meta := []string{}
	if d.Author != "" {
		meta = append(meta, tr("作者 ")+d.Author)
	}
	if d.Homepage != "" {
		meta = append(meta, d.Homepage)
	}
	if d.License != "" {
		meta = append(meta, d.License)
	}
	if d.SourceNote != "" {
		meta = append(meta, d.SourceNote)
	}
	if len(meta) > 0 {
		ui.Text(c, strings.Join(meta, "  ·  ")).FontSize(11.5).TextColor(tk.Faint).Selectable()
	}

	a.pguiProfilesBlock(c, tk, pg, det, b)
	a.pguiSettingsBlock(c, tk, pg, det, b)
	if strings.TrimSpace(d.Help) != "" {
		a.block(c, tk, tr("部署说明"), func() {
			ic := iChev
			if det.helpOpen {
				ic = iDown
			}
			if a.iconButton(c, tk, ic, "", tr("展开或收起"), false, 0).Clicked() {
				det.helpOpen = !det.helpOpen
			}
		}, func() {
			if det.helpOpen {
				ui.Column(c.Key("pg-help")).Padding(10, 14, 12, 14).Children(func() { a.markdownView(c, tk, d.Help) })
			}
		})
	}
	a.pguiExposeBlock(c, tk, pg, d)
	a.pguiPermBlock(c, tk, d)
	a.pguiActionsBlock(c, tk, d)
	a.pguiManageBlock(c, tk, pg, det, b)
}

// pguiProfilesBlock lists the profiles (accounts) as tabs, with adding, renaming, the default and deleting.
func (a *App) pguiProfilesBlock(c *ui.Context, tk *Tokens, pg *pguiPage, det *pguiDet, b pluginBackend) {
	d := det.d
	if len(d.Fields) == 0 && len(d.Profiles) <= 1 && !d.Multi {
		return
	}
	a.block(c, tk, tr("配置档"), nil, func() {
		rowCustom(c, tk, "pg-prof", func() {
			ui.Text(c, tr("一个配置档是一套设置和密钥，比如一个账号。动作里的 account 参数选用哪一个，不填用默认。")).FontSize(11.5).TextColor(tk.Muted)
			ui.Row(c).Gap(6).Wrap().Padding(4, 0, 0, 0).Children(func() {
				for _, p := range d.Profiles {
					label := p
					if p == d.Default {
						label += tr(" · 默认")
					}
					if chip(c, tk, "prof-"+p, label, p == det.profile).Clicked() && p != det.profile {
						det.profile, det.err, det.msg, det.test = p, "", "", nil
						det.adding, det.renaming, det.delProfile = false, false, false
						det.fill(a)
					}
				}
			})
		}, nil)
		if det.adding || det.renaming {
			rowCustom(c, tk, "pg-prof-edit", func() {
				if det.adding {
					ui.TextInput(c.Key("pg-newprof"), &det.newName).Placeholder(tr("配置档名称，例如 个人账号")).AutoFocus()
				} else {
					ui.TextInput(c.Key("pg-renprof"), &det.renTo).AutoFocus()
				}
			}, func() {
				if accentButton(c, tk, tr("保存"), nil).Clicked() {
					var err error
					if det.adding {
						name := strings.TrimSpace(det.newName)
						if err = b.PluginAddProfile(d.ID, name); err == nil {
							det.profile = name
						}
					} else {
						to := strings.TrimSpace(det.renTo)
						if err = b.PluginRenameProfile(d.ID, det.profile, to); err == nil {
							det.profile = to
						}
					}
					if err != nil {
						det.err = err.Error()
					} else {
						det.err, det.adding, det.renaming, det.newName = "", false, false, ""
						pg.reload(a)
						det.loaded = ""
						pg.reloadDetail(a, false)
					}
				}
				if smallButton(c, tk, tr("取消"), nil).Clicked() {
					det.adding, det.renaming, det.err = false, false, ""
				}
			})
			return
		}
		rowCustom(c, tk, "pg-prof-ops", func() {}, func() {
			if d.Multi {
				if smallButton(c, tk, tr("新增配置档"), iPlus).Clicked() {
					det.adding, det.newName, det.err = true, "", ""
				}
			}
			if det.profile != "" {
				if smallButton(c, tk, tr("重命名"), iEdit).Clicked() {
					det.renaming, det.renTo, det.err = true, det.profile, ""
				}
				if det.profile != d.Default && smallButton(c, tk, tr("设为默认"), iCheck).Clicked() {
					if err := b.PluginSetDefaultProfile(d.ID, det.profile); err != nil {
						det.err = err.Error()
					} else {
						pg.reload(a)
					}
				}
				if len(d.Profiles) > 1 {
					label := tr("删除")
					if det.delProfile {
						label = tr("确认删除")
					}
					if dangerButton(c, tk, label, det.delProfile).Clicked() {
						if !det.delProfile {
							det.delProfile = true
						} else {
							det.delProfile = false
							if err := b.PluginDeleteProfile(d.ID, det.profile); err != nil {
								det.err = err.Error()
							} else {
								det.profile, det.loaded = "", ""
								pg.reload(a)
							}
						}
					}
				}
			}
		})
	})
}

// pguiSettingsBlock is the form generated from the manifest's settings.
func (a *App) pguiSettingsBlock(c *ui.Context, tk *Tokens, pg *pguiPage, det *pguiDet, b pluginBackend) {
	d := det.d
	if len(d.Fields) == 0 {
		return
	}
	title := tr("设置")
	if len(d.Profiles) > 1 || d.Multi {
		title = fmt.Sprintf(tr("设置 · %s"), det.profile)
	}
	a.block(c, tk, title, nil, func() {
		pk := det.profile + "/"
		for _, f := range d.Fields {
			f := f
			label := f.Label
			if f.Required {
				label += " *"
			}
			switch f.Type {
			case "bool":
				rowi(c, tk, "pgf-"+pk+f.Key, label, pguiFirstLine(f.Help), func() {
					ui.Switch(c.Key("pgfs-"+pk+f.Key), det.bools[f.Key])
				})
			case "choice":
				rowi(c, tk, "pgf-"+pk+f.Key, label, pguiFirstLine(f.Help), func() {
					ui.Row(c).Gap(6).Wrap().Children(func() {
						for _, ch := range f.Choices {
							if chip(c, tk, pk+f.Key+ch, ch, *det.vals[f.Key] == ch).Clicked() {
								*det.vals[f.Key] = ch
							}
						}
					})
				})
			case "secret":
				fieldRowPad(c, tk, label, pguiFirstLine(f.Help), func() {
					in := ui.TextInput(c.Key("pgfi-"+pk+f.Key), det.secrets[f.Key]).Password()
					switch {
					case det.clear[f.Key]:
						in.Placeholder(tr("保存后会清除"))
					case det.saved[f.Key]:
						in.Placeholder(tr("已保存，不显示；输入新值可替换"))
					default:
						in.Placeholder(tr("粘贴密钥"))
					}
					if det.saved[f.Key] {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							pill(c, tr("已保存"), tk.OK, tk.OKWeak)
							if !det.clear[f.Key] && smallButton(c, tk, tr("清除"), nil).Clicked() {
								det.clear[f.Key], *det.secrets[f.Key] = true, ""
							} else if det.clear[f.Key] && smallButton(c, tk, tr("撤销清除"), nil).Clicked() {
								det.clear[f.Key] = false
							}
						})
					}
				})
			default:
				fieldRowPad(c, tk, label, pguiFirstLine(f.Help), func() {
					ui.TextInput(c.Key("pgfi-"+pk+f.Key), det.vals[f.Key]).Placeholder(f.Default)
				})
			}
		}
		rowCustom(c, tk, "pg-save", func() {
			if det.testing {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).Size(14, 14)
					ui.Text(c, tr("正在测试…")).FontSize(12).TextColor(tk.Muted)
				})
			} else if t := det.test; t != nil {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					if t.OK {
						ui.Icon(c, iCheck).FontSize(13).TextColor(tk.OK)
						ui.Text(c, tr("连接正常")).FontSize(12.5).TextColor(tk.OK).FontWeight(600)
					} else {
						ui.Icon(c, iX).FontSize(13).TextColor(tk.Bad)
						ui.Text(c, tr("连接失败")).FontSize(12.5).TextColor(tk.Bad).FontWeight(600)
					}
					ui.Text(c, fmt.Sprintf(tr("用时 %d 毫秒"), t.Took.Milliseconds())).FontSize(11.5).TextColor(tk.Faint)
				})
				if t.Message != "" {
					ui.Text(c, t.Message).FontSize(11.5).TextColor(tk.Muted).Selectable()
				}
			}
		}, func() {
			if smallButton(c, tk, tr("测试连接"), iRefresh).Clicked() && !det.testing {
				a.pguiTest(pg, det)
			}
			if accentButton(c, tk, tr("保存"), iSave).Clicked() {
				if a.pguiSave(pg, det) {
					det.msg = tr("已保存")
				}
			}
		})
	})
}

func pguiFirstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// pguiSave checks the required fields and stores the form of the shown profile.
func (a *App) pguiSave(pg *pguiPage, det *pguiDet) bool {
	det.err, det.msg = "", ""
	vals := map[string]string{}
	secrets := map[string]string{}
	var clear []string
	for _, f := range det.d.Fields {
		switch f.Type {
		case "bool":
			vals[f.Key] = fmt.Sprint(*det.bools[f.Key])
		case "secret":
			v := strings.TrimSpace(*det.secrets[f.Key])
			if v != "" {
				secrets[f.Key] = v
			}
			if det.clear[f.Key] {
				clear = append(clear, f.Key)
			}
			if f.Required && v == "" && (!det.saved[f.Key] || det.clear[f.Key]) {
				det.err = fmt.Sprintf(tr("请填写：%s"), f.Label)
				return false
			}
		default:
			v := strings.TrimSpace(*det.vals[f.Key])
			vals[f.Key] = v
			if f.Required && v == "" {
				det.err = fmt.Sprintf(tr("请填写：%s"), f.Label)
				return false
			}
		}
	}
	if err := a.plugAPI().PluginSaveSettings(det.d.ID, det.profile, vals, secrets, clear); err != nil {
		det.err = err.Error()
		return false
	}
	pg.reload(a)
	det.loaded = ""
	pg.reloadDetail(a, false)
	return true
}

// pguiTest saves what is typed, then runs the health check of the shown profile in the background.
func (a *App) pguiTest(pg *pguiPage, det *pguiDet) {
	if !a.pguiSave(pg, det) {
		return
	}
	det.testing, det.test = true, nil
	id, prof := det.d.ID, det.profile
	b := a.plugAPI()
	var res pguiTest
	a.pguiGo(func() { res = b.PluginTest(id, prof) }, func() {
		det.testing = false
		if pg.det == det {
			det.test = &res
		}
	})
}

// pguiExposeBlock has the two switches that open the plug-in to MCP and CLI callers.
func (a *App) pguiExposeBlock(c *ui.Context, tk *Tokens, pg *pguiPage, d pguiDetail) {
	a.block(c, tk, tr("对外开放"), nil, func() {
		hint := tr("默认关闭。")
		if !pg.gMCP {
			hint += tr("设置页顶部的 MCP 总开关现在是关的。")
		}
		rowi(c, tk, "pg-xmcp", tr("对 MCP 开放"), hint, func() {
			on := d.MCP
			ui.Switch(c.Key("pg-xmcp-sw"), &on).Label(tr("MCP 开关"))
			if on != d.MCP {
				a.pguiToggleExpose(pg, d.pguiInfo, "mcp", on)
			}
		})
		hint = tr("默认关闭。")
		if !pg.gCLI {
			hint += tr("设置页顶部的命令行总开关现在是关的。")
		}
		rowi(c, tk, "pg-xcli", tr("对命令行开放"), hint, func() {
			on := d.CLI
			ui.Switch(c.Key("pg-xcli-sw"), &on).Label(tr("命令行开关"))
			if on != d.CLI {
				a.pguiToggleExpose(pg, d.pguiInfo, "cli", on)
			}
		})
	})
}

// pguiPermBlock summarises what the plug-in may reach.
func (a *App) pguiPermBlock(c *ui.Context, tk *Tokens, d pguiDetail) {
	a.block(c, tk, tr("插件权限"), nil, func() {
		kv := func(key, label string, vals []string, empty string) {
			rowCustom(c, tk, "pg-p-"+key, func() {
				ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(tk.Muted)
				if len(vals) == 0 {
					ui.Text(c, empty).FontSize(12.5).TextColor(tk.Faint)
					return
				}
				for _, v := range vals {
					ui.Text(c, v).FontSize(12.5).Font(fontMono).Selectable()
				}
			}, nil)
		}
		kv("net", tr("可以访问的主机（只用 https）"), d.Hosts, tr("无"))
		kv("sec", tr("使用的密钥"), d.Secrets, tr("无"))
		if len(d.Execs) > 0 {
			var l []string
			for _, e := range d.Execs {
				l = append(l, e.Path+"  "+pguiShortSHA(e.SHA256))
			}
			kv("exec", tr("会运行的程序或脚本"), l, "")
		}
		if len(d.ThirdParty) > 0 {
			var l []string
			for _, t := range d.ThirdParty {
				l = append(l, t.Name+"  "+t.URL)
			}
			kv("third", tr("声明的第三方代码来源"), l, "")
		}
	})
}

func pguiShortSHA(s string) string {
	if s == "" {
		return ""
	}
	if len(s) > 16 {
		s = s[:16] + "…"
	}
	return "sha256:" + s
}

func (a *App) pguiActionsBlock(c *ui.Context, tk *Tokens, d pguiDetail) {
	a.block(c, tk, fmt.Sprintf(tr("动作（%d）"), len(d.Actions)), nil, func() {
		if len(d.Actions) == 0 {
			rowi(c, tk, "pg-a-none", tr("没有动作"), "", nil)
		}
		for _, ac := range d.Actions {
			ac := ac
			rowCustom(c, tk, "pg-a-"+ac.Name, func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, ac.Name).Font(fontMono).FontSize(12).FontWeight(600)
					l, fg, bg := pguiRiskLabel(tk, ac.Risk)
					pill(c, l, fg, bg)
				})
				if ac.Summary != "" {
					ui.Text(c, ac.Summary).FontSize(11.5).TextColor(tk.Muted)
				}
			}, nil)
		}
	})
}

// pguiManageBlock: update, roll back, export, show the manifest, delete.
func (a *App) pguiManageBlock(c *ui.Context, tk *Tokens, pg *pguiPage, det *pguiDet, b pluginBackend) {
	d := det.d
	a.block(c, tk, tr("管理"), nil, func() {
		if d.Source != pguiSrcBuiltin {
			rowi(c, tk, "pg-m-up", tr("更新"), tr("重新导入同一个插件的新版本。权限变大时会让你重新确认。"), func() {
				if smallButton(c, tk, tr("更新…"), iRefresh).Clicked() {
					if d.Source == pguiSrcGit && d.SourceNote != "" {
						a.pguiOpenImport(&pguiSource{Kind: "git", URL: d.SourceNote})
					} else {
						a.pguiOpenImport(nil)
					}
				}
				if d.CanRollback {
					label := tr("回滚到上一版")
					if det.rbArmed {
						label = tr("确认回滚")
					}
					if dangerButton(c, tk, label, det.rbArmed).Clicked() {
						if !det.rbArmed {
							det.rbArmed = true
						} else {
							det.rbArmed = false
							if err := b.PluginRollback(d.ID); err != nil {
								det.err = err.Error()
							} else {
								det.msg = tr("已回滚到上一版")
								pg.reload(a)
							}
						}
					}
				}
			})
		}
		rowi(c, tk, "pg-m-exp", tr("导出"), tr("导出为 zip，方便分享。不含你的配置和密钥。"), func() {
			if smallButton(c, tk, tr("导出…"), iSave).Clicked() {
				a.pickSaveAny(tr("导出插件"), d.ID+"-"+d.Version+".zip", func(p string) {
					if p == "" {
						return
					}
					if err := b.PluginExport(d.ID, p); err != nil {
						det.err = err.Error()
						return
					}
					det.err, det.msg = "", fmt.Sprintf(tr("已导出到 %s（不含配置和密钥）"), p)
				})
			}
		})
		rowi(c, tk, "pg-m-man", tr("清单"), tr("插件的 plugin.yaml 原文。"), func() {
			label := tr("查看清单")
			if det.manifestOpen {
				label = tr("收起清单")
			}
			if smallButton(c, tk, label, iList).Clicked() {
				det.manifestOpen = !det.manifestOpen
				if det.manifestOpen && det.manifest == "" {
					m, err := b.PluginManifest(d.ID)
					if err != nil {
						det.err = err.Error()
					}
					det.manifest = m
				}
			}
		})
		if det.manifestOpen {
			ui.Column(c.Key("pg-manifest")).Padding(0, 12, 10, 12).Children(func() {
				ui.Column(c).Radius(8).Background(tk.Sunken).Border(1, tk.Line).Clip().Children(func() {
					ui.ScrollHorizontal(c).MaxHeight(320).Children(func() {
						ui.Text(c, det.manifest).Font(fontMono).FontSize(11.5).Padding(8, 10).NoWrap().Selectable()
					})
				})
			})
		}
		if d.Source != pguiSrcBuiltin {
			rowi(c, tk, "pg-m-del", tr("删除"), tr("删除插件本体；你的配置和密钥也会一起清掉。"), func() {
				label := tr("删除插件")
				if det.delArmed {
					label = tr("确认删除")
				}
				if dangerButton(c, tk, label, det.delArmed).Clicked() {
					if !det.delArmed {
						det.delArmed = true
						return
					}
					if err := b.PluginDelete(d.ID); err != nil {
						det.err, det.delArmed = err.Error(), false
						return
					}
					pg.sel, pg.det = "", nil
					pg.msg = fmt.Sprintf(tr("已删除「%s」"), d.Name)
					pg.reload(a)
				}
			})
		}
	})
}

var _ = time.Second
