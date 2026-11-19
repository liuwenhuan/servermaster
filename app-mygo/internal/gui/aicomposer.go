package gui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/core"
)

// The composer of the assistant (spec/design/ai-composer.md): one bordered box with the text and, inside it at the
// bottom, one row of tools — attach, history, the conversation's automatic approval ⟷ model, send/stop. The row
// shrinks with the panel's logical width instead of wrapping: full labels from 400, short ones from 300, icons below.

// composerState is what the composer keeps between frames.
type composerState struct {
	width   float32 // the composer's logical width last frame (0 before the first)
	boxW    float32 // the input box's width last frame
	focused bool    // the text area had the focus last frame

	autoOpen, modelOpen, histOpen, scopeOpen bool // the menus

	capAt time.Time          // when capLvl was read from the settings
	capLv assistant.Approval // the cap of the settings (approve.assistant_max)

	caretEnd bool // put the caret at the end of the text next frame (a message filled in from the history)
	noticed  bool // the one-time notice of the settings' migration was looked for
}

// approvalSess is a session whose approval level the window sets (*assistant.Session).
type approvalSess interface {
	SetApproval(assistant.Approval) error
	Approval() assistant.ApprovalState
}

var (
	iHist     = icon(`<path d="M2.5 8a5.5 5.5 0 1 0 1.7-4L2.5 5.6"/><path d="M2.5 2.6v3h3"/><path d="M8 5.2V8l2 1.3"/>`, ``)
	iHand     = icon(`<path d="M8 1.8 13 3.5v4c0 3-2.2 5.3-5 6.7-2.8-1.4-5-3.7-5-6.7v-4z"/><path d="M6 8h4"/>`, ``)
	iBoltF    = icon(`<path d="M9 1.5 3.5 9H8l-1 5.5L12.5 7H8z" fill="currentColor"/>`, ``)
	iShieldOK = icon(`<path d="M8 1.8 13 3.5v4c0 3-2.2 5.3-5 6.7-2.8-1.4-5-3.7-5-6.7v-4z"/><path d="m6 8 1.4 1.4L10.2 6.6"/>`, ``)
	iWarn     = icon(`<path d="M8 2.2 1.6 13.4h12.8z"/><path d="M8 6.6v3M8 11.6h.01"/>`, ``)
)

// approvalText names a level: in full, short, what it does, and its icon.
func approvalText(l assistant.Approval) (full, short, desc string, svg *ui.SVG) {
	switch l {
	case assistant.ApproveAsk:
		return tr("全部确认"), tr("全确认"), tr("每一步都先问你，包括只读的查询。适合一步一步看。"), iHand
	case assistant.ApproveMedium:
		return tr("中风险也自动"), tr("中风险"), tr("新增、修改、重启服务也直接执行。删除、覆盖、改凭据仍会问你。"), iBoltF
	}
	return tr("只读自动"), tr("只读"), tr("查看日志、状态这类只读操作直接执行；修改都先问你。"), iBolt
}

func approvalRank(l assistant.Approval) int {
	for i, x := range assistant.Approvals {
		if x == l {
			return i
		}
	}
	return 1
}

// defaultApproval is the level a new conversation starts with: the setting, within the cap.
func (a *App) defaultApproval() assistant.Approval {
	return assistant.Approval(actions.ClampAssistantLevel(a.setting(actions.KeyAssistantDefault, actions.DefaultAssistantDefault),
		a.setting(actions.KeyAssistantMax, actions.DefaultAssistantMax)))
}

// approvalCap is the highest level the settings allow, read again at most once a second.
func (p *aiPanel) approvalCap() assistant.Approval {
	now := time.Now()
	if p.comp.capLv == "" || now.Sub(p.comp.capAt) > time.Second {
		v := actions.DefaultAssistantMax
		if p.app != nil {
			v = p.app.setting(actions.KeyAssistantMax, actions.DefaultAssistantMax)
		}
		l, ok := assistant.ParseApproval(v)
		if !ok {
			l = assistant.ApproveRead
		}
		p.comp.capLv, p.comp.capAt = l, now
	}
	return p.comp.capLv
}

