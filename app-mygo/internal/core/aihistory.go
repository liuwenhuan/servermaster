package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The history of what the user sent to the assistant, read from the stored conversations (store.AIChat): to pick an
// earlier question again, and to look at what was answered to it. For callers of the actions (the assistant, MCP, CLI)
// everything that comes out of here is masked (historyMask): a password or key the user typed into a message, the
// passwords and passphrases of the servers, and the secret placeholders of a conversation (‹SECRET_1›,
// ‹web-1.password›) come back as OmittedSecret ("‹密码已省略›"), never as themselves. The app's own window asks for
// the plain form (HistoryQuery.Plain, SentExchangeLocal: the user decided on 2026-11-17 that it shows real values):
// texts as stored, only the secret placeholders whose values were never stored become the mark. The interface keeps
// the send key disabled while that mark is in the input box.

// The kinds of the stored messages (the GUI's aiMsgKind; gui/aichats_kinds_test.go keeps them equal).
const (
	ChatKindUser    = 0
	ChatKindText    = 1
	ChatKindTool    = 2
	ChatKindConfirm = 3
	ChatKindErr     = 4
)

// OmittedSecret is what stands for a secret in the history, in the interface language.
func OmittedSecret() string { return i18n.Tr("‹密码已省略›") }

var secretPhRx = regexp.MustCompile(`‹(SECRET(_\d+)?|[^‹›\s]{1,80}\.(password|passphrase))›`)

// historyMask hides the secrets of a stored text and counts them: known secrets (the servers' passwords, longest
// first), what the rules recognise, and secret placeholders.
func historyMask(rules *redact.Rules, known []string, text string) (string, int) {
	mark := OmittedSecret()
	k := 0
	for _, v := range known {
		if c := strings.Count(text, v); c > 0 {
			k += c
			text = strings.ReplaceAll(text, v, mark)
		}
	}
	out, n := rules.MaskSecrets(text)
	m := 0
	out = secretPhRx.ReplaceAllStringFunc(out, func(string) string { m++; return mark })
	return out, k + max(n, m)
}

// historyPlain is the form for the app's own window: only the secret placeholders (whose values were never stored)
// become the mark.
func historyPlain(text string) (string, int) {
	mark := OmittedSecret()
	m := 0
	out := secretPhRx.ReplaceAllStringFunc(text, func(string) string { m++; return mark })
	return out, m
}

