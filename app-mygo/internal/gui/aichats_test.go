package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func waitChatSaved(t *testing.T, a *App, key, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ch, _ := a.Core.Store.LatestAIChat(context.Background(), key)
		if strings.Contains(ch.Body, want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("conversation %q was not saved with %q", key, want)
}

// A conversation about a host is kept: opening the assistant for that host again shows it, another scope starts empty,
// and the settings page lists and searches it.
func TestAssistantConversationsAreKept(t *testing.T) {
	a, _, _ := aiApp(t, say("**nginx** 正常，没有异常。"))
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.askServer("tokyo-web-01")
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	typeAndSend(t, tt, "检查一下 nginx 状态 203.0.113.41")
	pumpUntil(t, a, tt, "answer", func() bool { return !a.ai.busy && len(a.ai.msgs) >= 2 })
	settle(tt)
	shot(t, tt, "ai-markdown-answer")
	key := scopeKey(a.ai.scope)
	waitChatSaved(t, a, key, "没有异常")

	// The strings hidden from the model, and where they are replaced.
	if err := tt.Click("查看被隐藏的敏感信息"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("203.0.113.41") || !tt.HasText("→") || !strings.Contains(strings.Join(tt.Texts(), " "), "不会发给远端的大模型") {
		t.Errorf("hidden strings view: %q", tt.Texts())
	}
	shot(t, tt, "ai-hidden-strings")
	// The hidden-strings view also closes from below it.
	if tt.HasText("查看被隐藏的敏感信息") {
		t.Errorf("the open link stays above the open view: %q", tt.Texts())
	}
	ip, _ := tt.Find("203.0.113.41")
	cl, ok := tt.Find("收起")
	if !ok || cl.Y < ip.Y {
		t.Fatalf("收起 is not below the hidden strings: ip %+v close %+v (%v)", ip, cl, ok)
	}
	if err := tt.Click("收起"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.ai.showHid || !tt.HasText("查看被隐藏的敏感信息") {
		t.Fatal("收起 did not close the hidden strings view")
	}

	a.closeAI()
	a.askServer("tokyo-web-01")
	if a.ai == nil || len(a.ai.msgs) < 2 || a.ai.msgs[0].text != "检查一下 nginx 状态 203.0.113.41" {
		t.Fatalf("the conversation was not brought back: %+v", a.ai)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai.sess != nil })
	a.closeAI()
	a.askServer("fra-db-01")
	if len(a.ai.msgs) != 0 {
		t.Fatal("another host's assistant shows this conversation")
	}
	a.closeAI()

	a.openSettings("助手对话记录")
	settle(tt)
	if !tt.HasText("检查一下 nginx 状态 203.0.113.41") {
		t.Fatalf("the conversation is not listed: %q", tt.Texts())
	}
	shot(t, tt, "ai-chats-page")
	cs := a.chatsPage()
	cs.query = "不存在的词"
	settle(tt)
	if !tt.HasText("没有找到匹配的对话") {
		t.Errorf("search found something: %q", tt.Texts())
	}
	cs.query = "tokyo nginx"
	settle(tt)
	if !tt.HasText("检查一下 nginx 状态 203.0.113.41") {
		t.Errorf("search did not find it: %q", tt.Texts())
	}
}

func TestMarkdownParsing(t *testing.T) {
	src := "# 标题\n\n段落 **粗** 和 `code`\n续行\n\n- 一\n- 二\n  1. 子\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```sh\nls -la\n```\n\n> 引用\n\n---\n"
	var kinds []string
	for _, b := range parseMarkdown(src) {
		kinds = append(kinds, b.kind)
	}
	want := "h p ul ul ol table code quote hr"
	if strings.Join(kinds, " ") != want {
		t.Fatalf("blocks %v, want %s", kinds, want)
	}
	if b := parseMarkdown(src)[1]; b.text != "段落 **粗** 和 `code` 续行" {
		t.Errorf("paragraph %q", b.text)
	}
	// An unfinished fence (the answer is still streaming) is a code block, not an error.
	if b := parseMarkdown("```\nabc"); len(b) != 1 || b[0].kind != "code" || b[0].text != "abc" {
		t.Errorf("open fence: %+v", b)
	}
}

func TestCleanOutput(t *testing.T) {
	in := "10%\r50%\r100%\nok\x1b[32m green\x1b[0m\r\nlast"
	if got := cleanOutput(in); got != "100%\nok green\nlast" {
		t.Errorf("cleanOutput = %q", got)
	}
}
