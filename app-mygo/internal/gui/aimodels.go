package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The model chip of the composer and its menu (spec/design/ai-composer.md §3): the models of every provider, asked
// with the action model.list_remote (cached for a day), grouped by provider with the current one first. A choice
// applies from the next message: the same session goes on with the new model (Session.SetModel), or, where that is
// refused (a conversation that ran unredacted with a trusted local model goes to a cloud one), a new session takes
// the text of the conversation (Resume) and redacts it before it is sent.

// modelPick is the model the user chose for a conversation.
type modelPick struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// modelPickKey carries a modelPick in the context of a session factory (defaultSession).
type modelPickKey struct{}

// modelMenu is the state of the model menu of a panel.
type modelMenu struct {
	providers []store.Provider // the OpenAI-compatible providers
	lists     map[string]*provList
	query     string
	showAll   bool
	sel       int
	flat      []modelItem // the items shown last frame, for the keys
	ready     bool        // providers were read
}

// provList is the list of one provider.
type provList struct {
	list    core.ModelList
	err     string
	loading bool
	done    bool // asked at least once
}

type modelItem struct {
	pv    store.Provider
	model string
}

// pickFromMsgs is the model chosen last in a stored conversation (its "以下回答来自" line), nil for none.
func pickFromMsgs(msgs []*aiMsg) *modelPick {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.kind == aiLocal && m.name == "model" {
			var pk modelPick
			if json.Unmarshal([]byte(m.args), &pk) == nil && pk.Model != "" {
				return &pk
			}
		}
	}
	return nil
}

// modelsReady reads the providers once the session is up; with one provider its list is asked at once, to know
// whether the chip is a menu or a label.
func (p *aiPanel) modelsReady() {
	a := p.app
	if a == nil || a.Core == nil || a.Core.Store == nil {
		return
	}
	list, err := a.Core.Store.Providers(context.Background())
	if err != nil {
		return
	}
	mm := &p.models
	mm.providers = mm.providers[:0]
	for _, pv := range list {
		if pv.Kind == "" || pv.Kind == "openai" {
			mm.providers = append(mm.providers, pv)
		}
	}
	mm.ready = true
	if mm.lists == nil {
		mm.lists = map[string]*provList{}
	}
	if len(mm.providers) == 1 {
		p.fetchModels(mm.providers[0].ID, false)
	}
}

// fetchModels asks a provider's list in the background (model.list_remote).
func (p *aiPanel) fetchModels(id string, refresh bool) {
	a := p.app
	mm := &p.models
	if mm.lists == nil {
		mm.lists = map[string]*provList{}
	}
	pl := mm.lists[id]
	if pl == nil {
		pl = &provList{}
		mm.lists[id] = pl
	}
	if pl.loading {
		return
	}
	pl.loading = true
	go func() {
		var l core.ModelList
		res, err := a.formActionCtx(context.Background(), "model.list_remote", map[string]any{"provider": id, "refresh": refresh})
		if err == nil {
			b, _ := json.Marshal(res)
			err = json.Unmarshal(b, &l)
		}
		p.update(func() {
			pl.loading, pl.done = false, true
			if err != nil {
				pl.err = err.Error()
				return
			}
			pl.err, pl.list = "", l
		})
	}()
}

// curProvider is the provider of the conversation's model.
func (p *aiPanel) curProvider() (store.Provider, bool) {
	for _, pv := range p.models.providers {
		if pv.ID == p.info.ProviderID {
			return pv, true
		}
	}
	return store.Provider{}, false
}

