package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Saving the edit form with a traffic quota added shows on the card at once, and a host whose history log is open is
// marked like one whose detail is open.
func TestEditRefreshesCardAndLogMarksHost(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTesterWith(a.View, 1300, 900, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Advance(600e6)
	tt.Frame()
	if ti, ok := a.trafficCache["tokyo-web-01"]; ok && ti.Quota > 0 {
		t.Fatal("quota before the edit")
	}
	a.openForm("tokyo-web-01")
	tt.Frame()
	b := a.form.bill
	if b == nil {
		t.Skip("no billing in this build")
	}
	b.quota, b.unitIdx, b.due = 500, 0, "2099-01-01"
	a.saveForm(a.form)
	pump(t, a, tt, func() bool { return a.form == nil })
	if ti := a.trafficCache["tokyo-web-01"]; ti.Quota != 500*gbyte {
		t.Errorf("traffic cache after the edit: quota %d", ti.Quota)
	}
	if a.hostOpen("tokyo-web-01") {
		t.Error("marked with nothing open")
	}
	a.agt.log = &agentLogPanel{id: "tokyo-web-01"}
	if !a.hostOpen("tokyo-web-01") || a.hostOpen("fra-db-01") {
		t.Error("the host of the open log is not the only one marked")
	}
}
