package gui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/core"
)

// The history of what the user sent to the assistant (spec/design/ai-composer.md §4), read from the stored
// conversations by core.SentMessages in the plain form (real values as stored: this window shows them; only secret
// placeholders whose values were never stored become ‹密码已省略›). In the composer: ↑ on an empty box goes back through the messages
// of this conversation and this host, ↓ forward and back to what was being written; Ctrl+R or the clock button opens
// the history panel: search, three tabs, Enter fills the box (A), Alt+Enter shows the message with its answer as a card
// in the conversation (B, on this computer only, never sent to the model), Delete hides it from the history.

// aiHistState is a panel's history.
type aiHistState struct {
	// recall: ↑/↓ in the composer
	recall []core.SentItem
	pos    int    // 0: not recalling; k: the k-th newest is in the box
	draft  string // what was in the box before
	shown  string // the text put in the box

	// the panel
	tab     string // core.HistoryChat, the host tab ("host"), core.HistoryAll
	query   string
	sel     int
	items   []core.SentItem
	loaded  string // tab and query the items were read for
	err     string
	refocus bool // give the search field the focus back next frame (after a tab was clicked)
	reveal  bool // the keyboard moved the selection: scroll it into view once (not every frame, or the wheel is undone)
}

// histCard is a message from the history shown again (B).
type histCard struct {
	ex    core.Exchange
	scope string
}

// histQuery is the query of a tab: the host tab is this host's conversations (alone or with others), or for a
// combination of hosts or all servers the conversations of exactly this scope.
func (p *aiPanel) histQuery(tab, query string) (core.HistoryQuery, bool) {
	q := core.HistoryQuery{Query: query, Limit: core.HistoryMax, Plain: true} // this window shows real values
	switch tab {
	case core.HistoryChat:
		if p.chatID == "" {
			return q, false
		}
		q.Scope, q.Chat = core.HistoryChat, p.chatID
	case core.HistoryAll:
		q.Scope = core.HistoryAll
	default:
		if p.scope.Kind == assistant.ScopeServer && len(p.scope.IDs) == 1 {
			q.Scope, q.Host = core.HistoryHost, p.scope.IDs[0]
		} else {
			q.Scope, q.ScopeKey = core.HistorySame, scopeKey(p.scope)
		}
	}
	return q, true
}

// histHostTab names the middle tab.
func (p *aiPanel) histHostTab() string {
	switch p.scope.Kind {
	case assistant.ScopeServer:
		return tr("本主机")
	case assistant.ScopeSelection:
		return tr("本组合")
	}
	return tr("本范围")
}

func (p *aiPanel) sentMessages(q core.HistoryQuery) ([]core.SentItem, error) {
	if p.app == nil || p.app.Core == nil || p.app.Core.Store == nil {
		return nil, nil
	}
	return p.app.Core.SentMessages(context.Background(), q)
}

// recallUp puts the next older message in the box (when the box is empty or shows one already).
func (p *aiPanel) recallUp(k ui.TextKey) bool {
	text := k.Text()
	if p.hist.pos == 0 {
		if strings.TrimSpace(text) != "" {
			return false
		}
		q, _ := p.histQuery("host", "")
		list, err := p.sentMessages(q)
		if err != nil || len(list) == 0 {
			return false
		}
		p.hist.recall, p.hist.draft = list, text
	} else if text != p.hist.shown {
		return false
	}
	if p.hist.pos >= len(p.hist.recall) {
		return true // the oldest: stays
	}
	p.hist.pos++
	p.hist.shown = p.hist.recall[p.hist.pos-1].Text
	k.SetText(p.hist.shown)
	return true
}

// recallDown goes back toward what was being written.
func (p *aiPanel) recallDown(k ui.TextKey) bool {
	if p.hist.pos == 0 || k.Text() != p.hist.shown {
		return false
	}
	p.hist.pos--
	if p.hist.pos == 0 {
		k.SetText(p.hist.draft)
		return true
	}
	p.hist.shown = p.hist.recall[p.hist.pos-1].Text
	k.SetText(p.hist.shown)
	return true
}