// modelsOf lists the models of a provider for the menu: its configured model first, then by name; the model in use is
// always there. hidden counts the models that are not for chat (shown with showAll).
func (p *aiPanel) modelsOf(pv store.Provider, showAll bool) (names []string, hidden int) {
	cur := ""
	if pv.ID == p.info.ProviderID {
		cur = p.info.Model
	}
	seen := map[string]bool{}
	add := func(n string) {
		if n != "" && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	add(pv.Model)
	add(cur)
	var rest []string
	if pl := p.models.lists[pv.ID]; pl != nil {
		for _, m := range pl.list.Models {
			if m.NonChat && !showAll {
				if m.ID != pv.Model && m.ID != cur {
					hidden++
				}
				continue
			}
			rest = append(rest, m.ID)
		}
	}
	sort.Strings(rest)
	for _, n := range rest {
		add(n)
	}
	return names, hidden
}

// modelStatic says whether the chip is only a label: one provider whose list has one chat model, or cannot be asked.
func (p *aiPanel) modelStatic() bool {
	mm := &p.models
	if !mm.ready || len(mm.providers) == 0 {
		return true
	}
	if len(mm.providers) > 1 {
		return false
	}
	pl := mm.lists[mm.providers[0].ID]
	if pl == nil || !pl.done || pl.err != "" {
		return false
	}
	if pl.list.Unsupported {
		return true
	}
	names, _ := p.modelsOf(mm.providers[0], false)
	return len(names) <= 1
}

// modelErr is why the list of the conversation's provider could not be had ("" when it could).
func (p *aiPanel) modelErr() string {
	if pl := p.models.lists[p.info.ProviderID]; pl != nil && !pl.loading && pl.err != "" {
		return pl.err
	}
	return ""
}

func trustText(trusted bool) string {
	if trusted {
		return tr("本机，不脱敏")
	}
	return tr("已脱敏")
}

// modelChip is the model of the conversation: a menu, or a label when there is nothing to choose.
func (a *App) modelChip(c *ui.Context, tk *Tokens, p *aiPanel, tier int) {
	if p.sess == nil && p.info.Model == "" {
		return
	}
	static := p.modelStatic()
	name := p.info.Model
	shield, shCol := iShield, tk.Faint
	if p.info.Trusted {
		shield, shCol = iShieldOK, tk.OK
	}
	maxW := float32(180)
	switch tier {
	case tierShort:
		maxW = 110
	case tierIcon:
		maxW = 72
	}
	errMsg := p.modelErr()
	b := ui.ButtonBase(c.Key("model")).Height(28).Radius(7).Shrink(1).MinWidth(0).Row().AlignItems(ui.Center).Gap(4).Padding(0, 6)
	tip := name + " · " + trustText(p.info.Trusted)
	switch {
	case static:
		tip += tr(" · 只有这一个模型")
	case p.busy:
		tip = tr("回答结束后可以切换")
		b.Opacity(0.5).Disabled(true)
	default:
		b.Cursor(ui.CursorPointer)
		if b.Hovered() || p.comp.modelOpen {
			b.Background(tk.Sunken)
		}
	}
	b.Tooltip(tip).Label(name + " · " + trustText(p.info.Trusted)) // what a screen reader says: the model, and whether it is redacted
	iconOnly := static && tier == tierIcon
	if iconOnly {
		b.Width(28).Padding(0).Justify(ui.Center)
	}
	b.Children(func() {
		ui.Icon(c, shield).FontSize(15).TextColor(shCol).Shrink(0)
		if iconOnly {
			return
		}
		sp := ui.Span{Text: name}
		if errMsg != "" {
			sp.DottedUnderline, sp.DecorationColor = true, tk.Warn
		}
		ui.RichText(c, sp).Font(fontMono).FontSize(11.5).TextColor(tk.Muted).SingleLine().MaxWidth(maxW).Shrink(1).MinWidth(0)
		if !static && tier != tierIcon {
			ui.Icon(c, iChevUp).FontSize(11).TextColor(tk.Muted.Alpha(0.7)).Shrink(0)
		}
	})
	if !static && !p.busy && b.Clicked() {
		p.comp.modelOpen = !p.comp.modelOpen
		p.comp.autoOpen, p.comp.histOpen = false, false
		if p.comp.modelOpen {
			p.openModels()
		}
	}
	if p.busy || static {
		p.comp.modelOpen = false
	}
	ui.PopoverBase(c, b, &p.comp.modelOpen, func(panel ui.Element) {
		menuPanel(panel, tk, p, 320).Transition(a.menuIn(c))
		panel.AttachTo(b, ui.AnchorTopEnd, ui.AnchorBottomEnd).MaxHeight(roomAbove(c, b, 400))
		panel.Children(func() { a.modelMenuBody(c, tk, p) })
	})
}

// openModels readies the menu: the providers again, and every list asked (from the cache when it is young).
func (p *aiPanel) openModels() {
	p.models.query, p.models.sel = "", 0
	p.modelsReady()
	for _, pv := range p.models.providers {
		pl := p.models.lists[pv.ID]
		if pl == nil || !pl.loading {
			p.fetchModels(pv.ID, false)
		}
	}
}

// menuOrder is the providers, the conversation's first.
func (p *aiPanel) menuOrder() []store.Provider {
	out := slices.Clone(p.models.providers)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID == p.info.ProviderID && out[j].ID != p.info.ProviderID })
	return out
}

