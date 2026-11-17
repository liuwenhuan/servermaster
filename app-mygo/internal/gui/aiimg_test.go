package gui

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

func imgTestPNG(t testing.TB, w, h int) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.SetNRGBA(x, y, color.NRGBA{uint8(x * 255 / w), uint8(y * 255 / h), 160, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func findLabel(t *testing.T, a *App, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	var r ui.Rect
	pumpUntil(t, a, tt, label, func() bool {
		var ok bool
		r, ok = tt.Find(label)
		return ok
	})
	return r
}

// A pasted picture shows in the message it was sent with, opens larger, is kept with the conversation and shows again
// after a restart; the conversation copied as Markdown names it without its bytes.
func TestAIImgPastedPictureInMessageAndHistory(t *testing.T) {
	usePrimary(t)
	a, _, _, tt := fgSetup(t, 1100, 760, say("看到了截图。"))
	raw := imgTestPNG(t, 2400, 1500) // larger than kept: made smaller
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, raw))))
	tt.Key(ui.Cmd, ui.KeyV)
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	name := a.ai.fx.atts[0].Name
	typeAndSend(t, tt, "这是截图")
	label := fmt.Sprintf("图片 %s，点击放大", name)
	r := findLabel(t, a, tt, label)
	pumpUntil(t, a, tt, "reply", func() bool { return tt.HasText("看到了截图。") && !a.ai.busy })
	if r.W > 242 || r.H > 182 { // and its border
		t.Errorf("thumbnail %v is larger than 240×180", r)
	}
	var user *aiMsg
	for _, m := range a.ai.msgs {
		if m.kind == aiUser {
			user = m
		}
	}
	if user == nil || len(user.imgs) != 1 || user.imgs[0].W != 1600 || user.imgs[0].OW != 2400 || user.imgs[0].Small {
		t.Fatalf("picture of the message: %+v", user)
	}
	shotPanel(t, tt, "aiimg-sent")

	// Click: the viewer opens; Escape closes it.
	r = findLabel(t, a, tt, label)
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if !tt.HasText("复制图片") || !tt.HasText("另存为") {
		t.Fatalf("no viewer: %q", tt.Texts())
	}
	shotPanel(t, tt, "aiimg-viewer")
	if err := tt.Click("复制图片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if d := tt.ClipboardData(); len(d.Items()) == 0 {
		t.Error("copy picture put nothing on the clipboard")
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if _, open := tt.Find("复制图片"); a.img.view != nil || open {
		t.Fatalf("Escape did not close the viewer: view=%v focused=%v", a.img.view != nil, tt.Focused("关闭"))
	}

	// Kept in the store, and the conversation names it.
	chat := a.ai.chatID
	pumpUntil(t, a, tt, "picture saved", func() bool {
		got, _ := a.Core.Store.AIChatImages(context.Background(), chat)
		return len(got) == 1
	})
	ch, err := a.Core.Store.AIChatByID(context.Background(), chat)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ch.Body, base64.StdEncoding.EncodeToString(raw[:30])) || len(ch.Body) > 8000 {
		t.Errorf("the picture's bytes went into the conversation's JSON (%d bytes)", len(ch.Body))
	}

	// A new app on the same store: the conversation opens again with its picture.
	b := New(a.Core)
	b.isDark = func() bool { return false }
	b.newSession = a.newSession
	b.files = newFGFake()
	updCh := make(chan func(), 16)
	updates[b] = updCh
	b.testUpdate = func(fn func()) { updCh <- fn }
	if err := b.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	tt2 := ui.NewTester(b.View, 1100, 760)
	settle(tt2)
	findLabel(t, b, tt2, label)

	// The settings page's view of the conversation shows it too; Markdown has a line instead of the bytes.
	cs := &chatsState{}
	cs.openChat(ch)
	fillChatImages(b.Core.Store, ch.ID, cs.recs)
	md := chatMarkdown(ch.Title, cs.recs)
	if !strings.Contains(md, "[图片："+name+"]") || strings.Contains(md, "base64") {
		t.Errorf("markdown %q", md)
	}
	var n int
	for _, m := range cs.recs {
		for _, im := range m.imgs {
			if len(im.data) > 0 {
				n++
			}
		}
	}
	if n != 1 {
		t.Errorf("history view has %d pictures with bytes", n)
	}
}

