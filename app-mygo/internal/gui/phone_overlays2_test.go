package gui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// bothPhones runs f on a small phone (360x640 DIPs, where the room above the keyboard is tight) and on a tall one.
func bothPhones(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	oldH, oldW := phoneH, phoneStageW
	t.Cleanup(func() { phoneH, phoneStageW = oldH, oldW })
	for _, s := range []struct {
		name string
		w, h int
	}{{"small", 360, 640}, {"tall", 390, 860}} {
		phoneStageW, phoneH = s.w, s.h
		t.Run(s.name, f)
	}
}

// roomEnd is where the room the system leaves ends at the bottom.
func roomEnd(kb bool) float32 {
	if kb {
		return float32(phoneH) - phoneKeyboard
	}
	return float32(phoneH) - phoneBars
}

// sees fails the test when r is not inside the room the bars and the keyboard leave.
func sees(t *testing.T, what string, r ui.Rect, kb bool) {
	t.Helper()
	if r.H <= 0 {
		t.Errorf("%s is not on screen", what)
		return
	}
	if r.Y < phoneStatus-phoneEdgeSlack || r.Y+r.H > roomEnd(kb)+phoneEdgeSlack {
		t.Errorf("%s (%v..%v) is outside the room %v..%v", what, r.Y, r.Y+r.H, float32(phoneStatus), roomEnd(kb))
	}
}

func accessOf(t *testing.T, tt *ui.Tester, role ui.Role, name string) ui.Rect {
	t.Helper()
	n, ok := tt.AccessByRole(role, name)
	if !ok {
		t.Fatalf("no %v %q: %q", role, name, tt.Texts())
	}
	return n.Bounds
}

// The assistant's input box and its buttons sit above the keyboard, with the keyboard up and down.
func TestPhoneComposerStaysAboveTheKeyboard(t *testing.T) {
	bothPhones(t, func(t *testing.T) {
		for _, kb := range []bool{false, true} {
			a, tt := phoneStage(t, kb)
			a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
			settle(tt)
			sees(t, fmt.Sprintf("input (kb=%v)", kb), accessOf(t, tt, ui.RoleTextField, ""), kb)
			sees(t, fmt.Sprintf("send (kb=%v)", kb), accessOf(t, tt, ui.RoleButton, "发送"), kb)
		}
	})
}

// The composer's popovers (the auto-run levels, the history) open inside the room, also with the keyboard up where the
// window has more room below the chip than the keyboard leaves.
func TestPhoneComposerPopoversStayInsideTheSafeArea(t *testing.T) {
	bothPhones(t, func(t *testing.T) {
		for _, kb := range []bool{false, true} {
			for _, c := range []struct{ button, popup string }{{"自动执行：只读自动", ""}, {"历史消息", "历史消息"}} {
				a, tt := phoneStage(t, kb)
				a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
				settle(tt)
				if err := tt.Click(c.button); err != nil {
					t.Fatal(err)
				}
				settle(tt)
				n, ok := tt.AccessByRole(ui.RolePopup, c.popup)
				if !ok {
					t.Fatalf("%s: no popover: %q", c.button, tt.Texts())
				}
				sees(t, fmt.Sprintf("the popover of %s (kb=%v)", c.button, kb), n.Bounds, kb)
			}
		}
	})
}

// A toast shows above the gesture bar and the keyboard, not under them.
func TestPhoneToastsShowAboveTheKeyboard(t *testing.T) {
	bothPhones(t, func(t *testing.T) {
		for _, kb := range []bool{false, true} {
			a, tt := phoneStage(t, kb)
			a.toastMsg = "已复制"
			tt.Frame()
			tt.Frame()
			r, ok := tt.Find("已复制")
			if !ok {
				t.Fatalf("no toast: %q", tt.Texts())
			}
			sees(t, fmt.Sprintf("the toast (kb=%v)", kb), r, kb)
		}
	})
}

// The sheets keep their footers (the button that goes ahead) in sight, with the keyboard down and, where they have a field,
// up; the input of the assistant's sheet is covered above.
func TestPhonePanelFootersStayInSight(t *testing.T) {
	bothPhones(t, func(t *testing.T) {
		panels := []struct {
			name   string
			open   func(a *App)
			button string
		}{
			{"batch", func(a *App) { a.openBatch([]string{"hk-cn2-gia", "fra-db-01"}) }, "在 2 台上执行"},
			{"tests", func(a *App) { a.openTests([]string{"hk-cn2-gia"}) }, "开始测试"},
			{"form", func(a *App) { a.openForm("tokyo-web-01") }, "保存"},
			{"billing", func(a *App) { a.openBilling() }, "导出 CSV"},
		}
		for _, p := range panels {
			for _, kb := range []bool{false, true} {
				a, tt := phoneStage(t, kb)
				p.open(a)
				settle(tt)
				sees(t, fmt.Sprintf("%s: %s (kb=%v)", p.name, p.button, kb), accessOf(t, tt, ui.RoleButton, p.button), kb)
				sees(t, fmt.Sprintf("%s: the title bar's back/close (kb=%v)", p.name, kb), firstNamed(t, tt, "返回", "关闭"), kb)
			}
		}
	})
}

func firstNamed(t *testing.T, tt *ui.Tester, names ...string) ui.Rect {
	t.Helper()
	for _, n := range names {
		if r := byName(tt, n); len(r) > 0 {
			return r[0]
		}
	}
	t.Fatalf("none of %q: %q", names, tt.Texts())
	return ui.Rect{}
}

// The batch bar floating over a sheet that covers the window stays above the bars.
func TestPhoneSelectionBarOverACoveringSheet(t *testing.T) {
	bothPhones(t, func(t *testing.T) {
		a, tt := phoneStage(t, false)
		a.toggleSel("tokyo-web-01")
		a.openDetail("fra-db-01")
		settle(tt)
		sees(t, "the batch bar's run button", accessOf(t, tt, ui.RoleButton, "执行指令"), false)
		bar := accessOf(t, tt, ui.RoleButton, "执行指令")
		status, ok := tt.Find("AI助手")
		if ok && bar.Y+bar.H > status.Y+0.5 {
			t.Errorf("the batch bar (%v) is over the status bar (%v)", bar.Y+bar.H, status.Y)
		}
	})
}

// The lists the status bar opens (terminals, assistants) open inside the room, above the bar.
func TestPhoneStatusBarMenusStayInsideTheSafeArea(t *testing.T) {
	a, tt, _, _ := phoneRig(t)
	a.terms.hidden = true
	tt.SetInsets(phoneStatus, 0, phoneBars, 0)
	settle(tt)
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	n, ok := tt.AccessByRole(ui.RoleMenu, "")
	if !ok {
		t.Fatalf("no menu: %q", tt.Texts())
	}
	if n.Bounds.Y < phoneStatus || n.Bounds.Y+n.Bounds.H > 780-phoneBars+phoneEdgeSlack {
		t.Errorf("the terminal list (%+v) is outside the room", n.Bounds)
	}
}
