package gui

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// A long saved conversation opened from 设置 › 助手对话记录 scrolls with the wheel.
func TestAIChatDetailScrolls(t *testing.T) {
	a, _, _ := aiApp(t, say("ok"))
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	var msgs []*aiMsg
	for i := range 40 {
		msgs = append(msgs, &aiMsg{kind: aiUser, text: fmt.Sprintf("问题 %02d", i)}, &aiMsg{kind: aiText, text: fmt.Sprintf("回答 %02d\n第二行\n第三行", i)})
	}
	a.openSettings("助手对话记录")
	settle(tt)
	cs := a.chatsPage()
	ch := store.AIChat{ID: "long", Title: "很长的对话"}
	cs.open, cs.recs = &ch, msgs
	settle(tt)
	r0, ok := tt.Find("问题 00")
	if !ok {
		t.Fatalf("no first message: %q", tt.Texts())
	}
	for range 10 {
		tt.Wheel(700, 400, 0, 400)
		tt.Frame()
	}
	settle(tt)
	r1, _ := tt.Find("问题 00")
	last, ok := tt.Find("问题 39")
	if r1.Y >= r0.Y || !ok || last.Y > 720 {
		t.Fatalf("the conversation did not scroll: first %v -> %v, last %+v (%v)", r0.Y, r1.Y, last, ok)
	}
}

// The history panel (Ctrl+R) with many messages scrolls with the wheel down to the oldest.
func TestAIHistPanelScrolls(t *testing.T) {
	a, _, _ := aiApp(t, say("ok"))
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.askServer("tokyo-web-01")
	settle(tt)
	p := a.ai
	p.openHist()
	settle(tt)
	var items []core.SentItem
	for i := range 40 {
		items = append(items, core.SentItem{Chat: "c", Index: i, Text: fmt.Sprintf("历史消息 %02d", i), At: time.Now()})
	}
	p.hist.items, p.hist.loaded = items, p.hist.tab+"\x00"+p.hist.query
	settle(tt)
	first, ok := tt.Find("历史消息 00")
	if !ok {
		t.Fatalf("no history rows: %q", tt.Texts())
	}
	for range 15 {
		tt.Wheel(first.X+20, first.Y+10, 0, 400)
		tt.Frame()
	}
	settle(tt)
	last, ok := tt.Find("历史消息 39")
	if !ok || last.H == 0 {
		t.Fatalf("the history panel did not scroll to the oldest: %+v (%v)", last, ok)
	}
}

// ↓ in the search field still brings a selection below the fold into view.
func TestAIHistPanelKeyboardReveals(t *testing.T) {
	a, _, _ := aiApp(t, say("ok"))
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.askServer("tokyo-web-01")
	settle(tt)
	p := a.ai
	p.openHist()
	settle(tt)
	var items []core.SentItem
	for i := range 40 {
		items = append(items, core.SentItem{Chat: "c", Index: i, Text: fmt.Sprintf("历史消息 %02d", i), At: time.Now()})
	}
	p.hist.items, p.hist.loaded = items, p.hist.tab+"\x00"+p.hist.query
	settle(tt)
	for range 20 {
		p.histKey(ui.TextKey{Key: ui.KeyDown})
		tt.Frame()
	}
	settle(tt)
	if r, ok := tt.Find("历史消息 20"); !ok || r.H == 0 {
		t.Fatalf("the selected row was not scrolled into view: %+v (%v)", r, ok)
	}
}

// A long conversation in the assistant panel scrolls up to its start and back down with the wheel.
func TestAIPanelLongConversationScrolls(t *testing.T) {
	a, _, _ := aiApp(t, say("ok"))
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.askServer("tokyo-web-01")
	settle(tt)
	for i := range 40 {
		a.ai.msgs = append(a.ai.msgs, &aiMsg{kind: aiUser, text: fmt.Sprintf("问题 %02d", i)}, &aiMsg{kind: aiText, text: fmt.Sprintf("回答 %02d\n\n第二段\n\n第三段", i)})
	}
	settle(tt)
	r, ok := tt.Find("问题 39")
	if !ok {
		t.Fatalf("no messages: %q", tt.Texts())
	}
	x, y := r.X, float32(300)
	for range 30 {
		tt.Wheel(x, y, 0, -400)
		tt.Frame()
	}
	settle(tt)
	if r, ok := tt.Find("问题 00"); !ok || r.H == 0 {
		t.Fatalf("could not scroll up to the first message: %+v (%v)", r, ok)
	}
	for range 30 {
		tt.Wheel(x, y, 0, 400)
		tt.Frame()
	}
	settle(tt)
	if r, ok := tt.Find("问题 39"); !ok || r.H == 0 {
		t.Fatalf("could not scroll back down to the last message: %+v (%v)", r, ok)
	}
}
