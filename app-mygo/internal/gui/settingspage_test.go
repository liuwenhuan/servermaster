package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The settings are a page of the whole window, with a list of pages at the side (tabs when narrow), a way back,
// and no sheet beside the servers.
func TestSettingsIsAFullWindowPage(t *testing.T) {
	for _, w := range []int{1400, 700, 420} {
		a := fixture(t)
		tt := ui.NewTester(a.View, w, 720)
		settle(tt)
		if err := tt.Click("设置"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if a.settings == nil || a.panelOpen() {
			t.Fatalf("w%d: settings %v panel %v", w, a.settings != nil, a.panelOpen())
		}
		if tt.HasText("tokyo-web-01") {
			t.Errorf("w%d: the servers still show beside the settings", w)
		}
		if w >= settingsNavBreakpoint {
			if r, ok := tt.Find("监控与告警"); !ok || r.X > 220 {
				t.Errorf("w%d: no page list at the side (%+v)", w, r)
			}
		}
		shot(t, tt, map[int]string{1400: "settings-1400", 700: "settings-700", 420: "settings-420"}[w])
		if err := tt.Click("关闭设置"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if a.settings != nil || !tt.HasText("tokyo-web-01") {
			t.Errorf("w%d: back did not return to the servers", w)
		}
	}
}