// knownSecrets are the passwords and key passphrases of the servers (4 characters or more), longest first: since the
// app's window shows real values, a stored answer may hold them as themselves.
func (c *Core) knownSecrets(ctx context.Context) []string {
	if c.Store == nil {
		return nil
	}
	list, err := c.Store.Servers(ctx)
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range list {
		for _, what := range []string{"password", "passphrase"} {
			if v, err := c.secret(s.ID, what); err == nil && len(v) >= 4 && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// chatRecLite is the part of a stored message the history reads.
type chatRecLite struct {
	Kind    int    `json:"k"`
	Text    string `json:"t"`
	Name    string `json:"n"`
	Summary string `json:"s"`
	IsErr   bool   `json:"e"`
	Args    string `json:"a"`
	Command string `json:"c"`
	State   string `json:"z"`
	At      int64  `json:"at"`
}

// History scopes.
const (
	HistoryChat = "chat" // one conversation
	HistoryHost = "host" // the conversations about one host (alone or with others)
	HistoryAll  = "all"
	// HistorySame: the conversations of exactly one scope (HistoryQuery.ScopeKey: the same host alone, or the same
	// combination of hosts).
	HistorySame = "same"
)

// KeyHistoryHidden is the setting with the messages the user took out of the history (HideSentMessage): the SHA-256 of
// their masked, space-normalised text. The conversations themselves are not changed.
const KeyHistoryHidden = "ai.history_hidden"

// HistoryQuery selects sent messages.
type HistoryQuery struct {
	Scope    string // HistoryChat, HistoryHost, HistorySame or HistoryAll ("" = all)
	Chat     string // the conversation, for HistoryChat
	Host     string // the server id, for HistoryHost
	ScopeKey string // the scope key of the conversations (gui.scopeKey: "all", "1:id", "2:id,id"), for HistorySame
	Query    string // words that must all occur in the message (any case)
	Limit    int    // default 30, at most HistoryMax
	// Plain: the texts as stored (the app's own window), not masked; deduplication and hiding still use the masked
	// form. No action sets it.
	Plain bool
}

// HistoryMax is the most messages one query returns; historyChats is how many conversations it reads (newest first).
const (
	HistoryMax   = 500
	historyChats = 1000
)

// SentItem is one message the user sent.
type SentItem struct {
	Chat  string    `json:"chat"`
	Index int       `json:"index"` // position in the conversation's record (for SentExchange)
	Text  string    `json:"text"`  // secrets masked
	At    time.Time `json:"at"`    // when it was sent; for messages saved before times were kept, when the conversation last changed
	Title string    `json:"title,omitempty"`
	Hosts string    `json:"hosts,omitempty"`
	// ScopeKey is the scope of the conversation ("all", "1:id", "2:id,id"), ScopeLabel its label as saved.
	ScopeKey   string `json:"scope_key"`
	ScopeLabel string `json:"scope_label,omitempty"`
	// Commands is how many commands the assistant ran for it (run_command, run_template, terminal); Answered whether
	// it got an answer in text.
	Commands int  `json:"commands"`
	Answered bool `json:"answered"`
	// Omitted is how many secrets were replaced by OmittedSecret in Text.
	Omitted int `json:"omitted,omitempty"`
	// Repeats is how many older copies of the same text were left out (the list has each text once, newest).
	Repeats int `json:"repeats,omitempty"`
}

// SentMessages lists what the user sent to the assistant, newest first, each text once.
func (c *Core) SentMessages(ctx context.Context, q HistoryQuery) ([]SentItem, error) {
	rules, err := redact.Default()
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 30
	}
	limit = min(limit, HistoryMax)
	var chats []store.AIChat
	switch q.Scope {
	case HistoryChat:
		if q.Chat == "" {
			return nil, errors.New(i18n.Tr("没有指定对话"))
		}
		ch, err := c.Store.AIChatByID(ctx, q.Chat)
		if err != nil {
			return nil, fmt.Errorf(i18n.Tr("没有这个对话：%s"), q.Chat)
		}
		chats = []store.AIChat{ch}
	case HistoryHost, HistorySame, HistoryAll, "":
		if q.Scope == HistoryHost && q.Host == "" {
			return nil, errors.New(i18n.Tr("没有指定主机"))
		}
		if q.Scope == HistorySame && q.ScopeKey == "" {
			return nil, errors.New(i18n.Tr("没有指定主机"))
		}
		list, err := c.Store.SearchAIChatsWithBody(ctx, "", historyChats)
		if err != nil {
			return nil, err
		}
		for _, ch := range list {
			switch {
			case q.Scope == HistoryHost && !chatHasHost(ch.ScopeKey, q.Host):
			case q.Scope == HistorySame && ch.ScopeKey != q.ScopeKey:
			default:
				chats = append(chats, ch)
			}
		}
	default:
		return nil, fmt.Errorf("unknown history scope %q", q.Scope)
	}
	words := strings.Fields(strings.ToLower(q.Query))
	hidden := c.hiddenHistory(ctx)
	known := c.knownSecrets(ctx)
	var all []SentItem
	for _, ch := range chats {
		var recs []chatRecLite
		if json.Unmarshal([]byte(ch.Body), &recs) != nil {
			continue
		}
		for i, r := range recs {
			if r.Kind != ChatKindUser || strings.TrimSpace(r.Text) == "" {
				continue
			}
			text, omitted := historyMask(rules, known, r.Text)
			if !allWords(strings.ToLower(text), words) || hidden[historyKey(text)] {
				continue
			}
			if q.Plain {
				text, omitted = historyPlain(r.Text)
			}
			cmds, answered := followUp(recs[i+1:])
			at := ch.Updated
			if r.At > 0 {
				at = time.Unix(r.At, 0)
			}
			all = append(all, SentItem{Chat: ch.ID, Index: i, Text: text, At: at, Title: ch.Title, Hosts: ch.Hosts,
				ScopeKey: ch.ScopeKey, ScopeLabel: ch.ScopeLabel, Commands: cmds, Answered: answered, Omitted: omitted})
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if !all[i].At.Equal(all[j].At) {
			return all[i].At.After(all[j].At)
		}
		if all[i].Chat == all[j].Chat {
			return all[i].Index > all[j].Index
		}
		return false
	})
	seen := map[string]int{}
	var out []SentItem
	for _, it := range all {
		key := historyKey(it.Text)
		if k, ok := seen[key]; ok {
			if k >= 0 {
				out[k].Repeats++
			}
			continue
		}
		if len(out) >= limit {
			seen[key] = -1
			continue
		}
		seen[key] = len(out)
		out = append(out, it)
	}
	return out, nil
}

// followUp counts the commands that ran after a sent message, up to the next one, and whether text came back.
func followUp(recs []chatRecLite) (cmds int, answered bool) {
	for _, r := range recs {
		if r.Kind == ChatKindUser {
			break
		}
		switch r.Kind {
		case ChatKindText:
			if strings.TrimSpace(r.Text) != "" {
				answered = true
			}
		case ChatKindTool:
			if toolCommand(r) != "" || r.Name == "run_template" {
				cmds++
			}
		}
	}
	return cmds, answered
}

// toolCommand is the command of a stored tool row (run_command, terminal run), "" for other tools.
func toolCommand(r chatRecLite) string {
	if r.Args == "" {
		return ""
	}
	var a struct {
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(r.Args), &a) != nil {
		return ""
	}
	return a.Command
}

// historyKey identifies a text for deduplication and hiding.
func historyKey(text string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(text), " ")))
	return hex.EncodeToString(sum[:])
}

func (c *Core) hiddenHistory(ctx context.Context) map[string]bool {
	var list []string
	_ = json.Unmarshal([]byte(c.Store.Setting(ctx, KeyHistoryHidden, "[]")), &list)
	m := map[string]bool{}
	for _, k := range list {
		m[k] = true
	}
	return m
}