// picModel answers with text, a picture in the answer's content and more text.
type picModel struct{ pic []byte }

func (m *picModel) Stream(ctx context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	onDelta(llm.Delta{Content: "这是生成的图："})
	onDelta(llm.Delta{Images: []llm.Image{{MIME: "image/png", Data: m.pic}}})
	return llm.Message{Role: "assistant", Content: "这是生成的图："}, nil
}

func TestAIImgModelPictureShown(t *testing.T) {
	a, _, _ := aiApp(t)
	pm := &picModel{pic: imgTestPNG(t, 300, 200)}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		s, err := assistant.New(ctx, assistant.Config{Scope: sc, Model: pm, Executor: &fakeExec{guiExec: guiExec{a}}, Terminal: term})
		return s, aiInfo{Model: "gpt-image"}, err
	}
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	typeAndSend(t, tt, "画一张图")
	r := findLabel(t, a, tt, "图片 助手的图片 1，点击放大")
	if r.W > 361 {
		t.Errorf("answer picture %v wider than 360", r)
	}
	if !tt.HasText("这是生成的图：") {
		t.Errorf("text lost: %q", tt.Texts())
	}
	tt.SetDark(true)
	a.isDark = func() bool { return true }
	settle(tt)
	shotPanel(t, tt, "aiimg-model-dark")

	// A narrow window: the picture stays inside it.
	tt.SetSize(520, 760)
	settle(tt)
	r = findLabel(t, a, tt, "图片 助手的图片 1，点击放大")
	if r.X < 0 || r.X+r.W > 520 {
		t.Errorf("picture %v outside a 520 wide window", r)
	}
	if dir := os.Getenv("VPSM_SHOTS"); dir != "" {
		if f, err := os.Create(filepath.Join(dir, "aiimg-model-narrow.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			f.Close()
		}
	}
}

func TestAIImgMarkdownDataPicture(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(imgTestPNG(t, 120, 80))
	a, _, _, tt := fgSetup(t, 1100, 760, say("看图：\n\n![状态图](data:image/png;base64,"+b64+")\n\n结束"))
	typeAndSend(t, tt, "给我看图")
	findLabel(t, a, tt, "图片 状态图，点击放大")
	if !tt.HasText("结束") || tt.HasText(b64[:20]) {
		t.Errorf("texts %q", tt.Texts())
	}
	// Selecting across the picture copies the text around it only.
	pumpUntil(t, a, tt, "reply", func() bool { return !a.ai.busy })
	settle(tt)
	usePrimary(t)
	dragSelect(t, tt, "看图：", "结束")
	tt.SetClipboard("before")
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if got := tt.Clipboard(); got != "看图：\n\n结束" {
		t.Errorf("copied %q", got)
	}
	if md := mdDataImagesOut("a ![x](data:image/png;base64," + b64 + ") b"); md != "a [图片：x] b" {
		t.Errorf("markdown export %q", md)
	}
}

