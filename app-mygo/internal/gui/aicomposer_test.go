package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The composer of spec/design/ai-composer.md: one row of tools inside the input box, the conversation's automatic
// approval, the model menu, the history of sent messages, send and stop.

// composerApp is an app whose assistant sessions are real engine sessions on a scripted model, with the level of
// the conversation capped by the settings as in the app.
func composerApp(t *testing.T, steps ...func([]llm.Message) llm.Message) (*App, *scriptModel) {
	t.Helper()
	a := fixture(t)
	m := &scriptModel{steps: steps}
	ex := &fakeExec{guiExec: guiExec{a}, out: "ok"}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		s, err := assistant.New(ctx, assistant.Config{Scope: sc, Model: m, Executor: ex, Terminal: term,
			ApprovalMax: func() assistant.Approval {
				return assistant.Approval(a.setting(actions.KeyAssistantMax, actions.DefaultAssistantMax))
			},
			Approval: a.defaultApproval()})
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	return a, m
}

// composerView shows a panel alone at a width and text scale (the panel's logical width is w/scale).
func composerView(t *testing.T, a *App, p *aiPanel, w int, scale float32) *ui.Tester {
	t.Helper()
	tt := ui.NewTesterWith(func(c *ui.Context) {
		c.SetZoom(scale)
		tk := a.tokens()
		c.SetTheme(uiTheme(tk, c.Preferences()))
		ui.Column(c).Fill().Background(tk.Panel).Font(fontUI).FontSize(13).TextColor(tk.Fg).Children(func() {
			ui.Row(c).Height(40).Padding(0, 6, 0, 14).Gap(6).AlignItems(ui.Center).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
				ui.Text(c, tr("助手")).FontWeight(650).FontSize(13.5)
				scopeChip(c, tk, p)
				ui.Spacer(c)
				a.aiHeadActions(c, tk, p)
			})
			a.aiBody(c, tk, p)
		})
	}, w, 640, testTextScaleOpts(scale))
	pumpUntil(t, a, tt, "session", func() bool { return p.sess != nil })
	settle(tt)
	return tt
}

func newComposerPanel(a *App, sc assistant.Scope) *aiPanel {
	return a.newAIPanel(sc, a.update, nil, nil)
}

var tokyo = assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{"tokyo-web-01"}}

// toolRow checks that the tools are on one line, in order, inside the panel.
func toolRow(t *testing.T, tt *ui.Tester, tag string, w int, labels ...string) {
	t.Helper()
	var prev ui.Rect
	for i, l := range labels {
		r, ok := tt.Find(l)
		if !ok {
			t.Errorf("%s: no %q in %q", tag, l, tt.Texts())
			return
		}
		if r.X < 0 || r.X+r.W > float32(w)+0.5 {
			t.Errorf("%s: %q leaves the panel: %+v (width %d)", tag, l, r, w)
		}
		if i > 0 {
			if d := (r.Y + r.H/2) - (prev.Y + prev.H/2); d > 2 || d < -2 {
				t.Errorf("%s: %q is not on the row of the one before it: %+v vs %+v", tag, l, r, prev)
			}
			if r.X < prev.X+prev.W-0.5 {
				t.Errorf("%s: %q overlaps or comes before the one before it: %+v vs %+v", tag, l, r, prev)
			}
		}
		prev = r
	}
}

