package gui

import "github.com/egoist/mygo/ui"

// testTextScaleOpts 返回指定字号倍率（夹紧到 [minTextScale,maxTextScale]）的 tester 选项，
// 同时关闭动画，供各界面的大字号布局测试使用。
func testTextScaleOpts(scale float32) ui.TesterOptions {
	if scale < minTextScale {
		scale = minTextScale
	}
	if scale > maxTextScale {
		scale = maxTextScale
	}
	return ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true, TextScale: scale}}
}
