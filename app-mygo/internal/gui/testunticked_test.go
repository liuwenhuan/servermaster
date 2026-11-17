package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A kind that is not ticked is not run: no route test when only another one is chosen, from the setup page and from
// the buttons of the IP and streaming cards.
func TestUntickedRouteIsNotRun(t *testing.T) {
	a, ft, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1000)
	settle(tt)
	a.openTests([]string{"hk-cn2-gia"})
	settle(tt)
	if err := tt.Click("回程路由"); err != nil { // untick it
		t.Fatal(err)
	}
	if err := tt.Click("带宽测速"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.test.cfg.Route || !a.test.cfg.Speed {
		t.Fatalf("ticks: route=%v speed=%v", a.test.cfg.Route, a.test.cfg.Speed)
	}
	if err := tt.Click("开始测试"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for a.test.phase != "done" && time.Now().Before(deadline) {
		pumpUntilTest(t, a, tt)
	}
	for _, c := range ft.Calls() {
		if strings.HasPrefix(c, "route:") {
			t.Errorf("a route test ran although it was not ticked: %v", ft.Calls())
			break
		}
	}
	if tt.HasText("回程路由 ·") {
		t.Errorf("a route result is shown: %q", tt.Texts())
	}
}

func pumpUntilTest(t *testing.T, a *App, tt *ui.Tester) {
	t.Helper()
	ch := updates[a]
	select {
	case fn := <-ch:
		fn()
		tt.Frame()
	case <-time.After(20 * time.Millisecond):
		tt.Frame()
	}
}
