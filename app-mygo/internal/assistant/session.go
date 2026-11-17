package assistant

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"regexp"
	"strings"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// DefaultMaxSteps is how many model calls (tool rounds) one turn may take unless the settings say otherwise.
const DefaultMaxSteps = 30

// Config creates a Session.
type Config struct {
	Scope    Scope
	Model    Model
	Executor Executor
	Terminal Terminal // optional; the terminal tools are offered only with ScopeServer and a Terminal
	// TerminalID is the id of the terminal this session works in (the assistant of a terminal tab). With Actions it
	// gives the session the `terminal` domain (run a command in that terminal and wait for it to end), bound to that
	// terminal only. TermRun hears about the commands run there, to show them as cards.
	TerminalID string
	TermRun    func(actions.TermRunEvent)
	Lang       string // language the model answers in, e.g. "zh"; default "zh"
	// Trusted skips redaction (a local model the user marked as trusted). Scope and risk rules still apply.
	Trusted    bool
	Store      *store.Store // optional: audit trail (chat_*) and execution history (job, job_run)
	ProviderID string       // recorded on the chat session
	Cipher     Cipher       // encrypts redact_map rows; without it the mapping is not persisted
	MaxSteps   int          // model calls per turn, default DefaultMaxSteps
	Risk       *risk.Rules  // default: shared rules
	Redact     *redact.Rules

	// Actions makes the app's actions (servers, groups, billing, settings, templates …) available as tools, in a
	// session of all servers. ActionAuto is the approval policy: it says whether a request is approved without
	// asking the user.
	Actions    *actions.Registry
	ActionAuto func(actions.Request) bool
	// ApprovalMax is the user's cap on the level one conversation may be set to (the setting
	// actions.KeyAssistantMax), read at every decision; nil means ApproveRead. See Approval.
	ApprovalMax func() Approval
	// Approval is the level the conversation starts with (the setting actions.KeyAssistantDefault); "" means
	// ApproveRead. SetApproval changes it.
	Approval Approval
	// PluginPrompt returns the system-prompt section about the enabled plugins ("" for none). It is asked at the start
	// of every turn, so turning a plugin on or off shows in the conversation that is already open: the section and the
	// tools are made again from the registry.
	PluginPrompt func() string

	// Files are the attachments of the conversation (the interface adds and removes them). With it the `file` tool is
	// offered in every scope and the model is told what is attached. SaveDialog asks the user where to save a file
	// ("@save"); without it saving is refused.
	Files      *files.Set
	SaveDialog func(ctx context.Context, suggest string) (string, error)
	// Progress hears about running file transfers and notes for the conversation (see actions.Progress).
	Progress func(actions.Progress)
	// Vision says whether the model takes pictures (file.view): VisionNo refuses them, VisionUnknown sends them with a
	// notice. See iml_image.go.
	Vision llm.Vision
}

// Session is one conversation. Turn and Approve may be called from different goroutines.
type Session struct {
	cfg      Config
	id       string
	rules    *risk.Rules
	red      *redact.Session
	redRules *redact.Rules
	tools    []llm.Tool
	system   string
	vars     map[string]string // what the system prompt was rendered with
	terminal bool
	servers  []ServerInfo
	scopeMu  sync.Mutex      // guards inScope and servers once the session runs
	inScope  map[string]bool // server id

	turnMu sync.Mutex // one turn at a time

	mu        sync.Mutex
	msgs      []llm.Message // history without the system message
	sent      []SentMessage
	redacted  int
	pending   map[string]chan bool
	secrets   map[string]chan secretAnswer
	confirmN  int
	jobN      int
	persisted map[string]bool

	lastManifest string   // the attachment list the model was last given
	localDirs    []string // folders of the attachments, hidden from the model
	contentCall  bool     // the last action result carried file content (not for the audit trail)

	approval  Approval     // the level the user chose for this conversation ("" = ApproveRead)
	nextModel *ModelChoice // a model switch that takes effect at the start of the next turn
	modelName string       // the model in use, as the interface named it ("" until a switch)

	pendingImgs  []files.PreparedImage // pictures file.view queued for the next request
	visionWarned bool
}