// level is the level in effect for this conversation.
func (p *aiPanel) level() assistant.Approval {
	if p.approval == "" {
		return assistant.ApproveRead
	}
	return p.approval
}

// syncCap lowers the conversation's level when the settings' cap went below it, and says so in the conversation.
func (p *aiPanel) syncCap() {
	cp := p.approvalCap()
	if approvalRank(p.level()) <= approvalRank(cp) {
		return
	}
	p.approval = cp
	if as, ok := p.sess.(approvalSess); ok {
		_ = as.SetApproval(cp)
	}
	full, _, _, _ := approvalText(cp)
	p.localNote(fmt.Sprintf(tr("设置里的上限改为「%s」，本对话已随之调整"), full), "", "")
}

// setApproval is the user's choice of a level in the composer's menu: the session, the audit trail and a line in the
// conversation (never sent to the model).
func (p *aiPanel) setApproval(to assistant.Approval) {
	from := p.level()
	p.comp.autoOpen = false
	if to == from {
		return
	}
	p.approval = to
	if as, ok := p.sess.(approvalSess); ok {
		_ = as.SetApproval(to)
	}
	if p.app != nil {
		p.app.Record(assistant.ApprovalChangeEvent(p.chatID, from, to))
	}
	ff, _, _, _ := approvalText(from)
	tf, _, _, _ := approvalText(to)
	p.localNote(fmt.Sprintf(tr("%s 你把本对话的自动执行从「%s」改为「%s」"), p.now().Format("15:04"), ff, tf), "", "")
}

// localNote adds a line of the window to the conversation (kind and args say what it is about; see aimodels.go).
func (p *aiPanel) localNote(text, kind, args string) {
	p.msgs = append(p.msgs, &aiMsg{kind: aiLocal, text: text, name: kind, args: args})
	p.follow = true
	p.persist()
}

func (p *aiPanel) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

// aiLocalLine draws a line of the window: small, faint, centered between two rules.
func (a *App) aiLocalLine(c *ui.Context, tk *Tokens, m *aiMsg) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(1, 0).Children(func() {
		ui.Box(c).Height(1).Grow(1).Basis(0).MinWidth(10).Background(tk.Line)
		ui.Text(c, m.text).FontSize(11.5).TextColor(tk.Faint).Shrink(1).MinWidth(0).TextAlign(ui.Center)
		ui.Box(c).Height(1).Grow(1).Basis(0).MinWidth(10).Background(tk.Line)
	})
}

// The composer's tiers by logical width.
const (
	tierFull = iota
	tierShort
	tierIcon
)

func composerTier(w float32) int {
	switch {
	case w <= 0 || w >= 400:
		return tierFull
	case w >= 300:
		return tierShort
	}
	return tierIcon
}

// omittedCount is how many secrets of a message from the history were not filled back in.
func omittedCount(s string) int { return strings.Count(s, core.OmittedSecret()) }

// canSend says whether the send key works.
func (p *aiPanel) canSend() bool {
	return p.sess != nil && !p.busy && strings.TrimSpace(p.input) != "" && omittedCount(p.input) == 0
}

// placeholder says what the conversation is about.
func (p *aiPanel) placeholder() string {
	switch p.scope.Kind {
	case assistant.ScopeAuthorTemplate:
		return tr("说说你想要一个什么样的指令…")
	case assistant.ScopeAuthorPlugin:
		return tr("说说你想接入什么服务、做哪些事…")
	case assistant.ScopeServer:
		if p.server != "" {
			return fmt.Sprintf(tr("问关于 %s 的问题"), p.server)
		}
	case assistant.ScopeSelection:
		return tr("对选中的服务器做什么？")
	}
	return tr("让助手查看、诊断或批量执行…")
}

