package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/vpsmaster/app-mygo/internal/monitor"
)

// A server whose detail is open is polled every second, and each sample moves its numbers by a hair.
// Animating every hair kept the window drawing at the display's rate for good (43% of a core on a real
// GPU); small moves must update the view without asking for frames, big ones keep their motion.
func TestSmallRefreshesDoNotKeepTheWindowAnimating(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.detail = "tokyo-web-01"
	settle(tt)
	if tt.FramePending() {
		t.Fatal("the window keeps asking for frames before any sample arrives")
	}
	push := func(mut func(s *monitor.Snapshot)) {
		s := a.snaps["tokyo-web-01"]
		mut(&s)
		s.LastSeen = time.Now()
		a.apply(map[string]monitor.Snapshot{"tokyo-web-01": s})
		tt.Frame()
	}
	cpu := a.snaps["tokyo-web-01"].CPU
	for i := 1; i <= 6; i++ {
		// the CPU jitters around where it was (its meter would follow a real drift), memory and disk creep
		push(func(s *monitor.Snapshot) { s.CPU = cpu + float64(i%2*2); s.MemUsed += 8 << 20; s.DiskUsed += 1 << 20 })
		if tt.FramePending() {
			t.Fatalf("a small refresh (#%d) leaves the window asking for frames: it would never rest at a 1 s poll", i)
		}
		tt.Advance(time.Second)
	}
	// A real change still moves: the memory meter and the digits animate.
	push(func(s *monitor.Snapshot) { s.CPU, s.MemUsed = 80, 1900<<20 })
	if !tt.FramePending() {
		t.Fatal("a big change no longer animates")
	}
	settle(tt)
	if tt.FramePending() {
		t.Fatal("the motion of a big change never ends")
	}
}

// Every screen must come to rest: once its entry motion is over, a window that nothing touches asks for no
// frames at all. A screen that keeps asking (a pulse, a loop, a tween that never lands) costs a full frame at
// the display's rate for as long as it is open, which on a real GPU is tens of percent of a core.
func TestEveryScreenComesToRest(t *testing.T) {
	screens := []struct {
		name string
		open func(a *App)
	}{
		{"overview", func(a *App) {}},
		{"detail", func(a *App) { a.openDetail("tokyo-web-01") }},
		{"tests-setup", func(a *App) { a.openTests([]string{"hk-cn2-gia"}) }},
		{"billing", func(a *App) { a.openBilling() }},
		{"settings", func(a *App) { a.openSettings("导入与导出") }},
		{"settings-tests", func(a *App) { a.openSettings("网络测试参数") }},
		{"settings-billing", func(a *App) { a.openSettings("费用") }},
		{"form-new", func(a *App) { a.openForm("") }},
		{"form-edit", func(a *App) { a.openForm("tokyo-web-01") }},
		{"batch", func(a *App) { a.openBatch([]string{"tokyo-web-01", "fra-db-01"}) }},
	}
	for _, dark := range []bool{false, true} {
		for _, sc := range screens {
			name := sc.name + map[bool]string{false: "-light", true: "-dark"}[dark]
			t.Run(name, func(t *testing.T) {
				a, _, _, _ := m34App(t)
				a.isDark = func() bool { return dark }
				tt := ui.NewTester(a.View, 1100, 720)
				settle(tt)
				sc.open(a)
				settle(tt)
				if tt.FramePending() {
					t.Fatalf("%s keeps asking for frames after settling", name)
				}
				// Time passing with nothing happening must not wake it either.
				tt.Advance(3 * time.Second)
				if tt.FramePending() {
					t.Fatalf("%s asks for frames when nothing changes", name)
				}
			})
		}
	}
}

// A new sample must not start any motion of its own on the cards: with several servers polled every few
// seconds, a pulse per sample ran back to back and the window drew at the display's rate for good (5% of a
// core on average over 15 minutes on a real GPU, 0.8% without).
func TestSamplesDoNotMakeTheCardsMove(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	for round := 0; round < 6; round++ {
		tt.Advance(5 * time.Second)
		batch := map[string]monitor.Snapshot{}
		for id, s := range a.snaps {
			s.LastSeen = tt.Now()
			batch[id] = s
		}
		a.apply(batch)
		tt.Frame()
		if tt.FramePending() {
			t.Fatalf("round %d: fresh samples keep the window asking for frames", round+1)
		}
	}
}

// The motion of both builds comes from shared/design/tokens.json; the few values that cannot be read at
// package initialisation must still agree with it.
func TestMotionAgreesWithTokens(t *testing.T) {
	if hopStep != motion.ms("hopInterval") {
		t.Errorf("hopStep %v, tokens say %v", hopStep, motion.ms("hopInterval"))
	}
	for _, n := range []string{"cardIn", "dock", "dockNarrow", "rise", "pop", "hopIn"} {
		_ = motion.from(n) // panics when a motion has no start
	}
	if c := motion.Calm; c.BarMoveMin <= 0 || c.TrafficMoveMin <= 0 || c.NumberMoveMin <= 0 {
		t.Errorf("calm thresholds %+v", c)
	}
}
