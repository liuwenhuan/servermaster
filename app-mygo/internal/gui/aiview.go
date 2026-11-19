package gui

import (
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"math"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

// aiSheet is the assistant in the main window: docked at the right when wide, full window when narrow.
func (a *App) aiSheet(c *ui.Context, tk *Tokens, width float32, docked bool) {
	p := a.ai
	a.sheetFrame(c, tk, "ai", width, docked, a.closeAI,
		func() {
			ui.Text(c, aiTitle(p)).FontWeight(650).FontSize(14).SingleLine()
			scopeChip(c, tk, p)
		}, func() { a.aiHeadActions(c, tk, p) },
		func() { a.aiBody(c, tk, p) })
}

// aiWaiting reports whether a panel has something the user has yet to answer (a command to approve, a secret to
// type, a plug-in to accept) or a turn still running.
func (p *aiPanel) aiWaiting() bool {
	if p == nil || p.sess == nil {
		return false
	}
	return p.busy || p.needsAnswer()
}

// needsAnswer reports whether a card of the panel waits for the user.
func (p *aiPanel) needsAnswer() bool {
	for _, m := range p.msgs {
		switch m.kind {
		case aiConfirm, aiPlugin:
			if m.state == "" || m.state == "second" {
				return true
			}
		case aiSecret:
			if m.state == "" {
				return true
			}
		}
	}
	return false
}

// parkAI is what opening another panel does to the assistant: an open conversation is set aside alive,
// with its session and its cards, and comes back when it is picked again (the status bar lists them); one the user
// closed, or one that never connected, is let go.
func (a *App) parkAI() {
	p := a.ai
	if p == nil || p.sess == nil {
		a.closeAI()
		return
	}
	if a.aiParked == nil {
		a.aiParked = map[string]*aiPanel{}
	}
	key := scopeKey(p.scope)
	if old := a.aiParked[key]; old != nil && old != p {
		old.stop()
		old.fgClose()
	}
	a.aiParked[key] = p
	a.ai = nil
}

// aiSessions lists the open assistant conversations: the one shown first, then those set aside.
func (a *App) aiSessions() []*aiPanel {
	var out []*aiPanel
	if a.ai != nil {
		out = append(out, a.ai)
	}
	var rest []*aiPanel
	for _, p := range a.aiParked {
		if p != a.ai {
			rest = append(rest, p)
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].label < rest[j].label })
	return append(out, rest...)
}

func (a *App) closeAI() {
	if a.ai != nil && a.ai.cancel != nil {
		a.ai.cancel()
	}
	if a.ai != nil {
		a.ai.fgClose()
	}
	a.ai = nil
}

// scopeChip shows what the assistant may touch: a lock and "仅 fra-db-01", "选中 3 台" (a click lists them), or
// "全部服务器"; an amber dot beside it while the conversation approves medium risk by itself.
func scopeChip(c *ui.Context, tk *Tokens, p *aiPanel) {
	single := p.scope.Kind != assistant.ScopeAll
	sel := p.scope.Kind == assistant.ScopeSelection && len(p.names) > 0
	row := ui.ButtonBase(c.Key("scope")).Height(20).Padding(0, 8, 0, 6).Gap(4).Radius(999).Row().AlignItems(ui.Center).Shrink(1).MinWidth(0)
	if single {
		row.Background(tk.Sunken)
	} else {
		row.Background(tk.AccentWeak)
	}
	medium := p.level() == assistant.ApproveMedium && p.sess != nil
	tip := map[bool]string{true: tr("助手只能读取和操作这里列出的服务器"), false: tr("助手可以查看和操作全部服务器")}[single]
	if t := authorTip(p.scope.Kind); t != "" {
		tip = t
	}
	if p.scope.Kind == assistant.ScopeSelection && p.app != nil {
		tip = p.app.hostsTip(p.scope.IDs)
	}
	if medium {
		tip = tr("本对话：中风险也自动") + "\n" + tip
	}
	row.Tooltip(tip).Label(p.label)
	if sel {
		row.Cursor(ui.CursorPointer)
	}
	row.Children(func() {
		col := tk.Accent
		if single {
			col = tk.Muted
			ui.Icon(c, iLock).FontSize(12).TextColor(col)
		}
		ui.Text(c, p.label).FontSize(11.5).FontWeight(600).TextColor(col).SingleLine().Shrink(1).MinWidth(0)
		if medium {
			ui.Box(c.Key("amber")).Size(7, 7).Radius(4).Background(tk.Warn).Margin(0, 0, 0, 3).Shrink(0).Label(tr("本对话：中风险也自动"))
		}
	})
	if sel && row.Clicked() {
		p.comp.scopeOpen = !p.comp.scopeOpen
	}
	if !sel {
		return
	}
	ui.PopoverBase(c, row, &p.comp.scopeOpen, func(panel ui.Element) {
		panel.Padding(6).Radius(10).Border(1, tk.Line).Margin(4, 0, 4, 0).MaxWidth(280).
			Shadow(0, 8, 28, -6, ui.RGBA(16, 24, 40, 0.22)).TextColor(tk.Fg).Font(fontUI).FontSize(13)
		p.app.popoverSurface(panel, tk)
		panel.Children(func() {
			ui.Text(c, tr("助手只能读取和操作这些服务器")).FontSize(11).FontWeight(600).TextColor(tk.Faint).Padding(4, 6)
			for _, n := range p.names {
				ui.Row(c.Key(n)).Gap(6).Padding(4, 6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iLock).FontSize(11).TextColor(tk.Faint)
					ui.Text(c, n).FontSize(12.5).SingleLine()
				})
			}
		})
	})
}

