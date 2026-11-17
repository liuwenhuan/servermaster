package gui

import (
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
)

// The history of sent messages (core.SentMessages) reads the stored conversations by these kinds.
func TestChatKindsMatchCore(t *testing.T) {
	if int(aiUser) != core.ChatKindUser || int(aiText) != core.ChatKindText || int(aiTool) != core.ChatKindTool ||
		int(aiConfirm) != core.ChatKindConfirm || int(aiErr) != core.ChatKindErr {
		t.Fatal("aiMsgKind and core.ChatKind* differ: the history of sent messages would misread the stored conversations")
	}
	r := toRec(&aiMsg{kind: aiUser, text: "x"})
	if r.At != 0 {
		t.Fatal("a message without a time must not get one")
	}
}