// openHist opens the history panel on the host tab.
func (p *aiPanel) openHist() {
	p.comp.histOpen = true
	p.comp.autoOpen, p.comp.modelOpen = false, false
	p.hist.tab = "host" // the design's default: this host's (or this combination's) messages
	p.hist.query, p.hist.sel, p.hist.loaded = "", 0, "\x00"
}

// loadHist reads the panel's list when its tab or query changed.
func (p *aiPanel) loadHist() {
	key := p.hist.tab + "\x00" + p.hist.query
	if key == p.hist.loaded {
		return
	}
	p.hist.loaded, p.hist.err, p.hist.items = key, "", nil
	q, ok := p.histQuery(p.hist.tab, p.hist.query)
	if !ok {
		return
	}
	list, err := p.sentMessages(q)
	if err != nil {
		p.hist.err = err.Error()
	}
	p.hist.items = list
	p.hist.sel = min(p.hist.sel, max(0, len(list)-1))
}

// fillFromHist puts a message in the box (A): secrets stay masked, and the send key waits until they are typed again.
func (p *aiPanel) fillFromHist(it core.SentItem) {
	p.comp.histOpen = false
	p.hist.pos = 0
	p.input = it.Text
	p.comp.caretEnd, p.clip.focus = true, true
}

// showFromHist puts a message with what came back to it in the conversation (B), on this computer only.
func (p *aiPanel) showFromHist(it core.SentItem) {
	p.comp.histOpen = false
	if p.app == nil {
		return
	}
	ex, err := p.app.Core.SentExchangeLocal(context.Background(), it.Chat, it.Index)
	if err != nil {
		p.clip.toast = &ui.Toast{ID: "ai-hist", Title: err.Error()}
		return
	}
	scope := it.ScopeLabel
	if scope == "" {
		scope = it.Hosts
	}
	p.msgs = append(p.msgs, &aiMsg{kind: aiHist, hx: &histCard{ex: ex, scope: scope}})
	p.follow, p.clip.focus = true, true
}

// hideFromHist takes a message out of the history (the conversation keeps it): assistant.history_hide, as the user.
func (p *aiPanel) hideFromHist(it core.SentItem) {
	if p.app == nil {
		return
	}
	if _, err := p.app.formAction("assistant.history_hide", map[string]any{"chat": it.Chat, "index": it.Index}); err != nil {
		p.clip.toast = &ui.Toast{ID: "ai-hist", Title: err.Error()}
		return
	}
	p.clip.toast = &ui.Toast{ID: "ai-hist", Title: tr("已从历史里隐藏（对话记录还在）"), Timeout: 2 * time.Second}
	p.hist.loaded = "\x00"
}

// histKey takes the panel's keys in its search field.
func (p *aiPanel) histKey(k ui.TextKey) bool {
	h := &p.hist
	switch {
	case k.Key == ui.KeyDown && k.Mods == 0:
		h.sel, h.reveal = min(h.sel+1, max(0, len(h.items)-1)), true
		return true
	case k.Key == ui.KeyUp && k.Mods == 0:
		h.sel, h.reveal = max(h.sel-1, 0), true
		return true
	case k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Alt):
		if h.sel < len(h.items) {
			if k.Mods == ui.Alt {
				p.showFromHist(h.items[h.sel])
			} else {
				p.fillFromHist(h.items[h.sel])
			}
		}
		return true
	case k.Key == ui.KeyDelete && k.Mods == 0 && k.Text() == "":
		if h.sel < len(h.items) {
			p.hideFromHist(h.items[h.sel])
		}
		return true
	case k.Key == ui.KeyEscape:
		p.comp.histOpen, p.clip.focus = false, true
		return true
	case k.Key == ui.KeyR && k.Mods == ui.Cmd:
		return true
	}
	h.sel = 0
	return false
}

// histTime is a message's time: today the hour, else the day.
func histTime(t, now time.Time) string {
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("01-02")
}

// maskedSpans shows the secrets of a history text as a small "••••••" block.
func maskedSpans(tk *Tokens, text string) []ui.Span {
	mark := core.OmittedSecret()
	parts := strings.Split(text, mark)
	var out []ui.Span
	for i, s := range parts {
		if i > 0 {
			out = append(out, ui.Span{Text: "••••••", Font: fontMono, Background: tk.Sunken, Color: tk.Muted, Radius: 4})
		}
		if s != "" {
			out = append(out, ui.Span{Text: s})
		}
	}
	return out
}

