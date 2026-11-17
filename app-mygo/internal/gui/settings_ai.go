package gui

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/cli"
	"github.com/vpsmaster/app-mygo/internal/tokens"
)

// extPage is the state of the settings page 「AI 与自动化」.
type extPage struct {
	enabled, high, secrets bool   // mirrors of the switches, to see which one changed
	ext                    int    // index into approveLevels (external callers)
	asstMax, asstDef       string // the in-app assistant: the labels chosen in the two drop-downs
	notice                 bool   // the old "up to high" of the assistant was migrated: say so once
	toks                   []tokens.Token
	toksAt                 time.Time // when toks was read (frame time)
	active                 bool      // the window had the input last frame

	newName, newActions, newServers string
	newWrite                        bool
	err                             string
	revoking                        string

	secret, snippet string // a token just made: shown once
}

func levelIndex(v string) int { return max(slices.Index(approveLevels, v), 0) }

func (a *App) extPageState() *extPage {
	s := a.settings
	if p, ok := s.pageState["ext"].(*extPage); ok {
		return p
	}
	p := &extPage{
		enabled: a.settingBool(keyMCPEnabled), high: a.settingBool(keyApproveHighOK), secrets: a.settingBool(keyMCPAllowSecrets),
		ext:  levelIndex(a.setting(keyApproveExternal, "off")),
		toks: a.tokenStore().List(),
	}
	p.asstMax = asstLevelLabel(a.setting(actions.KeyAssistantMax, actions.DefaultAssistantMax))
	p.asstDef = asstLevelLabel(string(a.defaultApproval()))
	p.notice = a.takeAssistantNotice()
	s.pageState["ext"] = p
	return p
}

func approveLabels() []string {
	return []string{tr("不自动"), tr("只读"), tr("到中风险"), tr("到高风险")}
}

// asstLevelLabels names the levels of a conversation of the in-app assistant (actions.AssistantLevels), for the
// drop-downs of the settings.
func asstLevelLabels() []string {
	var out []string
	for _, l := range actions.AssistantLevels {
		full, _, _, _ := approvalText(assistant.Approval(l))
		out = append(out, full)
	}
	return out
}

func asstLevelLabel(v string) string {
	full, _, _, _ := approvalText(assistant.Approval(v))
	return full
}

func asstLevelValue(label string) string {
	for _, l := range actions.AssistantLevels {
		if asstLevelLabel(l) == label {
			return l
		}
	}
	return "read"
}

func approveHint(i int) string {
	return []string{
		tr("每次修改都会先问你。"),
		tr("只读的查询直接执行；修改和删除都要你确认。"),
		tr("查询和新增、修改直接执行；删除、覆盖和改凭据仍要你确认。"),
		tr("所有操作都不再询问，包括删除和覆盖。"),
	}[i]
}

// extTokensEvery is how often the open page re-reads the token list. Tokens also come and go outside the window (the
// command line `servermaster tokens create|revoke` writes the database from another process), so the list is read
// again while the page shows, and at once when the window gets the input back (the user comes from the terminal).
const extTokensEvery = 2 * time.Second

// refreshTokens re-reads the token list when it is due; it is one small row of the database, never every frame.
func (a *App) refreshTokens(c *ui.Context, p *extPage) {
	now, active := c.Now(), c.WindowActive()
	if p.toksAt.IsZero() || now.Sub(p.toksAt) >= extTokensEvery || (active && !p.active) {
		p.toks, p.toksAt = a.tokenStore().List(), now
	}
	p.active = active
	c.After(extTokensEvery)
}

