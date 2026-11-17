package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

func TestProviderModelsCache(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestCore(t)
	var hits atomic.Int32
	var fail atomic.Bool
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		auth.Store(r.Header.Get("Authorization"))
		if fail.Load() {
			http.Error(w, `{"error":{"message":"down"}}`, 500)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"},{"id":"m2"}]}`))
	}))
	defer srv.Close()
	p, err := c.SaveProvider(ctx, store.Provider{Name: "X", BaseURL: srv.URL + "/v1", Model: "m1"}, "sk-x")
	if err != nil {
		t.Fatal(err)
	}
	l, err := c.ProviderModels(ctx, "", false)
	if err != nil || len(l.Models) != 2 || l.Cached || l.Current != "m1" || hits.Load() != 1 {
		t.Fatalf("first: %+v %v hits %d", l, err, hits.Load())
	}
	if auth.Load() != "Bearer sk-x" {
		t.Errorf("key not sent: %v", auth.Load())
	}
	// cached within the day
	if l, _ = c.ProviderModels(ctx, p.ID, false); !l.Cached || hits.Load() != 1 {
		t.Fatalf("second should come from the cache: %+v hits %d", l, hits.Load())
	}
	// the key never lands in the cache
	if raw := c.Store.Setting(ctx, KeyModelCache, ""); strings.Contains(raw, "sk-x") || !strings.Contains(raw, "m2") {
		t.Fatalf("cache: %s", raw)
	}
	// refresh asks again
	if l, _ = c.ProviderModels(ctx, p.ID, true); l.Cached || hits.Load() != 2 {
		t.Fatalf("refresh: %+v hits %d", l, hits.Load())
	}
	// a failed refresh gives the older list, marked
	fail.Store(true)
	l, err = c.ProviderModels(ctx, p.ID, true)
	if err != nil || !l.Stale || len(l.Models) != 2 || !strings.Contains(l.Error, "down") {
		t.Fatalf("stale: %+v %v", l, err)
	}
	// an old cache entry is asked again
	m := c.loadModelCache(ctx)
	e := m[p.ID]
	e.FetchedAt = time.Now().Add(-ModelCacheTTL - time.Minute)
	m[p.ID] = e
	c.saveModelCache(ctx, m)
	fail.Store(false)
	before := hits.Load()
	if l, _ = c.ProviderModels(ctx, p.ID, false); l.Cached || hits.Load() != before+1 {
		t.Fatalf("expired: %+v", l)
	}
	// another address: the cache is not used
	p.BaseURL = srv.URL + "/other"
	if _, err := c.SaveProvider(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	before = hits.Load()
	if _, err := c.ProviderModels(ctx, p.ID, false); err != nil || hits.Load() != before+1 {
		t.Fatalf("new address must ask: %v", err)
	}
	// no endpoint and no cache: an error
	fail.Store(true)
	q, _ := c.SaveProvider(ctx, store.Provider{Name: "Y", BaseURL: srv.URL + "/y", Model: "m"}, "")
	if _, err := c.ProviderModels(ctx, q.ID, false); err == nil {
		t.Fatal("no error without a list")
	}
}

