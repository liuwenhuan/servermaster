package actions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

func TestNettestMedia(t *testing.T) {
	env, _, _ := testEnv(t)
	reg := Default(env)
	old := mediaRunner.Media
	t.Cleanup(func() { mediaRunner.Media = old })
	var mu sync.Mutex
	var calls []string
	mediaRunner.Media = func(_ context.Context, _ *Env, id string, opt nettest.MediaOptions) (nettest.MediaResult, error) {
		ids, ipv := opt.IDs, opt.IPVersion
		mu.Lock()
		calls = append(calls, id+"|"+strings.Join(ids, ",")+"|"+string(rune('0'+ipv)))
		mu.Unlock()
		if id == "db-1" {
			return nettest.MediaResult{}, errors.New("ssh down")
		}
		r := nettest.MediaResult{IP: "203.0.113.10", Version: ipv, At: time.Now(), Items: []nettest.MediaItem{
			{ID: "netflix", Name: "Netflix", Group: "video", Status: nettest.MediaPartial, Region: "SG", Detail: "仅解锁自制剧（SG）", Ms: 900, Checked: "2026-11-14"}}}
		r.Summary.Partial = 1
		return r, nil
	}
	a, ok := reg.Get("nettest.media")
	if !ok || a.Risk != risk.Low || len(a.Covers) == 0 {
		t.Fatalf("action: %+v", a)
	}
	if strings.Contains(a.Summary, "Bilibili") {
		t.Error("the action still advertises the removed Bilibili HK/MO/TW probe")
	}
	call := func(args string) (Result, map[string]any, error) {
		res, err := reg.Call(context.Background(), Caller{Source: "assistant"}, "nettest.media", json.RawMessage(args)) // no Approve: only read-only runs
		var m map[string]any
		if err == nil {
			js, _ := json.Marshal(res.Data)
			_ = json.Unmarshal(js, &m)
		}
		return res, m, err
	}
	_, m, err := call(`{"server":"web-1","ids":["netflix"],"ipv":"6"}`)
	if err != nil {
		t.Fatal(err)
	}
	data := m["web-1"].(map[string]any)
	items := data["items"].([]any)
	it := items[0].(map[string]any)
	if len(items) != 1 || it["status"] != "partial" || it["region"] != "SG" || data["ip_version"].(float64) != 6 {
		t.Fatalf("%+v", data)
	}
	if len(calls) != 1 || calls[0] != "web-1|netflix|6" {
		t.Fatalf("calls %v", calls)
	}
	// two servers: one fails, the other still answers
	res, m, err := call(`{"servers":["web-1","db-1"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if m["db-1"].(map[string]any)["error"] != "ssh down" || m["web-1"].(map[string]any)["items"] == nil || !strings.Contains(res.Summary, "1") {
		t.Fatalf("%+v %q", m, res.Summary)
	}
	// bad arguments never reach the server
	n := len(calls)
	for _, args := range []string{`{"server":"web-1","ids":["netflix; rm -rf /"]}`, `{"server":"web-1","ids":["bilibili-hmt"]}`, `{"server":"web-1","ipv":"5"}`, `{"server":"nope"}`, `{}`} {
		if _, _, err := call(args); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	if len(calls) != n {
		t.Error("bad arguments reached the runner")
	}
}

func TestNettestMediaProgress(t *testing.T) {
	env, _, _ := testEnv(t)
	reg := Default(env)
	old := mediaRunner.Media
	t.Cleanup(func() { mediaRunner.Media = old })
	mediaRunner.Media = func(_ context.Context, _ *Env, id string, opt nettest.MediaOptions) (nettest.MediaResult, error) {
		var r nettest.MediaResult
		for i, it := range []nettest.MediaItem{
			{ID: "netflix", Name: "Netflix", Status: nettest.MediaUnlocked, Region: "JP", Detail: "ok"},
			{ID: "spotify", Name: "Spotify", Status: nettest.MediaFailed, Detail: "页面内容无法识别", Diag: "rule=spotify"},
		} {
			r.Items = append(r.Items, it)
			if opt.OnItem != nil {
				opt.OnItem(it, i+1, 2)
			}
		}
		return r, nil
	}
	var evs []StepProgress
	ctx := WithStepProgress(context.Background(), func(p StepProgress) { evs = append(evs, p) })
	if _, err := reg.Call(ctx, Caller{Source: "assistant"}, "nettest.media", json.RawMessage(`{"servers":["web-1","db-1"],"ids":["netflix","spotify"]}`)); err != nil {
		t.Fatal(err)
	}
	var data []StepProgress
	starts := 0
	for _, e := range evs {
		if e.Data == nil {
			starts++
			continue
		}
		data = append(data, e)
	}
	if starts != 2 || len(data) != 4 {
		t.Fatalf("events %+v", evs)
	}
	for _, e := range data {
		it := e.Data.(nettest.MediaItem)
		if e.Total != 4 || e.Done < 1 || e.Done > 4 || !strings.Contains(e.Item, " · "+it.Name) || (it.Status == nettest.MediaFailed) != (e.Err != "") {
			t.Errorf("%+v", e)
		}
		if it.Status == nettest.MediaFailed && it.Diag == "" {
			t.Error("Diag lost")
		}
	}
	if last := data[3]; last.Done != 4 {
		t.Errorf("done counter %d", last.Done)
	}
	// without a progress callback in ctx the action behaves as before
	if _, err := reg.Call(context.Background(), Caller{Source: "assistant"}, "nettest.media", json.RawMessage(`{"server":"web-1"}`)); err != nil {
		t.Fatal(err)
	}
}