// aiBody is the conversation: model line, message stream, composer. It is shared by the sheet and the terminal panel.
func (a *App) aiBody(c *ui.Context, tk *Tokens, p *aiPanel) {
	a.fgBody(c, tk, p, func() { a.aiBodyInner(c, tk, p) })
}

func (a *App) aiBodyInner(c *ui.Context, tk *Tokens, p *aiPanel) {
	// The model and whether it is redacted are in the composer's model chip; a new conversation is in the header.
	if p.starting {
		ui.Row(c).Shrink(0).Padding(7, 14).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
			ui.Spinner(c)
			ui.Text(c, tr("正在连接…")).FontSize(11.5).TextColor(tk.Muted)
		})
	}
	sc := ui.Scroll(c.Key("stream")).Grow(1).Basis(0).TrackScroll(&p.scroll)
	if p.follow {
		p.scroll.Y, p.follow = math.MaxFloat32, false
	}
	svc := c.Services()
	sc.ObserveInput(func(ev ui.InputEvent) { a.streamInput(p, svc, ev) })
	var col ui.Element
	sc.Children(func() {
		// One selection across the whole conversation (aiclip.go).
		col = p.streamSelectable(tk, ui.Column(c.Key("msgs")).Padding(14).Gap(10))
		col.Children(func() {
			p.buildStream(func() { a.aiStreamItems(c, tk, p) })
		})
	})
	p.afterStream(c, col)
	a.aiComposer(c, tk, p)
}

// aiStreamItems is what the conversation shows, top to bottom.
func (a *App) aiStreamItems(c *ui.Context, tk *Tokens, p *aiPanel) {
	switch {
	case p.setupErr != "":
		a.aiSetupError(c, tk, p)
	case !p.saidAnything():
		a.aiIntro(c, tk, p)
	}
	for i, m := range p.msgs {
		a.aiMessage(c.Key(i), tk, p, m)
	}
	if p.busy && p.lastIsUser() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c)
			ui.Text(c, tr("思考中…")).TextColor(tk.Muted).FontSize(12)
		})
	}
	a.aiRedaction(c, tk, p)
}

// saidAnything says whether the conversation has a message of the user or the model (not only lines of the window).
func (p *aiPanel) saidAnything() bool {
	for _, m := range p.msgs {
		if m.kind != aiLocal && m.kind != aiHist {
			return true
		}
	}
	return false
}

func (p *aiPanel) lastIsUser() bool { m := p.last(); return m != nil && m.kind == aiUser }

func pillLabel(c *ui.Context, text string, fg, bg ui.Color) {
	ui.Text(c, text).FontSize(11).FontWeight(600).Padding(1, 7).Radius(999).Background(bg).TextColor(fg).Shrink(0).SingleLine()
}

