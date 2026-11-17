package gui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The assistant conversations are kept: one record per conversation, with the messages as the user saw them (real
// names and values, only on this computer). Opening the assistant for the same host or the same combination of hosts
// shows the latest conversation again and goes on from it; the settings page "助手对话记录" lists and searches all.

// chatRec is a message as stored.
type chatRec struct {
	Kind     int      `json:"k"`
	Text     string   `json:"t,omitempty"`
	Name     string   `json:"n,omitempty"`
	Args     string   `json:"a,omitempty"`
	Summary  string   `json:"s,omitempty"`
	Done     bool     `json:"d,omitempty"`
	IsErr    bool     `json:"e,omitempty"`
	Manual   bool     `json:"m,omitempty"`
	Redacted int      `json:"r,omitempty"`
	Targets  []string `json:"g,omitempty"`
	Command  string   `json:"c,omitempty"`
	Level    int      `json:"l,omitempty"`
	Reason   string   `json:"w,omitempty"`
	Double   bool     `json:"x,omitempty"`
	State    string   `json:"z,omitempty"`
	Elapsed  int64    `json:"el,omitempty"` // ms a call ran
	HostFail bool     `json:"hf,omitempty"`
	AutoLv   string   `json:"al,omitempty"` // the conversation's level approved the call by itself
	At       int64    `json:"at,omitempty"` // Unix seconds a user message was sent (core.SentMessages reads it)

	// Attached files keep only name, hash and size (and the path on this computer, to check them again).
	Files []fgRec      `json:"f,omitempty"`
	Prog  *fgProgress  `json:"o,omitempty"`
	Gen   *fgGenerated `json:"u,omitempty"`
	FC    *fgConfirm   `json:"v,omitempty"`
	PL    *pguiCard    `json:"p,omitempty"`
	TR    *termRunCard `json:"y,omitempty"`

	// Pictures: their size and name; the bytes are in the store's ai_chat_image (aiimg.go).
	Imgs []chatImg `json:"im,omitempty"`
}

func toRec(m *aiMsg) chatRec {
	r := chatRec{Kind: int(m.kind), Text: m.text, Name: m.name, Args: m.args, Summary: m.summary, Done: m.done, IsErr: m.isErr,
		Manual: m.manual, Redacted: m.redacted, Targets: m.targets, Command: m.command, Level: int(m.level), Reason: m.reason,
		Double: m.double, State: m.state, Prog: m.prog, Gen: m.gen, FC: m.fc, PL: m.pl, TR: m.trc,
		Elapsed: m.elapsed.Milliseconds(), HostFail: m.hostFail, AutoLv: m.autoLv, Imgs: imgRecs(m.imgs)}
	if !m.at.IsZero() {
		r.At = m.at.Unix()
	}
	for _, a := range m.files {
		r.Files = append(r.Files, a.rec())
	}
	return r
}

// fromRec rebuilds a message; what was waiting for an answer when the conversation was saved is closed.
func fromRec(r chatRec) *aiMsg {
	m := &aiMsg{kind: aiMsgKind(r.Kind), text: r.Text, name: r.Name, args: r.Args, summary: r.Summary, done: r.Done, isErr: r.IsErr,
		manual: r.Manual, redacted: r.Redacted, targets: r.Targets, command: r.Command, level: risk.Level(r.Level), reason: r.Reason,
		double: r.Double, state: r.State, prog: r.Prog, gen: r.Gen, fc: r.FC, pl: r.PL, trc: r.TR,
		elapsed: time.Duration(r.Elapsed) * time.Millisecond, hostFail: r.HostFail, autoLv: r.AutoLv, imgs: imgsFromRecs(r.Imgs)}
	if r.At > 0 {
		m.at = time.Unix(r.At, 0)
	}
	for _, f := range r.Files {
		m.files = append(m.files, f.attachment())
	}
	switch m.kind {
	case aiProgress:
		if m.prog != nil && m.prog.State == "running" { // it was running when the conversation was saved
			m.prog.State, m.prog.Err = "failed", tr("已中断")
		}
	case aiTermRun:
		if m.trc != nil && (m.trc.State == "running" || m.trc.State == "timeout") { // it was going on when the conversation was saved
			m.trc.State = "interrupted"
		}
	case aiTool:
		m.done = true
	case aiConfirm:
		if m.state == "" || m.state == "second" {
			m.state = "denied"
		}
	case aiSecret:
		if m.state == "" {
			m.state = "cancelled"
		}
	case aiPlugin:
		if m.state == "" || m.state == "approved" { // the draft lived in the old session: it cannot be approved any more
			m.state = "expired"
		}
	}
	return m
}

// The keys of the writing assistants' conversations: kept apart from every host's (see authoring.go).
const (
	authorTemplateKey = "author:template"
	authorPluginKey   = "author:plugin"
)

// scopeKey identifies the combination of hosts a conversation is about.
func scopeKey(sc assistant.Scope) string {
	switch sc.Kind {
	case assistant.ScopeAuthorTemplate:
		return authorTemplateKey
	case assistant.ScopeAuthorPlugin:
		return authorPluginKey
	}
	if sc.Kind == assistant.ScopeAll || len(sc.IDs) == 0 {
		return "all"
	}
	ids := slices.Clone(sc.IDs)
	slices.Sort(ids)
	return strconv.Itoa(int(sc.Kind)) + ":" + strings.Join(ids, ",")
}

// scopeFromKey is the reverse of scopeKey.
func scopeFromKey(key string) assistant.Scope {
	switch key {
	case authorTemplateKey:
		return assistant.Scope{Kind: assistant.ScopeAuthorTemplate}
	case authorPluginKey:
		return assistant.Scope{Kind: assistant.ScopeAuthorPlugin}
	}
	kind, ids, ok := strings.Cut(key, ":")
	if !ok {
		return assistant.Scope{}
	}
	k, _ := strconv.Atoi(kind)
	return assistant.Scope{Kind: assistant.ScopeKind(k), IDs: strings.Split(ids, ",")}
}

func newChatID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// restore loads the conversation to show: the one a.nextChat names, else the latest of this scope.
func (p *aiPanel) restore(a *App) {
	st := a.Core.Store
	if st == nil {
		return
	}
	var ch store.AIChat
	var err error
	if id := a.nextChat; id != "" {
		a.nextChat = ""
		ch, err = st.AIChatByID(context.Background(), id)
	} else {
		ch, err = st.LatestAIChat(context.Background(), scopeKey(p.scope))
	}
	if err != nil || ch.ID == "" {
		return
	}
	var recs []chatRec
	if json.Unmarshal([]byte(ch.Body), &recs) != nil {
		return
	}
	p.chatID, p.created = ch.ID, ch.Created
	for _, r := range recs {
		p.msgs = append(p.msgs, fromRec(r))
	}
	fillChatImages(st, ch.ID, p.msgs)
	for _, m := range p.msgs {
		switch m.kind {
		case aiUser:
			p.past = append(p.past, assistant.Past{Role: "user", Text: m.text})
		case aiText:
			p.past = append(p.past, assistant.Past{Role: "assistant", Text: m.text})
		}
	}
	p.pick = pickFromMsgs(p.msgs) // the model chosen in it goes on (aimodels.go)
}

// persist writes the conversation down (called on the main thread after each change that matters).
func (p *aiPanel) persist() {
	a := p.app
	if a == nil || a.Core.Store == nil || len(p.msgs) == 0 {
		return
	}
	if p.chatID == "" {
		p.chatID, p.created = newChatID(), time.Now()
	}
	recs := make([]chatRec, 0, len(p.msgs))
	var text strings.Builder
	title := ""
	for _, m := range p.msgs {
		if m.kind == aiHist { // shown from the history on this computer: not part of the conversation
			continue
		}
		recs = append(recs, toRec(m))
		switch m.kind {
		case aiUser:
			if title == "" {
				title = m.text
			}
			text.WriteString(m.text + "\n")
		case aiText, aiErr:
			text.WriteString(m.text + "\n")
		case aiTool:
			text.WriteString(m.name + " " + m.args + " " + m.summary + "\n")
		case aiConfirm:
			text.WriteString(m.command + "\n")
			if m.fc != nil {
				text.WriteString(m.fc.Name + " " + m.fc.Target + " " + m.fc.Path + "\n")
			}
		case aiFiles:
			for _, a := range m.files {
				text.WriteString(a.Name + "\n")
			}
		case aiNote:
			text.WriteString(m.text + "\n")
		case aiGen:
			if m.gen != nil {
				text.WriteString(m.gen.Name + "\n")
			}
		}
	}
	body, _ := json.Marshal(recs)
	title = strings.Join(strings.Fields(title), " ")
	if r := []rune(title); len(r) > 60 {
		title = string(r[:60]) + "…"
	}
	label, names := a.aiScopeFor(p.scope)
	ch := store.AIChat{ID: p.chatID, ScopeKey: scopeKey(p.scope), ScopeKind: int(p.scope.Kind), ScopeLabel: label,
		Hosts: strings.Join(names, " "), Title: title, Search: text.String(), Body: string(body), Created: p.created, Updated: time.Now()}
	st := a.Core.Store
	p.saveSeq++
	seq := p.saveSeq
	imgs := p.imgSaves()
	go func() {
		// The saves run in goroutines that may be scheduled in any order: an older state must not be written
		// after a newer one.
		p.saveMu.Lock()
		defer p.saveMu.Unlock()
		if seq < p.savedAt { // its pictures still go: the newer save that was written already has the conversation
			saveChatImages(st, ch.ID, imgs)
			return
		}
		p.savedAt = seq
		if err := st.SaveAIChat(context.Background(), ch); err != nil {
			log.Printf("save assistant chat: %v", err)
		}
		saveChatImages(st, ch.ID, imgs)
	}()
}

// openAssistantChat opens the assistant on a stored conversation, in the scope it had (the hosts that still exist).
func (a *App) openAssistantChat(ch store.AIChat) {
	sc := scopeFromKey(ch.ScopeKey)
	var ids []string
	for _, id := range sc.IDs {
		if _, ok := a.Core.Server(id); ok {
			ids = append(ids, id)
		}
	}
	if sc.Kind != assistant.ScopeAll && !sc.Kind.Authoring() && len(ids) == 0 {
		a.toastMsg = tr("这个对话里的主机都已删除")
		return
	}
	sc.IDs = ids
	a.nextChat = ch.ID
	a.openAssistant(sc)
}

// ---- the settings page ----

type chatsState struct {
	query  string
	last   string // the query the list was loaded for
	loaded bool
	list   []store.AIChat
	err    string
	open   *store.AIChat
	recs   []*aiMsg
	clear  bool // "clear all" armed
	del    bool
}

func (a *App) chatsPage() *chatsState {
	s := a.settings
	if v, ok := s.pageState["aichats"].(*chatsState); ok {
		return v
	}
	v := &chatsState{}
	s.pageState["aichats"] = v
	return v
}

// chatListLimit is how many conversations the settings page lists; the search reaches all of them.
const chatListLimit = 300

// chatScopeLabel is what a stored conversation is about, in the language of the interface now (the label saved with
// the record is in the language it was written in).
func chatScopeLabel(ch store.AIChat) string {
	sc := scopeFromKey(ch.ScopeKey)
	switch {
	case ch.ScopeKey == authorTemplateKey:
		return tr("编写指令")
	case ch.ScopeKey == authorPluginKey:
		return tr("编写插件")
	case ch.ScopeKey == "all" || ch.ScopeKind == int(assistant.ScopeAll):
		return tr("全部服务器")
	case ch.ScopeKind == int(assistant.ScopeServer) && ch.Hosts != "":
		return tr("仅 ") + ch.Hosts
	case ch.ScopeKind == int(assistant.ScopeSelection) && len(sc.IDs) > 0:
		return fmt.Sprintf(tr("选中 %d 台"), len(sc.IDs))
	}
	return ch.ScopeLabel
}

func (cs *chatsState) reload(a *App) {
	cs.loaded, cs.last = true, cs.query
	list, err := a.Core.Store.SearchAIChats(context.Background(), cs.query, chatListLimit)
	cs.list, cs.err = list, errText(err)
}

func (a *App) pageAIChats(c *ui.Context, tk *Tokens) {
	cs := a.chatsPage()
	if !cs.loaded || cs.query != cs.last {
		cs.reload(a)
	}
	if cs.open != nil {
		a.chatDetail(c, tk, cs)
		return
	}
	pageTitle(c, tk, tr("助手对话记录"), tr("助手与你的每次对话都保存在这台电脑上，按主机或主机组合分开。再次打开同一台主机（或同一组主机）的助手时，会接着上次的对话。"))
	errorBox(c, tk, cs.err)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.TextInput(c.Key("q"), &cs.query).Placeholder(tr("搜索：主机名、问题、命令、回答里的文字")).Grow(1).MinWidth(0)
		if cs.query != "" && smallButton(c, tk, tr("清除"), iX).Clicked() {
			cs.query = ""
		}
		if len(cs.list) > 0 && cs.query == "" {
			lbl := tr("清空全部")
			if cs.clear {
				lbl = tr("确认清空")
			}
			if dangerButton(c, tk, lbl, cs.clear).Clicked() {
				if cs.clear {
					_ = a.Core.Store.ClearAIChats(context.Background())
					cs.clear = false
					cs.reload(a)
				} else {
					cs.clear = true
				}
			}
		}
	})
	if len(cs.list) == 0 && cs.err == "" {
		msg := tr("还没有对话记录")
		if cs.query != "" {
			msg = tr("没有找到匹配的对话")
		}
		ui.Column(c).Padding(24, 12).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, msg).FontWeight(600)
		})
		return
	}
	head := fmt.Sprintf(tr("共 %d 个对话"), len(cs.list))
	if len(cs.list) >= chatListLimit {
		head = fmt.Sprintf(tr("最近 %d 个对话（更早的请用搜索）"), len(cs.list))
	}
	a.block(c, tk, head, nil, func() {
		for _, ch := range cs.list {
			ch := ch
			row := ui.ButtonBase(c.Key("chat-"+ch.ID)).Row().AlignItems(ui.Center).Gap(10).Padding(9, 12).
				BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(tk.Sunken)
			}
			row.Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, ch.Title).FontSize(13).FontWeight(600).SingleLine()
					sub := ch.Updated.Format("2006-01-02 15:04") + " · " + chatScopeLabel(ch)
					if ch.ScopeKind == 2 && ch.Hosts != "" {
						sub += "：" + ch.Hosts
					}
					ui.Text(c, sub).FontSize(11.5).TextColor(tk.Muted).SingleLine()
				})
				ui.Icon(c, iChev).FontSize(12).TextColor(tk.Faint)
			})
			if row.Clicked() {
				full, err := a.Core.Store.AIChatByID(context.Background(), ch.ID)
				if err != nil {
					cs.err = err.Error()
					return
				}
				cs.openChat(full)
				fillChatImages(a.Core.Store, full.ID, cs.recs)
			}
		}
	})
}