// histPanel is the history panel above the input box.
func (a *App) histPanel(c *ui.Context, tk *Tokens, p *aiPanel, box ui.Element, winH float32) {
	if !p.comp.histOpen {
		return
	}
	p.loadHist()
	ui.PopoverBase(c, box, &p.comp.histOpen, func(panel ui.Element) {
		w := p.comp.boxW
		if w <= 0 {
			w = 340
		}
		panel.AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Width(w).MaxHeight(roomAbove(c, box, min(340, winH*0.55))).
			Radius(10).Border(1, tk.Line).Margin(2, 0, 2, 0).Shadow(0, 8, 28, -6, ui.RGBA(16, 24, 40, 0.22)).
			TextColor(tk.Fg).Font(fontUI).FontSize(13).Column()
		a.popoverSurface(panel, tk)
		if !c.Preferences().ReduceMotion {
			panel.Transition(riseIn())
		}
		panel.Label(tr("历史消息"))
		panel.Children(func() { a.histPanelBody(c, tk, p) })
	})
}

func (a *App) histPanelBody(c *ui.Context, tk *Tokens, p *aiPanel) {
	h := &p.hist
	ui.Column(c.Key("htop")).Padding(7, 7, 0, 7).Gap(6).Shrink(0).Children(func() {
		in := ui.TextInput(c.Key("hsearch"), &h.query).Placeholder(tr("搜索你发过的消息")).AutoFocus().Height(30).Label(tr("搜索历史"))
		in.OnTextKey(func(k ui.TextKey) bool { return p.histKey(k) })
		if h.refocus {
			h.refocus = false
			in.Focus()
		}
		ui.Row(c.Key("htabs")).Gap(2).Children(func() {
			for _, t := range []struct{ k, label string }{{core.HistoryChat, tr("本对话")}, {"host", p.histHostTab()}, {core.HistoryAll, tr("全部")}} {
				on := h.tab == t.k
				b := ui.ButtonBase(c.Key("tab-"+t.k)).Padding(4, 8).Radius(6).Cursor(ui.CursorPointer).Label(t.label)
				if on {
					b.Background(tk.AccentWeak)
				} else if b.Hovered() {
					b.Background(tk.Sunken)
				}
				b.Children(func() {
					tx := ui.Text(c, t.label).FontSize(12).TextColor(tk.Muted)
					if on {
						tx.TextColor(tk.Accent).FontWeight(600)
					}
				})
				if b.Clicked() {
					h.tab, h.sel, h.refocus = t.k, 0, true
				}
			}
		})
	})
	now := p.now()
	ui.Scroll(c.Key("hlist")).Shrink(1).MinHeight(40).Children(func() {
		ui.Column(c).Padding(4).Children(func() {
			if h.err != "" {
				ui.Text(c, h.err).FontSize(12).TextColor(tk.Bad).Padding(12)
			}
			if len(h.items) == 0 && h.err == "" {
				empty := tr("还没有发过消息")
				if strings.TrimSpace(h.query) != "" {
					empty = tr("没有匹配的消息")
				}
				ui.Text(c, empty).FontSize(12).TextColor(tk.Faint).Padding(18).TextAlign(ui.Center)
			}
			for i, it := range h.items {
				a.histRow(c.Key(fmt.Sprintf("h%d-%s-%d", i, it.Chat, it.Index)), tk, p, i, it, now)
			}
		})
	})
	ui.Row(c.Key("hfoot")).Gap(10).Wrap().Padding(6, 10).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		for _, s := range []string{tr("Enter 填入"), tr("Alt+Enter 在对话里查看"), tr("Del 从历史隐藏"), tr("Esc 关闭")} {
			ui.Text(c, s).FontSize(11).TextColor(tk.Faint).SingleLine()
		}
	})
}

