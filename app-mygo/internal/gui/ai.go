package gui

import (
	"context"
	"errors"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// aiSession is the part of *assistant.Session the panel uses (tests may substitute it).
type aiSession interface {
	Turn(ctx context.Context, text string) <-chan assistant.Event
	Approve(id string, ok bool) bool
	Sent() []assistant.SentMessage
	RedactedCount() int
	Replacements() []redact.Replacement
}

// aiRetrier is a session that can run its last turn again after it failed.
type aiRetrier interface {
	Retry(ctx context.Context) <-chan assistant.Event
}

// aiInfo describes the model behind a session, for the panel header.
type aiInfo struct {
	Model      string
	Trusted    bool   // local model: nothing is redacted
	ProviderID string // the provider in the store ("" when not known: a test session)
}

// errNoModel means no provider is configured yet.
var errNoModel = errors.New(tr("还没有配置模型"))

type aiMsgKind int

const (
	aiUser aiMsgKind = iota
	aiText
	aiTool
	aiConfirm
	aiErr
	aiSecret   // the assistant asks for a password or key
	aiFiles    // the files the user attached to a message
	aiNote     // a line about files: a reading level changed, content was sent
	aiProgress // an upload, run or download in flight
	aiGen      // a file the assistant wrote
	aiPlugin   // a plug-in the assistant wrote and submitted: waits for the user's approval (plugin_gui_ai.go)
	aiTermRun  // a command the assistant ran in the user's terminal (termexec.go)
	aiLocal    // a line of the window only, never sent to the model: the approval level or the model changed (aicomposer.go)
	aiHist     // an earlier message shown again from the history, on this computer only; not saved (aihist.go)
)

type aiMsg struct {
	kind aiMsgKind
	text string
	at   time.Time // aiUser: when it was sent (kept for the history of sent messages)

	// tool calls
	name, args, summary string
	done, isErr, manual bool
	redacted            int
	open                bool
	call                string        // the tool call's id (aiTool)
	live                *aiLive       // aiTool: the call as it runs in this session (airun.go), nil for a saved one
	elapsed             time.Duration // aiTool, aiConfirm: how long the call ran (saved)
	autoLv              string        // aiTool: the conversation's level that approved it by itself ("medium"; saved)
	hostFail            bool          // aiTool: a server's command failed (saved)
	tool                *aiMsg        // aiConfirm: the row of the call it approves (this session only)

	// confirmations
	id      string
	targets []string
	command string
	level   risk.Level
	reason  string
	double  bool
	// "" waiting, "second" asked again, "approved" (running), "ran", "runfail", "stopped", "denied", "typed"; for aiSecret
	// "" waiting, "given", "cancelled"; for aiTool "stopped" or ""
	state string

	secret string // aiSecret: what the user is typing (cleared as soon as it is sent)

	canRetry bool // aiErr: the turn that failed can be run again (not for a turn the user stopped)

	// files (files_api.go)
	files []fgAttachment // aiFiles
	imgs  []*chatImg     // aiUser: the pictures sent with it; aiText: the pictures of the answer (aiimg.go)
	prog  *fgProgress    // aiProgress
	gen   *fgGenerated   // aiGen
	fc    *fgConfirm     // aiConfirm of a file operation
	pl    *pguiCard      // aiPlugin
	trc   *termRunCard   // aiTermRun
	hx    *histCard      // aiHist
}

// aiPanel is one assistant conversation shown in a sheet or in a terminal window.
type aiPanel struct {
	scope  assistant.Scope
	label  string  // "仅 fra-db-01"
	slotW  float32 // shown in the place of the docked terminals: their width, until the user drags it (termswap.go)
	server string  // the single server's alias, for hints
	names  []string

	sess     aiSession
	info     aiInfo
	starting bool
	setupErr string

	msgs     []*aiMsg
	input    string
	busy     bool
	cancel   context.CancelFunc
	showRaw  bool
	showHid  bool // the list of hidden sensitive strings is open
	redacted int
	scroll   ui.ScrollState
	follow   bool
	sendReq  bool     // Enter was pressed in the composer
	fx       *fgState // the attached files; nil in a read-only view
	clip     aiClip   // copying from the conversation, pasting into the composer (aiclip.go)

	approval assistant.Approval // the level of this conversation, chosen in the composer (never stored)
	comp     composerState      // the composer's menus and measures (aicomposer.go)
	models   modelMenu          // the model menu (aimodels.go)
	hist     aiHistState        // the history of sent messages (aihist.go)
	pick     *modelPick         // the model the user chose for this conversation; nil is the provider's default
	gen      int                // counts the sessions connected, so a late one of an earlier connect is dropped

	app     *App
	chatID  string           // the stored conversation this panel shows and adds to ("" until the first message)
	created time.Time        // when it began
	saveMu  sync.Mutex       // orders the background saves of the conversation (see persist)
	saveSeq int              // the number of the latest save asked for (main thread)
	savedAt int              // the number of the latest save written (under saveMu)
	past    []assistant.Past // what an earlier conversation said, to give the model once its session is ready

	nowFn    func() time.Time        // the clock of the timers (tests); nil is time.Now
	update   func(func())            // runs fn on the owning window's main thread
	typeTerm func(text string) error // non-nil inside a terminal window
	term     assistant.Terminal
}

// aiScopeFor describes a scope for the chip.
func (a *App) aiScopeFor(sc assistant.Scope) (label string, names []string) {
	for _, id := range sc.IDs {
		if s, ok := a.Core.Server(id); ok {
			names = append(names, s.Alias)
		}
	}
	switch sc.Kind {
	case assistant.ScopeAuthorTemplate:
		return tr("编写指令"), nil
	case assistant.ScopeAuthorPlugin:
		return tr("编写插件"), nil
	case assistant.ScopeServer:
		if len(names) == 1 {
			return tr("仅 ") + names[0], names
		}
	case assistant.ScopeSelection:
		return fmt.Sprintf(tr("选中 %d 台"), len(names)), names
	}
	return tr("全部服务器"), nil
}

// newAIPanel creates the panel and connects the session in the background.
func (a *App) newAIPanel(sc assistant.Scope, update func(func()), term assistant.Terminal, typeTerm func(string) error) *aiPanel {
	p := &aiPanel{scope: sc, update: update, term: term, typeTerm: typeTerm, starting: true, follow: true, app: a}
	p.label, p.names = a.aiScopeFor(sc)
	a.fgInit(p)
	p.restore(a)
	if sc.Kind == assistant.ScopeServer && len(p.names) == 1 {
		p.server = p.names[0]
	}
	p.fgRestore()
	p.approval = a.defaultApproval()
	p.connect(nil)
	return p
}

// connect builds the session of the panel in the background (the model the user picked, else the provider's default)
// and gives it what was said before; done, if set, runs on the main thread once it is ready.
func (p *aiPanel) connect(done func()) {
	a := p.app
	p.gen++
	gen := p.gen
	p.starting, p.setupErr = true, ""
	fsess := ""
	if p.fx != nil {
		fsess = p.fx.sess
	}
	sc, term, pick, level := p.scope, p.term, p.pick, p.approval
	go func() {
		factory := a.newSession
		if factory == nil {
			factory = a.defaultSession
		}
		sctx := context.WithValue(context.Background(), fgSessKey{}, fsess)
		if pick != nil {
			sctx = context.WithValue(sctx, modelPickKey{}, *pick)
		}
		sess, info, err := factory(sctx, sc, term)
		p.update(func() {
			if gen != p.gen { // a newer connect replaced this one
				return
			}
			p.starting = false
			if err != nil {
				p.setupErr = err.Error()
				return
			}
			p.sess, p.info = sess, info
			if as, ok := sess.(approvalSess); ok && level != "" {
				_ = as.SetApproval(level)
			}
			if r, ok := sess.(interface{ Resume([]assistant.Past) }); ok && len(p.past) > 0 {
				r.Resume(p.past)
			}
			p.modelsReady()
			if done != nil {
				done()
			}
		})
	}()
}

// defaultSession builds a real engine session from the default provider in the store.
func (a *App) defaultSession(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
	st := a.Core.Store
	id := st.DefaultProviderID(ctx)
	pick, picked := ctx.Value(modelPickKey{}).(modelPick)
	if picked && pick.Provider != "" {
		if _, err := st.Provider(ctx, pick.Provider); err == nil {
			id = pick.Provider
		}
	}
	if id == "" {
		return nil, aiInfo{}, errNoModel
	}
	pv, err := st.Provider(ctx, id)
	if err != nil {
		return nil, aiInfo{}, err
	}
	if picked && pick.Model != "" && pick.Provider == pv.ID {
		pv.Model = pick.Model
	}
	if pv.Kind != "" && pv.Kind != "openai" {
		return nil, aiInfo{}, fmt.Errorf(tr("暂不支持 %s 接口，请换成 OpenAI 兼容的模型"), pv.Kind)
	}
	key, err := a.providerAPIKey(pv)
	if err != nil {
		return nil, aiInfo{}, err
	}
	cfg := assistant.Config{
		Scope: sc, Model: &llm.Client{BaseURL: pv.BaseURL, APIKey: key, Model: pv.Model},
		Executor: guiExec{a}, Terminal: term, Trusted: pv.Trusted, Store: st, ProviderID: pv.ID, MaxSteps: a.aiSteps(), Actions: a.actionRegistry(), ActionAuto: func(r actions.Request) bool { return a.autoApprove("assistant", r) },
		ApprovalMax: func() assistant.Approval {
			return assistant.Approval(a.setting(actions.KeyAssistantMax, actions.DefaultAssistantMax))
		},
		Approval: a.defaultApproval(),
		Lang:     map[i18n.Lang]string{i18n.ZH: "Simplified Chinese (简体中文)", i18n.EN: "English"}[i18n.Get()],
	}
	if a.Secrets != nil {
		if ci, err := assistant.NewKeychainCipher(a.Secrets); err == nil {
			cfg.Cipher = ci
		}
	}
	wireTerm(&cfg, term)
	a.fgWire(&cfg, fgSessFrom(ctx))
	if m := a.pg.m; m != nil {
		cfg.PluginPrompt = func() string { return m.PromptSection(context.Background()) }
	}
	s, err := assistant.New(ctx, cfg)
	if err != nil {
		return nil, aiInfo{}, err
	}
	return s, aiInfo{Model: pv.Model, Trusted: pv.Trusted, ProviderID: pv.ID}, nil
}

// providerAPIKey reads the API key of a provider from the keychain; a local (trusted) model may have none.
func (a *App) providerAPIKey(pv store.Provider) (string, error) {
	if pv.SecretRef == "" || a.Secrets == nil {
		return "", nil
	}
	b, err := a.Secrets.Get(pv.SecretRef)
	if err != nil {
		if pv.Trusted {
			return "", nil
		}
		return "", fmt.Errorf(tr("钥匙串里没有 %s 的 API Key，请到设置 › 模型里重新填写"), pv.Name)
	}
	return string(b), nil
}

// send starts a turn with the composer text.
func (p *aiPanel) send(text string) {
	text = strings.TrimSpace(text)
	if text == "" || p.busy || p.sess == nil {
		return
	}
	p.input = ""
	p.fgFlush()
	um := &aiMsg{kind: aiUser, text: text, at: time.Now()}
	if f := p.last(); f != nil && f.kind == aiFiles {
		p.sentImages(um, f.files) // the pictures attached show in the message (aiimg.go)
	}
	p.msgs = append(p.msgs, um)
	p.busy, p.follow = true, true
	p.persist()
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.drain(p.sess.Turn(ctx, text), cancel)
}

// drain hands the events of a turn to the window until it ends.
func (p *aiPanel) drain(ch <-chan assistant.Event, cancel context.CancelFunc) {
	go func() {
		for ev := range ch {
			p.update(func() { p.handle(ev) })
		}
		p.update(func() {
			cancel()
			p.busy = false
			if p.sess != nil { // a new conversation may have replaced the session meanwhile
				p.redacted = p.sess.RedactedCount()
			}
			p.stopTools() // a call that never got its result does not run on
		})
	}()
}

// retry runs the failed turn again: the error card goes away and the model is asked once more on the same history,
// so the user's message is not sent twice.
func (p *aiPanel) retry(m *aiMsg) {
	r, ok := p.sess.(aiRetrier)
	if p.busy || p.sess == nil || !ok {
		return
	}
	if i := slices.Index(p.msgs, m); i >= 0 {
		p.msgs = slices.Delete(p.msgs, i, i+1)
	}
	p.busy, p.follow = true, true
	p.persist()
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.drain(r.Retry(ctx), cancel)
}

// stop cancels the running turn.
func (p *aiPanel) stop() {
	if p.cancel != nil {
		p.cancel()
	}
	p.stopTools()
	for _, m := range p.msgs {
		if (m.kind == aiConfirm || m.kind == aiPlugin) && m.state == "" || m.state == "second" {
			m.state = "denied"
		}
		if m.kind == aiSecret && m.state == "" {
			m.state, m.secret = "cancelled", ""
		}
	}
}

func (p *aiPanel) last() *aiMsg {
	if len(p.msgs) == 0 {
		return nil
	}
	return p.msgs[len(p.msgs)-1]
}

// handle applies one engine event to the message list (main thread).
func (p *aiPanel) handle(ev assistant.Event) {
	p.follow = true
	p.redacted = p.sess.RedactedCount()
	switch ev.Kind {
	case assistant.EvDelta:
		if len(ev.Images) > 0 {
			p.modelImages(ev.Images)
		}
		if ev.Text == "" {
			return
		}
		if m := p.last(); m != nil && m.kind == aiText {
			m.text += ev.Text
		} else {
			p.msgs = append(p.msgs, &aiMsg{kind: aiText, text: ev.Text})
		}
	case assistant.EvToolStart:
		p.toolStarted(ev)
	case assistant.EvToolProgress:
		p.toolProgress(ev)
	case assistant.EvToolResult:
		if n := fgToolNote(ev); n != "" {
			defer func() { p.msgs = append(p.msgs, &aiMsg{kind: aiNote, text: n}) }()
		}
		if p.toolResult(ev) {
			p.persist()
			return
		}
		p.msgs = append(p.msgs, &aiMsg{kind: aiTool, name: ev.Name, call: ev.Call, done: true, summary: ev.Summary, isErr: ev.IsError, redacted: ev.Redacted})
	case assistant.EvConfirm:
		card := &aiMsg{kind: aiConfirm, id: ev.ConfirmID, targets: ev.Targets, command: ev.Command,
			level: ev.Risk, reason: ev.Reason, double: ev.Double || ev.Risk == risk.High}
		p.toolConfirm(ev, card)
		p.msgs = append(p.msgs, card)
		if p.fx != nil && p.app != nil {
			if fc, ok := fgConfirmFrom(ev.Preview); ok {
				if sc, can := p.app.fileAPI().(interface {
					SetConfirm(sess, id string, fc fgConfirm)
				}); can {
					sc.SetConfirm(p.fx.sess, ev.ConfirmID, fc)
				}
				if ev.Preview.PathRisk == "high" {
					p.last().double = true
				}
			}
			if fc, ok := p.app.fileAPI().ConfirmInfo(p.fx.sess, ev.ConfirmID); ok {
				p.last().fc = &fc
			}
		}
	case assistant.EvAutoApproved:
		m := p.findTool(ev.Call, "")
		if m == nil && ev.Call == "" {
			for i := len(p.msgs) - 1; i >= 0; i-- {
				if x := p.msgs[i]; x.kind == aiTool && !x.done {
					m = x
					break
				}
			}
		}
		if m != nil {
			m.autoLv = ev.Text
		}
	case assistant.EvSecret:
		p.msgs = append(p.msgs, &aiMsg{kind: aiSecret, id: ev.ConfirmID, text: ev.Text})
	case assistant.EvError:
		p.busy = false
		text := tr("出错了")
		if ev.Err != nil && !errors.Is(ev.Err, context.Canceled) {
			text = ev.Err.Error()
		} else if ev.Err != nil {
			text = tr("已停止")
		}
		_, canRetry := p.sess.(aiRetrier)
		p.msgs = append(p.msgs, &aiMsg{kind: aiErr, text: text, canRetry: canRetry && ev.Err != nil && !errors.Is(ev.Err, context.Canceled)})
		p.persist()
	case assistant.EvDone:
		p.busy = false
		p.persist()
	}
}

// decide answers a confirmation card. HIGH risk asks a second time before approving.
func (p *aiPanel) decide(m *aiMsg, action string) {
	defer p.persist()
	switch action {
	case "run":
		if m.double && m.state != "second" {
			m.state = "second"
			return
		}
		m.state = "approved"
		p.toolApproved(m)
		p.sess.Approve(m.id, true)
	case "deny":
		m.state = "denied"
		p.sess.Approve(m.id, false)
	case "type":
		// The user takes over: the command goes into the terminal without Enter; the engine is told "no".
		if p.typeTerm != nil && p.typeTerm(m.command) == nil {
			m.state = "typed"
			p.sess.Approve(m.id, false)
		}
	}
}

// giveSecret answers an ask_secret card: the typed value goes to the session (never into the message list), or the
// request is cancelled.
func (p *aiPanel) giveSecret(m *aiMsg, ok bool) {
	ps, can := p.sess.(interface {
		ProvideSecret(id, value string, ok bool) bool
	})
	val := m.secret
	m.secret = ""
	if !can {
		m.state = "cancelled"
		return
	}
	if !ok || val == "" {
		m.state = "cancelled"
		ps.ProvideSecret(m.id, "", false)
		return
	}
	m.state = "given"
	ps.ProvideSecret(m.id, val, true)
}

// suggestions are the starter questions of an empty conversation.
func (p *aiPanel) suggestions() []string {
	switch p.scope.Kind {
	case assistant.ScopeAuthorTemplate:
		return []string{tr("写一个指令：查看占用空间最大的 10 个目录"), tr("写一个指令：把指定端口加入防火墙放行，端口作为参数"), tr("帮我检查一下我已有的指令写得对不对")}
	case assistant.ScopeAuthorPlugin:
		return []string{tr("写一个插件：查询 GitHub 仓库的最新 Release"), tr("写插件之前，我需要准备什么？"), tr("帮我检查已安装插件的写法")}
	case assistant.ScopeServer:
		return []string{tr("现在这台机器的负载怎么样？"), tr("磁盘是被什么占满的？"), tr("最近有没有异常登录？")}
	case assistant.ScopeSelection:
		return []string{tr("这几台的系统版本和内核一致吗？"), tr("对比一下它们的 CPU 和内存使用"), tr("给它们都做一次磁盘检查")}
	}
	return []string{tr("哪些服务器现在需要关注？"), tr("磁盘使用超过 60% 的机器分别是什么占的空间？"), tr("本月流量最多的 3 台，流量都去了哪里？")}
}

var _ = core.ErrNoSecret
