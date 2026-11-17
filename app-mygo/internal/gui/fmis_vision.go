package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/llm"
)

// visionModes are the values of the "assistant.vision" setting, in the order of the switch below.
var visionModes = [...]string{"auto", "yes", "no"}

func visionIndex(v string) int {
	for i, m := range visionModes {
		if m == v {
			return i
		}
	}
	return 0
}

// visionRow is the settings row "does the model take pictures". The setting is read where a picture is sent
// (fgVision, files_wire), so a change applies to the open conversation at once.
func (a *App) visionRow(c *ui.Context, tk *Tokens) {
	rowi(c, tk, "vision", tr("模型是否支持图片"),
		tr("决定能不能让助手看图片。「自动判断」按模型名猜；猜不准时照常发送，模型若说看不到图片再改成「否」。选「是」或「否」则不再猜。助手自己不能改这一项。"), func() {
			idx := visionIndex(a.setting(llm.SettingVision, "auto"))
			ui.Segmented(c, &idx, tr("自动判断"), tr("是"), tr("否"))
			if idx != visionIndex(a.setting(llm.SettingVision, "auto")) {
				a.saveSetting(llm.SettingVision, visionModes[idx])
			}
		})
}