// A picture by address is never fetched by itself: one click fetches it once; not a picture, or too big, is refused.
func TestAIImgNetworkPictureOnlyOnClick(t *testing.T) {
	pic := imgTestPNG(t, 200, 120)
	var mu sync.Mutex
	hits := map[string]int{}
	var total atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/a.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(pic)
		case "/page":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<html>"))
		case "/big.png":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", fmt.Sprint(netImgMax+1))
			w.Write(make([]byte, 1024))
		}
	}))
	defer srv.Close()
	old := netImgClient
	netImgClient = func() *http.Client { return srv.Client() }
	defer func() { netImgClient = old }()

	reply := fmt.Sprintf("远程图片：\n\n![图一](%s/a.png)\n\n![网页](%s/page)\n\n![大图](%s/big.png)\n\n完", srv.URL, srv.URL, srv.URL)
	a, _, _, tt := fgSetup(t, 1100, 900, say(reply))
	typeAndSend(t, tt, "看远程图片")
	pumpUntil(t, a, tt, "reply", func() bool { return tt.HasText("完") && !a.ai.busy })
	settle(tt)
	host := strings.TrimPrefix(srv.URL, "http://")
	card := fmt.Sprintf("网络图片「图一」（%s），点击加载", host)
	if _, ok := tt.Find(card); !ok {
		t.Fatalf("no card %q: %q", card, tt.Texts())
	}
	if !tt.HasText("图一") || !tt.HasText("点击加载") {
		t.Errorf("card texts %q", tt.Texts())
	}
	if n := total.Load(); n != 0 {
		t.Fatalf("%d requests before any click", n)
	}
	shotPanel(t, tt, "aiimg-net-card")

	r := findLabel(t, a, tt, card) // the first card: 图一
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	findLabel(t, a, tt, "图片 图一，点击放大")
	for i := 0; i < 3; i++ {
		settle(tt)
	}
	mu.Lock()
	if hits["/a.png"] != 1 || total.Load() != 1 {
		t.Errorf("requests %v", hits)
	}
	mu.Unlock()

	// The others: not a picture, too big.
	for alt, want := range map[string]string{"网页": "不是图片", "大图": "图片太大"} {
		r := findLabel(t, a, tt, fmt.Sprintf("网络图片「%s」（%s），点击加载", alt, host))
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		pumpUntil(t, a, tt, want, func() bool {
			for _, s := range tt.Texts() {
				if strings.Contains(s, want) {
					return true
				}
			}
			return false
		})
	}
	shotPanel(t, tt, "aiimg-net-loaded")
	if total.Load() != 3 {
		t.Errorf("%d requests, want 3", total.Load())
	}
}

func TestAIImgPrepareAndBudget(t *testing.T) {
	noise := image.NewNRGBA(image.Rect(0, 0, 3200, 900))
	for i := range noise.Pix {
		noise.Pix[i] = uint8(i*7919 + i/13*31)
	}
	for i := 3; i < len(noise.Pix); i += 4 {
		noise.Pix[i] = 255
	}
	var nb bytes.Buffer
	if err := png.Encode(&nb, noise); err != nil {
		t.Fatal(err)
	}
	pr, err := prepareImage(nb.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if pr.w != 1600 || pr.h != 450 || pr.ow != 3200 || pr.tw != 480 || len(pr.full) <= len(pr.thumb) || len(pr.full) > imgMaxBytes {
		t.Fatalf("prepared %dx%d (%dx%d) thumb %d bytes %d", pr.w, pr.h, pr.ow, pr.oh, pr.tw, len(pr.full))
	}
	var im chatImg
	im.keep(pr, imgChatBytes)
	if im.Small || im.Drop || im.ID == "" || im.MIME == "" {
		t.Errorf("room for all: %+v", im)
	}
	im = chatImg{}
	im.keep(pr, len(pr.thumb))
	if !im.Small || im.Drop || im.W != 480 {
		t.Errorf("room for a thumbnail: %+v", im)
	}
	im = chatImg{}
	im.keep(pr, 10)
	if !im.Drop || im.ID != "" || len(im.data) == 0 {
		t.Errorf("no room: %+v", im)
	}
	if _, err := prepareImage([]byte("not a picture")); err == nil {
		t.Error("garbage accepted")
	}
}

func TestMarkdownSplitsPictures(t *testing.T) {
	bs := parseMarkdown("前 ![a](https://x/y.png) 后\n\n![b](data:image/png;base64,AAAA")
	var kinds []string
	for _, b := range bs {
		kinds = append(kinds, b.kind+":"+b.text)
	}
	if got := strings.Join(kinds, "|"); got != "p:前|img:a|p:后|img:b" {
		t.Fatalf("%q", got)
	}
}