// New starts a session: it reads the server list (for scoping and the redaction dictionary), renders
// the system prompt and registers the audit session.
func New(ctx context.Context, cfg Config) (*Session, error) {
	if cfg.Model == nil || cfg.Executor == nil {
		return nil, errors.New("assistant: Model and Executor are required")
	}
	if cfg.Lang == "" {
		cfg.Lang = "zh"
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = DefaultMaxSteps
	}
	s := &Session{cfg: cfg, pending: map[string]chan bool{}, secrets: map[string]chan secretAnswer{}, persisted: map[string]bool{}, inScope: map[string]bool{}}
	var err error
	if s.rules = cfg.Risk; s.rules == nil {
		if s.rules, err = risk.Default(); err != nil {
			return nil, err
		}
	}
	rr := cfg.Redact
	if rr == nil {
		if rr, err = redact.Default(); err != nil {
			return nil, err
		}
	}
	if s.servers, err = cfg.Executor.Servers(ctx); err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	var known []redact.Server
	for _, sv := range s.servers {
		k := sv.Redact
		k.Alias = sv.Alias
		known = append(known, k)
	}
	s.red, s.redRules = rr.NewSession(known), rr
	switch cfg.Scope.Kind {
	case ScopeAll, ScopeAuthorTemplate: // a command may be tried on any server the user names
		for _, sv := range s.servers {
			s.inScope[sv.ID] = true
		}
	default:
		for _, id := range cfg.Scope.IDs {
			s.inScope[id] = true
		}
		if cfg.Scope.Kind == ScopeServer && len(cfg.Scope.IDs) != 1 {
			return nil, errors.New("assistant: single-server scope needs exactly one id")
		}
	}
	if cfg.Scope.Kind.Authoring() {
		// a writing assistant: its own allow-list of tools and its own prompt (author.go)
		if s.tools, err = authorTools(cfg); err != nil {
			return nil, err
		}
		s.vars = map[string]string{"lang": cfg.Lang}
		s.system = authorPrompt(cfg)
		return s.start(ctx)
	}
	terminal := cfg.Terminal != nil && cfg.Scope.Kind == ScopeServer
	if s.tools, err = llm.SharedTools(terminal); err != nil {
		return nil, err
	}
	if cfg.Actions != nil && (cfg.Scope.Kind == ScopeAll || cfg.Files != nil) {
		s.tools = append(s.tools, actionTools(cfg.Actions, cfg.Scope.Kind == ScopeAll, cfg.Files != nil)...)
	}
	if cfg.Actions != nil && cfg.TerminalID != "" && cfg.Scope.Kind != ScopeAll {
		s.tools = append(s.tools, terminalTools(cfg.Actions)...)
	}
	vars := map[string]string{"lang": cfg.Lang}
	var aliases []string
	for _, sv := range s.servers {
		if s.inScope[sv.ID] {
			aliases = append(aliases, sv.Alias)
			if cfg.Scope.Kind == ScopeServer {
				vars["scope"], vars["scope_os"] = sv.Alias, sv.OS
			}
		}
	}
	if cfg.Scope.Kind == ScopeSelection {
		vars["selection"] = strings.Join(aliases, ", ")
	}
	if terminal {
		vars["terminal"] = "1"
		if cfg.Actions != nil && cfg.TerminalID != "" {
			vars["term_exec"] = "1"
		}
	}
	if cfg.Actions != nil && cfg.Scope.Kind == ScopeAll {
		vars["actions"] = "1"
		vars["domains"] = strings.Join(cfg.Actions.Domains(), ", ")
		vars["template_guide"] = actions.TemplateAuthoringGuide()
	}
	if cfg.Files != nil {
		vars["files"] = "1"
	}
	if cfg.PluginPrompt != nil && vars["actions"] != "" {
		vars["plugins"] = s.redactPrompt(cfg.PluginPrompt())
	}
	s.vars, s.terminal = vars, terminal
	s.system = systemPrompt(vars)
	return s.start(ctx)
}

// start gives the session its id and registers it in the audit trail, with the system prompt.
func (s *Session) start(ctx context.Context) (*Session, error) {
	cfg := s.cfg
	var b [8]byte
	_, _ = rand.Read(b[:])
	s.id = hex.EncodeToString(b[:])
	s.sent = append(s.sent, SentMessage{Role: "system", Content: s.system})
	if cfg.Store != nil {
		scope := ""
		if cfg.Scope.Kind == ScopeServer {
			scope = cfg.Scope.IDs[0]
		}
		if err := cfg.Store.CreateChatSession(ctx, s.id, scope, cfg.ProviderID); err != nil {
			return nil, err
		}
		s.audit("system", s.system, "")
	}
	return s, nil
}

// ID is the chat session id (chat_session.id).
func (s *Session) ID() string { return s.id }

// Sent returns every message sent to the model so far, as sent (redacted): the "实际发送内容" view.
func (s *Session) Sent() []SentMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SentMessage(nil), s.sent...)
}

