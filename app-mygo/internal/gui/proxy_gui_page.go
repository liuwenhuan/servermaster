package gui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

var iGlobe = icon(`<circle cx="8" cy="8" r="6"/><path d="M2 8h12M8 2c2.2 2 2.2 10 0 12M8 2c-2.2 2-2.2 10 0 12"/>`, ``)

// pxgTestState is the last test of one proxy.
type pxgTestState struct {
	busy  bool
	lines []pxgTestLine
}

type pxgTestLine struct {
	ok  bool
	msg string
}

// pxgEdit is the window that adds or changes a proxy.
type pxgEdit struct {
	p         pxgProxy
	isNew     bool
	port      float64
	kindIdx   int
	password  string
	replacePw bool // a saved password is being replaced
	clearPw   bool
	wasSSH    bool // the proxy was open to SSH when the window opened
	err       string
	busy      bool
}

// pxgState is everything the page keeps.
type pxgState struct {
	edit     *pxgEdit
	tests    map[string]*pxgTestState
	arm      string // proxy whose deletion waits for the second click
	deleting string // proxy being deleted in the background
	srv      string // alias of the server the SSH test goes to
	modeIdx  int
	custom   bool // the custom list is shown although the service has no default proxy yet (it needs one)
	err      string
}

func (a *App) pxgTest(id string) *pxgTestState {
	if a.pxg.tests == nil {
		a.pxg.tests = map[string]*pxgTestState{}
	}
	if a.pxg.tests[id] == nil {
		a.pxg.tests[id] = &pxgTestState{}
	}
	return a.pxg.tests[id]
}

// proxySection is the 代理 part of 设置 › 网络.
func (a *App) proxySection(c *ui.Context, tk *Tokens) {
	api := a.proxyAPI()
	a.sectionTitle(c, tk, "代理", tr("SSH 连接默认不走代理，除非在服务器的「跳板机」里选了代理。"))
	if !a.pxgReady() {
		errorBox(c, tk, tr("代理服务尚未就绪，暂时不能设置。"))
	}
	mode := api.Mode()
	if a.pxg.custom && mode != pxgModeCustom {
		mode = pxgModeCustom
	}
	a.block(c, tk, tr("代理方式"), nil, func() {
		rowi(c, tk, "pxg-mode", tr("应用联网使用"), "", func() {
			a.pxg.modeIdx = max(slices.Index(pxgModes, mode), 0)
			ui.Segmented(c, &a.pxg.modeIdx, tr("跟随系统"), tr("直连"), tr("自定义"))
			if m := pxgModes[a.pxg.modeIdx]; m != mode {
				a.pxg.custom, a.pxg.err = false, ""
				if err := api.SetMode(m); err != nil {
					if m == pxgModeCustom && len(api.List()) == 0 {
						a.pxg.custom = true // add the first proxy; it becomes the default
					} else {
						a.pxg.err = err.Error()
					}
				}
				mode = pxgModes[a.pxg.modeIdx]
			}
		})
	})
	errorBox(c, tk, a.pxg.err)
	switch mode {
	case pxgModeSystem:
		a.pxgSystemBlock(c, tk, api.System())
	case pxgModeCustom:
		a.pxgListBlock(c, tk, api)
	default:
		a.block(c, tk, tr("直连"), nil, func() {
			rowi(c, tk, "pxg-direct", tr("应用的联网请求不经过任何代理"), "", nil)
		})
	}
}

func (a *App) pxgSystemBlock(c *ui.Context, tk *Tokens, sys pxgSystem) {
	a.block(c, tk, tr("检测到的系统代理"), nil, func() {
		if !sys.Found || len(sys.Items) == 0 {
			rowi(c, tk, "pxg-sys-none", tr("未检测到系统代理，将直连"), "", nil)
			return
		}
		rowi(c, tk, "pxg-sys-src", tr("来源"), "", func() {
			ui.Text(c, pxgSourceName(sys.Source)).FontSize(12.5)
		})
		for _, it := range sys.Items {
			rowi(c, tk, "pxg-sys-"+it.Scheme, strings.ToUpper(it.Scheme), "", func() {
				ui.Text(c, it.Addr).Font(fontMono).FontSize(12).Selectable()
			})
		}
		if sys.NoProxy != "" {
			rowi(c, tk, "pxg-sys-np", "NO_PROXY", "", nil)
			rowCustom(c, tk, "pxg-sys-npv", func() {
				ui.Text(c, sys.NoProxy).Font(fontMono).FontSize(11.5).TextColor(tk.Muted).Selectable()
			}, nil)
		}
	})
}

