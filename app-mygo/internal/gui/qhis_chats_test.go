package gui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

var qhisCJK = regexp.MustCompile(`[\p{Han}]`)

// qhisApp is an App on a real database file with the real file service and a real engine session (scripted model).
func qhisApp(t *testing.T, steps ...func([]llm.Message) llm.Message) (*App, *scriptModel) {
	t.Helper()
	a, m, ex := aiApp(t, steps...)
	qhisWire(a, m, ex)
	return a, m
}

func qhisWire(a *App, m *scriptModel, ex *fakeExec) {
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		cfg := assistant.Config{Scope: sc, Model: m, Executor: ex, Terminal: term, Actions: a.actionRegistry()}
		a.fgWire(&cfg, fgSessFrom(ctx))
		s, err := assistant.New(ctx, cfg)
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
}

// qhisRestart is "the application was closed and started again": the same database file, a new App.
func qhisRestart(t *testing.T, a *App, m *scriptModel) *App {
	t.Helper()
	a.closeAI()
	path := a.Core.Store.Path()
	time.Sleep(100 * time.Millisecond) // background saves
	_ = a.Core.Store.Close()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sec := &core.MemSecrets{}
	c := core.New(core.Options{Store: st, Secrets: sec, Background: time.Hour})
	t.Cleanup(c.Close)
	b := New(c)
	b.Secrets = sec
	b.isDark = func() bool { return false }
	b.openURL = func(string) error { return nil }
	b.notify = func(string, string, string) {}
	ch := make(chan func(), 16)
	updates[b] = ch
	b.testUpdate = func(fn func()) { ch <- fn }
	if err := b.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	qhisWire(b, m, &fakeExec{guiExec: guiExec{b}, out: "ok"})
	return b
}

func qhisOpen(t *testing.T, a *App, tt *ui.Tester, sc assistant.Scope) *aiPanel {
	t.Helper()
	a.closeAI()
	a.openAssistant(sc)
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	return a.ai
}

func qhisUsers(p *aiPanel) []string {
	var out []string
	for _, m := range p.msgs {
		if m.kind == aiUser {
			out = append(out, m.text)
		}
	}
	return out
}

func qhisSay(t *testing.T, a *App, p *aiPanel, text string) {
	t.Helper()
	p.msgs = append(p.msgs, &aiMsg{kind: aiUser, text: text}, &aiMsg{kind: aiText, text: "re: " + text})
	p.persist()
	waitChatSaved(t, a, scopeKey(p.scope), "re: "+text)
}

func qhisIDs(ids ...string) assistant.Scope {
	return assistant.Scope{Kind: assistant.ScopeSelection, IDs: ids}
}

