package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/llm"
)

// picModel answers with text, a picture and more text.
type picModel struct{ last []llm.Message }

func (m *picModel) Stream(ctx context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	m.last = msgs
	onDelta(llm.Delta{Content: "图如下："})
	onDelta(llm.Delta{Images: []llm.Image{{MIME: "image/png", Data: []byte("\x89PNG\r\n\x1a\nxx")}}})
	onDelta(llm.Delta{Content: "完毕"})
	return llm.Message{Role: "assistant", Content: "图如下：完毕"}, nil
}

func TestModelPicturesReachTheInterface(t *testing.T) {
	m := &picModel{}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: m, Executor: newFakeExec(loadFixture(t), &scenario{})})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for ev := range s.Turn(context.Background(), "画个图") {
		if ev.Kind != EvDelta {
			continue
		}
		if len(ev.Images) > 0 {
			order = append(order, "IMG")
		}
		if ev.Text != "" {
			order = append(order, ev.Text)
		}
	}
	if got := strings.Join(order, "|"); got != "图如下：|IMG|完毕" {
		t.Fatalf("events %q", got)
	}
}