func (a *App) pxgListBlock(c *ui.Context, tk *Tokens, api proxyBackend) {
	list := api.List()
	def := api.Default()
	a.block(c, tk, tr("代理列表"), func() {
		if accentButton(c, tk, tr("添加代理"), iPlus).Clicked() {
			a.pxgOpenEdit(pxgProxy{})
		}
	}, func() {
		if len(list) == 0 {
			rowi(c, tk, "pxg-none", tr("还没有代理"), "", nil)
		}
		for _, p := range list {
			a.pxgRow(c, tk, api, p, p.ID == def)
		}
		if len(list) > 0 {
			rowi(c, tk, "pxg-srv", tr("测试 SSH 端口的服务器"), tr("测试代理时顺带检查经代理连它的 SSH 端口"), func() {
				opts := []string{""}
				for _, s := range a.servers {
					opts = append(opts, s.Alias)
				}
				ui.Combobox(c.Key("pxg-srv-cb"), &a.pxg.srv, opts).Placeholder(tr("不测试")).MinWidth(0)
			})
		}
	})
	if def == "" {
		ui.Text(c, tr("自定义方式需要一个应用默认代理：添加的第一个代理会自动设为默认。")).FontSize(12).TextColor(tk.Muted)
	}
}

func (a *App) pxgRow(c *ui.Context, tk *Tokens, api proxyBackend, p pxgProxy, isDef bool) {
	rowCustom(c, tk, "pxg-"+p.ID, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, p.Name).FontWeight(600).FontSize(13).SingleLine().Shrink(1).MinWidth(0)
			if isDef {
				pxgBadge(c, tk, tr("应用默认"), tk.Accent, tk.AccentWeak)
			}
			if p.SSH {
				pxgBadge(c, tk, tr("可用于 SSH"), tk.OK, tk.Sunken)
			}
		})
		sub := pxgKindName(p.Kind) + " · " + pxgAddr(p)
		if p.User != "" {
			sub += " · " + p.User
			if p.HasPassword {
				sub += " · " + tr("密码已保存")
			}
		}
		ui.Text(c, sub).Font(fontMono).FontSize(11.5).TextColor(tk.Muted).Selectable()
		if p.NoProxy != "" {
			ui.Text(c, "NO_PROXY: "+p.NoProxy).Font(fontMono).FontSize(11).TextColor(tk.Faint)
		}
		ts := a.pxgTest(p.ID)
		for i, l := range ts.lines {
			col := tk.Bad
			if l.ok {
				col = tk.OK
			}
			ui.Text(c.Key(fmt.Sprintf("pxg-tl-%s-%d", p.ID, i)), l.msg).FontSize(11.5).TextColor(col).Selectable()
		}
		ui.Row(c.Key("pxg-btn-"+p.ID)).Gap(6).Wrap().Margin(4, 0, 0, 0).Children(func() {
			if ts.busy {
				ui.Spinner(c)
			} else if smallButton(c.Key("pxg-t-"+p.ID), tk, tr("测试"), iRefresh).Clicked() {
				a.pxgRunTest(p)
			}
			if !isDef && smallButton(c.Key("pxg-d-"+p.ID), tk, tr("设为应用默认代理"), nil).Clicked() {
				if err := api.SetDefault(p.ID); err != nil {
					a.pxg.err = err.Error()
				}
			}
			if smallButton(c.Key("pxg-e-"+p.ID), tk, tr("编辑"), iEdit).Clicked() {
				a.pxgOpenEdit(p)
			}
			armed := a.pxg.arm == p.ID
			label := tr("删除")
			if armed {
				label = tr("确认删除")
			}
			if dangerButton(c.Key("pxg-x-"+p.ID), tk, label, armed).Clicked() {
				if armed {
					a.pxg.arm = ""
					a.pxgDelete(api, p.ID)
				} else {
					a.pxg.arm = p.ID
				}
			}
		})
		if a.pxg.arm == p.ID {
			if users := api.ServersUsing(p.ID); len(users) > 0 {
				ui.Text(c.Key("pxg-warn-"+p.ID), fmt.Sprintf(tr("有 %d 台服务器在用它：%s。删除后它们将回落为直连。"), len(users), strings.Join(users, "、"))).
					FontSize(11.5).TextColor(tk.Warn)
			} else {
				ui.Text(c.Key("pxg-warn-"+p.ID), tr("没有服务器在用它。再点一次「确认删除」。")).FontSize(11.5).TextColor(tk.Muted)
			}
		}
	}, nil)
}

func pxgBadge(c *ui.Context, tk *Tokens, label string, fg, bg ui.Color) {
	ui.Row(c.Key("pxgb-"+label)).Padding(1, 7).Radius(999).Background(bg).Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(10.5).FontWeight(600).TextColor(fg)
	})
}

