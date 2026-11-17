package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// TestAssistantRealEngine runs the real assistant package, Core-backed executor and keychain against a
// local OpenAI-compatible server: a read-only tool call, then an answer. The server records what it was sent.
func TestAssistantRealEngine(t *testing.T) {
	a := fixture(t)
	var mu sync.Mutex
	var bodies []string
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		auth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(v any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		if n == 1 {
			send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "id": "c1", "type": "function", "function": map[string]any{"name": "list_servers", "arguments": "{}"}}}}}}})
			send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "tool_calls"}}})
		} else {
			send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "这台机器看起来正常。"}}}})
			send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "stop"}}})
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	if _, err := a.Core.SaveProvider(context.Background(), store.Provider{Name: "测试云端", BaseURL: srv.URL, Model: "m1"}, "sk-real-key"); err != nil {
		t.Fatal(err)
	}

	a.openAssistant(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{"tokyo-web-01"}})
	tt := ui.NewTester(a.View, 1100, 720)
	pumpUntil(t, a, tt, "session", func() bool { return a.ai.sess != nil || a.ai.setupErr != "" })
	if a.ai.setupErr != "" {
		t.Fatal(a.ai.setupErr)
	}
	settle(tt)
	if !tt.HasText("仅 tokyo-web-01") || !tt.HasText("已脱敏") {
		t.Fatalf("header: %q", tt.Texts())
	}
	a.ai.send("看看这台机器")
	pumpUntil(t, a, tt, "answer", func() bool { return !a.ai.busy })
	settle(tt)
	if !tt.HasText("这台机器看起来正常。") {
		t.Fatalf("no answer: %q", tt.Texts())
	}
	mu.Lock()
	all := strings.Join(bodies, "\n")
	gotAuth := auth
	mu.Unlock()
	if gotAuth != "Bearer sk-real-key" {
		t.Fatalf("key from keychain not used: %q", gotAuth)
	}
	if len(bodies) != 2 || strings.Contains(all, "127.0.0.1") {
		t.Fatalf("model saw %d requests, real IP leaked: %v", len(bodies), strings.Contains(all, "127.0.0.1"))
	}
	if len(a.ai.sess.Sent()) == 0 {
		t.Fatal("nothing audited")
	}
	shot(t, tt, "ai-real-engine")
}
