package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestParseAmount(t *testing.T) {
	for in, want := range map[string]float64{"500": 500, " 12.5 ": 12.5, "1,5": 1.5, "": 0, "abc": 0, "-3": 0, "0": 0, "1e9": 0, "NaN": 0, "Inf": 0} {
		if got := parseAmount(in); got != want {
			t.Errorf("parseAmount(%q) = %v, want %v", in, got, want)
		}
	}
}

// The calibration row is a number field, the unit and the button on one line inside the sheet, with no − and + buttons.
func TestCalibrateRowFitsTheSheet(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1300)
	a.openDetail("hk-cn2-gia")
	settle(tt)
	btn, ok := tt.Find("校准")
	if !ok {
		t.Fatalf("no calibrate button: %q", tt.Texts())
	}
	var in, seg, buttons int
	for _, n := range tt.AccessAll() {
		if n.Bounds.Y < btn.Y-20 || n.Bounds.Y > btn.Y+20 || n.Bounds.X < 380 {
			continue
		}
		switch {
		case n.Role == ui.RoleTextField:
			in++
		case n.Name == "GB" || n.Name == "TB":
			seg++
		case n.Role == ui.RoleButton:
			buttons++
		}
		if n.Bounds.X+n.Bounds.W > 1100-8 {
			t.Errorf("%q (%+v) runs out of the sheet", n.Name, n.Bounds)
		}
	}
	if in != 1 || seg != 2 || buttons != 1 {
		t.Errorf("the row has the field, GB and TB and the one button: %d %d %d", in, seg, buttons)
	}
}

// The renew link is at the end of the 价格 row of the cost block, and the detail no longer ends with a button.
func TestRenewLinkInTheCostBlock(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1300)
	urls := captureURLs(a)
	a.openDetail("tokyo-web-01") // has a renewal page, due in 3 days, not auto-renewing
	settle(tt)
	link, ok := tt.Find("去续费")
	price, ok2 := tt.Find("价格")
	if !ok || !ok2 {
		t.Fatalf("no link or no price row: %q", tt.Texts())
	}
	if d := link.Y - price.Y; d > 12 || d < -12 {
		t.Errorf("the link is not on the price row: link %+v, row %+v", link, price)
	}
	n := 0
	for _, x := range tt.AccessAll() {
		if x.Name == "去续费" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d 去续费 on the page, want the one link", n)
	}
	if err := tt.Click("去续费"); err != nil {
		t.Fatal(err)
	}
	if got := urls(); len(got) != 1 || got[0] != "https://example.com/renew" {
		t.Errorf("the link opened %v", got)
	}
	// a host without a renewal page: the link is there but does nothing
	a.openDetail("hk-cn2-gia")
	settle(tt)
	if err := tt.Click("去续费"); err != nil {
		t.Fatal(err)
	}
	if got := urls(); len(got) != 0 {
		t.Errorf("nothing to open, yet %v", got)
	}
}

// The calibration field offers MB, GB and TB; it starts on GB, and the figure typed is in the unit chosen.
func TestCalibrateUnits(t *testing.T) {
	a, _, _, ftr := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1300)
	a.openDetail("hk-cn2-gia")
	settle(tt)
	for _, name := range []string{"MB", "GB", "TB"} {
		if _, ok := accessNode(tt, name); !ok {
			t.Errorf("no %s in the unit picker", name)
		}
	}
	if a.cal == nil || a.cal.unit != calUnitGB {
		t.Fatalf("starts on GB: %+v", a.cal)
	}
	for unit, want := range map[int]int64{0: 500 * mbyte, 1: 500 * gbyte, 2: 500 * tbyte} {
		a.cal.val, a.cal.unit = 500, unit
		tt.Frame()
		if err := tt.Click("校准"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		ftr.mu.Lock()
		got := ftr.calls[len(ftr.calls)-1]
		ftr.mu.Unlock()
		if got != want {
			t.Errorf("unit %d: calibrated to %d, want %d", unit, got, want)
		}
		a.cal.unit = unit // the form clears the figure after a calibration, not the unit
		settle(tt)
	}
}

// The address is shown once in the detail, in its own card; the header only says what the system is.
func TestDetailHeaderDoesNotRepeatTheAddress(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 900)
	settle(tt)
	count := func() int {
		s, _ := a.Core.Server("tokyo-web-01")
		n := 0
		for _, x := range tt.Texts() {
			if x == hostPort(s) {
				n++
			}
		}
		return n
	}
	before := count()
	a.openDetail("tokyo-web-01")
	settle(tt)
	if after := count(); after != before+1 {
		t.Errorf("the detail should add the address once (the IP card): %d before, %d after", before, after)
	}
}

// The detail's buttons share one line evenly: the same width and the same gaps, with 传文件 among them.
func TestDetailButtonsShareOneLine(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 1400)
	a.openDetail("tokyo-web-01")
	settle(tt)
	var bs []ui.Rect
	for _, name := range []string{"问助手", "打开终端", "传文件"} {
		var found ui.Rect
		ok := false
		for _, n := range tt.AccessAll() {
			if n.Name == name && n.Role == ui.RoleButton && n.Bounds.X > 360 { // the detail is the sheet at the right (the overview keeps 360)
				found, ok = n.Bounds, true
			}
		}
		if !ok {
			t.Fatalf("no %q button in the detail: %q", name, tt.Texts())
		}
		bs = append(bs, found)
	}
	near := func(x, y float32) bool { return x-y < 1.5 && y-x < 1.5 }
	for _, b := range bs[1:] {
		if !near(b.Y, bs[0].Y) || !near(b.W, bs[0].W) {
			t.Errorf("not on one line with the same width: %+v vs %+v", b, bs[0])
		}
	}
	if g1, g2 := bs[1].X-(bs[0].X+bs[0].W), bs[2].X-(bs[1].X+bs[1].W); !near(g1, g2) {
		t.Errorf("the gaps differ: %v and %v", g1, g2)
	}
	if end := bs[2].X + bs[2].W; end < 1300-30 {
		t.Errorf("the buttons stop at %v, short of the sheet's right edge", end)
	}
}
