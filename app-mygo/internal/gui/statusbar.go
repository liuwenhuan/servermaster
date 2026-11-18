package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// statusBarHeight is the height of the bar at the bottom of the window.
const statusBarHeight = 34

// statusBar is the bar at the bottom of the window: the costs on the left (what this month comes to; a click opens
// them), the terminals and the assistant on the right.
func (a *App) statusBar(c *ui.Context, tk *Tokens) {
	a.surface(ui.Row(c.Key("statusbar")).Height(statusBarHeight).Shrink(0).Padding(0, 8).Gap(4).AlignItems(ui.Center), tk).
		BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		a.billingButton(c, tk)
		ui.Spacer(c)
		a.fmStatus(c, tk)
		n := 0
		if a.terms != nil {
			n = len(a.terms.tabs)
		}
		tb := a.ops(a.iconButton(c, tk, iTerm, tr("终端"), tr("终端窗口"), n > 0, n))
		if n == 0 {
			if tb.Clicked() {
				a.showTerminals()
			}
		} else { // open terminals: a vertical list to pick one from; a tab's assistant is listed under it
			tb.PopoverMenuButton(func(m *ui.Menu) {
				hidden := a.terms.hidden
				for i, t := range a.terms.tabs {
					it := m.Item(t.title).Checked(i == a.terms.active && !hidden)
					if hidden && i == a.terms.active {
						it = it.Subtitle(tr("已收起"))
					}
					if it.Chosen() {
						a.terms.active = i
						a.showTerminals()
					}
					if t.ai != nil && m.Item("    "+termAILabel(t, true)).Tooltip(tr("打开这个终端和它的助手")).Chosen() {
						a.showTermAI(i)
					}
				}
			}, a.menuLook(tk))
		}
		ss := a.aiSessions()
		tas := a.termAIs()
		ab := a.ops(a.iconButton(c, tk, iChat, tr("AI助手"), tr("AI助手 · 全部服务器"), a.ai != nil, len(ss)+len(tas)))
		if len(ss)+len(tas) == 0 {
			if ab.Clicked() {
				a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
			}
		} else { // open assistant conversations: a vertical list; the ones waiting for an answer say so
			ab.PopoverMenuButton(func(m *ui.Menu) {
				hasAll := false
				for _, p := range ss {
					hasAll = hasAll || p.scope.Kind == assistant.ScopeAll
					lbl := p.label
					if p.needsAnswer() {
						lbl += " · " + tr("等你确认")
					}
					if m.Item(lbl).Checked(p == a.ai).Chosen() && p != a.ai {
						a.openAssistant(p.scope)
					}
				}
				// The assistants inside terminal tabs: picking one brings back its terminal with it open.
				for _, ta := range tas {
					if m.Item(termAILabel(ta.tab, false)).Chosen() {
						a.showTermAI(ta.i)
					}
				}
				if !hasAll && m.Item(tr("全部服务器")).Chosen() {
					a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
				}
			}, a.menuLook(tk))
		}
	})
}

// MinWindowWidth is the narrowest the main window can be made: every button of the title bar, the close button
// included, shows in full. It is the windowMinWidth of the design tokens (tested).
const MinWindowWidth = 340
