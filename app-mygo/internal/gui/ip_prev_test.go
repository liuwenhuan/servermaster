package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func routeCalls(ft *fakeTests) int {
	n := 0
	for _, c := range ft.Calls() {
		if strings.HasPrefix(c, "route:") {
			n++
		}
	}
	return n
}

func runAndWait(t *testing.T, a *App, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

// 先完整跑一次（延迟 + 路由），再只跑别的：路由不会再跑，页面上它是折叠的「上次结果（本次未测）」。
func TestEarlierResultsAreMarkedAndFolded(t *testing.T) {
	for _, only := range []string{"speed", "rep", "media"} {
		t.Run(only, func(t *testing.T) {
			a, ft, fi := ipApp(t)
			onlyTarget(a, "ct")
			tt := openIPPanel(t, a, 1100, 2400)
			p := a.test
			runAndWait(t, a, tt, "开始测试")
			pumpUntil(t, a, tt, "first run", func() bool { return p.phase == "done" })
			settle(tt)
			if routeCalls(ft) != 1 {
				t.Fatalf("route calls after the first run: %v", ft.Calls())
			}
			runAndWait(t, a, tt, "再测一次")
			settle(tt)
			// the ticks of the first run are remembered: untick latency and route
			tt.Click("延迟与丢包")
			tt.Click("回程路由")
			switch only {
			case "speed":
				tt.Click("带宽测速")
			case "rep":
				tt.Click("IP 纯净度")
			case "media":
				tt.Click("流媒体解锁")
			}
			tt.Frame()
			if p.cfg.Route || p.cfg.Latency {
				t.Fatalf("ticks: lat=%v route=%v", p.cfg.Latency, p.cfg.Route)
			}
			runAndWait(t, a, tt, "开始测试")
			pumpUntil(t, a, tt, "second run", func() bool { return p.phase == "done" })
			settle(tt)
			if n := routeCalls(ft); n != 1 {
				t.Fatalf("a route test ran again: %v", ft.Calls())
			}
			for _, c := range ft.Calls() {
				if strings.HasPrefix(c, "latency:") && only != "" && strings.Count(strings.Join(ft.Calls(), ","), "latency:") > 1 {
					t.Fatalf("latency ran again: %v", ft.Calls())
				}
			}
			_ = fi
			wantTexts(t, tt, "回程路由 · 上次结果", "（本次未测）", "延迟与丢包 · 上次结果")
			for _, h := range fakeHops["ct"] {
				noTexts(t, tt, h.IP) // folded: no hop of the earlier route on the page
			}
			noTexts(t, tt, "回程路由 · 今天", "延迟与丢包 · 今天")
			tt.Click(tr("回程路由") + " · 上次结果 " + clock(p.results("hk-cn2-gia").Routes["ct"].At) + "（本次未测）")
			tt.Frame()
			if !tt.HasText(fakeHops["ct"][0].IP) {
				t.Fatalf("unfolding shows nothing: %q", tt.Texts())
			}
		})
	}
}

// 勾选的记忆：取消勾选的路由，下次打开面板仍然是取消的；IP 纯净度和流媒体永远不记。
func TestTicksAreRemembered(t *testing.T) {
	a, _, _ := ipApp(t)
	onlyTarget(a, "ct")
	tt := openIPPanel(t, a, 1100, 2000)
	p := a.test
	p.cfg.Route, p.cfg.Latency, p.cfg.Rep, p.cfg.Media = false, true, true, true
	tt.Click("开始测试")
	pumpUntil(t, a, tt, "done", func() bool { return p.phase == "done" })
	a.closeTest()
	a.openTests([]string{"hk-cn2-gia"})
	if a.test.cfg.Route || !a.test.cfg.Latency || a.test.cfg.Rep || a.test.cfg.Media {
		t.Fatalf("remembered ticks: %+v", a.test.cfg)
	}
	// a card button does not change the ticks either
	settle(tt)
	if err := tt.Click("重新检测纯净度"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "card run", func() bool { return a.test.phase == "done" && a.test.runs["hk-cn2-gia"] != nil })
	if a.test.cfg.Route || a.test.cfg.Rep {
		t.Fatalf("a card run changed the ticks: %+v", a.test.cfg)
	}
}