func (a *App) pageExternal(c *ui.Context, tk *Tokens) {
	p := a.extPageState()
	a.refreshTokens(c, p)
	pageTitle(c, tk, tr("AI 与自动化"), tr("让其他 AI 工具（MCP）和脚本通过本机操作 ServerMaster。每个修改动作默认都会在这里弹窗问你。"))

	a.block(c, tk, tr("外部接入"), nil, func() {
		rowi(c, tk, "mcp", tr("允许外部程序连接"), tr("打开后，本机的 MCP 客户端和命令行（需要令牌）才能连上正在运行的 ServerMaster"), func() {
			ui.Switch(c, &p.enabled)
		})
		rowCustom(c, tk, "sock", func() {
			listening, errMsg := a.controlStatus()
			switch {
			case errMsg != "":
				ui.Text(c, errMsg).FontSize(12).TextColor(tk.Bad).Selectable()
			case listening:
				ui.Text(c, tr("正在监听")).FontSize(12).TextColor(tk.OK)
			default:
				ui.Text(c, tr("未开启")).FontSize(12).TextColor(tk.Muted)
			}
			ui.Text(c, a.controlPath()).Font(fontMono).FontSize(11).TextColor(tk.Faint).Selectable()
		}, nil)
		rowi(c, tk, "secrets", tr("允许外部调用直接传密码"), tr("默认由你在应用里输入密码，AI 工具看不到；打开后它们可以直接把密码写进参数"), func() {
			ui.Switch(c, &p.secrets)
		})
	})

	a.block(c, tk, tr("自动批准"), nil, func() {
		level := func(key, title string, idx *int) {
			rowCustom(c, tk, key, func() {
				ui.Text(c, title).FontSize(13)
				ui.Segmented(c.Key(key+"-seg"), idx, approveLabels()...)
				ui.Text(c, approveHint(*idx)).FontSize(11.5).TextColor(tk.Muted)
			}, nil)
		}
		if p.notice {
			ui.Row(c.Key("asst-notice")).Margin(10, 12, 0, 12).Padding(7, 10).Gap(8).Radius(8).Background(tk.WarnWeak).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, iWarn).FontSize(13).TextColor(tk.Warn).Shrink(0)
				ui.Text(c, tr("应用内助手不再自动批准高风险操作：原来的「到高风险」已改为新对话默认「中风险也自动」。")).FontSize(12).TextColor(tk.Warn).Grow(1).Basis(0).MinWidth(0)
				if ui.ButtonBase(c.Key("asst-notice-x")).Size(18, 18).Radius(5).Center().Cursor(ui.CursorPointer).Label(tr("知道了")).Children(func() {
					ui.Icon(c, iX).FontSize(11).TextColor(tk.Warn)
				}).Clicked() {
					p.notice = false
				}
			})
		}
		rowCustom(c, tk, "asst", func() {
			ui.Text(c, tr("应用内助手")).FontSize(13)
			ui.Text(c, tr("每个对话在输入框的「自动执行」里选档位；这里定上限和新对话的默认。高风险和写 authorized_keys 总是会问你。")).FontSize(11.5).TextColor(tk.Muted)
		}, nil)
		rowi(c, tk, "asst-max", tr("会话最高可选"), tr("对话里能选的最高档位"), func() {
			ui.Select(c.Key("asst-max-sel"), &p.asstMax, asstLevelLabels()).Label(tr("会话最高可选"))
		})
		rowi(c, tk, "asst-def", tr("新对话默认"), tr("不会高于上限"), func() {
			ui.Select(c.Key("asst-def-sel"), &p.asstDef, asstLevelLabels()).Label(tr("新对话默认"))
		})
		level("ext", tr("外部调用"), &p.ext)
		if p.ext == 3 || p.high {
			rowi(c, tk, "high", tr("确认允许自动批准高风险"), tr("只对外部调用（MCP、命令行）有效。高风险包括删除服务器、覆盖数据、修改凭据。打开后选了「到高风险」的外部调用不再询问。"), func() {
				ui.Switch(c, &p.high)
			})
			ui.Row(c).Padding(0, 12, 10, 12).Children(func() {
				ui.Text(c, tr("注意：AI 出错或被提示词欺骗时，没有人能拦住它。")).FontSize(11.5).TextColor(tk.Bad)
			})
		}
	})
	a.applyExtSwitches(p)

	a.tokenBlock(c, tk, p)
	a.logBlock(c, tk)
}

// applyExtSwitches saves what the user changed this frame and applies it.
func (a *App) applyExtSwitches(p *extPage) {
	if a.settingBool(keyMCPEnabled) != p.enabled {
		a.saveBool(keyMCPEnabled, p.enabled)
		a.syncControl()
	}
	if a.settingBool(keyMCPAllowSecrets) != p.secrets {
		a.saveBool(keyMCPAllowSecrets, p.secrets)
	}
	if a.settingBool(keyApproveHighOK) != p.high {
		a.saveBool(keyApproveHighOK, p.high)
	}
	if a.setting(keyApproveExternal, "off") != approveLevels[p.ext] {
		a.saveSetting(keyApproveExternal, approveLevels[p.ext])
	}
	mx, def := asstLevelValue(p.asstMax), asstLevelValue(p.asstDef)
	if a.setting(actions.KeyAssistantMax, actions.DefaultAssistantMax) != mx {
		a.saveSetting(actions.KeyAssistantMax, mx)
	}
	if c := actions.ClampAssistantLevel(def, mx); c != def { // the default never goes above the cap
		def, p.asstDef = c, asstLevelLabel(c)
	}
	if a.setting(actions.KeyAssistantDefault, actions.DefaultAssistantDefault) != def {
		a.saveSetting(actions.KeyAssistantDefault, def)
	}
}

func scopeText(l []string, all string) string {
	if len(l) == 0 {
		return all
	}
	return strings.Join(l, ", ")
}