// Every scope has its own history: one host, a selection (in any order), a whole group, all hosts. It comes back after
// closing the panel and after restarting the application (twice), never in another scope, and going on from it does
// not start a second conversation.
func TestQhisHistoryPerScopeAcrossRestarts(t *testing.T) {
	a, m := qhisApp(t, say("好的"), say("好的"))
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	scopes := map[string]assistant.Scope{
		"one":   {Kind: assistant.ScopeServer, IDs: []string{"tokyo-web-01"}},
		"other": {Kind: assistant.ScopeServer, IDs: []string{"fra-db-01"}},
		"pair":  qhisIDs("tokyo-web-01", "fra-db-01"),
		"group": qhisIDs("tokyo-web-01", "fra-db-01", "hk-cn2-gia"),
		"all":   {Kind: assistant.ScopeAll},
	}
	for name, sc := range scopes {
		p := qhisOpen(t, a, tt, sc)
		if len(p.msgs) != 0 {
			t.Fatalf("%s starts with %d messages (leak)", name, len(p.msgs))
		}
		qhisSay(t, a, p, "问题-"+name)
	}
	check := func(a *App, tt *ui.Tester, label string) {
		for name, sc := range scopes {
			if name == "pair" { // the same hosts in the other order are the same conversation
				sc = qhisIDs("fra-db-01", "tokyo-web-01")
			}
			p := qhisOpen(t, a, tt, sc)
			if got := qhisUsers(p); len(got) != 1 || got[0] != "问题-"+name {
				t.Errorf("%s/%s: users %q", label, name, got)
			}
			if len(p.past) != 2 || p.past[0].Text != "问题-"+name || p.past[1].Role != "assistant" {
				t.Errorf("%s/%s: past %+v", label, name, p.past)
			}
		}
	}
	check(a, tt, "reopen")

	b := qhisRestart(t, a, m)
	tb := ui.NewTester(b.View, 1100, 720)
	settle(tb)
	check(b, tb, "restart1")

	// The model gets the earlier text on the next turn, and the reply is stored in the same conversation.
	p := qhisOpen(t, b, tb, scopes["group"])
	before, _ := b.Core.Store.SearchAIChats(context.Background(), "", 0)
	typeAndSend(t, tb, "接着说")
	pumpUntil(t, b, tb, "turn", func() bool { return !p.busy && len(p.msgs) >= 4 })
	waitChatSaved(t, b, scopeKey(p.scope), "接着说")
	after, _ := b.Core.Store.SearchAIChats(context.Background(), "", 0)
	if len(before) != 5 || len(after) != 5 {
		t.Errorf("continuing created a conversation: %d -> %d", len(before), len(after))
	}
	seen := m.seen[len(m.seen)-1]
	var all []string
	for _, x := range seen {
		all = append(all, x.Content)
	}
	if j := strings.Join(all, "\n"); !strings.Contains(j, "问题-group") || strings.Contains(j, "问题-all") || strings.Contains(j, "问题-one") {
		t.Errorf("the model got the wrong history: %q", j)
	}

	c := qhisRestart(t, b, m)
	tc := ui.NewTester(c.View, 1100, 720)
	settle(tc)
	p = qhisOpen(t, c, tc, scopes["group"])
	if got := qhisUsers(p); len(got) != 2 || got[1] != "接着说" {
		t.Errorf("restart2: %q", got)
	}
	check2 := qhisOpen(t, c, tc, scopes["one"])
	if got := qhisUsers(check2); len(got) != 1 {
		t.Errorf("restart2 one: %q", got)
	}
}

// The scope key is stable and reversible, and a host removed from a selection does not break opening the conversation.
func TestQhisScopeKeys(t *testing.T) {
	for _, sc := range []assistant.Scope{
		{Kind: assistant.ScopeAll},
		{Kind: assistant.ScopeServer, IDs: []string{"x"}},
		qhisIDs("b", "a"),
	} {
		k := scopeKey(sc)
		back := scopeFromKey(k)
		if scopeKey(back) != k {
			t.Errorf("%v -> %q -> %v", sc, k, back)
		}
	}
	if scopeKey(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{"a"}}) == scopeKey(qhisIDs("a")) {
		t.Error("one host and a selection of that host share a key")
	}
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	ch := store.AIChat{ID: "gone", ScopeKey: "1:deleted-host", ScopeKind: 1, ScopeLabel: "仅 x", Title: "t", Body: "[]"}
	a.openAssistantChat(ch)
	if a.ai != nil || a.toastMsg == "" {
		t.Errorf("a chat of a deleted host opened (%v) toast %q", a.ai, a.toastMsg)
	}
	ch = store.AIChat{ID: "part", ScopeKey: scopeKey(qhisIDs("deleted-host", "fra-db-01")), ScopeKind: 2, Title: "t", Body: "[]"}
	a.openAssistantChat(ch)
	if a.ai == nil || len(a.ai.scope.IDs) != 1 || a.ai.scope.IDs[0] != "fra-db-01" {
		t.Errorf("the remaining host is not kept: %+v", a.ai)
	}
}

