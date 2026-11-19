package gui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/core"
)

func waitFor(t *testing.T, tt *ui.Tester, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
		a := updates
		for _, ch := range a {
			for len(ch) > 0 {
				(<-ch)()
			}
		}
		settle(tt)
		if ok() {
			return
		}
	}
	t.Fatalf("timeout waiting for %s: %q", what, tt.Texts())
}

func TestModelSettings(t *testing.T) {
	a := fixture(t)
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.Header.Get("Authorization"), "bad") {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":{"message":"Incorrect API key"}}`))
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"pong"}}]}`))
	}))
	defer srv.Close()

	for _, size := range [][2]int{{420, 830}, {1100, 760}} {
		name := map[bool]string{true: "wide", false: "narrow"}[size[0] > 800]
		a.openSettings("AI助手")
		tt := ui.NewTester(a.View, size[0], size[1])
		settle(tt)
		if !tt.HasText("还没有模型") && name == "narrow" {
			t.Fatalf("empty: %q", tt.Texts())
		}
		if name == "narrow" {
			shot(t, tt, "models-empty-narrow")
		}
		if err := tt.Click("添加模型"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		e := a.settings.mdl.edit
		e.name, e.url, e.model, e.key = "测试云端 "+name, srv.URL, "m1", "sk-bad"
		if err := tt.Click("测试连接"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "probe error", func() bool { return e.probe != nil })
		if e.probe.OK || !strings.Contains(e.probe.Error, "Incorrect API key") {
			t.Fatalf("probe %+v", e.probe)
		}
		shot(t, tt, "models-probe-fail-"+name)
		e.key = "sk-good"
		if err := tt.Click("测试连接"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "probe ok", func() bool { return e.probe != nil && e.probe.OK })
		if gotAuth != "Bearer sk-good" {
			t.Fatalf("auth header %q", gotAuth)
		}
		if err := tt.Click("保存"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if a.settings.mdl.edit != nil {
			t.Fatalf("not saved: %s", a.settings.mdl.edit.err)
		}
		list, _ := a.Core.Providers(context.Background())
		var p core.ProviderInfo
		for _, x := range list {
			if strings.HasSuffix(x.Name, name) {
				p = x
			}
		}
		if !p.HasKey || p.Model != "m1" {
			t.Fatalf("stored %+v", list)
		}
		b, err := a.Secrets.Get(core.ProviderKey(p.ID))
		if err != nil || string(b) != "sk-good" {
			t.Fatalf("keychain: %q %v", b, err)
		}
		if strings.Contains(p.SecretRef, "sk-") {
			t.Fatal("secret leaked into the row")
		}
		shot(t, tt, "models-list-"+name)
	}
	// Two providers: the first is default; switch it.
	tt := ui.NewTester(a.View, 1100, 720)
	a.openSettings("AI助手")
	settle(tt)
	if err := tt.Click("设为默认"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.Core.Store.DefaultProviderID(context.Background()) == "" {
		t.Fatal("no default")
	}
	// Ollama preset: local, no key.
	if err := tt.Click("添加本机 Ollama"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	e := a.settings.mdl.edit
	if e.url != "http://localhost:11434/v1" || !e.local {
		t.Fatalf("preset %+v", e)
	}
	shot(t, tt, "models-ollama")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	list, _ := a.Core.Providers(context.Background())
	if len(list) != 3 || !list[2].Trusted || list[2].HasKey {
		t.Fatalf("after ollama: %+v", list)
	}
	// Delete removes the key too.
	id := list[0].ID
	_ = tt.Click("删除")
	settle(tt)
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if _, err := a.Secrets.Get(core.ProviderKey(id)); err == nil {
		t.Fatal("key survived delete")
	}
}