// historyHiddenMax bounds the hidden list (the oldest entries drop out).
const historyHiddenMax = 2000

// HideSentMessage takes the message at index of a conversation (and every copy of the same text) out of the history of
// sent messages; the conversation keeps it.
func (c *Core) HideSentMessage(ctx context.Context, chat string, index int) error {
	ex, err := c.SentExchange(ctx, chat, index)
	if err != nil {
		return err
	}
	var list []string
	_ = json.Unmarshal([]byte(c.Store.Setting(ctx, KeyHistoryHidden, "[]")), &list)
	k := historyKey(ex.Question)
	if slices.Contains(list, k) {
		return nil
	}
	list = append(list, k)
	if len(list) > historyHiddenMax {
		list = list[len(list)-historyHiddenMax:]
	}
	b, _ := json.Marshal(list)
	return c.Store.SetSetting(ctx, KeyHistoryHidden, string(b))
}

func allWords(s string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}

// chatHasHost says whether a conversation's scope key ("kind:id,id", see gui.scopeKey) names the server.
func chatHasHost(scopeKey, host string) bool {
	kind, ids, ok := strings.Cut(scopeKey, ":")
	if !ok {
		return false
	}
	if _, err := strconv.Atoi(kind); err != nil {
		return false
	}
	return slices.Contains(strings.Split(ids, ","), host)
}

// ExchangePart is one thing that followed a sent message.
type ExchangePart struct {
	Kind string `json:"kind"` // "text" (the answer), "tool" (a tool the assistant used), "confirm" (a command it asked about), "error"
	Text string `json:"text"` // secrets masked
	Tool string `json:"tool,omitempty"`
	// Command is the command a tool ran (run_command, terminal), secrets masked; Text is then its result line.
	Command string `json:"command,omitempty"`
}

// Exchange is a sent message with what came back to it, up to the next message of the user.
type Exchange struct {
	Chat     string         `json:"chat"`
	Index    int            `json:"index"`
	Title    string         `json:"title,omitempty"`
	Hosts    string         `json:"hosts,omitempty"`
	At       time.Time      `json:"at"`
	Question string         `json:"question"`
	Omitted  int            `json:"omitted,omitempty"` // secrets replaced in Question
	Answer   []ExchangePart `json:"answer"`
}

// SentExchange returns the message at index of a conversation (it must be one the user sent) and what followed it,
// masked.
func (c *Core) SentExchange(ctx context.Context, chat string, index int) (Exchange, error) {
	return c.sentExchange(ctx, chat, index, false)
}

// SentExchangeLocal is SentExchange for the app's own window: the texts as stored (see historyPlain).
func (c *Core) SentExchangeLocal(ctx context.Context, chat string, index int) (Exchange, error) {
	return c.sentExchange(ctx, chat, index, true)
}

func (c *Core) sentExchange(ctx context.Context, chat string, index int, plain bool) (Exchange, error) {
	rules, err := redact.Default()
	if err != nil {
		return Exchange{}, err
	}
	ch, err := c.Store.AIChatByID(ctx, chat)
	if err != nil {
		return Exchange{}, fmt.Errorf(i18n.Tr("没有这个对话：%s"), chat)
	}
	var recs []chatRecLite
	if err := json.Unmarshal([]byte(ch.Body), &recs); err != nil {
		return Exchange{}, err
	}
	if index < 0 || index >= len(recs) || recs[index].Kind != ChatKindUser {
		return Exchange{}, fmt.Errorf(i18n.Tr("对话里第 %d 条不是用户发出的消息"), index)
	}
	known := c.knownSecrets(ctx)
	maskN := func(s string) (string, int) { return historyMask(rules, known, s) }
	if plain {
		maskN = historyPlain
	}
	mask := func(s string) string { out, _ := maskN(s); return out }
	r := recs[index]
	q, omitted := maskN(r.Text)
	ex := Exchange{Chat: ch.ID, Index: index, Title: ch.Title, Hosts: ch.Hosts, At: ch.Updated, Question: q, Omitted: omitted}
	if r.At > 0 {
		ex.At = time.Unix(r.At, 0)
	}
	ex.Answer = []ExchangePart{}
	for _, r := range recs[index+1:] {
		if r.Kind == ChatKindUser {
			break
		}
		switch r.Kind {
		case ChatKindText:
			if strings.TrimSpace(r.Text) != "" {
				ex.Answer = append(ex.Answer, ExchangePart{Kind: "text", Text: mask(r.Text)})
			}
		case ChatKindTool:
			p := ExchangePart{Kind: "tool", Tool: r.Name, Text: mask(r.Summary)}
			if cmd := toolCommand(r); cmd != "" {
				p.Command = mask(cmd)
			}
			ex.Answer = append(ex.Answer, p)
		case ChatKindConfirm:
			ex.Answer = append(ex.Answer, ExchangePart{Kind: "confirm", Text: mask(r.Command) + " [" + r.State + "]"})
		case ChatKindErr:
			ex.Answer = append(ex.Answer, ExchangePart{Kind: "error", Text: mask(r.Text)})
		}
	}
	return ex, nil
}
