package actions

import (
	"context"
	"fmt"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// The models a provider offers (the model menu of the assistant window), and the history of what the user sent to the
// assistant (the history menu of its input box).

func init() {
	register(modelListActions)
	register(historyActions)
	RegisterNotOpen(core.KeyHistoryHidden, "messages the user took out of the history of sent messages (assistant.history_hide adds to it)")
	RegisterNotOpen(core.KeyModelCache, "the cached lists of the models of each provider (model.list_remote reads and refreshes them)")
}

func modelListActions() []Action {
	return []Action{{
		Domain: "model", Op: "list_remote",
		Summary: "List the models a provider offers (asked from its endpoint: GET {base}/models for OpenAI-compatible ones). " +
			"The list is cached for a day; refresh=true asks again. unsupported=true means the endpoint cannot list its models; stale=true that asking failed and an older list is shown. non_chat marks models that are not for chat (embeddings, speech, images).",
		Params: []Param{
			{Name: "provider", Type: String, Desc: "Name or id of the provider; omit for the default one."},
			{Name: "refresh", Type: Bool, Desc: "Ask the endpoint again instead of using the cached list."},
		},
		Risk: risk.Low,
		Describe: func(a Args) string {
			if a.Str("provider") == "" {
				return i18n.Tr("列出默认模型服务商提供的模型")
			}
			return fmt.Sprintf(i18n.Tr("列出模型服务商「%s」提供的模型"), a.Str("provider"))
		},
		Covers: []string{"ProviderModels"},
		Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
			id := ""
			if ref := a.Str("provider"); ref != "" {
				p, err := findProvider(ctx, e, ref)
				if err != nil {
					return Result{}, err
				}
				id = p.ID
			}
			l, err := e.Core.ProviderModels(ctx, id, a.Bool("refresh"))
			if err != nil {
				return Result{}, err
			}
			sum := fmt.Sprintf(i18n.Tr("%d 个模型"), len(l.Models))
			switch {
			case l.Unsupported:
				sum = i18n.Tr("这个服务商不支持列出模型")
			case l.Stale:
				sum += i18n.Tr("（刷新失败，显示的是上次的列表）")
			}
			return Result{Summary: sum, Data: l}, nil
		},
	}}
}

func historyActions() []Action {
	return []Action{
		{
			Domain: "assistant", Op: "history",
			Summary: "The messages the user sent to the assistant earlier, newest first, each text once (repeats counts the older copies). " +
				"scope: chat (one conversation, give chat), host (conversations about one server, alone or with others; give server), same (conversations of exactly one scope, give scope_key), all. " +
				"Each has its conversation, index, time, scope, how many commands ran for it and whether it was answered. Passwords, keys and secret placeholders in them are replaced by a mark (‹密码已省略› in Chinese); omitted counts them.",
			Params: []Param{
				{Name: "scope", Type: Enum, Enum: []string{core.HistoryChat, core.HistoryHost, core.HistorySame, core.HistoryAll}, Default: core.HistoryAll, Desc: "Which conversations to read."},
				{Name: "scope_key", Type: String, Desc: "The scope key of the conversations (\"all\", \"1:<server id>\", \"2:<id>,<id>\"), for scope same."},
				{Name: "chat", Type: String, Desc: "The conversation id, for scope chat."},
				{Name: "server", Type: String, Desc: "Alias or id of the server, for scope host."},
				{Name: "query", Type: String, Desc: "Words that must all occur in the message."},
				{Name: "limit", Type: Int, Default: 30, Desc: "At most this many messages (up to 500)."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return i18n.Tr("查看发给助手的历史消息")
			},
			Covers: []string{"SentMessages"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				q := core.HistoryQuery{Scope: a.Str("scope"), Chat: a.Str("chat"), ScopeKey: a.Str("scope_key"), Query: a.Str("query"), Limit: a.Int("limit")}
				if q.Scope == core.HistoryHost {
					sv, _, err := findServer(ctx, e, a.Str("server"))
					if err != nil {
						return Result{}, err
					}
					q.Host = sv.ID
				}
				list, err := e.Core.SentMessages(ctx, q)
				if err != nil {
					return Result{}, err
				}
				if list == nil {
					list = []core.SentItem{}
				}
				return Result{Summary: fmt.Sprintf(i18n.Tr("%d 条历史消息"), len(list)), Data: map[string]any{"messages": list}}, nil
			},
		},
		{
			Domain: "assistant", Op: "history_get",
			Summary: "One message the user sent earlier (chat and index from assistant.history) with what came back to it: the answer text, the tools used, the commands asked about, errors. Secrets are replaced by the same mark.",
			Params: []Param{
				{Name: "chat", Type: String, Required: true, Desc: "The conversation id."},
				{Name: "index", Type: Int, Required: true, Desc: "The index of the message in it."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return i18n.Tr("查看一条历史消息和当时的回答")
			},
			Covers: []string{"SentExchange"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				ex, err := e.Core.SentExchange(ctx, a.Str("chat"), a.Int("index"))
				if err != nil {
					return Result{}, err
				}
				return Result{Summary: i18n.Tr("历史消息和回答"), Data: ex}, nil
			},
		},
		{
			Domain: "assistant", Op: "history_hide",
			Summary: "Take a sent message (chat and index from assistant.history) and every copy of its text out of the history of sent messages. The conversation itself keeps it.",
			Params: []Param{
				{Name: "chat", Type: String, Required: true, Desc: "The conversation id."},
				{Name: "index", Type: Int, Required: true, Desc: "The index of the message in it."},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return i18n.Tr("从历史消息里隐藏一条消息（对话记录不变）")
			},
			Covers: []string{"HideSentMessage"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				if err := e.Core.HideSentMessage(ctx, a.Str("chat"), a.Int("index")); err != nil {
					return Result{}, err
				}
				return Result{Summary: i18n.Tr("已从历史消息里隐藏")}, nil
			},
		},
	}
}
