package gui

// In a narrow window the batch bar floats over the full-window assistant; the assistant's input must stay above it.

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/i18n"
)

func TestFraceNarrowAssistantInputAboveSelectionBar(t *testing.T) {
	defer i18n.Set(i18n.ZH)
	for _, w := range []int{380, 640} {
		for _, lang := range []i18n.Lang{i18n.ZH, i18n.EN} {
			t.Run(fmt.Sprintf("%d-%v", w, lang), func(t *testing.T) {
				i18n.Set(lang)
				a, _, _ := aiApp(t, say("好的"))
				tt := ui.NewTester(a.View, w, 760)
				settle(tt)
				a.sel["tokyo-web-01"], a.sel["fra-db-01"] = true, true
				a.openAssistant(assistant.Scope{Kind: assistant.ScopeSelection, IDs: a.selectedIDs()})
				pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
				settle(tt)

				var bar ui.Rect
				var haveBar bool
				for _, in := range tt.AccessAll() {
					if in.Role == ui.RoleButton && in.Bounds.H > 0 && (in.Name == tr("执行指令") || in.Name == tr("测试")) {
						if !haveBar || in.Bounds.Y < bar.Y {
							bar, haveBar = in.Bounds, true
						}
					}
				}
				if !haveBar {
					t.Fatalf("no batch bar in %q", tt.Texts())
				}
				found := false
				for _, in := range tt.AccessAll() {
					if in.Role != ui.RoleTextField || in.Bounds.H == 0 {
						continue
					}
					found = true
					b := in.Bounds
					if b.Y < 0 || b.Y+b.H > float32(760) || b.X < 0 || b.X+b.W > float32(w)+0.5 {
						t.Errorf("input outside the window: %+v", b)
					}
					if b.Y+b.H > bar.Y {
						t.Errorf("input %+v runs under the batch bar (top %.1f)", b, bar.Y)
					}
				}
				if !found {
					t.Fatal("no input field in the assistant")
				}
				shot(t, tt, fmt.Sprintf("frace-selbar-ai-%d-%v", w, lang))
			})
		}
	}
}