func TestComposerToolRowFitsAllWidths(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, c := range []struct {
			w     int
			scale float32
			tier  int
		}{{420, 1, tierFull}, {360, 1, tierShort}, {420, 1.3, tierShort}, {360, 1.3, tierIcon}} {
			name := fmt.Sprintf("%d-%v", c.w, c.scale)
			if dark {
				name += "-dark"
			}
			t.Run(name, func(t *testing.T) {
				a, _ := composerApp(t)
				if dark {
					a.themeMode = ThemeDark
				}
				p := newComposerPanel(a, tokyo)
				tt := composerView(t, a, p, c.w, c.scale)
				if got := composerTier(p.comp.width); got != c.tier {
					t.Errorf("tier %d at logical width %v, want %d", got, p.comp.width, c.tier)
				}
				toolRow(t, tt, name, c.w, "添加文件", "历史消息", "自动执行：只读自动", "deepseek-chat · 已脱敏", "发送")
				_, full := tt.Find("只读自动")
				_, short := tt.Find("只读")
				switch c.tier {
				case tierFull:
					if !full || short {
						t.Errorf("full tier shows full %v short %v", full, short)
					}
				case tierShort:
					if full || !short {
						t.Errorf("short tier shows full %v short %v", full, short)
					}
				case tierIcon:
					if full || short {
						t.Errorf("icon tier shows a name: full %v short %v", full, short)
					}
				}
				// The old lines are gone: no model line with "清空", no hint line above the input.
				for _, s := range []string{"清空", "这里的命令只会在"} {
					if tt.HasText(s) {
						t.Errorf("%q still shown", s)
					}
				}
				if p.placeholder() != "问关于 tokyo-web-01 的问题" {
					t.Errorf("placeholder %q", p.placeholder())
				}
				// Medium: the chip, the input box and the header's dot.
				p.setApproval(assistant.ApproveMedium)
				p.input = "重启 app.service"
				settle(tt)
				toolRow(t, tt, name+"-medium", c.w, "添加文件", "历史消息", "自动执行：中风险也自动", "deepseek-chat · 已脱敏", "发送")
				shot(t, tt, "composer-"+name)
			})
		}
	}
}