func (a *App) aiComposer(c *ui.Context, tk *Tokens, p *aiPanel) {
	_, winH := safeSize(c) // the keyboard takes its share of the room the input and its panels have
	svc := c.Services()
	p.syncCap()
	a.aiNotice(p)
	if p.hist.pos > 0 && p.input != p.hist.shown { // edited: the recalled text is the user's own now
		p.hist.pos = 0
	}
	tier := composerTier(p.comp.width)
	medium := p.level() == assistant.ApproveMedium
	col := ui.Column(c.Key("composer")).Shrink(0).Padding(6, 10, 10, 10).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
	col.Children(func() {
		a.inputGrip(c, tk, winH)
		if n := omittedCount(p.input); n > 0 {
			ui.Row(c.Key("omitted")).Gap(6).Padding(5, 9).Radius(7).Background(tk.WarnWeak).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, iWarn).FontSize(13).TextColor(tk.Warn).Shrink(0)
				ui.Textf(c, tr("有 %d 处密码没有填回，请重新输入或删掉「%s」后再发送。"), n, core.OmittedSecret()).
					FontSize(11.5).TextColor(tk.Warn).Grow(1).Basis(0).MinWidth(0)
			})
		}
		a.fgChips(c, tk, p)
		border := tk.Line
		switch {
		case medium && p.comp.focused:
			border = tk.Warn
		case medium:
			border = tk.Warn.Alpha(0.55)
		case p.comp.focused:
			border = tk.Accent
		}
		box := ui.Column(c.Key("cbox")).Radius(10).Border(1, border)
		box.Children(func() {
			if p.hist.pos > 0 {
				ui.Textf(c, tr("历史 %d / %d · ↓ 返回 · Ctrl+R 搜索"), p.hist.pos, len(p.hist.recall)).
					FontSize(11).TextColor(tk.Faint).Padding(5, 12, 0, 12).SingleLine()
			}
			wrap := ui.Column(c.Key("input")).MinWidth(0)
			wrap.ObserveInput(func(ev ui.InputEvent) { p.composerInput(ev) }) // the middle button pastes the primary selection (Linux)
			wrap.Children(func() {
				lo, hi := a.inputHeights(winH)
				ta := ui.TextAreaBase(c, &p.input).Placeholder(p.placeholder()).MinHeight(lo).MaxHeight(hi).AutoFocus().
					Padding(8, 12, 2, 12).FontSize(13)
				ta.OnPaste(func(text string) bool { return a.composerPaste(p, svc, text) })
				ta.OnTextKey(func(k ui.TextKey) bool { return p.composerKey(svc, k) || p.composerNav(c, k) })
				p.composerClip(c, ta)
				if p.comp.caretEnd {
					p.comp.caretEnd = false
					n := utf8.RuneCountInString(p.input)
					ta.SetTextSelection(n, n)
				}
				p.comp.focused = ta.Focused()
				a.psz.inpNow = ta.Bounds().H
			})
			a.composerTools(c, tk, p, tier)
		})
		p.comp.boxW = box.Bounds().W
		a.histPanel(c, tk, p, box, winH)
	})
	p.comp.width = col.Bounds().W
}

// composerNav takes the composer's own keys: Enter sends (not while an answer comes), Esc stops, ↑/↓ go through the
// history of sent messages from an empty box, Ctrl+R opens the history panel.
func (p *aiPanel) composerNav(c *ui.Context, k ui.TextKey) bool {
	switch {
	case k.Key == ui.KeyEnter && k.Mods == 0:
		switch {
		case p.busy:
			p.clip.toast = &ui.Toast{ID: "ai-busy", Title: tr("回答结束后再发送"), Timeout: 1600 * time.Millisecond}
		case omittedCount(k.Text()) > 0:
			p.clip.toast = &ui.Toast{ID: "ai-omitted", Title: tr("有密码没有填回，请重新输入后再发送"), Timeout: 2 * time.Second}
		case p.sess != nil && strings.TrimSpace(k.Text()) != "":
			text := k.Text()
			k.SetText("")
			p.input = text
			p.send(text)
		}
		return true
	case k.Key == ui.KeyEscape && k.Mods == 0:
		switch {
		case p.hist.pos > 0:
			p.hist.pos = 0
			k.SetText(p.hist.draft)
			return true
		case p.busy:
			p.stop()
			return true
		}
	case k.Key == ui.KeyR && k.Mods == ui.Cmd:
		p.openHist()
		return true
	case k.Key == ui.KeyUp && k.Mods == 0:
		return p.recallUp(k)
	case k.Key == ui.KeyDown && k.Mods == 0:
		return p.recallDown(k)
	}
	return false
}

