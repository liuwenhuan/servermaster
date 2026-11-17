package gui

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The 自动续费 switch sits in the vertical middle of the inputs in its row.
func TestAutoRenewSwitchIsCentred(t *testing.T) {
	for _, s := range []float32{1, 1.3} {
		a := fixture(t)
		tt := ui.NewTesterWith(a.View, 1100, 1700, testTextScaleOpts(s))
		settle(tt)
		a.openForm("")
		settle(tt)
		var sw, combo, price ui.Rect
		var haveSw, haveCombo bool
		for _, in := range tt.AccessAll() {
			switch in.Role {
			case ui.RoleSwitch:
				if in.Bounds.H > 0 {
					sw, haveSw = in.Bounds, true
				}
			case ui.RoleComboBox:
				if in.Bounds.H > 0 && !haveCombo && math.Abs(float64(in.Bounds.Y-sw.Y)) < 80 {
					combo = in.Bounds
				}
			}
		}
		_ = price
		for _, in := range tt.AccessAll() {
			if in.Role == ui.RoleComboBox && in.Bounds.H > 0 && math.Abs(float64(in.Bounds.Y+in.Bounds.H/2-(sw.Y+sw.H/2))) < 30 {
				combo, haveCombo = in.Bounds, true
			}
		}
		if !haveSw || !haveCombo {
			t.Fatalf("scale %v: switch %v combo %v", s, haveSw, haveCombo)
		}
		d := (sw.Y + sw.H/2) - (combo.Y + combo.H/2)
		t.Logf("scale %v: switch %+v combo %+v offset %.1f", s, sw, combo, d)
		if math.Abs(float64(d)) > 1.5 {
			t.Errorf("scale %v: the switch is %.1fpx off the middle of the input beside it", s, d)
		}
	}
}