func TestProviderModelsUnsupported(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestCore(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	p, _ := c.SaveProvider(ctx, store.Provider{Name: "X", BaseURL: srv.URL, Model: "m"}, "")
	l, err := c.ProviderModels(ctx, p.ID, false)
	if err != nil || !l.Unsupported {
		t.Fatalf("%+v %v", l, err)
	}
}

// chat saves a conversation in the GUI's format (kind, text, at).
func saveChat(t *testing.T, c *Core, id, scope string, updated time.Time, recs ...map[string]any) {
	t.Helper()
	b, _ := json.Marshal(recs)
	if err := c.Store.SaveAIChat(context.Background(), store.AIChat{ID: id, ScopeKey: scope, Title: id, Body: string(b), Created: updated, Updated: updated}); err != nil {
		t.Fatal(err)
	}
}

func TestSentMessages(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestCore(t)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	saveChat(t, c, "c1", "1:web", t0,
		map[string]any{"k": ChatKindUser, "t": "检查 nginx 状态", "at": t0.Add(-time.Hour).Unix()},
		map[string]any{"k": ChatKindText, "t": "nginx 正常"},
		map[string]any{"k": ChatKindUser, "t": "数据库 password=hunter2-Pr0d! 连不上", "at": t0.Add(-30 * time.Minute).Unix()},
		map[string]any{"k": ChatKindTool, "n": "run_command", "s": "1 台", "a": `{"servers":["web"],"command":"mysql -ppassword=hunter2-Pr0d! -e 'select 1'"}`},
		map[string]any{"k": ChatKindConfirm, "c": "systemctl restart mysql", "z": "ran"},
		map[string]any{"k": ChatKindText, "t": "已重启，密码 password=hunter2-Pr0d! 没有问题"},
		map[string]any{"k": 5, "t": "SSH 密码"}, // ask_secret card: never a sent message
		map[string]any{"k": ChatKindUser, "t": "用 ‹SECRET_1› 登录"},
	)
	saveChat(t, c, "c2", "2:db,web", t0.Add(time.Hour),
		map[string]any{"k": ChatKindUser, "t": "检查  nginx 状态", "at": t0.Add(50 * time.Minute).Unix()},
	)
	saveChat(t, c, "c3", "all", t0.Add(2*time.Hour),
		map[string]any{"k": ChatKindUser, "t": "列出所有服务器"},
	)

	all, err := c.SentMessages(ctx, HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, it := range all {
		texts = append(texts, it.Text)
		if strings.Contains(it.Text, "hunter2") {
			t.Fatalf("a secret came back: %q", it.Text)
		}
	}
	want := []string{"列出所有服务器", "检查  nginx 状态", "用 ‹密码已省略› 登录", "数据库 password=‹密码已省略› 连不上"}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Fatalf("all:\n got %q\nwant %q", texts, want)
	}
	if all[1].Repeats != 1 || all[1].Chat != "c2" || all[1].ScopeKey != "2:db,web" {
		t.Errorf("dedup: %+v", all[1])
	}
	if all[2].Omitted != 1 || all[0].Omitted != 0 {
		t.Errorf("omitted counts: %+v", all)
	}
	if all[3].Commands != 1 || !all[3].Answered || all[2].Answered || all[2].Commands != 0 {
		t.Errorf("follow-up: %+v / %+v", all[3], all[2])
	}
	same, _ := c.SentMessages(ctx, HistoryQuery{Scope: HistorySame, ScopeKey: "1:web"})
	if len(same) != 3 {
		t.Fatalf("same scope 1:web: %+v", same)
	}
	webAll, _ := c.SentMessages(ctx, HistoryQuery{Scope: HistoryHost, Host: "web"})
	if len(webAll) != 3 || webAll[0].Chat != "c2" {
		t.Fatalf("host web: %+v", webAll)
	}
	// the one without a time of its own sorts by its conversation's time (c1: t0), after the ones that have one
	if !all[2].At.Equal(t0) {
		t.Errorf("fallback time %v", all[2].At)
	}

	host, _ := c.SentMessages(ctx, HistoryQuery{Scope: HistoryHost, Host: "db"})
	if len(host) != 1 || host[0].Chat != "c2" {
		t.Fatalf("host db: %+v", host)
	}
	chat, _ := c.SentMessages(ctx, HistoryQuery{Scope: HistoryChat, Chat: "c1", Query: "NGINX"})
	if len(chat) != 1 || chat[0].Index != 0 {
		t.Fatalf("chat c1 nginx: %+v", chat)
	}
	lim, _ := c.SentMessages(ctx, HistoryQuery{Limit: 2})
	if len(lim) != 2 {
		t.Fatalf("limit: %d", len(lim))
	}
	if _, err := c.SentMessages(ctx, HistoryQuery{Scope: HistoryChat}); err == nil {
		t.Error("chat scope without a chat")
	}

	ex, err := c.SentExchange(ctx, "c1", 2)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ex)
	if strings.Contains(string(b), "hunter2") {
		t.Fatalf("a secret came back: %s", b)
	}
	if ex.Question != "数据库 password=‹密码已省略› 连不上" || ex.Omitted != 1 || len(ex.Answer) != 3 || ex.Answer[0].Tool != "run_command" || !strings.Contains(ex.Answer[0].Command, "mysql") ||
		ex.Answer[1].Kind != "confirm" || ex.Answer[2].Kind != "text" || strings.Contains(ex.Answer[2].Text, "SSH 密码") {
		t.Fatalf("exchange: %s", b)
	}
	if _, err := c.SentExchange(ctx, "c1", 1); err == nil {
		t.Error("index of an answer accepted")
	}
	if _, err := c.SentExchange(ctx, "nope", 0); err == nil {
		t.Error("unknown chat accepted")
	}
	// hiding takes every copy of the text out; the conversation keeps it
	if err := c.HideSentMessage(ctx, "c2", 0); err != nil {
		t.Fatal(err)
	}
	after, _ := c.SentMessages(ctx, HistoryQuery{})
	for _, it := range after {
		if strings.Contains(it.Text, "nginx") {
			t.Fatalf("hidden text still listed: %+v", it)
		}
	}
	if len(after) != 3 {
		t.Fatalf("after hiding: %+v", after)
	}
	if _, err := c.SentExchange(ctx, "c2", 0); err != nil {
		t.Fatal("the conversation lost the message")
	}
	if err := c.HideSentMessage(ctx, "c1", 1); err == nil {
		t.Error("hiding an answer accepted")
	}
}