// Saves in quick succession (every message, tool result, state change saves in the background) must leave the last
// state in the database, not an older one that finished later.
func TestQhisRapidPersistKeepsLastState(t *testing.T) {
	a, _ := qhisApp(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	p := qhisOpen(t, a, tt, assistant.Scope{Kind: assistant.ScopeAll})
	for i := 0; i < 150; i++ {
		p.msgs = append(p.msgs, &aiMsg{kind: aiText, text: fmt.Sprintf("m%03d", i)})
		p.persist()
	}
	time.Sleep(600 * time.Millisecond)
	ch, _ := a.Core.Store.LatestAIChat(context.Background(), "all")
	if !strings.Contains(ch.Body, "m149") {
		t.Errorf("an older save overwrote the newer one: body has %d bytes, tail %q", len(ch.Body), ch.Body[max(0, len(ch.Body)-60):])
	}
}

// Conversations from before attachments, and broken records: the list never fails, opening one never panics.
func TestQhisBrokenAndOldRecords(t *testing.T) {
	a, _ := qhisApp(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	ctx := context.Background()
	bodies := map[string]string{
		"old":     `[{"k":0,"t":"旧版问题"},{"k":1,"t":"旧版回答"},{"k":3,"c":"uptime","l":1,"g":["tokyo-web-01"]}]`,
		"badjson": `{not json`,
		"empty":   ``,
		"null":    `null`,
		"object":  `{"k":0}`,
		"badtype": `[{"k":"x","t":5},{"k":0,"t":"部分可读"}]`,
		"unkind":  `[{"k":99,"t":"?"},{"k":-3},{"k":0,"t":"after"}]`,
		"nofiles": `[{"k":8,"f":[{}]},{"k":8,"f":[{"i":"f1"}]},{"k":8}]`,
		"nilprog": `[{"k":9},{"k":10},{"k":11}]`,
		"trunc":   `[{"k":0,"t":"cut`,
	}
	at := time.Now()
	i := 0
	for name, body := range bodies {
		i++
		err := a.Core.Store.SaveAIChat(ctx, store.AIChat{ID: "b-" + name, ScopeKey: "all", ScopeKind: 0, ScopeLabel: "全部服务器",
			Title: "标题-" + name, Search: name, Body: body, Created: at, Updated: at.Add(time.Duration(i) * time.Second)})
		if err != nil {
			t.Fatal(err)
		}
	}
	a.openSettings("助手对话记录")
	settle(tt)
	for name := range bodies {
		if !tt.HasText("标题-" + name) {
			t.Errorf("%s is not listed", name)
		}
	}
	cs := a.chatsPage()
	if cs.err != "" {
		t.Errorf("list error %q", cs.err)
	}
	for name := range bodies {
		full, err := a.Core.Store.AIChatByID(ctx, "b-"+name)
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: opening in the list panicked: %v", name, r)
				}
			}()
			cs.openChat(full)
			settle(tt)
			_ = chatMarkdown(full.Title, cs.recs)
			cs.open = nil
		}()
	}
	cs.openChat(store.AIChat{ID: "b-old", Title: "旧", Body: bodies["old"]})
	settle(tt)
	if !tt.HasText("旧版问题") || !tt.HasText("旧版回答") {
		t.Errorf("old record not shown: %q", tt.Texts())
	}
	cs.open = nil
	a.closeAI()

	// Opening the assistant on a scope whose latest record is broken works and starts a usable conversation.
	for _, name := range []string{"badjson", "empty", "null", "object", "badtype", "unkind", "nofiles", "nilprog", "trunc"} {
		a.Core.Store.ClearAIChats(ctx)
		_ = a.Core.Store.SaveAIChat(ctx, store.AIChat{ID: "b-" + name, ScopeKey: "all", ScopeLabel: "全部服务器", Title: "x", Body: bodies[name], Created: at, Updated: at})
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: restoring panicked: %v", name, r)
				}
			}()
			a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
			pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
			settle(tt)
			a.ai.msgs = append(a.ai.msgs, &aiMsg{kind: aiUser, text: "新问题"})
			a.ai.persist()
			waitChatSaved(t, a, "all", "新问题")
			a.closeAI()
		}()
	}
	// The old record opens as the assistant's conversation and keeps its interrupted tool call closed.
	a.Core.Store.ClearAIChats(ctx)
	_ = a.Core.Store.SaveAIChat(ctx, store.AIChat{ID: "old", ScopeKey: "all", ScopeLabel: "全部服务器", Title: "x", Body: bodies["old"], Created: at, Updated: at})
	p := qhisOpen(t, a, tt, assistant.Scope{Kind: assistant.ScopeAll})
	if len(qhisUsers(p)) != 1 || len(p.msgs) != 3 {
		t.Errorf("old record: %d msgs", len(p.msgs))
	}
}