func (a *App) modelMenuBody(c *ui.Context, tk *Tokens, p *aiPanel) {
	mm := &p.models
	order := p.menuOrder()
	total, hidden := 0, 0
	for _, pv := range order {
		n, h := p.modelsOf(pv, mm.showAll)
		total += len(n)
		hidden += h
	}
	if total > 8 {
		in := ui.TextInput(c.Key("msearch"), &mm.query).Placeholder(tr("搜索模型")).AutoFocus().Height(30).Margin(2, 2, 4, 2).Label(tr("搜索模型"))
		in.OnTextKey(func(k ui.TextKey) bool { return p.modelKey(k) })
	}
	cur, _ := p.curProvider()
	if cur.Trusted || p.info.Trusted {
		cloud := false
		for _, pv := range order {
			cloud = cloud || !pv.Trusted
		}
		if cloud {
			menuInfo(c, tk, "trust", tr("换到云端模型后，之后发送的内容（包括之前的对话）会先脱敏再发给它。"))
		}
	}
	q := strings.ToLower(strings.TrimSpace(mm.query))
	mm.flat = mm.flat[:0]
	if mm.sel < 0 {
		mm.sel = 0
	}
	ui.Scroll(c.Key("mlist")).MaxHeight(240).Shrink(1).Children(func() {
		ui.Column(c).Children(func() {
			for _, pv := range order {
				names, _ := p.modelsOf(pv, mm.showAll)
				var vis []string
				for _, n := range names {
					if q == "" || strings.Contains(strings.ToLower(n), q) {
						vis = append(vis, n)
					}
				}
				pl := mm.lists[pv.ID]
				if len(vis) == 0 && (pl == nil || pl.err == "") {
					continue
				}
				a.modelGroupHead(c.Key("g-"+pv.ID), tk, pv, pl)
				for _, n := range vis {
					a.modelRow(c.Key("m-"+pv.ID+"/"+n), tk, p, modelItem{pv, n})
				}
				if pl != nil && pl.err != "" && !pl.loading {
					a.modelListErr(c.Key("e-"+pv.ID), tk, p, pv.ID, pl.err)
				}
			}
			if len(mm.flat) == 0 && q != "" {
				ui.Textf(c, tr("没有匹配「%s」的模型"), mm.query).FontSize(12).TextColor(tk.Faint).Padding(14).TextAlign(ui.Center)
			}
		})
	})
	if mm.sel >= len(mm.flat) {
		mm.sel = max(0, len(mm.flat)-1)
	}
	ui.Row(c.Key("mfoot")).Gap(8).Padding(7, 7, 3, 7).Margin(4, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).AlignItems(ui.Center).Children(func() {
		if menuLink(c, tk, "refresh", tr("刷新")) {
			for _, pv := range order {
				p.fetchModels(pv.ID, true)
			}
		}
		pl := mm.lists[p.info.ProviderID]
		switch {
		case pl != nil && pl.loading:
			ui.Text(c, tr("· 正在刷新…")).FontSize(11.5).TextColor(tk.Faint).SingleLine()
		case pl != nil && pl.list.Stale:
			ui.Text(c, tr("· 刷新失败，显示的是上次的列表")).FontSize(11.5).TextColor(tk.Warn).SingleLine().Shrink(1).MinWidth(0)
		case pl != nil && !pl.list.FetchedAt.IsZero():
			ui.Text(c, "· "+listAgo(p.now().Sub(pl.list.FetchedAt))).FontSize(11.5).TextColor(tk.Faint).SingleLine()
		}
		ui.Spacer(c)
		switch {
		case mm.showAll:
			if menuLink(c, tk, "chatonly", tr("只看对话模型")) {
				mm.showAll = false
			}
		case hidden > 0:
			if menuLink(c, tk, "showall", fmt.Sprintf(tr("显示全部（%d）"), hidden)) {
				mm.showAll = true
			}
		}
	})
}

