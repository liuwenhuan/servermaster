package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/llm"
)

func TestFmisVisionSetting(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 900)
	a.openSettings("AI助手")
	settle(tt)
	wantTexts(t, tt, "模型是否支持图片", "自动判断")
	if got := a.setting(llm.SettingVision, "auto"); got != "auto" {
		t.Fatalf("default %q", got)
	}
	shot(t, tt, "fmis-vision-settings")
	for _, c := range []struct{ click, want string }{{"否", "no"}, {"是", "yes"}, {"自动判断", "auto"}} {
		if err := tt.Click(c.click); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if got := a.setting(llm.SettingVision, "auto"); got != c.want {
			t.Errorf("after %q: %q, want %q", c.click, got, c.want)
		}
	}
	// the switch takes effect where pictures are sent: the model-name guess follows the setting at once
	a.saveSetting(llm.SettingVision, "no")
	if v := llm.ModelVision("gpt-4o", a.setting(llm.SettingVision, "")); v != llm.VisionNo {
		t.Errorf("vision with override no: %v", v)
	}
}