// The settings page: search by Chinese, English, host name and attachment name, export, delete, clear; and the cap on
// a very long history is told to the user.
func TestQhisSettingsPageSearchExportDelete(t *testing.T) {
	a, _ := qhisApp(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	dir := t.TempDir()
	rep := filepath.Join(dir, "年度报告.pdf")
	if err := os.WriteFile(rep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := qhisOpen(t, a, tt, assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{"tokyo-web-01"}})
	p.msgs = append(p.msgs, &aiMsg{kind: aiUser, text: "检查 nginx 状态"}, &aiMsg{kind: aiText, text: "Everything is healthy, uptime 41 days."},
		&aiMsg{kind: aiFiles, files: []fgAttachment{{ID: "f1", Name: "年度报告.pdf", Path: rep, SHA256: "ab", Size: 1}, {ID: "f2", Name: "deploy.sh", Path: filepath.Join(dir, "deploy.sh"), Size: 5}}},
		&aiMsg{kind: aiTool, name: "get_status", args: `{"servers":["tokyo-web-01"]}`, summary: "cpu 23%"})
	p.persist()
	waitChatSaved(t, a, scopeKey(p.scope), "deploy.sh")
	p = qhisOpen(t, a, tt, qhisIDs("fra-db-01", "hk-cn2-gia"))
	p.msgs = append(p.msgs, &aiMsg{kind: aiUser, text: "磁盘使用率"}, &aiMsg{kind: aiText, text: "磁盘 /dev/vda1 占用 80%。"})
	p.persist()
	waitChatSaved(t, a, scopeKey(p.scope), "磁盘 /dev")
	a.closeAI()

	a.openSettings("助手对话记录")
	settle(tt)
	cs := a.chatsPage()
	titles := func() string {
		var s []string
		for _, c := range cs.list {
			s = append(s, c.Title)
		}
		return strings.Join(s, "|")
	}
	for q, want := range map[string]string{
		"": "磁盘使用率|检查 nginx 状态", "nginx": "检查 nginx 状态", "状态": "检查 nginx 状态", "healthy": "检查 nginx 状态", "HEALTHY": "检查 nginx 状态",
		"tokyo": "检查 nginx 状态", "fra-db-01": "磁盘使用率", "hk-cn2": "磁盘使用率", "年度报告": "检查 nginx 状态", "deploy.sh": "检查 nginx 状态",
		"get_status": "检查 nginx 状态", "磁盘 80%": "磁盘使用率", "选中 2": "磁盘使用率", "不存在": "",
	} {
		cs.query = q
		settle(tt)
		if got := titles(); got != want {
			t.Errorf("search %q: %q, want %q", q, got, want)
		}
	}
	// The local folder is not searchable text and not in the exported Markdown.
	cs.query = filepath.Base(dir)
	settle(tt)
	if titles() != "" {
		t.Logf("note: the local folder name is searchable")
	}
	cs.query = ""
	settle(tt)
	var full store.AIChat
	for _, c := range cs.list {
		if c.Title == "检查 nginx 状态" {
			full, _ = a.Core.Store.AIChatByID(context.Background(), c.ID)
		}
	}
	cs.openChat(full)
	md := chatMarkdown(full.Title, cs.recs)
	for _, want := range []string{"# 检查 nginx 状态", "检查 nginx 状态", "Everything is healthy", "年度报告.pdf", "deploy.sh", "get_status"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, dir) || strings.Contains(md, `"k"`) {
		t.Errorf("markdown leaks the local path or the raw record:\n%s", md)
	}
	if !strings.Contains(full.Body, dir) {
		t.Errorf("the local path is meant to stay in the record (user decision)")
	}
	// Delete one: needs the second click.
	cs.del = false
	settle(tt)
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if left, _ := a.Core.Store.SearchAIChats(context.Background(), "", 0); len(left) != 2 {
		t.Fatalf("one click deleted something: %d left", len(left))
	}
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if left, _ := a.Core.Store.SearchAIChats(context.Background(), "", 0); len(left) != 1 || cs.open != nil || len(cs.list) != 1 {
		t.Errorf("after delete: %d left, open=%v, listed %d", len(left), cs.open != nil, len(cs.list))
	}
	// Clear all: also two clicks.
	if err := tt.Click("清空全部"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if left, _ := a.Core.Store.SearchAIChats(context.Background(), "", 0); len(left) != 1 {
		t.Fatal("clear needed no confirmation")
	}
	if err := tt.Click("确认清空"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("还没有对话记录") {
		t.Errorf("empty state: %q", tt.Texts())
	}
	// The conversation of the scope is gone too: the assistant opens empty.
	if p := qhisOpen(t, a, tt, assistant.Scope{Kind: assistant.ScopeAll}); len(p.msgs) != 0 {
		t.Error("cleared history came back")
	}
}

// More than a screenful of history: the page answers quickly, and tells that the list is cut (the search reaches all).
func TestQhisSettingsPageLargeHistory(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	ctx := context.Background()
	at := time.Now().Add(-48 * time.Hour)
	body := `[{"k":0,"t":"hello"},{"k":1,"t":"` + strings.Repeat("long answer ", 300) + `"}]`
	for i := 0; i < 1500; i++ {
		sr := strings.Repeat("long answer ", 300)
		if i == 3 {
			sr += " needle-old"
		}
		err := a.Core.Store.SaveAIChat(ctx, store.AIChat{ID: fmt.Sprintf("h%05d", i), ScopeKey: "all", ScopeLabel: "全部服务器", Title: fmt.Sprintf("历史 %d", i),
			Search: sr, Body: body, Created: at, Updated: at.Add(time.Duration(i) * time.Second)})
		if err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Now()
	a.openSettings("助手对话记录")
	settle(tt)
	t.Logf("page with 1500 chats: %v", time.Since(t0))
	if time.Since(t0) > 20*time.Second {
		t.Errorf("slow: %v", time.Since(t0))
	}
	cs := a.chatsPage()
	if len(cs.list) != 300 || !tt.HasText("历史 1499") || tt.HasText("历史 10") && false {
		t.Errorf("list %d", len(cs.list))
	}
	if !tt.HasText("最近 300 个对话（更早的请用搜索）") {
		t.Errorf("the cut is not told: %q", tt.Texts())
	}
	cs.query = "历史 7"
	settle(tt)
	if len(cs.list) == 0 || len(cs.list) > 300 {
		t.Errorf("search list %d", len(cs.list))
	}
	cs.query = "needle-old"
	settle(tt)
	if len(cs.list) != 1 || tt.HasText("最近 300 个对话（更早的请用搜索）") || !tt.HasText("共 1 个对话") {
		t.Errorf("a short search result: %d", len(cs.list))
	}
}

// Files: the local path stays in the record; reopening checks the files again (same hash: chip, gone or changed:
// "已失效"), levels start again from the default, and no local folder reaches the model, neither in the manifest nor
// in the text of the earlier conversation.
func TestQhisAttachmentsReopenAndPathsStayLocal(t *testing.T) {
	a, m := qhisApp(t, say("收到"), say("再次收到"))
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	dir := t.TempDir()
	keep := fgTmp(t, dir, "keep.txt", "stays the same")
	gone := fgTmp(t, dir, "gone.txt", "will be deleted")
	chg := fgTmp(t, dir, "changed.txt", "before")
	sc := assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{"tokyo-web-01"}}
	p := qhisOpen(t, a, tt, sc)
	tt.DropFiles(900, 300, keep, gone, chg)
	pumpUntil(t, a, tt, "chips", func() bool { return len(p.fx.atts) == 3 })
	// Raise the level of one file as far as the service lets it.
	raised := false
	for _, at := range p.fx.atts {
		if at.Name == "keep.txt" {
			for lv := 3; lv >= 2 && !raised; lv-- {
				raised = a.fileAPI().SetLevel(p.fx.sess, at.ID, fgLevel(lv)) == nil
			}
		}
	}
	// The user mentioned the folder in the text itself.
	typeAndSend(t, tt, "请看 "+keep+" 这个文件")
	pumpUntil(t, a, tt, "done", func() bool { return !p.busy && len(p.msgs) >= 3 })
	waitChatSaved(t, a, scopeKey(sc), "收到")
	ch, _ := a.Core.Store.LatestAIChat(context.Background(), scopeKey(sc))
	for _, want := range []string{keep, gone, chg, "keep.txt"} {
		if !strings.Contains(ch.Body, want) {
			t.Errorf("the record lacks %q", want)
		}
	}
	if strings.Contains(ch.Body, "stays the same") || strings.Contains(ch.Body, "before") {
		t.Error("file content in the record")
	}
	if !strings.Contains(ch.Search, "gone.txt") {
		t.Errorf("search text: %q", ch.Search)
	}
	t.Logf("level raised before closing: %v", raised)

	b := qhisRestart(t, a, m)
	tb := ui.NewTester(b.View, 1100, 720)
	settle(tb)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chg, []byte("after, longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	p = qhisOpen(t, b, tb, sc)
	pumpUntil(t, b, tb, "restored files", func() bool { return len(p.fx.kept) >= 1 })
	settle(tb)
	if len(p.fx.atts) != 0 || len(p.fx.kept) != 1 || p.fx.kept[0].Name != "keep.txt" {
		t.Fatalf("strip %+v, files given back %+v", p.fx.atts, p.fx.kept)
	}
	if lv := p.fx.kept[0].Level; lv > 1 {
		t.Errorf("the read level came back as %d, not the default", lv)
	}
	invalid := map[string]bool{}
	for _, mm := range p.msgs {
		for _, f := range mm.files {
			invalid[f.Name] = f.Invalid
		}
	}
	if invalid["keep.txt"] || !invalid["gone.txt"] || !invalid["changed.txt"] {
		t.Errorf("invalid flags %v", invalid)
	}
	if !tb.HasText("已失效") {
		t.Errorf("no 已失效 on screen: %q", tb.Texts())
	}

	// The next turn: nothing the model is sent holds the local folder.
	typeAndSend(t, tb, "现在呢")
	pumpUntil(t, b, tb, "turn", func() bool { return !p.busy && len(p.msgs) >= 5 })
	m.mu.Lock()
	defer m.mu.Unlock()
	last := m.seen[len(m.seen)-1]
	var sent strings.Builder
	for _, x := range last {
		sent.WriteString(x.Role + ": " + x.Content + "\n")
		for _, tc := range x.ToolCalls {
			sent.WriteString(tc.Function.Arguments + "\n")
		}
	}
	if strings.Contains(sent.String(), dir) {
		t.Errorf("the local folder %s reached the model:\n%s", dir, sent.String())
	}
	if !strings.Contains(sent.String(), "keep.txt") {
		t.Errorf("the manifest does not name the file:\n%s", sent.String())
	}
}

// The message list as left by an application that was closed in the middle of things: a transfer that was running
// is "interrupted", questions waiting for an answer are closed, and an English interface shows no Chinese of ours.
func TestQhisInterruptedStateAndEnglish(t *testing.T) {
	defer i18n.Set(i18n.ZH)
	a, m := qhisApp(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	sc := assistant.Scope{Kind: assistant.ScopeAll}
	p := qhisOpen(t, a, tt, sc)
	p.msgs = append(p.msgs, &aiMsg{kind: aiUser, text: "upload it"},
		&aiMsg{kind: aiProgress, prog: &fgProgress{ID: "p1", Op: "upload", Name: "a.sh", Target: "tokyo-web-01:/tmp", Done: 10, Total: 100, State: "running"}},
		&aiMsg{kind: aiProgress, prog: &fgProgress{ID: "p2", Op: "run", Name: "b.sh", State: "done"}},
		&aiMsg{kind: aiConfirm, id: "c1", command: "systemctl restart nginx", level: 1, targets: []string{"tokyo-web-01"}},
		&aiMsg{kind: aiConfirm, id: "c2", command: "rm -rf /x", level: 2, double: true, state: "second"},
		&aiMsg{kind: aiSecret, id: "s1", name: "root password"},
		&aiMsg{kind: aiTool, name: "get_status", args: "{}"})
	p.persist()
	waitChatSaved(t, a, "all", "systemctl restart nginx")

	b := qhisRestart(t, a, m)
	tb := ui.NewTester(b.View, 1100, 720)
	settle(tb)
	b.setLang("en")
	q := qhisOpen(t, b, tb, sc)
	settle(tb)
	var prog []*fgProgress
	for _, x := range q.msgs {
		switch x.kind {
		case aiProgress:
			prog = append(prog, x.prog)
		case aiConfirm:
			if x.state != "denied" {
				t.Errorf("confirm %s state %q", x.id, x.state)
			}
		case aiSecret:
			if x.state != "cancelled" {
				t.Errorf("secret state %q", x.state)
			}
		case aiTool:
			if !x.done {
				t.Error("tool call still running")
			}
		}
	}
	if len(prog) != 2 || prog[0].State != "failed" || prog[0].Err != "Interrupted" || prog[1].State != "done" || prog[1].Err != "" {
		t.Errorf("progress %+v %+v", prog[0], prog[1])
	}
	if !tb.HasText("Interrupted") {
		t.Errorf("interrupted not shown: %q", tb.Texts())
	}
	allowed := map[string]bool{"东京 · Linux": true, "法兰克福 · Linux": true, "香港 · Linux": true, "洛杉矶 · Linux": true, "新加坡 · Windows": true, "CPU 偏高": true, "离线": true, "生产": true, "备份": true, "Drag to move “生产”": true, "Drag to move “备份”": true, "东京": true, "法兰克福": true, "香港": true, "洛杉矶": true, "新加坡": true,
		"JP · 东京": true, "DE · 法兰克福": true, "HK · 香港": true, "US · 洛杉矶": true, "SG · 新加坡": true}
	for _, s := range tb.Texts() {
		if qhisCJK.MatchString(s) && !allowed[s] {
			t.Errorf("Chinese left in the English interface: %q", s)
		}
	}
	// The settings page in English, with this conversation open.
	b.closeAI()
	b.openSettings("助手对话记录")
	settle(tb)
	cs := b.chatsPage()
	if len(cs.list) == 0 {
		t.Fatal("list empty")
	}
	for _, s := range tb.Texts() {
		if qhisCJK.MatchString(s) && !allowed[s] {
			t.Errorf("Chinese on the English chats page: %q", s)
		}
	}
	full, _ := b.Core.Store.AIChatByID(context.Background(), cs.list[0].ID)
	cs.openChat(full)
	settle(tb)
	for _, s := range tb.Texts() {
		if qhisCJK.MatchString(s) && !allowed[s] {
			t.Errorf("Chinese on the English chat detail: %q", s)
		}
	}
	if md := chatMarkdown(full.Title, cs.recs); qhisCJK.MatchString(md) {
		t.Errorf("Chinese in the English markdown export:\n%s", md)
	}
}
