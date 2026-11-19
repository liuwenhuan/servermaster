package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// What a conversation keeps of the files of a message goes through the store and comes back on the same message:
// name, size, kind and hash of each file, in order, and the bytes of a picture from the store's picture table.
func TestAttachmentsStoreRoundTrip(t *testing.T) {
	a, _, _ := aiApp(t)
	sc := assistant.Scope{Kind: assistant.ScopeAll}
	p := &aiPanel{scope: sc, app: a}
	um := &aiMsg{kind: aiUser, text: "看这两个文件"}
	um.imgs = []*chatImg{{ID: "img1", Name: "shot.png", MIME: "image/png", W: 4, H: 3, data: []byte("PNGDATA")}}
	p.msgs = []*aiMsg{
		{kind: aiFiles, files: []fgAttachment{
			{ID: "f1", Name: "notes.txt", Path: "/tmp/notes.txt", Size: 18, SHA256: "abc123", Kind: fgText},
			{ID: "f2", Name: "shot.png", Path: "/tmp/shot.png", Size: 2048, SHA256: "def456", Kind: fgImage},
		}},
		um,
		{kind: aiText, text: "好的"},
		{kind: aiUser, text: "没有文件"},
	}
	p.persist()
	waitChatSaved(t, a, scopeKey(sc), "没有文件")
	ch, err := a.Core.Store.LatestAIChat(context.Background(), scopeKey(sc))
	if err != nil {
		t.Fatal(err)
	}
	waitImagesSaved(t, a, ch.ID)
	cs := &chatsState{}
	cs.openChat(ch)
	fillChatImages(a.Core.Store, ch.ID, cs.recs)
	if len(cs.recs) != 4 || cs.recs[0].kind != aiFiles || cs.recs[1].kind != aiUser || cs.recs[3].kind != aiUser {
		t.Fatalf("messages %+v", cs.recs)
	}
	fs := cs.recs[0].files
	if len(fs) != 2 || fs[0].Name != "notes.txt" || fs[0].Size != 18 || fs[0].SHA256 != "abc123" || fs[1].Kind != fgImage || fs[1].Size != 2048 {
		t.Fatalf("files %+v", fs)
	}
	if len(cs.recs[1].imgs) != 1 || string(cs.recs[1].imgs[0].data) != "PNGDATA" || cs.recs[1].imgs[0].Name != "shot.png" {
		t.Fatalf("pictures %+v", cs.recs[1].imgs)
	}
	if len(cs.recs[3].files) != 0 || len(cs.recs[3].imgs) != 0 {
		t.Errorf("the message without files got some")
	}
	if ch.Search == "" || !strings.Contains(ch.Search, "notes.txt") || !strings.Contains(ch.Search, "shot.png") {
		t.Errorf("the file names are not searchable: %q", ch.Search)
	}
}

func waitImagesSaved(t *testing.T, a *App, chat string) {
	t.Helper()
	for i := 0; i < 250; i++ {
		if got, err := a.Core.Store.AIChatImages(context.Background(), chat); err == nil && len(got) > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the pictures were not saved")
}