// composerTools is the row inside the input box.
func (a *App) composerTools(c *ui.Context, tk *Tokens, p *aiPanel, tier int) {
	ui.Row(c.Key("tools")).Height(36).Padding(0, 6, 4, 6).Gap(4).AlignItems(ui.Center).Children(func() {
		if p.fx != nil {
			if toolIcon(c, tk, "attach", fgIClip, tr("添加文件（也可以拖进来或粘贴）"), tr("添加文件"), false).Clicked() {
				a.pickOpenMulti(tr("添加文件到对话"), func(paths []string) { p.fgAdd(paths) })
			}
		}
		hb := toolIcon(c, tk, "hist", iHist, tr("历史消息（Ctrl+R）"), tr("历史消息"), p.comp.histOpen)
		if hb.Clicked() {
			if p.comp.histOpen {
				p.comp.histOpen = false
			} else {
				p.openHist()
			}
		}
		a.approvalChip(c, tk, p, tier)
		gap := ui.Box(c.Key("gap")).Grow(1).Basis(0).MinWidth(0).Height(28)
		if gap.Clicked() { // the empty part of the row is the input box too
			p.clip.focus = true
		}
		a.modelChip(c, tk, p, tier)
		a.sendKey(c, tk, p)
	})
}

// toolIcon is a 28×28 icon button of the row (38×38 on a phone).
func toolIcon(c *ui.Context, tk *Tokens, key string, svg *ui.SVG, tip, label string, on bool) ui.Element {
	sz := touchSize(28)
	b := ui.ButtonBase(c.Key(key)).Size(sz, sz).Radius(7).Center().Shrink(0).Cursor(ui.CursorPointer).Tooltip(tip).Label(label)
	col := tk.Muted
	switch {
	case on:
		b.Background(tk.Sunken)
		col = tk.Fg
	case b.Hovered():
		b.Background(tk.Sunken)
		col = tk.Fg
	}
	b.Children(func() { ui.Icon(c, svg).FontSize(16).TextColor(col) })
	return b
}

// approvalChip is the conversation's automatic approval and its menu.
func (a *App) approvalChip(c *ui.Context, tk *Tokens, p *aiPanel, tier int) {
	lv := p.level()
	full, short, _, svg := approvalText(lv)
	b := ui.ButtonBase(c.Key("auto")).Height(touchSize(28)).Radius(7).Shrink(0).Row().AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).
		Tooltip(tr("自动执行：") + full).Label(tr("自动执行：") + full)
	if tier == tierIcon {
		b.Width(touchSize(28)).Justify(ui.Center)
	} else {
		b.Padding(0, 6)
	}
	fg, bg := tk.Muted, ui.Transparent
	switch {
	case lv == assistant.ApproveMedium:
		fg, bg = tk.Warn, tk.WarnWeak
		if b.Hovered() || p.comp.autoOpen {
			bg = tk.WarnWeak.Mix(tk.Warn, 0.18)
		}
	case lv == assistant.ApproveAsk:
		fg = tk.Accent
		if b.Hovered() || p.comp.autoOpen {
			bg = tk.Sunken
		}
	case b.Hovered() || p.comp.autoOpen:
		fg, bg = tk.Fg, tk.Sunken
	}
	b.Background(a.fadeColor(c, b, "bg", bg))
	b.Children(func() {
		ui.Icon(c, svg).FontSize(16).TextColor(fg)
		if tier == tierIcon {
			return
		}
		name := full
		if tier == tierShort {
			name = short
		}
		ui.Text(c, name).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
		ui.Icon(c, iChevUp).FontSize(11).TextColor(fg.Alpha(0.7))
	})
	if b.Clicked() {
		p.comp.autoOpen = !p.comp.autoOpen
		p.comp.modelOpen, p.comp.histOpen = false, false
	}
	ui.PopoverBase(c, b, &p.comp.autoOpen, func(panel ui.Element) {
		// It opens upward, as the chip is at the bottom: the window is not the room it has when the keyboard covers the
		// bottom, and it scrolls where the room is small.
		menuPanel(panel, tk, p, 300).Transition(a.menuIn(c)).AttachTo(b, ui.AnchorTopStart, ui.AnchorBottomStart).MaxHeight(roomAbove(c, b, 400))
		panel.Children(func() {
			ui.Scroll(c.Key("lvscroll")).Children(func() { a.approvalMenuBody(c, tk, p) })
		})
	})
}

