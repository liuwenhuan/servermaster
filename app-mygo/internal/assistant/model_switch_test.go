package assistant

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// seenModel answers every call with its name and keeps what it was sent.
type seenModel struct {
	name string
	mu   sync.Mutex
	sent [][]llm.Message
}

func (m *seenModel) Stream(_ context.Context, msgs []llm.Message, _ []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	m.mu.Lock()
	m.sent = append(m.sent, msgs)
	m.mu.Unlock()
	onDelta(llm.Delta{Content: "from " + m.name})
	return llm.Message{Role: "assistant", Content: "from " + m.name}, nil
}

func (m *seenModel) calls() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.sent) }

func TestSetModelNextTurnKeepsContext(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, b := &seenModel{name: "A"}, &seenModel{name: "B"}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: a, Executor: newFakeExec(loadFixture(t), &scenario{}), Store: st})
	if err != nil {
		t.Fatal(err)
	}
	drive(t, s, "第一个问题", true, "")
	if err := s.SetModel(ModelChoice{Model: b, Name: "model-b", ProviderID: "pb"}); err != nil {
		t.Fatal(err)
	}
	if a.calls() != 1 || b.calls() != 0 {
		t.Fatalf("calls before the next turn: A %d B %d", a.calls(), b.calls())
	}
	drive(t, s, "第二个问题", true, "")
	if a.calls() != 1 || b.calls() != 1 {
		t.Fatalf("the next turn must use B: A %d B %d", a.calls(), b.calls())
	}
	var all strings.Builder
	for _, m := range b.sent[0] {
		all.WriteString(m.Role + ":" + m.Content + "\n")
	}
	for _, w := range []string{"第一个问题", "from A", "第二个问题"} {
		if !strings.Contains(all.String(), w) {
			t.Errorf("B was not given %q:\n%s", w, all.String())
		}
	}
	if s.ModelName() != "model-b" {
		t.Errorf("ModelName %q", s.ModelName())
	}
	rows, err := st.ChatMessages(context.Background(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.Role == "system" && strings.Contains(r.Content, "model switched to model-b") && strings.Contains(r.ToolJSON, `"provider":"pb"`) {
			found = true
		}
	}
	if !found {
		t.Error("the switch is not in the audit trail")
	}
}

func TestSetModelTrustedToUntrustedRefused(t *testing.T) {
	a, b := &seenModel{name: "A"}, &seenModel{name: "B"}
	fx := loadFixture(t)
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: a, Executor: newFakeExec(fx, &scenario{}), Trusted: true})
	if err != nil {
		t.Fatal(err)
	}
	// before anything was said it is allowed (nothing unredacted to leak)
	if err := s.SetModel(ModelChoice{Model: b, Name: "b"}); err != nil {
		t.Fatalf("switch of an empty conversation: %v", err)
	}
	s2, _ := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: a, Executor: newFakeExec(fx, &scenario{}), Trusted: true})
	drive(t, s2, "fra-db-01 的密码是 hunter2-Pr0d!", true, "")
	if err := s2.SetModel(ModelChoice{Model: b, Name: "b"}); err == nil {
		t.Fatal("a trusted conversation switched to an untrusted model")
	}
	if err := s2.SetModel(ModelChoice{Model: b, Name: "b", Trusted: true}); err != nil {
		t.Fatalf("trusted to trusted: %v", err)
	}
	// untrusted to trusted is fine; what follows is no longer redacted
	s3, _ := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: a, Executor: newFakeExec(fx, &scenario{})})
	drive(t, s3, "看看 203.0.113.41", true, "")
	if err := s3.SetModel(ModelChoice{Model: b, Name: "b", Trusted: true}); err != nil {
		t.Fatal(err)
	}
	drive(t, s3, "再看 203.0.113.41", true, "")
	var got strings.Builder
	for _, m := range b.sent[len(b.sent)-1] {
		got.WriteString(m.Content + "\n")
	}
	if !strings.Contains(got.String(), "‹") || !strings.Contains(got.String(), "再看 203.0.113.41") {
		t.Errorf("after the switch: earlier text stays redacted, new text is not:\n%s", got.String())
	}
}
