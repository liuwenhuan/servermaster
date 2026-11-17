package gui

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// The assistant asks for a password in a private box in the chat; what is typed reaches the action, not the model.
func TestAssistantAsksForASecretInTheChat(t *testing.T) {
	a := fixture(t)
	var got actions.Args
	reg := actions.New(&actions.Env{}, actions.Action{Domain: "server", Op: "add", Summary: "Add a server", Risk: risk.Medium,
		Params:   []actions.Param{{Name: "alias", Type: actions.String, Required: true}, {Name: "password", Type: actions.Secret}},
		Describe: func(x actions.Args) string { return "新增服务器 " + x.Str("alias") },
		Run: func(_ context.Context, _ *actions.Env, x actions.Args) (actions.Result, error) {
			got = x
			return actions.Result{Summary: "ok"}, nil
		}})
	m := &scriptModel{steps: []func([]llm.Message) llm.Message{
		call("c1", "ask_secret", map[string]any{"prompt": "web-9 的 SSH 密码"}, ""),
		call("c2", "server", map[string]any{"op": "add", "alias": "web-9", "password": "‹SECRET_1›"}, ""),
		say("已新增 web-9。"),
	}}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		s, err := assistant.New(ctx, assistant.Config{Scope: sc, Model: m, Executor: guiExec{a}, Terminal: term, Actions: reg})
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	typeAndSend(t, tt, "新增服务器 web-9")
	pumpUntil(t, a, tt, "secret card", func() bool { m := a.ai.last(); return m != nil && m.kind == aiSecret })
	settle(tt)
	if !tt.HasText("助手需要一个密码或密钥") || !tt.HasText("web-9 的 SSH 密码") {
		t.Fatalf("no secret card: %q", tt.Texts())
	}
	shot(t, tt, "ai-secret-card")
	tt.Type("p@ss-real-123")
	if err := tt.Click("确定"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	if !tt.HasText("将要进行的修改：") || !tt.HasText("新增服务器 web-9") {
		t.Fatalf("confirm text: %q", tt.Texts())
	}
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	if got.Str("password") != "p@ss-real-123" || got.Str("alias") != "web-9" {
		t.Fatalf("the action got %v", got)
	}
	for _, msgs := range m.seen {
		for _, msg := range msgs {
			if strings.Contains(msg.Content, "p@ss-real-123") || strings.Contains(msg.Content, "real-123") {
				t.Fatalf("the model saw the secret: %q", msg.Content)
			}
		}
	}
	for _, msg := range a.ai.msgs {
		if strings.Contains(msg.text, "p@ss-real-123") || strings.Contains(msg.secret, "real-123") {
			t.Fatalf("the secret stayed in the conversation: %+v", msg)
		}
	}
}