func (a *App) aiSetupError(c *ui.Context, tk *Tokens, p *aiPanel) {
	ui.Column(c).Gap(8).Padding(12).Radius(10).Border(1, tk.Line).Children(func() {
		if p.setupErr == errNoModel.Error() {
			ui.Text(c, tr("还没有配置模型")).FontWeight(650)
			ui.Text(c, tr("助手需要一个兼容 OpenAI 接口的模型：云端服务，或本机运行的 Ollama。发给云端模型的内容会先在本机脱敏。")).FontSize(12.5).TextColor(tk.Muted)
			if accentButton(c, tk, tr("去设置模型"), iGear).AlignSelf(ui.Start).Clicked() {
				a.openSettings(tr("AI助手"))
				if a.Win != nil {
					a.Win.Focus()
				}
			}
			return
		}
		ui.Text(c, tr("助手暂时不可用")).FontWeight(650).TextColor(tk.Bad)
		ui.Text(c, p.setupErr).FontSize(12.5).TextColor(tk.Muted).Selectable()
	})
}

func (a *App) aiIntro(c *ui.Context, tk *Tokens, p *aiPanel) {
	hint := tr("可以让我查看、诊断或批量处理你的全部服务器。修改服务器的操作都会先让你确认。")
	switch p.scope.Kind {
	case assistant.ScopeAuthorTemplate, assistant.ScopeAuthorPlugin:
		hint = authorIntro(p.scope.Kind)
	case assistant.ScopeServer:
		hint = fmt.Sprintf(tr("我只能查看和操作 %s。读取信息会自动进行，修改的操作会先让你确认。"), p.server)
	case assistant.ScopeSelection:
		hint = fmt.Sprintf(tr("我只能操作你选中的 %d 台服务器。修改的操作会先让你确认。"), len(p.names))
	}
	ui.Text(c, hint).TextColor(tk.Muted).LineHeight(1.5)
	if p.sess == nil {
		return
	}
	ui.Column(c).Gap(6).Children(func() {
		for _, s := range p.suggestions() {
			b := ui.ButtonBase(c.Key(s)).Padding(8, 10).Radius(9).Border(1, tk.Line).Row().AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer)
			if b.Hovered() {
				b.Background(tk.Sunken)
			}
			b.Children(func() {
				ui.Icon(c, iSearch).FontSize(14).TextColor(tk.Faint).Shrink(0)
				ui.Text(c, s).FontSize(12.5).Grow(1).MinWidth(0)
			})
			if b.Clicked() {
				p.send(s)
			}
		}
	})
}