func (a *App) histRow(c *ui.Context, tk *Tokens, p *aiPanel, i int, it core.SentItem, now time.Time) {
	on := i == p.hist.sel
	r := ui.ButtonBase(c).Padding(6, 8).Radius(7).Row().Gap(8).AlignItems(ui.Start).Cursor(ui.CursorPointer).Label(it.Text)
	if on || r.Hovered() {
		r.Background(tk.Sunken)
	}
	see := false
	r.Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.RichText(c, maskedSpans(tk, it.Text)...).FontSize(12.5).MaxLines(2)
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				scope := it.ScopeLabel
				if scope == "" {
					scope = tr("全部服务器")
				}
				ui.Text(c, scope).FontSize(11).TextColor(tk.Faint).SingleLine()
				switch {
				case it.Commands > 0:
					ui.Textf(c, tr("· 执行了 %d 条命令"), it.Commands).FontSize(11).TextColor(tk.Faint).SingleLine()
				case !it.Answered:
					ui.Text(c, tr("· 没有回答")).FontSize(11).TextColor(tk.Faint).SingleLine()
				}
				if it.Repeats > 0 {
					ui.Textf(c, "· ×%d", it.Repeats+1).FontSize(11).TextColor(tk.Faint).SingleLine()
				}
				if on {
					see = menuLink(c, tk, "see", tr("在对话里查看"))
				}
			})
		})
		ui.Text(c, histTime(it.At, now)).FontSize(11).Font(fontMono).TextColor(tk.Faint).Shrink(0).FontFeatures("tnum")
	})
	if on && p.hist.reveal {
		p.hist.reveal = false
		r.ScrollIntoView()
	}
	switch {
	case see:
		p.showFromHist(it)
	case r.Clicked():
		p.fillFromHist(it)
	}
}

// aiHistCard is a message from the history in the conversation (B): where it came from, the question, the answer,
// the commands that ran; it is never sent to the model.
func (a *App) aiHistCard(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	hx := m.hx
	if hx == nil {
		return
	}
	ex := hx.ex
	card := ui.Column(c).Gap(6).Padding(8, 10).Radius(10).Border(1, tk.Line2).BorderStyle(ui.BorderDashed).Background(tk.Sunken.Alpha(0.55))
	card.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iHist).FontSize(12).TextColor(tk.Faint).Shrink(0)
			src := ex.At.Format("01-02 15:04")
			if hx.scope != "" {
				src += " · " + hx.scope
			}
			ui.Textf(c, tr("来自 %s 的对话 · 只在本机显示，不发给模型"), src).FontSize(11).TextColor(tk.Faint).Grow(1).Basis(0).MinWidth(0)
		})
		ui.RichText(c, maskedSpans(tk, ex.Question)...).FontWeight(600).FontSize(12.5)
		for i, part := range ex.Answer {
			switch part.Kind {
			case "text":
				ui.Text(c.Key(i), part.Text).FontSize(12.5).LineHeight(1.55)
			case "tool":
				if part.Command == "" {
					continue
				}
				ui.Row(c.Key(i)).Gap(7).Padding(5, 8).Radius(8).Border(1, tk.Line).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iCheck).FontSize(13).TextColor(tk.OK).Shrink(0)
					ui.Text(c, part.Command).Font(fontMono).FontSize(11.5).SingleLine().Grow(1).Basis(0).MinWidth(0)
					if part.Text != "" {
						ui.Text(c, part.Text).FontSize(11).TextColor(tk.Faint).SingleLine().Shrink(1).MinWidth(0).MaxWidth(140)
					}
				})
			case "error":
				ui.Text(c.Key(i), part.Text).FontSize(12).TextColor(tk.Bad)
			}
		}
		ui.Row(c.Key("links")).Gap(12).Children(func() {
			if menuLink(c, tk, "fill", tr("填入输入框")) {
				p.fillFromHist(core.SentItem{Text: ex.Question})
			}
			if menuLink(c, tk, "open", tr("打开原对话")) {
				if ch, err := a.Core.Store.AIChatByID(context.Background(), ex.Chat); err == nil {
					a.openAssistantChat(ch)
				}
			}
			rm := ui.ButtonBase(c.Key("rm")).Cursor(ui.CursorPointer).Label(tr("移除"))
			rm.Children(func() { ui.Text(c, tr("移除")).FontSize(11.5).TextColor(tk.Muted) })
			if rm.Clicked() {
				for i, x := range p.msgs {
					if x == m {
						p.msgs = append(p.msgs[:i:i], p.msgs[i+1:]...)
						break
					}
				}
			}
		})
	})
}
