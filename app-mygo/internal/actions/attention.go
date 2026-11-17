package actions

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/attention"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

func init() {
	RegisterNotOpen(attention.SettingKey, "what the user marked 已处理 or 忽略 in the overview's 需要处理 list (JSON); edited with attention.dismiss and attention.restore")
	register(attentionActions)
}

// AttentionSource is implemented by a Host that knows what the overview shows right now (the window). Without it
// attention.list only reports the stored decisions and attention.dismiss cannot check the key.
type AttentionSource interface {
	AttentionEvents() []attention.Event
}

// attnMu makes the read-change-write of the stored decisions one step (the window sends several at once).
var attnMu sync.Mutex

func attentionEvents(e *Env) ([]attention.Event, bool) {
	if src, ok := e.Host.(AttentionSource); ok {
		return src.AttentionEvents(), true
	}
	return nil, false
}

func attentionActions() []Action {
	return []Action{
		{
			Domain: "attention", Op: "list",
			Summary: "List what the overview's \"needs attention\" bar shows: the active events (key, kind, server, title), the events marked handled (hidden until the problem goes away and comes back) and the ignored ones (hidden until restored).",
			Risk:    risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("查看需要处理的事项")
			},
			Covers: []string{"ui:attention.list"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				st := attention.Load(ctx, e.Core.Store)
				all, _ := attentionEvents(e)
				active := []attention.Event{}
				for _, ev := range all {
					if !st.Hidden(ev.Key) {
						active = append(active, ev)
					}
				}
				data := map[string]any{"active": active, "handled": st.HandledList(), "ignored": st.IgnoredList()}
				return Result{Summary: fmt.Sprintf(i18n.Tr("%d 件事需要处理，已忽略 %d 项"), len(active), len(st.Ignored)), Data: data}, nil
			},
		},
		{
			Domain: "attention", Op: "dismiss",
			Summary: "Close one event of the \"needs attention\" bar. mode=handled: the user dealt with it; it stays hidden while the problem lasts and is shown again if it goes away and comes back. mode=ignore: hide this kind of problem on this server for good (even when it comes back) until attention.restore.",
			Params: []Param{
				{Name: "key", Type: String, Desc: "Key of the event, from attention.list (for example off-<server id>, warn-<id>, tr-<id>, due-<id>@<date>).", Required: true},
				{Name: "mode", Type: Enum, Enum: []string{"handled", "ignore"}, Desc: "handled or ignore.", Required: true},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				if a.Str("mode") == "ignore" {
					return fmt.Sprintf(i18n.Tr("忽略提示「%s」，之后再出现也不再提醒"), a.Str("key"))
				}
				return fmt.Sprintf(i18n.Tr("把提示「%s」标记为已处理"), a.Str("key"))
			},
			Covers: []string{"ui:attention.dismiss"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				key := strings.TrimSpace(a.Str("key"))
				mode := a.Str("mode")
				if key == "" {
					return Result{}, fmt.Errorf("%w: key is empty", ErrBadArgs)
				}
				if mode != "handled" && mode != "ignore" {
					return Result{}, fmt.Errorf("%w: mode must be handled or ignore", ErrBadArgs)
				}
				attnMu.Lock()
				defer attnMu.Unlock()
				st := attention.Load(ctx, e.Core.Store)
				var ev attention.Event
				found := false
				all, known := attentionEvents(e)
				for _, x := range all {
					if x.Key == key {
						ev, found = x, true
					}
				}
				if known && !found {
					return Result{}, fmt.Errorf("%w: no such event %q (see attention.list)", ErrBadArgs, key)
				}
				now := time.Now()
				if mode == "ignore" {
					if !found {
						ev = attention.Event{Key: key, Title: key}
					}
					st.Ignore(ev, now)
				} else {
					st.Handle(key, now)
				}
				if err := st.Save(ctx, e.Core.Store); err != nil {
					return Result{}, err
				}
				if e.Host != nil {
					_ = e.Host.ReloadSettings(ctx)
				}
				msg := i18n.Tr("已标记为已处理")
				if mode == "ignore" {
					msg = i18n.Tr("已忽略这条提示")
				}
				return Result{Summary: msg, Data: map[string]any{"key": key, "mode": mode}}, nil
			},
		},
		{
			Domain: "attention", Op: "restore",
			Summary: "Show an ignored (or handled) event of the \"needs attention\" bar again.",
			Params:  []Param{{Name: "key", Type: String, Desc: "Key of the event, from attention.list (ignored or handled).", Required: true}},
			Risk:    risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("恢复提示「%s」"), a.Str("key"))
			},
			Covers: []string{"ui:attention.restore"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				key := strings.TrimSpace(a.Str("key"))
				attnMu.Lock()
				defer attnMu.Unlock()
				st := attention.Load(ctx, e.Core.Store)
				if !st.Restore(key) {
					return Result{}, fmt.Errorf("%w: %q is neither ignored nor handled", ErrBadArgs, key)
				}
				if err := st.Save(ctx, e.Core.Store); err != nil {
					return Result{}, err
				}
				if e.Host != nil {
					_ = e.Host.ReloadSettings(ctx)
				}
				return Result{Summary: i18n.Tr("已恢复提示"), Data: map[string]any{"key": key}}, nil
			},
		},
	}
}