func (a *App) aiMessage(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	switch m.kind {
	case aiUser:
		ui.Column(c).AlignItems(ui.End).Gap(4).Children(func() {
			a.chatImages(c, tk, m.imgs, 240, 180, true) // the pictures sent with it (aiimg.go)
			ui.Row(c).Justify(ui.End).FillWidth().Children(func() {
				selNote(ui.Text(c, m.text).Padding(7, 11).Radius(12, 12, 3, 12).Background(tk.Accent).TextColor(tk.AccentFg).MaxWidth(320).Selectable().
					SelectionColor(tk.AccentFg.Alpha(0.38)), "\n\n", "") // the usual highlight is the bubble's own color
			})
		})
	case aiText:
		if m.text != "" {
			// a picture whose address carries a value the model saw as a placeholder asks before loading (aiimg_md.go)
			a.mdReveal, _ = p.sess.(mdRevealer)
			a.markdownView(c, tk, m.text)
			a.mdReveal = nil
		}
		if len(m.imgs) > 0 {
			ui.Column(c.Key("ans-imgs")).Padding(2, 0, 0, 0).Children(func() { a.chatImages(c, tk, m.imgs, 360, 270, false) })
		}
	case aiErr:
		ui.Row(c).Gap(8).Padding(8, 10).Radius(8).Background(tk.BadWeak).Children(func() {
			ui.Icon(c, iInfo).FontSize(14).TextColor(tk.Bad).Shrink(0)
			ui.Text(c, m.text).FontSize(12.5).TextColor(tk.Bad).Grow(1).MinWidth(0).Selectable()
			if m.canRetry && !p.busy && m == p.last() {
				b := ui.ButtonBase(c.Key("retry")).Height(24).Padding(0, 10).Radius(6).Row().AlignItems(ui.Center).Gap(4).Shrink(0).
					Border(1, tk.Bad.Alpha(0.5)).Cursor(ui.CursorPointer).Tooltip(tr("再向模型发送一次，不会重复你的消息")).Label(tr("重试"))
				if b.Hovered() {
					b.Background(tk.Bad.Alpha(0.1))
				}
				b.Children(func() {
					ui.Icon(c, iRefresh).FontSize(12).TextColor(tk.Bad)
					ui.Text(c, tr("重试")).FontSize(12).FontWeight(600).TextColor(tk.Bad)
				})
				if b.Clicked() {
					p.retry(m)
				}
			}
		})
	case aiTool:
		a.aiTool(c, tk, p, m)
	case aiConfirm:
		a.aiConfirm(c, tk, p, m)
	case aiSecret:
		a.aiSecretCard(c, tk, p, m)
	case aiFiles:
		a.fgFilesCard(c, tk, m)
	case aiNote:
		a.fgNote(c, tk, m)
	case aiProgress:
		a.fgProgressLine(c, tk, p, m)
	case aiGen:
		a.fgGenCard(c, tk, p, m)
	case aiPlugin:
		a.pguiAICard(c, tk, p, m)
	case aiTermRun:
		a.termRunLine(c, tk, p, m)
	case aiLocal:
		a.aiLocalLine(c, tk, m)
	case aiHist:
		a.aiHistCard(c, tk, p, m)
	}
}

func shortArgs(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 56 {
		return string(r[:56]) + "…"
	}
	return s
}

// aiConfirm is the card that asks before anything that is not read-only runs.
func (a *App) aiConfirm(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	label, fg, weak := riskLabel(tk, m.level)
	headIcon := iShield
	if m.level == risk.Low { // only in a conversation that asks for everything: lighter than a change
		label, fg, weak, headIcon = tr("只读 · 等你确认"), tk.Accent, tk.AccentWeak, iHand
	}
	second := m.state == "second"
	if second {
		label, fg, weak = tr("高风险 · 再确认一次"), tk.Bad, tk.BadWeak
	}
	card := ui.Column(c).Radius(10).Border(1, fg.Alpha(0.5)).Clip()
	card.Children(func() {
		ui.Row(c).Padding(7, 10).Gap(7).AlignItems(ui.Center).Background(weak).Children(func() {
			ui.Icon(c, headIcon).FontSize(14).TextColor(fg)
			head := label
			if m.reason != "" && !second {
				head += " · " + m.reason
			}
			ui.Text(c, head).FontSize(12.5).FontWeight(650).TextColor(fg).Grow(1).MinWidth(0)
		})
		ui.Column(c).Padding(9, 10).Gap(6).Children(func() {
			if m.fc != nil { // a file operation: the details say what and where to
				a.fgConfirmBody(c, tk, m.fc)
			} else if len(m.targets) == 0 { // a change of the app itself, not a command on servers
				ui.Text(c, tr("将要进行的修改：")).FontSize(12.5).TextColor(tk.Muted)
			} else {
				on := strings.Join(m.targets, tr("、"))
				if len(m.targets) > 3 {
					on = fmt.Sprintf(tr("%s 等 %d 台"), strings.Join(m.targets[:3], tr("、")), len(m.targets))
				}
				ui.RichText(c, ui.Span{Text: tr("在 "), Color: tk.Muted}, ui.Span{Text: on, Weight: 650}, ui.Span{Text: tr(" 上执行："), Color: tk.Muted}).FontSize(12.5)
			}
			if m.command != "" {
				ui.Text(c, m.command).Font(fontMono).FontSize(12).Padding(7, 9).Radius(7).Background(tk.Sunken).Selectable()
			}
			if second {
				ui.Text(c, tr("这个操作可能造成服务中断或数据丢失，确认要继续吗？")).FontSize(12).TextColor(tk.Bad)
			}
		})
		ui.Row(c).Padding(0, 10, 9, 10).Gap(6).Wrap().Children(func() {
			switch m.state {
			case "approved", "ran", "runfail", "stopped":
				a.confirmStatus(c, tk, p, m)
			case "denied":
				status(c, tk, iX, tr("已拒绝"), tk.Muted)
			case "typed":
				status(c, tk, iType, tr("已输入到终端，检查后按回车执行"), tk.Accent)
			case "second":
				run := ui.ButtonBase(c.Key("go")).Height(28).Padding(0, 12).Radius(7).Background(tk.Bad).TextColor(tk.AccentFg).Cursor(ui.CursorPointer).Center()
				run.Children(func() { ui.Text(c, tr("确认执行")).FontWeight(600).FontSize(12.5) })
				if run.Clicked() {
					p.decide(m, "run")
				}
				if smallButton(c, tk, tr("取消"), nil).Height(28).Clicked() {
					p.decide(m, "deny")
				}
			default:
				if p.typeTerm != nil {
					t := accentButton(c, tk, tr("输入到终端"), iType).Height(28)
					if t.Clicked() {
						p.decide(m, "type")
					}
					if smallButton(c, tk, tr("直接执行"), nil).Height(28).Clicked() {
						p.decide(m, "run")
					}
				} else if accentButton(c, tk, tr("执行"), nil).Height(28).Clicked() {
					p.decide(m, "run")
				}
				if smallButton(c, tk, tr("拒绝"), nil).Height(28).Clicked() {
					p.decide(m, "deny")
				}
			}
		})
	})
}