// Replacements lists what was hidden from the model in what has been sent so far: each placeholder the model saw and
// the real value behind it. The values stay on this machine; this is only for showing them to the user.
func (s *Session) Replacements() []redact.Replacement {
	sent := s.Sent()
	texts := make([]string, 0, 2*len(sent))
	for _, m := range sent {
		texts = append(texts, m.Content, m.Tools)
	}
	return s.red.Used(texts...)
}

// Revealed lists the hidden values (secrets included: display puts them back too) that text carries, among the
// placeholders the model wrote. text is something the user sees after display(): an address in
// the answer the model wrote with a placeholder in it is a real address of the user's once shown, and opening it sends
// that value to someone else (the interface asks first).
func (s *Session) Revealed(text string) []redact.Replacement {
	var texts []string
	for _, m := range s.Sent() {
		if m.Role == "assistant" { // what the model wrote (the system prompt's examples are not placeholders of the user's)
			texts = append(texts, m.Content, m.Tools)
		}
	}
	var out []redact.Replacement
	for _, r := range s.red.Used(texts...) {
		if r.Value != "" && strings.Contains(text, r.Value) {
			out = append(out, r)
		}
	}
	return out
}

// RedactedCount is how many values were replaced before sending so far ("发送前替换了 N 处").
func (s *Session) RedactedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.redacted
}

// Approve answers an EvConfirm. It reports whether a confirmation with that id was waiting.
func (s *Session) Approve(id string, ok bool) bool {
	s.mu.Lock()
	ch := s.pending[id]
	s.mu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- ok:
		return true
	default:
		return false
	}
}

func (s *Session) audit(role, content, toolJSON string) {
	if s.cfg.Store == nil {
		return
	}
	_ = s.cfg.Store.AddChatMessage(context.Background(), s.id, role, content, toolJSON)
}

// redactText replaces sensitive values for the model and counts them.
func (s *Session) redactText(text string) (string, int) {
	if s.cfg.Trusted {
		return text, 0
	}
	text, paths := s.hideLocalPaths(text)
	out, n := s.red.Redact(text)
	n += paths
	s.mu.Lock()
	s.redacted += n
	s.mu.Unlock()
	return out, n
}

// redactPrompt redacts a part of the system prompt that comes from outside the app's own text (the plugins' section:
// names and descriptions a plugin author or the user wrote). It is sent with every request, so it is not counted. The
// rest of the prompt is the app's template plus the aliases of the servers in scope, which stay: aliases are how the
// model names servers, and every placeholder is built from them.
func (s *Session) redactPrompt(text string) string {
	if s.cfg.Trusted || text == "" {
		return text
	}
	text, _ = s.hideLocalPaths(text)
	out, _ := s.red.Redact(text)
	return out
}

// auditLine is the form of a line the audit trail (chat_message) keeps: what the model could see (redacted), or with a
// trusted model, at least without the secrets.
func (s *Session) auditLine(text string) string {
	if !s.cfg.Trusted {
		out, _ := s.red.Redact(text)
		return out
	}
	out, _ := s.redRules.MaskSecrets(s.red.HideSecrets(text))
	return out
}

var phRx = regexp.MustCompile(`‹[^‹›\s]{1,80}›`)

func isSecretPlaceholder(ph string) bool {
	inner := strings.TrimSuffix(strings.TrimPrefix(ph, "‹"), "›")
	return strings.HasPrefix(inner, "SECRET_") || strings.HasSuffix(inner, ".password") || strings.HasSuffix(inner, ".passphrase")
}

// display restores placeholders for the user to read on this computer: every placeholder this session issued,
// passwords and typed secrets included (the user decided on 2026-11-17 that the app's own window shows real values);
// unknown placeholders stay as they are. What goes to the model, the audit trail and the job history is never made
// from it without hiding the secrets again (HideSecrets, auditLine).
func (s *Session) display(text string) string {
	if !strings.Contains(text, "‹") {
		return text
	}
	m := s.red.Mapping()
	return phRx.ReplaceAllStringFunc(text, func(ph string) string {
		if v, ok := m[ph]; ok {
			return v
		}
		return ph
	})
}

// toolError is an error with a stable code.
type toolError struct {
	code string
	err  error
}

func (e *toolError) Error() string { return e.err.Error() }
func (e *toolError) Unwrap() error { return e.err }

func coded(code string, format string, a ...any) error {
	return &toolError{code, fmt.Errorf(format, a...)}
}

