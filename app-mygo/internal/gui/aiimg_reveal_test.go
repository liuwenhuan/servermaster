package gui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// A picture whose address the model wrote with a placeholder (a server's IP) is a real address once shown: a click asks
// first and says what would be sent where; only "仍然加载" fetches it. An address without such a value loads at once.
func TestAIImgRevealedAddressAsksFirst(t *testing.T) {
	pic := imgTestPNG(t, 120, 80)
	var total atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		w.Header().Set("Content-Type", "image/png")
		w.Write(pic)
	}))
	defer srv.Close()
	old := netImgClient
	netImgClient = func() *http.Client { return srv.Client() }
	defer func() { netImgClient = old }()

	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	host := "127.0.0.1:" + port
	reply := fmt.Sprintf("监控图：\n\n![面板](http://‹fra-db-01.ip›:%s/a.png)\n\n完", port)
	a, _, _, tt := fgSetup(t, 1100, 900, say(reply))
	typeAndSend(t, tt, "看监控图")
	pumpUntil(t, a, tt, "reply", func() bool { return tt.HasText("完") && !a.ai.busy })
	settle(tt)

	card := fmt.Sprintf("网络图片「面板」（%s），点击加载", host)
	r := findLabel(t, a, tt, card)
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	settle(tt)
	note := fmt.Sprintf("这个地址包含你服务器的真实信息（127.0.0.1），打开会发给 %s。", host)
	if !tt.HasText(note) {
		t.Fatalf("no warning %q: %q", note, tt.Texts())
	}
	if n := total.Load(); n != 0 {
		t.Fatalf("%d requests before the user confirmed", n)
	}
	shotPanel(t, tt, "aiimg-reveal-ask")

	// "不加载" goes back to the card; nothing is sent
	if err := tt.Click("不加载"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if _, ok := tt.Find(card); !ok || total.Load() != 0 {
		t.Fatalf("after cancel: card %v, %d requests", ok, total.Load())
	}

	// asked again, then confirmed: fetched once
	r = findLabel(t, a, tt, card)
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	settle(tt)
	if err := tt.Click("仍然加载"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "picture", func() bool { _, ok := tt.Find("图片 面板，点击放大"); return ok })
	if n := total.Load(); n != 1 {
		t.Fatalf("%d requests, want 1", n)
	}
}
