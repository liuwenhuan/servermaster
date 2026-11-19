package gui

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
)

// distinctColors counts how many different colours a column of pixels takes: a flat ground has one, the glass look's
// field of colour many.
func distinctColors(tt *ui.Tester, x, y0, y1 int) int {
	img := tt.Image()
	seen := map[color.RGBA]bool{}
	for y := y0; y < y1; y += 4 {
		r, g, b, a := img.At(x, y).RGBA()
		seen[color.RGBA{uint8(r >> 10), uint8(g >> 10), uint8(b >> 10), uint8(a >> 10)}] = true
	}
	return len(seen)
}

// With the glass look on, a panel that covers the phone's window (the detail, the assistant, a form, the commands) shows the
// field of colour of the glass behind it, like the overview and the settings do; with it off the ground stays flat.
func TestPhoneCoveringPanelShowsTheGlassField(t *testing.T) {
	asPhone(t)
	count := map[bool]int{}
	for _, glass := range []bool{false, true} {
		a := fixture(t)
		if glass {
			a.glass = glassRegular
		}
		tt := ui.NewTester(a.View, 390, 780)
		settle(tt)
		a.openDetail("tokyo-web-01")
		settle(tt)
		shot(t, tt, map[bool]string{false: "glass-off-detail", true: "glass-on-detail"}[glass])
		img := tt.Image()
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		// a strip down the right edge of the panel, where there is no text: only the ground
		count[glass] = distinctColors(tt, w-6, h/4, h*3/4)
	}
	if count[true] <= count[false] {
		t.Errorf("the covering panel does not show the glass field: %d colours with glass, %d without", count[true], count[false])
	}
}
