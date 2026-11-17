package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/monitor"
)

func bannerOK(id string) monitor.Snapshot {
	return monitor.Snapshot{ID: id, Status: monitor.OK, HasRates: true, CPU: 20, MemUsed: 1 << 30, MemTotal: 4 << 30}
}

func bannerWarn(id string) monitor.Snapshot {
	s := bannerOK(id)
	s.Status, s.Reasons, s.CPU = monitor.Warn, []string{"CPU 偏高"}, 75
	return s
}

// bannerFixture is the overview with every server fine and no banner.
func bannerFixture(t *testing.T, reduce bool) (*App, *ui.Tester) {
	t.Helper()
	a := fixture(t)
	all := map[string]monitor.Snapshot{}
	for _, s := range a.servers {
		all[s.ID] = bannerOK(s.ID)
	}
	a.apply(all)
	tt := ui.NewTesterWith(a.View, 1100, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: reduce}})
	tt.Frame()
	if tt.HasText("需要处理") {
		t.Fatalf("no event, no banner: %q", tt.Texts())
	}
	return a, tt
}

func cardY(t *testing.T, tt *ui.Tester) float32 {
	t.Helper()
	r, ok := tt.Find("tokyo-web-01")
	if !ok {
		t.Fatalf("no card: %q", tt.Texts())
	}
	return r.Y
}

// A warning that comes and goes at every poll (a CPU around its threshold) used to make the banner come and go with
// it, and the whole page jump by its height each time. It now shows once and stays while the problem keeps coming
// back; the cards stay where they are.
func TestAttnBannerDoesNotFlapWithTheEvents(t *testing.T) {
	a, tt := bannerFixture(t, true)
	y0 := cardY(t, tt)

	// A blip shorter than attnShowAfter never shows.
	a.apply(map[string]monitor.Snapshot{"fra-db-01": bannerWarn("fra-db-01")})
	tt.Frame()
	tt.Advance(time.Second)
	a.apply(map[string]monitor.Snapshot{"fra-db-01": bannerOK("fra-db-01")})
	tt.Advance(attnHideAfter)
	tt.Frame()
	if tt.HasText("需要处理") || cardY(t, tt) != y0 || a.attn.banner.flips != 0 {
		t.Fatalf("a one-second blip moved the page: flips %d, texts %q", a.attn.banner.flips, tt.Texts())
	}

	// Warn and OK at every 30 s poll for five minutes.
	poll := 30 * time.Second
	var yShown float32
	for i := range 10 {
		snap := bannerWarn("fra-db-01")
		if i%2 == 1 {
			snap = bannerOK("fra-db-01")
		}
		a.apply(map[string]monitor.Snapshot{"fra-db-01": snap})
		tt.Frame()
		for step := time.Duration(0); step < poll; step += 5 * time.Second {
			tt.Advance(5 * time.Second)
			tt.Frame()
			if i == 0 && step == 0 {
				yShown = cardY(t, tt)
				continue
			}
			if !tt.HasText("需要处理") {
				t.Fatalf("poll %d +%v: the banner went away between two warnings", i, step)
			}
			if y := cardY(t, tt); y != yShown {
				t.Fatalf("poll %d +%v: the cards moved from %v to %v", i, step, yShown, y)
			}
		}
	}
	if a.attn.banner.flips != 1 {
		t.Fatalf("the banner changed %d times; want once (it showed)", a.attn.banner.flips)
	}
	if yShown <= y0 {
		t.Fatalf("the banner should push the cards down: %v -> %v", y0, yShown)
	}
	shot(t, tt, "attn-banner-steady")

	// The problem is gone for good: the banner keeps what it showed (no "all fine" note), then goes once.
	a.apply(map[string]monitor.Snapshot{"fra-db-01": bannerOK("fra-db-01")})
	tt.Advance(5 * time.Second)
	tt.Frame()
	if tt.HasText("都处理好了") || !tt.HasText("1 件事需要处理") || cardY(t, tt) != yShown {
		t.Fatalf("while it waits to go the banner should stay as it was: %q", tt.Texts())
	}
	tt.Advance(attnHideAfter)
	tt.Frame()
	if tt.HasText("需要处理") || cardY(t, tt) != y0 || a.attn.banner.flips != 2 {
		t.Fatalf("the banner should have gone once: flips %d, y %v, texts %q", a.attn.banner.flips, cardY(t, tt), tt.Texts())
	}
}

// The banner slides open: the cards move down over a few frames, never backwards.
func TestAttnBannerSlides(t *testing.T) {
	a, tt := bannerFixture(t, false)
	y0 := cardY(t, tt)
	a.apply(map[string]monitor.Snapshot{"fra-db-01": bannerWarn("fra-db-01")})
	tt.Frame()
	tt.Advance(attnShowAfter)
	var ys []float32
	for range 8 {
		tt.Advance(40 * time.Millisecond)
		ys = append(ys, cardY(t, tt))
	}
	tt.Advance(time.Second)
	end := cardY(t, tt)
	mid := 0
	for i, y := range ys {
		if i > 0 && y < ys[i-1] {
			t.Fatalf("the cards went back up: %v", ys)
		}
		if y > y0 && y < end {
			mid++
		}
	}
	if end <= y0 || mid == 0 {
		t.Fatalf("no slide from %v to %v: %v", y0, end, ys)
	}
}

// What the user does in the banner shows at once; a change from the data waits while the pointer is over the list,
// but not for ever.
func TestAttnBannerStep(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	var b attnBanner
	if s, _ := b.step(t0, false, false); s {
		t.Fatal("starts hidden")
	}
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	if s, w := b.step(at(0), true, true); s || w != attnShowAfter {
		t.Fatalf("show waits: %v %v", s, w)
	}
	if s, w := b.step(at(attnShowAfter), true, true); s || w <= 0 {
		t.Fatalf("held back while pointing at the list: %v %v", s, w)
	}
	if s, _ := b.step(at(attnShowAfter+time.Second), true, false); !s {
		t.Fatal("shows once the pointer leaves")
	}
	// Pointing at the list for ever does not hold it back for ever.
	b = attnBanner{}
	b.step(t0, false, false)
	b.step(at(0), true, true)
	if s, _ := b.step(at(attnShowAfter+attnHoldMax), true, true); !s {
		t.Fatal("held back longer than attnHoldMax")
	}
	// The user's own decision: at once.
	b.urgent = true
	if s, _ := b.step(at(attnShowAfter+attnHoldMax+time.Millisecond), false, true); s {
		t.Fatal("the user's change should show at once")
	}
}