// listAgo says how long ago a list was asked.
func listAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return tr("刚刚更新")
	case d < time.Hour:
		return fmt.Sprintf(tr("%d 分钟前更新"), int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf(tr("%d 小时前更新"), int(d/time.Hour))
	}
	return fmt.Sprintf(tr("%d 天前更新"), int(d/(24*time.Hour)))
}

func (a *App) modelGroupHead(c *ui.Context, tk *Tokens, pv store.Provider, pl *provList) {
	ui.Row(c).Gap(6).Padding(6, 8, 4, 8).AlignItems(ui.Center).Children(func() {
		svg := iShield
		if pv.Trusted {
			svg = iShieldOK
		}
		ui.Icon(c, svg).FontSize(12).TextColor(tk.Faint).Shrink(0)
		ui.Text(c, pv.Name).FontSize(11).FontWeight(600).TextColor(tk.Faint).SingleLine().Shrink(1).MinWidth(0)
		ui.Text(c, "· "+trustText(pv.Trusted)).FontSize(11).TextColor(tk.Faint).SingleLine().Shrink(0)
		if pl != nil && pl.loading {
			ui.Spinner(c).Size(10, 10)
			ui.Text(c, tr("正在刷新")).FontSize(11).TextColor(tk.Faint).SingleLine()
		}
	})
}

func (a *App) modelRow(c *ui.Context, tk *Tokens, p *aiPanel, it modelItem) {
	mm := &p.models
	k := len(mm.flat)
	mm.flat = append(mm.flat, it)
	on := it.pv.ID == p.info.ProviderID && it.model == p.info.Model
	b := ui.ButtonBase(c).Padding(5, 8).Radius(7).Row().Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(it.model)
	if k == mm.sel || b.Hovered() {
		b.Background(tk.Sunken)
	}
	b.Children(func() {
		ui.Box(c).Width(14).Shrink(0).Children(func() {
			if on {
				ui.Icon(c, iCheck).FontSize(14).TextColor(tk.Accent)
			}
		})
		ui.Text(c, it.model).Font(fontMono).FontSize(12).SingleLine().Grow(1).Basis(0).MinWidth(0)
	})
	if b.Clicked() {
		p.chooseModel(it.pv, it.model)
	}
}

func (a *App) modelListErr(c *ui.Context, tk *Tokens, p *aiPanel, id, err string) {
	ui.Row(c).Gap(6).Margin(4, 4, 6, 4).Padding(6, 8).Radius(7).Background(tk.WarnWeak).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, iWarn).FontSize(13).TextColor(tk.Warn).Shrink(0)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, tr("没能取到模型列表：")+err).FontSize(11.5).TextColor(tk.Warn)
			if menuLink(c, tk, "retry-"+id, tr("重试")) {
				p.fetchModels(id, true)
			}
		})
	})
}