func (a *App) tokenBlock(c *ui.Context, tk *Tokens, p *extPage) {
	a.block(c, tk, tr("访问令牌"), nil, func() {
		for _, t := range p.toks {
			rowCustom(c, tk, "tok-"+t.Name, func() {
				ui.Text(c, t.Name).FontWeight(600)
				mode := tr("只读")
				if t.Write {
					mode = tr("可修改（每次仍需批准）")
				}
				ui.Text(c, mode+" · "+tr("动作：")+scopeText(t.Actions, tr("全部"))+" · "+tr("服务器：")+scopeText(t.Servers, tr("全部"))).
					FontSize(11.5).TextColor(tk.Muted)
			}, func() {
				armed := p.revoking == t.Name
				label := tr("撤销")
				if armed {
					label = tr("确认撤销")
				}
				if dangerButton(c, tk, label, armed).Clicked() {
					if !armed {
						p.revoking = t.Name
					} else {
						p.revoking = ""
						if err := a.tokenStore().Revoke(t.Name); err != nil {
							p.err = err.Error()
						}
						p.toks = a.tokenStore().List()
					}
				}
			})
		}
		if len(p.toks) == 0 {
			rowi(c, tk, "none", tr("还没有令牌"), tr("外部程序需要令牌才能连接"), nil)
		}
	})

	if p.secret != "" {
		a.block(c, tk, tr("新令牌（只显示这一次）"), nil, func() {
			ui.Column(c.Key("newsecret")).Padding(12).Gap(8).Children(func() {
				ui.Text(c, p.secret).Font(fontMono).FontSize(12).Padding(8, 10).Background(tk.Sunken).Radius(8).Selectable()
				ui.Text(c, tr("MCP 客户端的配置（粘贴到客户端的 mcpServers 设置里）：")).FontSize(11.5).TextColor(tk.Muted)
				ui.Text(c, p.snippet).Font(fontMono).FontSize(11).Padding(8, 10).Background(tk.Sunken).Radius(8).Selectable()
				ui.Row(c).Gap(8).Children(func() {
					if smallButton(c, tk, tr("复制令牌"), nil).Clicked() {
						c.WriteClipboard(p.secret)
					}
					if smallButton(c, tk, tr("复制配置"), nil).Clicked() {
						c.WriteClipboard(p.snippet)
					}
					if accentButton(c, tk, tr("我已保存"), iCheck).Clicked() {
						p.secret, p.snippet = "", ""
					}
				})
			})
		})
	}

	a.block(c, tk, tr("新建令牌"), nil, func() {
		ui.Column(c.Key("newtok")).Padding(12).Gap(10).Children(func() {
			fieldRow(c, tk, tr("名称"), tr("方便你以后认出它，例如 claude-desktop"), func() { ui.TextInput(c, &p.newName).Placeholder("claude-desktop") })
			ui.Row(c.Key("newwrite")).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Switch(c, &p.newWrite).Label(tr("允许修改"))
				ui.Text(c, tr("允许它调用会修改数据的动作（每次仍要你批准，除非开了自动批准）")).FontSize(12).TextColor(tk.Muted).Grow(1).Basis(0).MinWidth(0)
			})
			fieldRow(c, tk, tr("可用动作"), tr("用逗号分隔，例如 server.list, billing.*；留空表示全部"), func() {
				ui.TextInput(c, &p.newActions).Placeholder("server.list, billing.*").Font(fontMono).FontSize(12.5)
			})
			fieldRow(c, tk, tr("可操作的服务器"), tr("填服务器别名，用逗号分隔；留空表示全部"), func() {
				ui.TextInput(c, &p.newServers).Placeholder("web-1, db-1").Font(fontMono).FontSize(12.5)
			})
			errorBox(c, tk, p.err)
			ui.Row(c).Children(func() {
				if accentButton(c, tk, tr("创建令牌"), iPlus).Clicked() {
					a.createToken(p)
				}
			})
		})
	})
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '，' || r == ' ' || r == '\n' }) {
		out = append(out, f)
	}
	return out
}

func (a *App) createToken(p *extPage) {
	p.err = ""
	secret, err := a.tokenStore().Create(p.newName, tokens.Options{Write: p.newWrite, Actions: splitList(p.newActions), Servers: splitList(p.newServers)})
	if err != nil {
		p.err = err.Error()
		return
	}
	exe, _ := os.Executable()
	p.secret, p.snippet = secret, cli.MCPSnippet(exe, secret)
	p.newName, p.newActions, p.newServers, p.newWrite = "", "", "", false
	p.toks = a.tokenStore().List()
}

func (a *App) logBlock(c *ui.Context, tk *Tokens) {
	a.block(c, tk, tr("最近的调用"), nil, func() {
		log := a.actionLog()
		if len(log) == 0 {
			rowi(c, tk, "nolog", tr("还没有记录"), "", nil)
			return
		}
		verdict := map[string]string{"auto": tr("自动批准"), "approved": tr("已批准"), "denied": tr("已拒绝"), "read": tr("只读")}
		for i := len(log) - 1; i >= 0 && i >= len(log)-10; i-- {
			e := log[i]
			rowCustom(c, tk, fmt.Sprintf("log%d", i), func() {
				ui.Text(c, e.Action).Font(fontMono).FontSize(12.5).SingleLine()
				who := e.Source
				if e.Token != "" {
					who += " · " + e.Token
				}
				v := verdict[e.Verdict]
				if e.Verdict == "auto" && e.AutoBy == actions.AutoSession {
					v = tr("本会话自动批准")
				}
				line := e.Time.Format("15:04:05") + " · " + who + " · " + v
				if e.Err != "" {
					line += " · " + shortErr(e.Err)
				}
				ui.Text(c, line).FontSize(11.5).TextColor(tk.Muted).SingleLine()
			}, nil)
		}
	})
}