// restore turns a model-written text back into real values; secrets and unknown placeholders are refused.
func (s *Session) restore(text string) (string, error) { return s.restoreWith(text, false) }

// restoreForHost is restore for a command that goes straight to the host over SSH. That text never goes back
// to the model, so the secrets the user typed (and the servers' own passwords) are restored as well; only
// placeholders this session never issued are refused.
func (s *Session) restoreForHost(text string) (string, error) { return s.restoreWith(text, true) }

func (s *Session) restoreWith(text string, forHost bool) (string, error) {
	var out string
	var err error
	if forHost {
		out, err = s.red.RestoreForHost(text)
	} else {
		out, err = s.red.Restore(text)
	}
	var sec redact.ErrSecretPlaceholder
	var unk redact.ErrUnknownPlaceholder
	switch {
	case errors.As(err, &sec):
		return "", &toolError{CodeSecretPlaceholder, fmt.Errorf("%w: %s", ErrSecretPlaceholder, sec.Placeholder)}
	case errors.As(err, &unk):
		return "", coded(CodeUnknownPlaceholder, "unknown placeholder %s", unk.Placeholder)
	case err != nil:
		return "", err
	}
	return out, nil
}

// Turn sends the user's text and streams what happens: text, tool use, confirmations. The channel
// closes after EvDone or EvError. Only one turn runs at a time.
func (s *Session) Turn(ctx context.Context, text string) <-chan Event {
	ch := make(chan Event, 256)
	emit := func(ev Event) {
		// Prefer delivering: after a cancel the final EvError must still reach a reader when there is room.
		select {
		case ch <- ev:
			return
		default:
		}
		select {
		case ch <- ev:
		case <-ctx.Done():
		}
	}
	go func() {
		defer close(ch)
		if !s.turnMu.TryLock() {
			emit(Event{Kind: EvError, Err: errors.New(i18n.Tr("上一条消息还在处理"))})
			return
		}
		defer s.turnMu.Unlock()
		s.applyModel()
		if err := s.runTurn(ctx, text, emit); err != nil {
			emit(Event{Kind: EvError, Err: err})
			return
		}
		emit(Event{Kind: EvDone})
	}()
	return ch
}

// Retry runs the model again on what the conversation already holds, after a turn failed (a network error, a timeout):
// the user's message is in the history, so nothing is added to it. It does nothing when the last thing in the
// history is already an answer.
func (s *Session) Retry(ctx context.Context) <-chan Event {
	ch := make(chan Event, 256)
	emit := func(ev Event) {
		select {
		case ch <- ev:
			return
		default:
		}
		select {
		case ch <- ev:
		case <-ctx.Done():
		}
	}
	go func() {
		defer close(ch)
		if !s.turnMu.TryLock() {
			emit(Event{Kind: EvError, Err: errors.New(i18n.Tr("上一条消息还在处理"))})
			return
		}
		defer s.turnMu.Unlock()
		s.applyModel()
		s.mu.Lock()
		pending := len(s.msgs) > 0 && s.msgs[len(s.msgs)-1].Role != "assistant"
		s.mu.Unlock()
		if !pending {
			emit(Event{Kind: EvDone})
			return
		}
		defer s.persistMapping(ctx)
		if err := s.runSteps(ctx, emit); err != nil {
			emit(Event{Kind: EvError, Err: err})
			return
		}
		emit(Event{Kind: EvDone})
	}()
	return ch
}

func (s *Session) appendMsg(m llm.Message, redacted int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, m)
	sm := SentMessage{Role: m.Role, Content: m.Content, Redacted: redacted}
	if len(m.ToolCalls) > 0 {
		b, _ := json.Marshal(m.ToolCalls)
		sm.Tools = string(b)
	}
	s.sent = append(s.sent, sm)
}

// refreshPlugins makes the plugin part of the prompt and the tools again (plugins may have been turned on or off).
func (s *Session) refreshPlugins() {
	if s.cfg.PluginPrompt == nil || s.vars["actions"] == "" {
		return
	}
	sec := s.redactPrompt(s.cfg.PluginPrompt())
	tools, err := llm.SharedTools(s.terminal)
	if err != nil {
		return
	}
	s.vars["plugins"] = sec
	s.system = systemPrompt(s.vars)
	s.tools = append(tools, actionTools(s.cfg.Actions, true, s.cfg.Files != nil)...)
}

