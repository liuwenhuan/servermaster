package gui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/cmdspec"
)

// Phone insets of a real device (1080x2420 px): a status bar and a gesture bar, and the soft keyboard on top of the latter.
const (
	phoneBars      = 24  // the bottom inset with the gesture bar only
	phoneStatus    = 28  // the top inset: the status bar
	phoneKeyboard  = 310 // the bottom inset while the soft keyboard shows
	phoneEdgeSlack = 0.5
)

// The stage is a small phone (360x640 DIPs), where the room left above the keyboard is tight; a test may take a taller one.
var phoneH, phoneStageW = 640, 360

// phoneStage is the app on a phone, with its bars (and the keyboard when kb is set).
func phoneStage(t *testing.T, kb bool) (*App, *ui.Tester) {
	t.Helper()
	old := onPhone
	onPhone = func() bool { return true }
	t.Cleanup(func() { onPhone = old })
	a, _, _ := aiApp(t)
	tt := ui.NewTesterWith(a.View, phoneStageW, phoneH, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	setBars(tt, kb)
	settle(tt)
	return a, tt
}

func setBars(tt *ui.Tester, kb bool) {
	b := float32(phoneBars)
	if kb {
		b = phoneKeyboard
	}
	tt.SetInsets(phoneStatus, 0, b, 0)
}

// inside lists the controls (buttons, fields) and the texts of what shows that lie outside the room the system leaves.
func outside(tt *ui.Tester, kb bool) []string {
	top, bottom := float32(phoneStatus), float32(phoneBars)
	if kb {
		bottom = phoneKeyboard
	}
	var bad []string
	for _, n := range tt.AccessAll() {
		switch n.Role {
		case ui.RoleButton, ui.RoleTextField, ui.RoleText, ui.RoleCheckBox, ui.RoleSwitch:
		default:
			continue
		}
		if strings.Contains(n.Name, "\n") {
			continue // a preview in a scroller of its own
		}
		b := n.Bounds
		if b.W <= 0 || b.H <= 0 {
			continue
		}
		if b.Y < top-phoneEdgeSlack || b.Y+b.H > float32(phoneH)-bottom+phoneEdgeSlack || b.X < -phoneEdgeSlack || b.X+b.W > float32(phoneStageW)+phoneEdgeSlack {
			bad = append(bad, fmt.Sprintf("%v %q %+v", n.Role, n.Name, b))
		}
	}
	return bad
}

// A dialog is centered in what the bars and the keyboard leave, and all of it stays in sight.
func TestPhoneDialogsStayInsideTheSafeArea(t *testing.T) {
	type dlg struct {
		name  string
		open  func(a *App)
		input bool // has a text field: also tried with the keyboard up
	}
	entries := []*resultEntry{{alias: "tokyo-web-01", ok: true, res: cmdspec.Result{Summary: "ok"}}}
	dialogs := []dlg{
		{"new group", func(a *App) { a.newGrp = &newGroupDialog{} }, true},
		{"delete host", func(a *App) { a.delHost = &delHostDialog{id: "la-backup", name: "la-backup"} }, false},
		{"three nets", func(a *App) { a.netConfirm = true }, false},
		{"mode password", func(a *App) { a.modeAsk = &modeAsk{kind: "password"} }, true},
		{"mode hint", func(a *App) { a.modeAsk = &modeAsk{kind: "hint"} }, false},
		{"mode close", func(a *App) { a.modeAsk = &modeAsk{kind: "close"} }, false},
		{"big output", func(a *App) { a.outBig = &bigOutput{title: "out", text: "line\nline\nline"} }, false},
		{"result", func(a *App) { a.result = &resultDialog{title: "result", entries: entries} }, false},
		{"share", func(a *App) { a.openShare(a.test, "hk-cn2-gia") }, false},
	}
	for _, d := range dialogs {
		for _, kb := range []bool{false, true} {
			if kb && !d.input {
				continue
			}
			t.Run(fmt.Sprintf("%s/kb=%v", d.name, kb), func(t *testing.T) {
				a, tt := phoneStage(t, kb)
				d.open(a)
				settle(tt)
				if bad := outside(tt, kb); len(bad) > 0 {
					t.Errorf("outside the safe area: %q", bad)
				}
				if len(tt.AccessAll()) < 3 {
					t.Errorf("the dialog is not on screen: %q", tt.Texts())
				}
			})
		}
	}
}