// aiSecretCard is where the assistant's request for a password or key is answered: a private box in the chat. What is
// typed goes straight to the session, which keeps it as a placeholder; the model never sees it and it is not kept in
// the conversation.
func (a *App) aiSecretCard(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	card := ui.Column(c).Radius(10).Border(1, tk.Accent.Alpha(0.5)).Clip()
	card.Children(func() {
		ui.Row(c).Padding(7, 10).Gap(7).AlignItems(ui.Center).Background(tk.AccentWeak).Children(func() {
			ui.Icon(c, iShield).FontSize(14).TextColor(tk.Accent)
			ui.Text(c, tr("助手需要一个密码或密钥")).FontSize(12.5).FontWeight(650).TextColor(tk.Accent).Grow(1).MinWidth(0)
		})
		ui.Column(c).Padding(9, 10).Gap(6).Children(func() {
			if m.text != "" {
				ui.Text(c, m.text).FontSize(12.5).Selectable()
			}
			switch m.state {
			case "given":
				status(c, tk, iCheck, tr("已输入，不会发给模型"), tk.OK)
			case "cancelled":
				status(c, tk, iX, tr("已取消"), tk.Muted)
			default:
				in := ui.TextInput(c.Key("secret-"+m.id), &m.secret).Password().AutoFocus()
				ui.Text(c, tr("只在本机使用，不会发给模型，也不会留在对话记录里。")).FontSize(11.5).TextColor(tk.Faint)
				ui.Row(c).Gap(6).Children(func() {
					if accentButton(c, tk, tr("确定"), iCheck).Height(28).Clicked() || in.Submitted() {
						p.giveSecret(m, true)
					}
					if smallButton(c, tk, tr("取消"), nil).Height(28).Clicked() {
						p.giveSecret(m, false)
					}
				})
			}
		})
	})
}

func status(c *ui.Context, tk *Tokens, svg *ui.SVG, text string, col ui.Color) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, svg).FontSize(13).TextColor(col)
		ui.Text(c, text).FontSize(12).TextColor(col)
	})
}