func (a *App) approvalMenuBody(c *ui.Context, tk *Tokens, p *aiPanel) {
	ui.Column(c).Children(func() {
		ui.Text(c, tr("本对话的自动执行")).FontSize(11).FontWeight(600).TextColor(tk.Faint).Padding(6, 8, 4, 8)
		cp := p.approvalCap()
		def := a.defaultApproval()
		for _, l := range assistant.Approvals {
			a.approvalItem(c, tk, p, l, approvalRank(l) > approvalRank(cp), l == def, cp)
		}
		ui.Row(c.Key("foot")).Gap(8).Padding(7, 7, 3, 7).Margin(4, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).AlignItems(ui.Start).Children(func() {
			ui.Icon(c, iShield).FontSize(12).TextColor(tk.Faint).Shrink(0)
			ui.Text(c, tr("高风险和写 authorized_keys 总会问你。只对这个对话有效。")).FontSize(11.5).TextColor(tk.Faint).Grow(1).Basis(0).MinWidth(0)
		})
	})
}

// approvalItem is one level of the menu; one above the settings' cap shows, disabled, with a way to the settings.
func (a *App) approvalItem(c *ui.Context, tk *Tokens, p *aiPanel, l assistant.Approval, over, isDef bool, cp assistant.Approval) {
	full, _, desc, _ := approvalText(l)
	on := p.level() == l
	it := ui.ButtonBase(c.Key("lv-"+string(l))).Padding(7, 8).Radius(7).Row().Gap(8).AlignItems(ui.Start).Label(full).Disabled(over)
	if !over {
		it.Cursor(ui.CursorPointer)
	}
	if (on || it.Hovered()) && !over {
		it.Background(tk.Sunken)
	}
	it.Children(func() {
		ui.Box(c).Width(14).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
			if on {
				ui.Icon(c, iCheck).FontSize(14).TextColor(tk.Accent)
			}
		})
		op := float32(1)
		if over {
			op = 0.45
		}
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(1).Opacity(op).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, full).FontSize(12.5).FontWeight(600)
				if isDef {
					ui.Text(c, tr("· 默认")).FontSize(12.5).TextColor(tk.Faint)
				}
			})
			if !over {
				ui.Text(c, desc).FontSize(11.5).TextColor(tk.Muted).LineHeight(1.45)
			}
		})
	})
	if over {
		cf, _, _, _ := approvalText(cp)
		ui.Row(c.Key("cap-"+string(l))).Gap(4).Padding(0, 8, 6, 30).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, tr("设置里的上限：%s"), cf).FontSize(11.5).TextColor(tk.Muted)
			ui.Text(c, "·").FontSize(11.5).TextColor(tk.Faint)
			lk := ui.ButtonBase(c.Key("goset-" + string(l))).Cursor(ui.CursorPointer).Label(tr("去设置"))
			lk.Children(func() { ui.Text(c, tr("去设置")).FontSize(11.5).TextColor(tk.Accent) })
			if lk.Clicked() {
				p.comp.autoOpen = false
				a.openSettings(tr("AI 与自动化"))
			}
		})
	}
	if it.Clicked() && !over {
		p.setApproval(l)
	}
}

// menuPanel styles the panel of a composer menu: a card above its button, at most maxW wide and never wider than the
// panel.
func menuPanel(panel ui.Element, tk *Tokens, p *aiPanel, maxW float32) ui.Element {
	w := maxW
	if p.comp.width > 0 {
		w = min(maxW, p.comp.width-20)
	}
	return p.app.popoverSurface(panel.Width(w).Padding(5).Radius(10).Border(1, tk.Line).Margin(4, 0, 4, 0).
		Shadow(0, 8, 28, -6, ui.RGBA(16, 24, 40, 0.22)).TextColor(tk.Fg).Font(fontUI).FontSize(13), tk)
}

