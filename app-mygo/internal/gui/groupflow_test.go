package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Card mode: each group has a header and its cards in a grid under it, one group under the other, with no frame.
func TestGroupsAreHeaderAndGridWithoutFrames(t *testing.T) {
	for _, w := range []int{1400, 900, 600, 420} {
		a := fixture(t)
		tt := ui.NewTesterWith(a.View, w, 900, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		settle(tt)
		gh, ok1 := tt.Find("生产")
		gb, ok2 := tt.Find("备份")
		if !ok1 || !ok2 {
			t.Fatalf("w%d: group headers missing: %q", w, tt.Texts())
		}
		if gb.Y <= gh.Y {
			t.Errorf("w%d: the 备份 group is not under 生产", w)
		}
		// Every card of a group lies under its header and above the next group's header.
		for _, c := range []struct {
			alias    string
			from, to float32
		}{{"tokyo-web-01", gh.Y, gb.Y}, {"fra-db-01", gh.Y, gb.Y}, {"hk-cn2-gia", gh.Y, gb.Y}} {
			r, ok := tt.Find(c.alias)
			if !ok {
				continue // a narrow window may scroll it out of view
			}
			if r.Y < c.from || r.Y > c.to {
				t.Errorf("w%d: %s (y=%.0f) is not in its group (%.0f–%.0f)", w, c.alias, r.Y, c.from, c.to)
			}
		}
		if w == 1400 {
			shot(t, tt, "groups-plain-1400")
		}
		if w == 420 {
			shot(t, tt, "groups-plain-420")
		}
	}
}