// aiRedaction is the "发送前替换了 N 处 / 查看实际发送内容" line and the views behind it. The top line only offers to
// open a view; an open view ends with its own "收起" link, so a long view can be closed where reading it ends instead
// of scrolling back up to the line above it.
func (a *App) aiRedaction(c *ui.Context, tk *Tokens, p *aiPanel) {
	if p.sess == nil || p.info.Trusted || !p.saidAnything() {
		return
	}
	link := func(key, label string) bool {
		l := ui.ButtonBase(c.Key(key)).Padding(2, 4).Cursor(ui.CursorPointer)
		l.Children(func() { ui.Text(c, label).FontSize(11.5).TextColor(tk.Accent) })
		return l.Clicked()
	}
	closeRow := func(key string, open *bool) {
		ui.Row(c.Key(key)).Gap(6).AlignItems(ui.Center).Padding(0, 0, 2, 0).Children(func() {
			ui.Icon(c, iChevUp).FontSize(12).TextColor(tk.Accent)
			if link(key+"-btn", tr("收起")) {
				*open = false
			}
		})
	}
	ui.Row(c.Key("redact")).Gap(6).Wrap().AlignItems(ui.Center).Padding(2, 0).Children(func() {
		ui.Icon(c, iShield).FontSize(13).TextColor(tk.Faint)
		ui.Textf(c, tr("发送前替换了 %d 处"), p.redacted).FontSize(11.5).TextColor(tk.Faint).Shrink(0)
		if !p.showRaw && link("raw", tr("查看实际发送内容")) {
			p.showRaw = true
		}
		if !p.showHid && link("hid", tr("查看被隐藏的敏感信息")) {
			p.showHid = true
		}
	})
	if p.showHid {
		a.aiHidden(c, tk, p)
		closeRow("hid-close", &p.showHid)
	}
	if p.showRaw {
		var b strings.Builder
		for _, m := range p.sess.Sent() {
			if m.Role == "system" {
				continue
			}
			fmt.Fprintf(&b, "[%s] %s", m.Role, m.Content)
			if m.Tools != "" {
				fmt.Fprintf(&b, "\n    tool_calls: %s", m.Tools)
			}
			b.WriteString("\n")
		}
		b.WriteString(tr("— 占位符与真实值的对应只保存在本机，不会发送 —"))
		ui.Text(c, b.String()).Font(fontMono).FontSize(11).Padding(8, 10).Radius(8).Background(tk.Sunken).Selectable().TextColor(tk.Muted)
		closeRow("raw-close", &p.showRaw)
	}
}

var _ = risk.Low

// aiHidden lists what was hidden from the model: the real strings and what the model saw in their place, and says
// where the replacing happens.
func (a *App) aiHidden(c *ui.Context, tk *Tokens, p *aiPanel) {
	rep := p.sess.Replacements()
	ui.Column(c.Key("hidden")).Padding(8, 10).Gap(6).Radius(8).Background(tk.Sunken).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Start).Children(func() {
			ui.Icon(c, iShield).FontSize(13).TextColor(tk.OK).Shrink(0)
			ui.Text(c, tr("这些敏感字符串是在本机完成替换的，不会发给远端的大模型，模型只会看到右边的替换符号。替换对照表里，密码、密钥类只在内存里，不写入磁盘；其余的（地址、主机名等）加密后存在本机数据库，密钥在系统钥匙串里。助手要在服务器上执行命令时，也是在本机把替换符号换回真实内容。")).
				FontSize(11.5).TextColor(tk.Muted).LineHeight(1.5).Grow(1).MinWidth(0)
		})
		if len(rep) == 0 {
			ui.Text(c, tr("到目前为止没有需要隐藏的内容。")).FontSize(11.5).TextColor(tk.Faint)
			return
		}
		for i, r := range rep {
			ui.Row(c.Key(fmt.Sprintf("rep%d", i))).Gap(8).AlignItems(ui.Start).Padding(3, 0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
				val := r.Value // passwords too: this window shows real values (the user's decision of 2026-11-17)
				ui.Text(c, val).Font(fontMono).FontSize(11.5).Grow(1).Basis(0).MinWidth(0).Selectable()
				ui.Text(c, "→").TextColor(tk.Faint).FontSize(11.5).Shrink(0)
				ui.Text(c, r.Placeholder).Font(fontMono).FontSize(11.5).TextColor(tk.Accent).Grow(1).Basis(0).MinWidth(0).Selectable()
			})
		}
	})
}

// hostsTip lists hosts for a tooltip, one per line: group, name and address.
func (a *App) hostsTip(ids []string) string {
	var b strings.Builder
	for _, id := range ids {
		s, ok := a.Core.Server(id)
		if !ok {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%s · %s · %s", groupLabel(groupOf(s)), s.Alias, s.Host)
	}
	return b.String()
}