// menuIn is how a composer menu comes in (pop), at once with reduced motion.
func (a *App) menuIn(c *ui.Context) ui.ElementTransition {
	if c.Preferences().ReduceMotion {
		return ui.ElementTransition{}
	}
	return popIn()
}

// fadeColor moves an element's color in hover time, at once with reduced motion.
func (a *App) fadeColor(c *ui.Context, e ui.Element, key string, to ui.Color) ui.Color {
	if c.Preferences().ReduceMotion {
		return to
	}
	return e.AnimateColor(key, to, ui.Animation{Duration: motion.ms("hover"), Ease: ease()})
}

// sendKey is send, or stop while an answer comes.
func (a *App) sendKey(c *ui.Context, tk *Tokens, p *aiPanel) {
	sz := touchSize(30)
	b := ui.ButtonBase(c.Key("send")).Size(sz, sz).Radius(8).Center().Shrink(0)
	if p.busy {
		b.Background(a.fadeColor(c, b, "bg", tk.Fg)).Label(tr("停止")).Tooltip(tr("停止（Esc）")).Cursor(ui.CursorPointer)
		b.Children(func() { ui.Icon(c, iStop).FontSize(13).TextColor(tk.Panel) })
		if b.Clicked() {
			p.stop()
		}
		return
	}
	ready := p.canSend()
	bg, fg := tk.Sunken, tk.Faint
	if ready {
		bg, fg = tk.Accent, tk.AccentFg
		b.Cursor(ui.CursorPointer)
	}
	b.Background(a.fadeColor(c, b, "bg", bg)).Label(tr("发送")).Tooltip(tr("发送（Enter）")).Disabled(!ready)
	b.Children(func() { ui.Icon(c, iSend).FontSize(15).TextColor(fg) })
	if b.Clicked() && ready {
		p.send(p.input)
	}
}

// aiNotice shows once that the in-app assistant no longer approves high risk by itself (the old setting was migrated).
func (a *App) aiNotice(p *aiPanel) {
	if p.comp.noticed {
		return
	}
	p.comp.noticed = true
	if a.takeAssistantNotice() {
		p.clip.toast = &ui.Toast{ID: "ai-notice", Title: tr("应用内助手不再自动批准高风险操作"),
			Description: tr("原来的「到高风险」已改为新对话默认「中风险也自动」，高风险每次都会问你。"), Timeout: 8 * time.Second}
	}
}

// takeAssistantNotice reports the one-time notice of the migration of approve.assistant and clears it.
func (a *App) takeAssistantNotice() bool {
	if a.setting(actions.KeyAssistantNotice, "") != "high_dropped" {
		return false
	}
	a.saveSetting(actions.KeyAssistantNotice, "")
	return true
}

// ---- the header ----

// aiHeadActions are the buttons of the assistant's header before close: a new conversation.
func (a *App) aiHeadActions(c *ui.Context, tk *Tokens, p *aiPanel) {
	if p == nil {
		return
	}
	if a.iconButton(c, tk, iPlus, "", tr("新对话"), false, 0).Clicked() {
		p.newChat()
	}
}

// newChat starts over: a new conversation with a new session (the model forgets this one; the record stays), back to
// the default level and model.
func (p *aiPanel) newChat() {
	if p.busy {
		p.stop()
	}
	if p.cancel != nil {
		p.cancel()
	}
	p.msgs, p.showRaw, p.showHid, p.redacted = nil, false, false, 0
	p.chatID, p.past, p.pick = "", nil, nil
	p.hist = aiHistState{}
	p.fgReset()
	p.comp.autoOpen, p.comp.modelOpen, p.comp.histOpen = false, false, false
	if p.app != nil {
		p.approval = p.app.defaultApproval()
	}
	p.sess, p.busy = nil, false
	p.follow = true
	p.connect(nil)
}
