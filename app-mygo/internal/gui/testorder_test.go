package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// textY is the top of the first text that starts with prefix, ok=false when none is on screen.
func textY(tt *ui.Tester, prefix string) (float32, bool) {
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, prefix) {
			if r, ok := tt.Find(s); ok {
				return r.Y, true
			}
		}
	}
	return 0, false
}

func countText(tt *ui.Tester, s string) int {
	n := 0
	for _, x := range tt.Texts() {
		if x == s {
			n++
		}
	}
	return n
}

// The network-test sidebar: results read 延迟 first and 回程路由 after it, no speed dial anywhere, and the
// trailing "* * *" hops of a trace are cut (a timeout between answering hops stays) with a note saying so.
func TestTestOrderNoGaugeTrimmedHops(t *testing.T) {
	a, ft, _, _ := m34App(t)
	onlyTarget(a, "ct")
	ft.hops = map[string][]hopRes{"ct": {
		{N: 1, IP: "10.10.0.1", Tag: "内网", Loc: "内网", RTT: 0.38, Private: true},
		{N: 2, IP: "203.0.113.1", ASN: "AS136038", Tag: "AS136038", TagKind: "pv", Loc: "香港 · DMIT", RTT: 0.71},
		{N: 3, Loss: 100}, // between answering hops: kept
		{N: 4, IP: "59.43.248.214", ASN: "AS4809", Tag: "CN2 GIA", TagKind: "cn2", Loc: "上海", RTT: 28.4},
		{N: 5, Loss: 100}, {N: 6, Loss: 100}, {N: 7, Loss: 100}, {N: 8, Loss: 100}, // the tail: cut
	}}
	ft.block = true // the speed step keeps running so the live card stays up
	tt := ui.NewTester(a.View, 1100, 1000)
	a.openTests([]string{"hk-cn2-gia"})
	p := a.test
	p.cfg.Latency, p.cfg.Route, p.cfg.Speed = true, true, true
	settle(tt)
	if err := tt.Click("开始测试"); err != nil {
		t.Fatal(err)
	}
	r := p.runs["hk-cn2-gia"]
	noGauge := func(when string) {
		t.Helper()
		if _, ok := tt.Access("测速仪表盘"); ok {
			t.Errorf("the speed dial is still drawn (%s)", when)
		}
	}
	pumpUntil(t, a, tt, "latency step", func() bool { return r.stage == kindLatency })
	noGauge("latency")
	pumpUntil(t, a, tt, "route result", func() bool { return len(r.routes) == 1 })
	noGauge("route")
	for i := 0; i < 12; i++ {
		tt.Advance(hopStep + 5*time.Millisecond)
		tt.Frame()
	}
	note := "之后 4 跳无响应，已省略"
	wantTexts(t, tt, "59.43.248.214", note)
	if n := countText(tt, "*"); n != 1 {
		t.Errorf("live hops: %d timeout rows, want 1 (the middle one); texts %q", n, tt.Texts())
	}
	pumpUntil(t, a, tt, "speed progress", func() bool { return len(r.live) == len(ft.speedProg) })
	tt.Frame()
	noGauge("speed")
	wantTexts(t, tt, "941 Mbps")
	shot(t, tt, "nettest-live-speed")

	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return p.phase == "done" })
	settle(tt)
	noGauge("done")
	order := func(when string) {
		t.Helper()
		yl, okl := textY(tt, "延迟与丢包 · ")
		yr, okr := textY(tt, "回程路由 · ")
		if !okl || !okr {
			t.Fatalf("%s: latency %v route %v in %q", when, okl, okr, tt.Texts())
		}
		if yl >= yr {
			t.Errorf("%s: 延迟 (y=%v) should come before 回程路由 (y=%v)", when, yl, yr)
		}
	}
	order("after the run")
	wantTexts(t, tt, note)
	if n := countText(tt, "*"); n != 1 {
		t.Errorf("result hops: %d timeout rows, want 1", n)
	}
	shot(t, tt, "nettest-done-order")

	// The stored results on the setup page read in the same order.
	if err := tt.Click("再测一次"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	order("setup page")
}

func TestTrimHopsGUI(t *testing.T) {
	hops := []hopRes{{N: 1, IP: "1.1.1.1", RTT: 1}, {N: 2}, {N: 3, IP: "2.2.2.2", RTT: 2}, {N: 4}, {N: 5}}
	kept, omitted := trimHops(hops)
	if len(kept) != 3 || omitted != 2 {
		t.Fatalf("kept %d omitted %d", len(kept), omitted)
	}
}