func (s *Session) runTurn(ctx context.Context, text string, emit func(Event)) error {
	defer s.persistMapping(ctx)
	s.refreshPlugins()
	s.refreshLocalDirs()
	red, n := s.redactText(s.withManifest(text))
	s.appendMsg(llm.Message{Role: "user", Content: red}, n)
	s.audit("user", red, "")
	return s.runSteps(ctx, emit)
}

// runSteps asks the model, runs the tools it calls and asks again, until it answers.
func (s *Session) runSteps(ctx context.Context, emit func(Event)) error {
	for step := 0; step < s.cfg.MaxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		msgs := append([]llm.Message{{Role: "system", Content: s.system}}, s.livePictures()...)
		st := &streamer{s: s, emit: emit}
		m, err := s.cfg.Model.Stream(ctx, msgs, s.tools, func(d llm.Delta) {
			st.push(d.Content)
			if len(d.Images) > 0 {
				st.flush()
				emit(Event{Kind: EvDelta, Images: d.Images})
			}
		})
		st.flush()
		if err != nil {
			if s.hasPictures() {
				err = fmt.Errorf("%w%s", err, i18n.Tr("（对话里带了图片；如果模型不支持图片，请到设置里把「模型是否支持图片」改成「否」）"))
			}
			return err
		}
		m.Role = "assistant"
		s.appendMsg(m, 0)
		var tj string
		if len(m.ToolCalls) > 0 {
			b, _ := json.Marshal(m.ToolCalls)
			tj = string(b)
		}
		s.audit("assistant", m.Content, tj)
		if len(m.ToolCalls) == 0 {
			return nil
		}
		for _, tc := range m.ToolCalls {
			s.runTool(ctx, tc, emit)
		}
		s.flushImages()
	}
	return fmt.Errorf(i18n.Tr("助手连续调用了 %d 次工具仍未结束，已停止"), s.cfg.MaxSteps)
}

// streamer restores placeholders in streamed text; a placeholder split across chunks is held back.
type streamer struct {
	s    *Session
	emit func(Event)
	buf  string
}

func (st *streamer) push(chunk string) {
	if chunk == "" {
		return
	}
	st.buf += chunk
	cut := len(st.buf)
	if i := strings.LastIndex(st.buf, "‹"); i >= 0 && !strings.Contains(st.buf[i:], "›") && len(st.buf)-i < 120 {
		cut = i
	}
	if cut > 0 {
		st.emit(Event{Kind: EvDelta, Text: st.s.display(st.buf[:cut])})
		st.buf = st.buf[cut:]
	}
}

func (st *streamer) flush() {
	if st.buf != "" {
		st.emit(Event{Kind: EvDelta, Text: st.s.display(st.buf)})
		st.buf = ""
	}
}

// persistMapping writes the non-secret placeholder mapping to redact_map, encrypted. Secret placeholders
// (SECRET_n, *.password, *.passphrase) are never persisted.
func (s *Session) persistMapping(ctx context.Context) {
	if s.cfg.Store == nil || s.cfg.Cipher == nil || s.cfg.Trusted {
		return
	}
	for ph, v := range s.red.Mapping() {
		if isSecretPlaceholder(ph) || s.persisted[ph] {
			continue
		}
		enc, err := s.cfg.Cipher.Seal([]byte(v))
		if err != nil {
			continue
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(ph, "‹"), "›")
		kind := inner
		if i := strings.LastIndex(inner, "."); i >= 0 {
			kind = inner[i+1:]
		} else if i := strings.Index(inner, "_"); i >= 0 {
			kind = inner[:i]
		}
		if s.cfg.Store.SaveRedactEntry(ctx, s.id, ph, kind, enc) == nil {
			s.persisted[ph] = true
		}
	}
}

// Turn of an earlier conversation, to carry on from it.
type Past struct {
	Role string // "user" or "assistant"
	Text string
}

// Resume gives the model the text of an earlier conversation of the same scope (what the user and the assistant said,
// not the tool calls), redacted like everything else, so a conversation opened again goes on where it stopped.
func (s *Session) Resume(past []Past) {
	s.refreshLocalDirs()
	for _, p := range past {
		if p.Text == "" || (p.Role != "user" && p.Role != "assistant") {
			continue
		}
		// the folders of the attachments too, as in a new message (redactText)
		out, paths := s.hideLocalPaths(p.Text)
		out, n := s.red.Redact(out)
		n += paths
		s.mu.Lock()
		s.redacted += n
		s.msgs = append(s.msgs, llm.Message{Role: p.Role, Content: out})
		s.sent = append(s.sent, SentMessage{Role: p.Role, Content: out, Redacted: n})
		s.mu.Unlock()
	}
}