// menuInfo is an amber note at the top of a menu.
func menuInfo(c *ui.Context, tk *Tokens, key, text string) {
	ui.Row(c.Key(key)).Gap(6).Margin(4, 4, 6, 4).Padding(6, 8).Radius(7).Background(tk.WarnWeak).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, iWarn).FontSize(13).TextColor(tk.Warn).Shrink(0)
		ui.Text(c, text).FontSize(11.5).TextColor(tk.Warn).Grow(1).Basis(0).MinWidth(0)
	})
}

// menuLink is a small accent link; it reports a click.
func menuLink(c *ui.Context, tk *Tokens, key, label string) bool {
	l := ui.ButtonBase(c.Key(key)).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	l.Children(func() { ui.Text(c, label).FontSize(11.5).TextColor(tk.Accent).SingleLine() })
	return l.Clicked()
}

// modelKey moves through the menu from its search field: ↑ ↓ choose, Enter takes.
func (p *aiPanel) modelKey(k ui.TextKey) bool {
	mm := &p.models
	switch {
	case k.Key == ui.KeyDown && k.Mods == 0:
		mm.sel = min(mm.sel+1, max(0, len(mm.flat)-1))
		return true
	case k.Key == ui.KeyUp && k.Mods == 0:
		mm.sel = max(mm.sel-1, 0)
		return true
	case k.Key == ui.KeyEnter && k.Mods == 0:
		if mm.sel < len(mm.flat) {
			it := mm.flat[mm.sel]
			p.chooseModel(it.pv, it.model)
		}
		return true
	}
	if k.Key != ui.KeyEscape {
		mm.sel = 0 // the list changes as the query does
	}
	return false
}

// modelChoice is the client of a provider's model.
func (a *App) modelChoice(pv store.Provider, model string) (assistant.ModelChoice, error) {
	key, err := a.providerAPIKey(pv)
	if err != nil {
		return assistant.ModelChoice{}, err
	}
	return assistant.ModelChoice{Model: &llm.Client{BaseURL: pv.BaseURL, APIKey: key, Model: model}, Name: model, ProviderID: pv.ID,
		Trusted: pv.Trusted, Vision: llm.ModelVision(model, a.setting(llm.SettingVision, ""))}, nil
}

// pastOf is what a conversation said, in text, for a new session to go on from.
func pastOf(msgs []*aiMsg) []assistant.Past {
	var out []assistant.Past
	for _, m := range msgs {
		switch m.kind {
		case aiUser:
			out = append(out, assistant.Past{Role: "user", Text: m.text})
		case aiText:
			out = append(out, assistant.Past{Role: "assistant", Text: m.text})
		}
	}
	return out
}

// modelSetter is a session that can go on with another model (*assistant.Session).
type modelSetter interface {
	SetModel(assistant.ModelChoice) error
}

// chooseModel switches the conversation to a model, from the next message on.
func (p *aiPanel) chooseModel(pv store.Provider, model string) {
	p.comp.modelOpen = false
	if p.busy || pv.ID == p.info.ProviderID && model == p.info.Model {
		return
	}
	a := p.app
	choice, err := a.modelChoice(pv, model)
	if err != nil {
		p.clip.toast = &ui.Toast{ID: "ai-model", Title: tr("没能切换模型"), Description: err.Error()}
		return
	}
	note := fmt.Sprintf(tr("以下回答来自 %s"), model)
	if p.info.Trusted && !pv.Trusted {
		note += tr("（之后的内容先脱敏再发送）")
	}
	pick := modelPick{Provider: pv.ID, Model: model}
	args, _ := json.Marshal(pick)
	p.pick = &pick
	if ms, ok := p.sess.(modelSetter); ok && ms.SetModel(choice) == nil {
		p.info = aiInfo{Model: model, Trusted: pv.Trusted, ProviderID: pv.ID}
		p.localNote(note, "model", string(args))
		return
	}
	// A new session goes on from the text of the conversation, redacted for the new model.
	p.past = pastOf(p.msgs)
	p.sess = nil
	p.info = aiInfo{Model: model, Trusted: pv.Trusted, ProviderID: pv.ID}
	p.localNote(note, "model", string(args))
	p.connect(nil)
}
