package gui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// The font-size layout audit of the panels (area B). The font size is a zoom (fontprefs.go): the content is laid
// out in a window 1/zoom as wide. Window widths below are in window DIPs; the narrowest is what the window may
// really be made at that zoom (minWindowFor).

func fontlayScales() []float32 {
	if raceOn {
		return []float32{1.3}
	}
	return []float32{0.85, 1, 1.3}
}

func fontlayWidths(sc float32) []int {
	if raceOn {
		return []int{minWindowFor(sc), 900}
	}
	return []int{minWindowFor(sc), 640, 900, 1400}
}

func fontlaySetup(t *testing.T, w int, scale float32, lang string) (*App, *ui.Tester) {
	t.Helper()
	a := fixture(t)
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	if lang != "zh" {
		a.setLang(lang)
	}
	t.Cleanup(func() { newWindow = old; i18n.Set(i18n.ZH) })
	tt := ui.NewTesterWith(a.View, w, 760, testTextScaleOpts(scale))
	settle(tt)
	return a, tt
}

// fontlayInWindow fails for a text that is not shown or leaves the window (window DIPs).
func fontlayInWindow(t *testing.T, tt *ui.Tester, w int, tag string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		r, ok := tt.Find(s)
		if !ok {
			t.Errorf("%s: %q not shown", tag, s)
			continue
		}
		if r.X < -0.5 || r.X+r.W > float32(w)+0.5 {
			t.Errorf("%s: %q leaves the window: %+v (window %d)", tag, s, r, w)
		}
	}
}

func fontlayAIMsgs(p *aiPanel) {
	p.msgs = []*aiMsg{
		{kind: aiUser, text: "帮我看看 fra-db-01 为什么磁盘占用突然升到 95%，并给出清理建议。"},
		{kind: aiText, text: "好的，我先查看磁盘使用情况。"},
		{kind: aiTool, name: "run_command", args: `{"server":"fra-db-01","command":"df -h"}`, done: true, summary: "Filesystem Size Used Avail"},
		{kind: aiErr, text: "连接超时：fra-db-01 在 30 秒内没有响应，请检查网络。"},
		{kind: aiConfirm, id: "c1", targets: []string{"fra-db-01", "tokyo-web-01"}, command: "journalctl --vacuum-size=200M && apt-get clean && rm -rf /var/log/old/*",
			level: risk.Medium, reason: "会删除日志"},
	}
}

func TestFontlayAssistantPanel(t *testing.T) {
	for _, lang := range []string{"zh", "en"} {
		if raceOn && lang == "en" {
			continue
		}
		for _, sc := range fontlayScales() {
			for _, w := range fontlayWidths(sc) {
				name := fmt.Sprintf("%s-%v-%d", lang, sc, w)
				t.Run(name, func(t *testing.T) {
					a, tt := fontlaySetup(t, w, sc, lang)
					// the title bar keeps all its buttons, the close button included
					fontlayInWindow(t, tt, w, name, tr("设置"), tr("关闭"), tr("最小化"), tr("最大化"))
					a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
					if a.ai == nil {
						t.Fatal("assistant not open")
					}
					fontlayAIMsgs(a.ai)
					a.ai.follow = true
					settle(tt)
					shot(t, tt, "fontlay-ai-"+name)
					fontlayInWindow(t, tt, w, name, tr("助手"), tr("发送"), tr("新对话"))
					// the confirm card shows its answer buttons, in the window
					a.ai.scroll.Y = 1e6
					settle(tt)
					fontlayInWindow(t, tt, w, name, tr("拒绝"))
				})
			}
		}
	}
}

// The terminal window (tabs, window buttons, the assistant beside or over the terminal) at every zoom.
func TestFontlayTerminalWindow(t *testing.T) {
	for _, sc := range fontlayScales() {
		wmin := scaledMin(420, sc)
		ws := []int{wmin, 700, 1000}
		if raceOn {
			ws = []int{wmin, 1000}
		}
		for _, w := range ws {
			for _, ai := range []bool{false, true} {
				name := fmt.Sprintf("%v-%d-ai%v", sc, w, ai)
				t.Run(name, func(t *testing.T) {
					a := fixture(t)
					tw := &TermWindow{app: a}
					for i, h := range []string{"tokyo-web-01", "fra-db-01", "hk-cn2-gia"} {
						tw.tabs = append(tw.tabs, &termTab{id: i + 1, serverID: h, title: h, err: "连接失败：connection refused"})
					}
					tw.nextID, tw.aiOpen = 4, ai
					tt := ui.NewTesterWith(tw.view, w, 520, testTextScaleOpts(sc))
					settle(tt)
					if ai {
						tw.ensureAI()
						fontlayAIMsgs(tw.tabs[0].ai)
						tw.tabs[0].ai.follow = true
						settle(tt)
						fontlayInWindow(t, tt, w, name, tr("助手"), tr("发送"))
					}
					shot(t, tt, "fontlay-term-"+name)
					fontlayInWindow(t, tt, w, name, tr("关闭"), tr("最小化"), tr("最大化"))
				})
			}
		}
	}
}