func (cs *chatsState) openChat(ch store.AIChat) {
	cs.open, cs.del, cs.recs = &ch, false, nil
	var recs []chatRec
	_ = json.Unmarshal([]byte(ch.Body), &recs)
	for _, r := range recs {
		cs.recs = append(cs.recs, fromRec(r))
	}
}

func (a *App) chatDetail(c *ui.Context, tk *Tokens, cs *chatsState) {
	ch := cs.open
	back := false
	ui.Row(c).Children(func() { back = smallButton(c, tk, tr("返回列表"), iLeft).Clicked() })
	if back {
		cs.open = nil
		cs.reload(a)
		return
	}
	sub := ch.Created.Format("2006-01-02 15:04") + " · " + chatScopeLabel(*ch)
	if ch.ScopeKind == 2 && ch.Hosts != "" {
		sub += "：" + ch.Hosts
	}
	pageTitle(c, tk, ch.Title, sub)
	ui.Row(c).Gap(8).Wrap().Children(func() {
		if accentButton(c, tk, tr("在助手里继续"), iChat).Clicked() {
			a.openAssistantChat(*ch)
		}
		if smallButton(c, tk, tr("复制（Markdown）"), iCopy).Clicked() {
			c.WriteClipboard(chatMarkdown(ch.Title, cs.recs))
			c.Toast(tr("已复制对话（Markdown）"))
		}
		lbl := tr("删除")
		if cs.del {
			lbl = tr("确认删除")
		}
		if dangerButton(c, tk, lbl, cs.del).Clicked() {
			if cs.del {
				_ = a.Core.Store.DeleteAIChat(context.Background(), ch.ID)
				cs.open = nil
				cs.reload(a)
				return
			}
			cs.del = true
		}
	})
	view := &aiPanel{msgs: cs.recs}
	ui.Column(c).Gap(10).Padding(6, 0).Children(func() {
		for i, m := range cs.recs {
			a.aiMessage(c.Key(i), tk, view, m)
		}
	})
}

func chatMarkdown(title string, msgs []*aiMsg) string {
	var b strings.Builder
	b.WriteString("# " + title + "\n\n")
	for _, m := range msgs {
		switch m.kind {
		case aiUser:
			b.WriteString("**" + tr("我") + "：** " + m.text + "\n\n")
			b.WriteString(imgMarkdown(m.imgs)) // pictures stay on this computer: a line of text each
		case aiText:
			b.WriteString(mdDataImagesOut(m.text) + "\n\n")
			b.WriteString(imgMarkdown(m.imgs))
		case aiTool:
			b.WriteString("`" + m.name + "(" + shortArgs(m.args) + ")`\n\n")
		case aiFiles:
			for _, a := range m.files {
				b.WriteString("- " + fgEscName(a.Name) + " (" + fgSize(a.Size) + ")\n")
			}
			b.WriteString("\n")
		case aiConfirm:
			b.WriteString("> " + tr("待确认的命令：") + "`" + m.command + "`\n\n")
		case aiErr:
			b.WriteString("> " + m.text + "\n\n")
		}
	}
	return b.String()
}
