package gui

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// flakyModel fails the first calls with a network error, then answers.
type flakyModel struct {
	mu    sync.Mutex
	fails int
	seen  [][]llm.Message
}

func (m *flakyModel) Stream(ctx context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seen = append(m.seen, append([]llm.Message(nil), msgs...))
	if m.fails > 0 {
		m.fails--
		return llm.Message{}, errors.New(`Post "https://api.deepseek.com/v1/chat/completions": net/http: TLS handshake timeout`)
	}
	onDelta(llm.Delta{Content: "好的，已经处理。"})
	return llm.Message{Role: "assistant", Content: "好的，已经处理。"}, nil
}

// A network error in the assistant shows a retry button; it asks the model again on the same history (the user's
// message is not sent twice), and a second failure shows the button again.
func TestAssistantNetworkErrorCanBeRetried(t *testing.T) {
	a := fixture(t)
	m := &flakyModel{fails: 2}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		s, err := assistant.New(ctx, assistant.Config{Scope: sc, Model: m, Executor: guiExec{a}, Terminal: term})
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	tt := ui.NewTesterWith(a.View, 1100, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	typeAndSend(t, tt, "看一下状态")
	pumpUntil(t, a, tt, "error", func() bool { l := a.ai.last(); return l != nil && l.kind == aiErr && !a.ai.busy })
	settle(tt)
	if !tt.HasText("TLS handshake timeout") && !tt.HasText(a.ai.last().text) {
		t.Fatalf("the error is not shown: %q", tt.Texts())
	}
	if !tt.HasText("重试") {
		t.Fatalf("no retry button: %q", tt.Texts())
	}
	shot(t, tt, "ai-error-retry")

	// First retry fails again: the card comes back with its button.
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "second error", func() bool { l := a.ai.last(); return l != nil && l.kind == aiErr && !a.ai.busy && len(m.seen) == 2 })
	settle(tt)
	if !tt.HasText("重试") {
		t.Fatalf("no retry button after a second failure: %q", tt.Texts())
	}
	// Second retry succeeds.
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "answer", func() bool { l := a.ai.last(); return l != nil && l.kind == aiText && !a.ai.busy })
	settle(tt)
	if !tt.HasText("好的，已经处理。") || tt.HasText("重试") {
		t.Fatalf("after the answer: %q", tt.Texts())
	}
	for _, msg := range a.ai.msgs {
		if msg.kind == aiErr {
			t.Errorf("an error card is left after the retry succeeded")
		}
	}
	// The user's message went to the model once in each request, and only once in the history.
	if len(m.seen) != 3 {
		t.Fatalf("model calls: %d", len(m.seen))
	}
	for i, msgs := range m.seen {
		n := 0
		for _, x := range msgs {
			if x.Role == "user" {
				n++
			}
		}
		if n != 1 {
			t.Errorf("request %d has %d user messages", i, n)
		}
	}
}