// pxgRunTest tests the proxy; with a server chosen and the proxy open to SSH it also tries the server's SSH port.
func (a *App) pxgRunTest(p pxgProxy) {
	ts := a.pxgTest(p.ID)
	if ts.busy {
		return
	}
	ts.busy, ts.lines = true, nil
	api := a.proxyAPI()
	srvAlias := a.pxg.srv
	srvID := ""
	for _, s := range a.servers {
		if s.Alias == srvAlias {
			srvID = s.ID
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		res := api.Test(ctx, p.ID)
		lines := []pxgTestLine{pxgLine(res, tr("联网"))}
		if p.SSH && srvID != "" {
			lines = append(lines, pxgLine(api.TestSSH(ctx, p.ID, srvID), "SSH · "+srvAlias))
		}
		a.update(func() { ts.busy, ts.lines = false, lines })
	}()
}

func pxgLine(r pxgTestResult, what string) pxgTestLine {
	if r.OK {
		return pxgTestLine{true, fmt.Sprintf(tr("%s：连通 · %d ms"), what, r.Elapsed.Milliseconds())}
	}
	return pxgTestLine{false, fmt.Sprintf(tr("%s：失败 · %s"), what, pxgErr(r.Err))}
}

func (a *App) pxgOpenEdit(p pxgProxy) {
	e := &pxgEdit{p: p, isNew: p.ID == "", port: float64(p.Port)}
	if e.isNew {
		e.p.Kind, e.port, e.p.SSH = pxgSocks5, 1080, true
	}
	e.wasSSH = !e.isNew && p.SSH
	e.kindIdx = max(slices.Index(pxgKinds, e.p.Kind), 0)
	a.pxg.edit = e
}

func (a *App) pxgSaveEdit(e *pxgEdit) {
	p := e.p
	p.Kind = pxgKinds[e.kindIdx]
	p.Port = int(e.port)
	p.Name, p.Host, p.User, p.NoProxy = strings.TrimSpace(p.Name), strings.TrimSpace(p.Host), strings.TrimSpace(p.User), strings.TrimSpace(p.NoProxy)
	switch {
	case p.Name == "":
		e.err = tr("请填写名称")
		return
	case p.Host == "":
		e.err = tr("请填写地址")
		return
	case p.Port < 1 || p.Port > 65535:
		e.err = tr("端口应在 1 到 65535 之间")
		return
	}
	pw := ""
	if e.isNew || e.replacePw {
		pw = e.password
	}
	if e.busy {
		return
	}
	api := a.proxyAPI()
	custom := a.pxg.custom
	// Saving writes the keychain (a password) and may have to wait for it: a locked keyring waits for its unlock
	// dialog. It runs in the background, with the window showing 保存中…, not on the interface's thread.
	e.busy, e.err = true, ""
	go func() {
		var released []string // servers that go direct because SSH is switched off
		if e.wasSSH && !p.SSH {
			released = api.ServersUsing(p.ID)
		}
		id, err := api.Save(p, pw, e.clearPw)
		defaulted := false
		if err == nil && (custom || (api.Mode() == pxgModeCustom && api.Default() == "")) {
			defaulted = true
			err = api.SetDefault(id)
		}
		a.update(func() { a.pxgSaved(e, released, defaulted && err == nil, err) })
	}()
}

// pxgSaved is the end of pxgSaveEdit, on the interface's thread: the window closes, or shows what went wrong. The
// window may have been closed meanwhile (取消, ×): then a failure shows on the page instead.
func (a *App) pxgSaved(e *pxgEdit, released []string, defaulted bool, err error) {
	e.busy = false
	if err != nil {
		if a.pxg.edit == e {
			e.err = pxgErr(err.Error())
		} else {
			a.pxg.err = pxgErr(err.Error())
		}
		return
	}
	if defaulted {
		a.pxg.custom = false
	}
	if a.pxg.edit == e {
		a.pxg.edit = nil
	}
	if len(released) > 0 {
		a.pxgServersChanged()
		a.toastMsg = fmt.Sprintf(tr("%d 台服务器改为直连：%s"), len(released), strings.Join(released, "、"))
	}
}

// pxgDelete deletes a proxy in the background (it deletes the password from the keychain, which may take as long as
// the keychain does) and shows the result on the interface's thread.
func (a *App) pxgDelete(api proxyBackend, id string) {
	if a.pxg.deleting != "" {
		return
	}
	a.pxg.deleting, a.pxg.err = id, ""
	go func() {
		err := api.Delete(id)
		a.update(func() {
			a.pxg.deleting = ""
			if err != nil {
				a.pxg.err = err.Error()
				return
			}
			a.pxgServersChanged()
		})
	}()
}

// pxgServersChanged re-reads the servers after the proxy service sent some of them back to a direct connection.
func (a *App) pxgServersChanged() {
	if a.Core != nil {
		_ = a.reloadServers(context.Background())
	}
}

// pxgEditWindow is the add / change window of a proxy.
func (a *App) pxgEditWindow(c *ui.Context, tk *Tokens, w, h float32) {
	e := a.pxg.edit
	w, h = safeSize(c) // the room the bars and the keyboard leave (the caller's size is the whole window)
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.pxg.edit = nil
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("pxg-edit")).Width(min(480, w-32)).MaxHeight(h-32).Radius(14), tk).Border(1, tk.Line).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				title := tr("添加代理")
				if !e.isNew {
					title = tr("编辑代理")
				}
				ui.Row(c).Padding(14, 14, 10, 18).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, title).FontWeight(650).FontSize(15).Grow(1).Basis(0).MinWidth(0)
					if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
						a.pxg.edit = nil
					}
				})
				if a.pxg.edit == nil {
					return
				}
				ui.Scroll(c).MaxHeight(max(h-170, 120)).Children(func() {
					ui.Column(c).Padding(0, 18, 14, 18).Gap(12).Children(func() { a.pxgEditBody(c, tk, e) })
				})
				errorBox(c, tk, e.err)
				ui.Row(c).Padding(10, 18, 16, 18).Gap(8).Justify(ui.End).Shrink(0).Children(func() {
					if smallButton(c, tk, tr("取消"), nil).Clicked() {
						a.pxg.edit = nil
					}
					label := tr("保存")
					if e.busy {
						label = tr("保存中…")
					}
					if accentButton(c, tk, label, nil).Clicked() && !e.busy {
						a.pxgSaveEdit(e)
					}
				})
			})
		})
	})
}