func TestComposerApprovalMenu(t *testing.T) {
	a, _ := composerApp(t)
	p := newComposerPanel(a, tokyo)
	tt := composerView(t, a, p, 420, 1)
	if p.level() != assistant.ApproveRead || p.sess.(approvalSess).Approval().Effective != assistant.ApproveRead {
		t.Fatalf("a new conversation starts at %q", p.level())
	}
	if err := tt.Click("自动执行：只读自动"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	for _, s := range []string{"本对话的自动执行", "全部确认", "中风险也自动", "· 默认", "高风险和写 authorized_keys 总会问你。只对这个对话有效。"} {
		if !tt.HasText(s) {
			t.Errorf("menu: no %q in %q", s, tt.Texts())
		}
	}
	shot(t, tt, "composer-auto-menu")
	if err := tt.Click("中风险也自动"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if p.level() != assistant.ApproveMedium || p.sess.(approvalSess).Approval().Effective != assistant.ApproveMedium || p.comp.autoOpen {
		t.Fatalf("level %q, session %+v, menu open %v", p.level(), p.sess.(approvalSess).Approval(), p.comp.autoOpen)
	}
	// The three reminders: the chip, the dot in the header (the box's border has no text: see the screenshot).
	if !tt.HasText("自动执行：中风险也自动") || !tt.HasText("本对话：中风险也自动") {
		t.Errorf("medium reminders missing: %q", tt.Texts())
	}
	// A line in the conversation, not for the model; the audit trail has the change.
	note := p.last()
	if note == nil || note.kind != aiLocal || !strings.Contains(note.text, "你把本对话的自动执行从「只读自动」改为「中风险也自动」") {
		t.Fatalf("no note: %+v", note)
	}
	if !tt.HasText("你把本对话的自动执行从「只读自动」改为「中风险也自动」") {
		t.Errorf("the note is not shown: %q", tt.Texts())
	}
	e := a.extS()
	e.mu.Lock()
	last := e.log[len(e.log)-1]
	e.mu.Unlock()
	if last.Action != "assistant.session_approve" || !strings.Contains(last.Args, `"to":"medium"`) || last.Source != "gui" {
		t.Errorf("audit %+v", last)
	}
	shot(t, tt, "composer-medium")
	a.themeMode = ThemeDark
	settle(tt)
	shot(t, tt, "composer-medium-dark")
	a.themeMode = ThemeLight

	// The settings lower the cap: the conversation follows at once, and says so.
	a.saveSetting(actions.KeyAssistantMax, "read")
	p.comp.capAt = time.Time{}
	settle(tt)
	if p.level() != assistant.ApproveRead || !strings.Contains(p.last().text, "设置里的上限改为「只读自动」") {
		t.Fatalf("not clamped: %q, last %q", p.level(), p.last().text)
	}
	// Above the cap: shown, disabled, with the way to the settings.
	if err := tt.Click("自动执行：只读自动"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("设置里的上限：只读自动") || !tt.HasText("去设置") {
		t.Errorf("the cap is not explained: %q", tt.Texts())
	}
	shot(t, tt, "composer-auto-capped")
	_ = tt.Click("中风险也自动")
	settle(tt)
	if p.level() != assistant.ApproveRead {
		t.Errorf("a level above the cap was taken: %q", p.level())
	}
	// All confirm.
	p.comp.autoOpen = true
	settle(tt)
	if err := tt.Click("全部确认"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if p.level() != assistant.ApproveAsk || p.sess.(approvalSess).Approval().Effective != assistant.ApproveAsk || !tt.HasText("自动执行：全部确认") {
		t.Errorf("ask: %q %q", p.level(), tt.Texts())
	}
	// A new conversation goes back to the default.
	if err := tt.Click("新对话"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "new session", func() bool { return p.sess != nil })
	if p.level() != assistant.ApproveRead || len(p.msgs) != 0 || p.chatID != "" {
		t.Errorf("new conversation: level %q msgs %d chat %q", p.level(), len(p.msgs), p.chatID)
	}
}

func TestComposerSendStopAndEnter(t *testing.T) {
	release := make(chan struct{})
	a, _ := composerApp(t, func([]llm.Message) llm.Message { <-release; return llm.Message{Role: "assistant", Content: "好了"} })
	p := newComposerPanel(a, tokyo)
	tt := composerView(t, a, p, 420, 1)
	if p.canSend() {
		t.Error("the send key works with an empty box")
	}
	shot(t, tt, "composer-empty")
	tt.Type("看看负载")
	settle(tt)
	if !p.canSend() {
		t.Error("the send key does not work with text")
	}
	shot(t, tt, "composer-ready")
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if !p.busy || p.input != "" || !tt.HasText("停止") {
		t.Fatalf("Enter did not send: busy %v input %q", p.busy, p.input)
	}
	shot(t, tt, "composer-busy")
	// While the answer comes: typing works, Enter does not send, the model chip is disabled.
	tt.Type("下一句")
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if p.input != "下一句" || p.lastIsUser() == false && len(p.msgs) > 1 {
		t.Errorf("Enter sent while busy: input %q msgs %d", p.input, len(p.msgs))
	}
	n := 0
	for _, m := range p.msgs {
		if m.kind == aiUser {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d user messages", n)
	}
	// Esc in the box stops.
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	close(release)
	pumpUntil(t, a, tt, "stopped", func() bool { return !p.busy })
	settle(tt)
	if !tt.HasText("发送") || tt.HasText("停止（Esc）") {
		t.Errorf("the stop key stays: %q", tt.Texts())
	}
}

// histSeed stores two conversations about tokyo-web-01 and one about fra-db-01.
func histSeed(t *testing.T, a *App) {
	t.Helper()
	ctx := context.Background()
	at := time.Now().Add(-time.Hour)
	save := func(id, key, label, hosts string, recs []chatRec) {
		body := chatBody(recs)
		if err := a.Core.Store.SaveAIChat(ctx, store.AIChat{ID: id, ScopeKey: key, ScopeKind: 1, ScopeLabel: label, Hosts: hosts, Title: recs[0].Text,
			Body: body, Created: at, Updated: at}); err != nil {
			t.Fatal(err)
		}
	}
	save("c1", "1:tokyo-web-01", "仅 tokyo-web-01", "tokyo-web-01", []chatRec{
		{Kind: int(aiUser), Text: "看看 tokyo-web-01 上 nginx 为什么返回 502", At: at.Unix()},
		{Kind: int(aiTool), Name: "run_command", Args: `{"command":"tail -n 40 /var/log/nginx/error.log"}`, Summary: "退出码 0", Done: true},
		{Kind: int(aiText), Text: "上游 127.0.0.1:8080 没有在监听。"},
		{Kind: int(aiUser), Text: "用 root 密码 ‹SECRET_1› 重启 app.service", At: at.Add(time.Minute).Unix()},
	})
	save("c2", "1:fra-db-01", "仅 fra-db-01", "fra-db-01", []chatRec{
		{Kind: int(aiUser), Text: "fra 的慢查询", At: at.Add(2 * time.Minute).Unix()},
	})
}

func chatBody(recs []chatRec) string {
	var b strings.Builder
	b.WriteString("[")
	for i, r := range recs {
		if i > 0 {
			b.WriteString(",")
		}
		j, _ := json.Marshal(r)
		b.Write(j)
	}
	b.WriteString("]")
	return b.String()
}

func TestComposerHistoryRecallAndPanel(t *testing.T) {
	a, _ := composerApp(t)
	histSeed(t, a)
	p := newComposerPanel(a, tokyo)
	if len(p.msgs) == 0 {
		t.Fatal("the latest conversation of the host was not restored")
	}
	p.msgs, p.chatID, p.past = nil, "", nil // start empty: the history comes from the records
	tt := composerView(t, a, p, 420, 1)

	// ↑ on an empty box: the newest message of this host, its secret not filled back.
	tt.Key(0, ui.KeyUp)
	settle(tt)
	want := "用 root 密码 " + core.OmittedSecret() + " 重启 app.service"
	if p.input != want || p.hist.pos != 1 {
		t.Fatalf("↑ gave %q (pos %d)", p.input, p.hist.pos)
	}
	if !tt.HasText("历史 1 / 2") || !tt.HasText("有 1 处密码没有填回") || p.canSend() {
		t.Errorf("recall hint or omitted secret: %q, can send %v", tt.Texts(), p.canSend())
	}
	shot(t, tt, "composer-recall-omitted")
	tt.Key(0, ui.KeyEnter) // refused while the mark is there
	settle(tt)
	if len(p.msgs) != 0 {
		t.Fatal("a message with an omitted secret was sent")
	}
	tt.Key(0, ui.KeyUp)
	settle(tt)
	if p.input != "看看 tokyo-web-01 上 nginx 为什么返回 502" {
		t.Fatalf("second ↑ gave %q", p.input)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	settle(tt)
	if p.input != "" || p.hist.pos != 0 {
		t.Fatalf("↓ did not come back to the draft: %q pos %d", p.input, p.hist.pos)
	}

	// Ctrl+R: the panel, on the host's tab; the other host's message only under 全部.
	tt.Key(ui.Cmd, ui.KeyR)
	settle(tt)
	if !p.comp.histOpen || !tt.HasText("搜索历史") || !tt.HasText("本主机") || !tt.HasText("执行了 1 条命令") {
		t.Fatalf("history panel: open %v %q", p.comp.histOpen, tt.Texts())
	}
	if tt.HasText("fra 的慢查询") || !tt.HasText("••••••") {
		t.Errorf("host tab or the mask: %q", tt.Texts())
	}
	shot(t, tt, "composer-history")
	if err := tt.Click("全部"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("fra 的慢查询") {
		t.Errorf("全部 lacks the other host: %q", tt.Texts())
	}
	tt.Type("nginx")
	settle(tt)
	if len(p.hist.items) != 1 {
		t.Fatalf("search: %d items", len(p.hist.items))
	}
	// Alt+Enter: the card in the conversation, not for the model.
	tt.Key(ui.Alt, ui.KeyEnter)
	settle(tt)
	if p.comp.histOpen || p.last() == nil || p.last().kind != aiHist {
		t.Fatalf("Alt+Enter: open %v last %+v", p.comp.histOpen, p.last())
	}
	for _, s := range []string{"只在本机显示，不发给模型", "tail -n 40 /var/log/nginx/error.log", "填入输入框", "打开原对话", "移除"} {
		if !tt.HasText(s) {
			t.Errorf("card: no %q in %q", s, tt.Texts())
		}
	}
	shot(t, tt, "composer-history-card")
	if pastOf(p.msgs) != nil {
		t.Error("the card would go to the model")
	}
	// Enter in the panel fills the box.
	tt.Key(ui.Cmd, ui.KeyR)
	settle(tt)
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if p.comp.histOpen || p.input != want {
		t.Errorf("Enter in the panel: open %v input %q", p.comp.histOpen, p.input)
	}
	// Delete hides the selected one.
	p.input = ""
	tt.Key(ui.Cmd, ui.KeyR)
	settle(tt)
	n := len(p.hist.items)
	tt.Key(0, ui.KeyDelete)
	settle(tt)
	if len(p.hist.items) != n-1 {
		t.Errorf("Delete: %d → %d", n, len(p.hist.items))
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if p.comp.histOpen {
		t.Error("Esc did not close the panel")
	}
}

// modelServer answers /models with the names given (a local test server, nothing leaves the machine).
func modelServer(t *testing.T, status int, names ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 200 {
			http.Error(w, "unauthorized", status)
			return
		}
		var b strings.Builder
		b.WriteString(`{"object":"list","data":[`)
		for i, n := range names {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"id":%q,"object":"model"}`, n)
		}
		b.WriteString("]}")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(b.String()))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// modelApp has providers whose sessions are the app's own (defaultSession: no turn is run in these tests).
func modelApp(t *testing.T, provs ...store.Provider) *App {
	t.Helper()
	a := fixture(t)
	a.newSession = nil
	for _, pv := range provs {
		if err := a.Core.Store.SaveProvider(context.Background(), pv); err != nil {
			t.Fatal(err)
		}
	}
	if len(provs) > 0 {
		_ = a.Core.Store.SetDefaultProvider(context.Background(), provs[0].ID)
	}
	return a
}

func TestComposerModelMenu(t *testing.T) {
	var many []string
	for i := 0; i < 12; i++ {
		many = append(many, fmt.Sprintf("model-%02d", i))
	}
	many = append(many, "text-embedding-3-small", "whisper-1")
	or := modelServer(t, 200, many...)
	ds := modelServer(t, 200, "deepseek-chat", "deepseek-reasoner")
	ol := modelServer(t, 200, "qwen2.5:7b")
	a := modelApp(t,
		store.Provider{ID: "ol", Kind: "openai", Name: "Ollama", BaseURL: ol.URL, Model: "qwen2.5:7b", Trusted: true, Sort: 0},
		store.Provider{ID: "ds", Kind: "openai", Name: "DeepSeek", BaseURL: ds.URL, Model: "deepseek-chat", Sort: 1},
		store.Provider{ID: "or", Kind: "openai", Name: "OpenRouter", BaseURL: or.URL, Model: "model-00", Sort: 2},
	)
	p := newComposerPanel(a, tokyo)
	tt := composerView(t, a, p, 420, 1)
	if p.info.ProviderID != "ol" || !p.info.Trusted || p.modelStatic() {
		t.Fatalf("info %+v static %v", p.info, p.modelStatic())
	}
	if err := tt.Click("qwen2.5:7b · 本机，不脱敏"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "lists", func() bool {
		for _, id := range []string{"ol", "ds", "or"} {
			if pl := p.models.lists[id]; pl == nil || !pl.done || pl.loading {
				return false
			}
		}
		return true
	})
	settle(tt)
	for _, s := range []string{"搜索模型", "Ollama", "DeepSeek", "OpenRouter", "deepseek-reasoner", "显示全部（2）", "刷新",
		"换到云端模型后，之后发送的内容（包括之前的对话）会先脱敏再发给它。"} {
		if !tt.HasText(s) {
			t.Errorf("menu: no %q", s)
		}
	}
	if tt.HasText("whisper-1") {
		t.Error("a speech model is shown by default")
	}
	shot(t, tt, "composer-model-menu")
	if err := tt.Click("显示全部（2）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("whisper-1") {
		t.Error("显示全部 does not show the hidden ones")
	}
	if err := tt.Click("搜索模型"); err != nil { // the link took the focus
		t.Fatal(err)
	}
	tt.Type("reason")
	settle(tt)
	if len(p.models.flat) != 1 {
		t.Fatalf("search left %d", len(p.models.flat))
	}
	tt.Key(0, ui.KeyEnter)
	pumpUntil(t, a, tt, "switched", func() bool { return p.sess != nil && p.info.Model == "deepseek-reasoner" })
	settle(tt)
	if p.info.ProviderID != "ds" || p.info.Trusted || p.pick == nil || p.pick.Model != "deepseek-reasoner" {
		t.Errorf("after the switch %+v pick %+v", p.info, p.pick)
	}
	if !tt.HasText("以下回答来自 deepseek-reasoner（之后的内容先脱敏再发送）") {
		t.Errorf("no note: %q", tt.Texts())
	}
	if pk := pickFromMsgs(p.msgs); pk == nil || *pk != (modelPick{Provider: "ds", Model: "deepseek-reasoner"}) {
		t.Errorf("the choice is not kept in the conversation: %+v", pk)
	}
	// Busy: the chip is disabled.
	p.busy = true
	settle(tt)
	_ = tt.Click("deepseek-reasoner · 已脱敏")
	settle(tt)
	if p.comp.modelOpen {
		t.Error("the menu opened during an answer")
	}
	p.busy = false
	shot(t, tt, "composer-model-switched")
}

func TestComposerModelSingleAndError(t *testing.T) {
	one := modelServer(t, 200, "deepseek-chat", "text-embedding-3-small")
	a := modelApp(t, store.Provider{ID: "ds", Kind: "openai", Name: "DeepSeek", BaseURL: one.URL, Model: "deepseek-chat"})
	p := newComposerPanel(a, tokyo)
	tt := composerView(t, a, p, 360, 1.3)
	pumpUntil(t, a, tt, "list", func() bool { pl := p.models.lists["ds"]; return pl != nil && pl.done })
	settle(tt)
	if !p.modelStatic() {
		t.Fatal("one chat model is not a label")
	}
	if _, ok := tt.Find("deepseek-chat"); ok {
		t.Error("the narrowest label still shows the name")
	}
	_ = tt.Click("deepseek-chat · 已脱敏")
	settle(tt)
	if p.comp.modelOpen {
		t.Error("a label opened a menu")
	}
	shot(t, tt, "composer-model-single-277")

	bad := modelServer(t, 401)
	a2 := modelApp(t, store.Provider{ID: "x", Kind: "openai", Name: "Cloud", BaseURL: bad.URL, Model: "gpt-4o"})
	p2 := newComposerPanel(a2, tokyo)
	tt2 := composerView(t, a2, p2, 420, 1)
	pumpUntil(t, a2, tt2, "list", func() bool { pl := p2.models.lists["x"]; return pl != nil && pl.done })
	settle(tt2)
	if p2.modelStatic() || p2.modelErr() == "" {
		t.Fatalf("an error is not shown: static %v err %q", p2.modelStatic(), p2.modelErr())
	}
	if err := tt2.Click("gpt-4o · 已脱敏"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a2, tt2, "retry done", func() bool { pl := p2.models.lists["x"]; return pl != nil && !pl.loading })
	settle(tt2)
	if !tt2.HasText("没能取到模型列表：") || !tt2.HasText("重试") || !tt2.HasText("gpt-4o") {
		t.Errorf("error menu: %q", tt2.Texts())
	}
	shot(t, tt2, "composer-model-error")
	// Sending is not affected.
	p2.input = "hi"
	if !p2.canSend() {
		t.Error("an error of the list blocks sending")
	}
}

func TestComposerSettingsDropdowns(t *testing.T) {
	a := extFixture(t)
	a.saveSetting(actions.KeyAssistantNotice, "high_dropped")
	a.openSettings("AI 与自动化")
	tt := ui.NewTester(a.View, 1100, 1800)
	settle(tt)
	p := a.extPageState()
	for _, s := range []string{"会话最高可选", "新对话默认", "应用内助手不再自动批准高风险操作"} {
		if !tt.HasText(s) {
			t.Errorf("no %q", s)
		}
	}
	if a.setting(actions.KeyAssistantNotice, "") != "" {
		t.Error("the notice is not cleared once shown")
	}
	shot(t, tt, "composer-settings")
	p.asstDef = asstLevelLabel("medium")
	settle(tt)
	if a.setting(actions.KeyAssistantDefault, "") != "medium" {
		t.Errorf("default not saved: %q", a.setting(actions.KeyAssistantDefault, ""))
	}
	p.asstMax = asstLevelLabel("read")
	settle(tt)
	if a.setting(actions.KeyAssistantMax, "") != "read" || a.setting(actions.KeyAssistantDefault, "") != "read" || p.asstDef != asstLevelLabel("read") {
		t.Errorf("the default is not kept under the cap: max %q default %q", a.setting(actions.KeyAssistantMax, ""), a.setting(actions.KeyAssistantDefault, ""))
	}
}

func TestComposerLevelsInTheConversation(t *testing.T) {
	a, _ := composerApp(t,
		call("c1", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl restart nginx", "reason": "重启 nginx"}, ""),
		say("已重启。"),
		call("c2", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "uptime", "reason": "看负载"}, ""),
		say("负载正常。"),
	)
	p := newComposerPanel(a, tokyo)
	tt := composerView(t, a, p, 420, 1)
	// Medium: no card, the row says the conversation approved it.
	p.setApproval(assistant.ApproveMedium)
	p.send("重启 nginx")
	pumpUntil(t, a, tt, "done", func() bool { return !p.busy })
	settle(tt)
	var row *aiMsg
	for _, m := range p.msgs {
		if m.kind == aiConfirm {
			t.Fatalf("a card in a medium conversation: %+v", m)
		}
		if m.kind == aiTool && m.name == "run_command" {
			row = m
		}
	}
	if row == nil || row.autoLv != "medium" || !tt.HasText("中风险 · 本对话自动") {
		t.Fatalf("the row does not say it was approved by the conversation: %+v %q", row, tt.Texts())
	}
	shot(t, tt, "composer-auto-row")
	// The row keeps it when the conversation is read again.
	if r := fromRec(toRec(row)); r.autoLv != "medium" {
		t.Error("not saved")
	}
	// Ask everything: a read-only command asks, with the lighter card.
	p.setApproval(assistant.ApproveAsk)
	p.send("看看负载")
	pumpUntil(t, a, tt, "card", func() bool { m := p.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	if !tt.HasText("只读 · 等你确认") {
		t.Errorf("no read-only card: %q", tt.Texts())
	}
	shot(t, tt, "composer-ask-card")
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return !p.busy })
}

func TestComposerToolRowEnglish(t *testing.T) {
	for _, c := range []struct {
		w     int
		scale float32
	}{{420, 1}, {360, 1}, {420, 1.3}, {360, 1.3}} {
		t.Run(fmt.Sprintf("%d-%v", c.w, c.scale), func(t *testing.T) {
			a, _ := composerApp(t)
			a.setLang("en")
			t.Cleanup(func() { i18n.Set(i18n.ZH) })
			p := newComposerPanel(a, tokyo)
			tt := composerView(t, a, p, c.w, c.scale)
			toolRow(t, tt, "en", c.w, tr("添加文件"), tr("历史消息"), tr("自动执行：")+tr("只读自动"), "deepseek-chat · "+tr("已脱敏"), tr("发送"))
			p.setApproval(assistant.ApproveMedium)
			settle(tt)
			toolRow(t, tt, "en-medium", c.w, tr("添加文件"), tr("历史消息"), tr("自动执行：")+tr("中风险也自动"), "deepseek-chat · "+tr("已脱敏"), tr("发送"))
			shot(t, tt, fmt.Sprintf("composer-en-%d-%v", c.w, c.scale))
		})
	}
}

// The row of a call the conversation approved, while it runs, at the narrowest panel: title, timer and pill fit.
func TestComposerAutoRowNarrow(t *testing.T) {
	release := make(chan struct{})
	a, _ := composerApp(t,
		call("c1", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl restart nginx", "reason": "重启 nginx"}, ""),
		say("已重启。"),
	)
	ex := &blockExec{fakeExec: fakeExec{guiExec: guiExec{a}, out: "ok"}, release: release}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		s, err := assistant.New(ctx, assistant.Config{Scope: sc, Model: &scriptModel{steps: []func([]llm.Message) llm.Message{
			call("c1", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl restart nginx", "reason": "重启 nginx"}, ""),
			say("已重启。")}}, Executor: ex, Terminal: term,
			ApprovalMax: func() assistant.Approval { return assistant.ApproveMedium }, Approval: assistant.ApproveMedium})
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	p := newComposerPanel(a, tokyo)
	tt := composerView(t, a, p, 360, 1.3)
	p.setApproval(assistant.ApproveMedium)
	p.send("重启 nginx")
	pumpUntil(t, a, tt, "auto row", func() bool {
		for _, m := range p.msgs {
			if m.kind == aiTool && m.autoLv == "medium" && !m.done {
				return true
			}
		}
		return false
	})
	settle(tt)
	// Narrow: a bolt instead of the pill.
	r, ok := tt.Find("中风险 · 本对话自动")
	if !ok || r.X < 0 || r.X+r.W > 360.5 || r.W > 24 {
		t.Errorf("the mark does not fit: %+v %v", r, ok)
	}
	shot(t, tt, "composer-auto-row-running-360-1.3")
	close(release)
	pumpUntil(t, a, tt, "done", func() bool { return !p.busy })
	settle(tt)
	shot(t, tt, "composer-auto-row-done-360-1.3")
}

// blockExec holds every command until release is closed.
type blockExec struct {
	fakeExec
	release chan struct{}
}

func (b *blockExec) Command(ctx context.Context, id, command string) (assistant.CmdResult, error) {
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return b.fakeExec.Command(ctx, id, command)
}
