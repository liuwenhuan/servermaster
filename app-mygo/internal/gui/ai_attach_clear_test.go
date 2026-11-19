package gui

import (
	"context"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// fgCards lists the attachment cards of a conversation with the text of the user message that follows each.
func fgCards(msgs []*aiMsg) (names [][]string, users []string) {
	for i, m := range msgs {
		if m.kind != aiFiles {
			continue
		}
		var ns []string
		for _, f := range m.files {
			ns = append(ns, f.Name)
		}
		names = append(names, ns)
		next := ""
		if i+1 < len(msgs) && msgs[i+1].kind == aiUser {
			next = msgs[i+1].text
		}
		users = append(users, next)
	}
	return
}

func attachStripEmpty(p *aiPanel) bool {
	return p.fx != nil && len(p.fx.atts) == 0 && p.fx.adding == 0
}

// The files above the input belong to the message being written: once it is sent they are on that message and the
// strip is empty again; the next message starts with its own files.
func TestAttachmentStripEmptiesAfterSend(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("收到"), say("又收到"))
	dir, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["notes"], ps["script"])
	pumpUntil(t, a, tt, "chips", func() bool { return len(a.ai.fx.atts) == 2 })
	typeAndSend(t, tt, "看看这两个文件")
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	settle(tt)
	if !attachStripEmpty(a.ai) {
		t.Fatalf("the strip keeps %d files after the message was sent", len(a.ai.fx.atts))
	}
	names, users := fgCards(a.ai.msgs)
	if len(names) != 1 || len(names[0]) != 2 || users[0] != "看看这两个文件" {
		t.Fatalf("cards %v users %v", names, users)
	}
	// A second message with another file: its card holds only that file.
	more := fgTmp(t, dir, "more.txt", "more")
	tt.DropFiles(900, 300, more)
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	typeAndSend(t, tt, "再看这个")
	pumpUntil(t, a, tt, "done2", func() bool { return !a.ai.busy })
	if !attachStripEmpty(a.ai) {
		t.Fatalf("strip after the second message: %+v", a.ai.fx.atts)
	}
	names, users = fgCards(a.ai.msgs)
	if len(names) != 2 || len(names[1]) != 1 || names[1][0] != "more.txt" || users[1] != "再看这个" {
		t.Fatalf("cards %v users %v", names, users)
	}
}

// A file sent earlier and attached again goes on the new message too.
func TestAttachmentSentAgainShowsOnTheNewMessage(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("收到"), say("又收到"))
	_, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["notes"])
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	typeAndSend(t, tt, "第一次")
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	tt.DropFiles(900, 300, ps["notes"])
	pumpUntil(t, a, tt, "chip again", func() bool { return len(a.ai.fx.atts) == 1 })
	typeAndSend(t, tt, "第二次")
	pumpUntil(t, a, tt, "done2", func() bool { return !a.ai.busy })
	if names, _ := fgCards(a.ai.msgs); len(names) != 2 {
		t.Fatalf("cards %v", names)
	}
}

// A new conversation starts with an empty strip, whether the files were sent or only waiting in it.
func TestAttachmentStripEmptyInNewChat(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("收到"), say("好"))
	dir, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["notes"])
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	typeAndSend(t, tt, "第一条")
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	tt.DropFiles(900, 300, fgTmp(t, dir, "waiting.txt", "w")) // attached, never sent
	pumpUntil(t, a, tt, "chip2", func() bool { return len(a.ai.fx.atts) == 1 })
	a.ai.newChat()
	pumpUntil(t, a, tt, "session", func() bool { return a.ai.sess != nil })
	settle(tt)
	if !attachStripEmpty(a.ai) || len(a.ai.fx.kept) != 0 || len(a.ai.msgs) != 0 {
		t.Fatalf("new chat: strip %+v kept %+v msgs %d", a.ai.fx.atts, a.ai.fx.kept, len(a.ai.msgs))
	}
	typeAndSend(t, tt, "第二条")
	pumpUntil(t, a, tt, "done2", func() bool { return !a.ai.busy })
	if names, _ := fgCards(a.ai.msgs); len(names) != 0 {
		t.Errorf("an old file came along: %v", names)
	}
}

// Reopening a stored conversation shows the files on the messages they were sent with and leaves the strip empty.
func TestAttachmentsReopenOnTheirMessagesStripEmpty(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("收到"), say("好"))
	_, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["notes"], ps["script"])
	pumpUntil(t, a, tt, "chips", func() bool { return len(a.ai.fx.atts) == 2 })
	typeAndSend(t, tt, "第一条带文件")
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	typeAndSend(t, tt, "第二条没有文件")
	pumpUntil(t, a, tt, "done2", func() bool { return !a.ai.busy })
	chatID := a.ai.chatID
	waitChatSaved(t, a, scopeKey(a.ai.scope), "第二条没有文件")
	a.closeAI()
	settle(tt)
	a.nextChat = chatID
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	pumpUntil(t, a, tt, "restored", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	if !attachStripEmpty(a.ai) {
		t.Fatalf("a reopened conversation fills the strip: %+v", a.ai.fx.atts)
	}
	names, users := fgCards(a.ai.msgs)
	if len(names) != 1 || len(names[0]) != 2 || users[0] != "第一条带文件" {
		t.Fatalf("cards %v users %v", names, users)
	}
	if !tt.HasText("notes.txt") || !tt.HasText("deploy.sh") {
		t.Errorf("the files are not on screen: %q", tt.Texts())
	}
	// The settings page's read-only view of the same conversation has them as well.
	ch, err := a.Core.Store.AIChatByID(context.Background(), chatID)
	if err != nil {
		t.Fatal(err)
	}
	cs := &chatsState{}
	cs.openChat(ch)
	if names, users = fgCards(cs.recs); len(names) != 1 || len(names[0]) != 2 || users[0] != "第一条带文件" {
		t.Fatalf("stored cards %v users %v", names, users)
	}
}