func (a *App) pxgEditBody(c *ui.Context, tk *Tokens, e *pxgEdit) {
	mono := func(x ui.Element) ui.Element { return x.Font(fontMono).FontSize(12.5) }
	fieldRow(c, tk, tr("名称"), "", func() { ui.TextInput(c, &e.p.Name).AutoFocus() })
	fieldRow(c, tk, tr("类型"), "", func() { ui.Segmented(c, &e.kindIdx, "SOCKS5", "HTTP", "HTTPS") })
	ui.Row(c.Key("pxg-hp")).GapX(10).GapY(12).Wrap().AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(170).MinWidth(0).Children(func() {
			fieldRow(c, tk, tr("地址"), "", func() { mono(ui.TextInput(c, &e.p.Host)).Placeholder("127.0.0.1") })
		})
		ui.Column(c).Width(110).Children(func() {
			fieldRow(c, tk, tr("端口"), "", func() { ui.NumberInput(c, &e.port, 1, 65535, 1) })
		})
	})
	ui.Row(c.Key("pxg-up")).GapX(10).GapY(12).Wrap().AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(130).MinWidth(0).Children(func() {
			fieldRow(c, tk, tr("用户名（可选）"), "", func() { mono(ui.TextInput(c, &e.p.User)) })
		})
		ui.Column(c).Grow(1).Basis(130).MinWidth(0).Children(func() {
			fieldRow(c, tk, tr("密码（可选）"), "", func() {
				if e.p.HasPassword && !e.replacePw && !e.clearPw {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Icon(c, iCheck).FontSize(13).TextColor(tk.OK).Shrink(0)
						ui.Text(c, tr("已保存")).FontSize(12.5).SingleLine()
						if smallButton(c, tk, tr("更换"), nil).Clicked() {
							e.replacePw = true
						}
						if smallButton(c, tk, tr("清除"), nil).Clicked() {
							e.clearPw = true
						}
					})
					return
				}
				if e.clearPw {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tr("保存后将清除密码")).FontSize(12.5).TextColor(tk.Muted).Grow(1)
						if smallButton(c, tk, tr("撤销"), nil).Clicked() {
							e.clearPw = false
						}
					})
					return
				}
				ui.TextInput(c, &e.password).Password()
			})
		})
	})
	ui.Row(c.Key("pxg-ssh")).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Switch(c, &e.p.SSH)
		ui.Text(c, tr("可用于 SSH 连接")).FontSize(13).FontWeight(600)
	})
	ui.Text(c, tr("需代理支持 SOCKS5 或 HTTP CONNECT")).FontSize(11.5).TextColor(tk.Faint)
	if e.wasSSH && !e.p.SSH {
		if users := a.proxyAPI().ServersUsing(e.p.ID); len(users) > 0 {
			ui.Text(c, fmt.Sprintf(tr("有 %d 台服务器在用它：%s。关掉后它们将回落为直连。"), len(users), strings.Join(users, "、"))).FontSize(11.5).TextColor(tk.Warn)
		}
	}
	fieldRow(c, tk, tr("直连例外（NO_PROXY）"), tr("这些地址不经过代理，逗号分隔，例如 localhost,10.0.0.0/8,.corp.example"), func() {
		mono(ui.TextInput(c, &e.p.NoProxy))
	})
}

// pxgErr is an error message cut to its first line and a readable length.
func pxgErr(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > 160 {
		s = string(r[:160]) + "…"
	}
	return s
}
