package gui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// 区域 A（状态栏、提示条、总览卡片/列表、选择栏、详情页）在 0.85–1.3 字号下的布局矩阵。

func flaSetup(t *testing.T, w, h int, scale float32, lang string, list bool) (*App, *ui.Tester) {
	a := fixture(t)
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	t.Cleanup(func() { newWindow = old; i18n.Set(i18n.ZH) })
	if lang != "zh" {
		a.setLang(lang)
	}
	a.listView = list
	tt := ui.NewTesterWith(a.View, w, h, testTextScaleOpts(scale))
	settle(tt)
	return a, tt
}

// flaWidths are the window widths of the matrix; the narrowest is the least a window can be made at that zoom.
func flaWidths(s float32) []int {
	if raceOn {
		return []int{minWindowFor(s), 900}
	}
	return []int{minWindowFor(s), 640, 900, 1400}
}

func flaScales() []float32 {
	if raceOn {
		return []float32{1.3}
	}
	return []float32{minTextScale, 1, maxTextScale}
}

// flaInside reports whether r lies within the window (with 1px slack).
func flaInside(r ui.Rect, w, h int) bool {
	return r.X >= -1 && r.Y >= -1 && r.X+r.W <= float32(w)+1 && r.Y+r.H <= float32(h)+1
}

func flaOverlap(a, b ui.Rect) bool {
	return a.X < b.X+b.W-1 && b.X < a.X+a.W-1 && a.Y < b.Y+b.H-1 && b.Y < a.Y+a.H-1
}

// 文字都在窗口内、同一行的文字不重叠；状态栏里的文字不超出状态栏。
func TestFontScaleOverviewMatrix(t *testing.T) {
	for _, lang := range []string{"zh", "en"} {
		for _, s := range flaScales() {
			for _, w := range flaWidths(s) {
				for _, list := range []bool{false, true} {
					name := fmt.Sprintf("%s/w%d/s%.2f/list=%v", lang, w, s, list)
					t.Run(name, func(t *testing.T) {
						const h = 760
						_, tt := flaSetup(t, w, h, s, lang, list)
						if lang == "zh" && s == maxTextScale {
							shot(t, tt, fmt.Sprintf("fla-overview-w%d-list%v", w, list))
						}
						for _, txt := range []string{"tokyo-web-01", "hk-cn2-gia"} {
							r, ok := tt.Find(txt)
							if !ok {
								t.Errorf("%q not shown", txt)
								continue
							}
							if r.W == 0 && r.H == 0 { // scrolled out of the list (one column in a narrow window)
								continue
							}
							if !flaInside(r, w, h) {
								t.Errorf("%q outside the window: %+v", txt, r)
							}
						}
						// 状态栏：按钮文字不超出底部 statusBarHeight 带，且两枚按钮互不重叠。
						bar := float32(h) - statusBarHeight*s
						var rs []ui.Rect
						for _, txt := range []string{tr("终端"), tr("AI助手")} {
							r, ok := tt.Find(txt)
							if !ok {
								continue // 窄窗口可能只剩图标
							}
							rs = append(rs, r)
							if r.Y < bar-1 || r.Y+r.H > float32(h)+1 || r.X+r.W > float32(w)+1 {
								t.Errorf("status bar text %q out of the bar (bar top %.0f): %+v", txt, bar, r)
							}
						}
						if len(rs) == 2 && flaOverlap(rs[0], rs[1]) {
							t.Errorf("status bar buttons overlap: %+v %+v", rs[0], rs[1])
						}
					})
				}
			}
		}
	}
}

// 提示条展开后，每行的两个按钮都在窗口内、不与标题重叠。
func TestFontScaleAttention(t *testing.T) {
	for _, s := range flaScales() {
		for _, w := range flaWidths(s) {
			t.Run(fmt.Sprintf("w%d/s%.2f", w, s), func(t *testing.T) {
				const h = 760
				a, tt := flaSetup(t, w, h, s, "zh", false)
				a.attnOpen = true
				settle(tt)
				if s == maxTextScale {
					shot(t, tt, fmt.Sprintf("fla-attn-w%d", w))
				}
				for _, it := range a.attention() {
					ig, ok1 := tt.Find(tr("忽略"))
					ha, ok2 := tt.Find(tr("已处理"))
					if !ok1 || !ok2 {
						t.Fatalf("attention buttons missing for %q: %q", it.title, tt.Texts())
					}
					if !flaInside(ig, w, h) || !flaInside(ha, w, h) {
						t.Errorf("attention buttons outside window: %+v %+v", ig, ha)
					}
					if flaOverlap(ig, ha) {
						t.Errorf("attention buttons overlap: %+v %+v", ig, ha)
					}
					if tr, ok := tt.Find(it.title); ok && (flaOverlap(tr, ig) || flaOverlap(tr, ha)) {
						t.Errorf("title %q overlaps a button: %+v vs %+v %+v", it.title, tr, ig, ha)
					}
					break // 同名按钮每行都有，Find 只取第一个
				}
				if err := tt.Click(tr("忽略")); err != nil {
					t.Errorf("cannot click 忽略: %v", err)
				}
			})
		}
	}
}

// 详情页打开后，标题和按钮都在窗口内。
func TestFontScaleDetail(t *testing.T) {
	for _, s := range flaScales() {
		for _, w := range flaWidths(s) {
			t.Run(fmt.Sprintf("w%d/s%.2f", w, s), func(t *testing.T) {
				const h = 760
				a, tt := flaSetup(t, w, h, s, "zh", false)
				a.openDetail("hk-cn2-gia")
				settle(tt)
				if s == maxTextScale {
					shot(t, tt, fmt.Sprintf("fla-detail-w%d", w))
				}
				if r, ok := tt.Find(tr("IP 地址")); !ok {
					t.Errorf("detail not shown: %q", tt.Texts())
				} else if !flaInside(r, w, h) {
					t.Errorf("IP label outside: %+v", r)
				}
			})
		}
	}
}
