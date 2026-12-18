package gui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
	appupdate "github.com/vpsmaster/app-mygo/internal/updates"
)

// pushAsk queues a question of an external caller the way waitAsk does, without blocking.
func pushAsk(a *App, k *ask) {
	e := a.extS()
	e.mu.Lock()
	e.asks = append(e.asks, k)
	e.mu.Unlock()
}

// The windows that used to fill the whole window with a plain padding keep their buttons, their scrolling body and
// their inputs inside what the status bar, the gesture bar and the soft keyboard leave, on a small and a tall phone.
func TestPhoneWindowsStayInsideTheSafeArea(t *testing.T) {
	type dlg struct {
		name  string
		open  func(t *testing.T, a *App)
		keys  []string // the buttons that have to be in sight
		field bool     // has a text field that must stay visible above the keyboard (also tried with the keyboard up)
	}
	dialogs := []dlg{
		{"agent install", func(t *testing.T, a *App) { a.openAgentDialog("install", []string{"tokyo-web-01"}) }, []string{"关闭", "取消", "安装"}, false},
		{"agent upgrade", func(t *testing.T, a *App) { a.openAgentDialog("upgrade", []string{"win-build"}) }, []string{"关闭", "取消", "升级"}, false},
		{"agent uninstall", func(t *testing.T, a *App) {
			a.openAgentDialog("uninstall", []string{"tokyo-web-01"})
			a.agt.dlg.armed = true
		}, []string{"关闭", "取消", "确认卸载"}, false},
		{"agent push", func(t *testing.T, a *App) { a.openAgentDialog("push", []string{"tokyo-web-01", "fra-db-01"}) }, []string{"关闭", "取消", "下发"}, false},
		{"agent config", func(t *testing.T, a *App) { a.openAgentDialog("config", []string{"tokyo-web-01"}) }, []string{"关闭", "取消", "保存"}, true},
		{"external secret", func(t *testing.T, a *App) {
			pushAsk(a, &ask{kind: askSecret, prompt: "ssh tokyo-web-01"})
		}, []string{"取消", "确定"}, true},
		{"external confirm", func(t *testing.T, a *App) {
			pushAsk(a, &ask{kind: askConfirm, req: req(risk.Medium, "server.add", actions.Args{"alias": "x"})})
		}, []string{"拒绝", "批准"}, false},
		{"external confirm high", func(t *testing.T, a *App) {
			pushAsk(a, &ask{kind: askConfirm, req: req(risk.High, "fs.delete", actions.Args{"path": "/etc"})})
		}, []string{"拒绝", "批准"}, true},
		{"import password", func(t *testing.T, a *App) {
			a.ig = &igFlow{kind: fgImpBackup, name: "backup.smb", mapSel: map[string]string{}, plan: &igPlan{Kind: fgImpBackup, Encrypted: true, Risk: risk.High}}
		}, []string{"关闭", "取消"}, true},
		{"import failed", func(t *testing.T, a *App) {
			a.ig = &igFlow{kind: fgImpHosts, name: "hosts.csv", mapSel: map[string]string{}, err: "读不懂这个文件"}
		}, []string{"关闭", "取消"}, false},
		{"plugin import choose", func(t *testing.T, a *App) { a.pguiOpenImport(nil) }, []string{"关闭", "取消", "下一步"}, true},
		{"plugin import confirm", func(t *testing.T, a *App) {
			a.pguiOpenImport(nil)
			a.pg.imp.step = 2
			a.pg.imp.prev = &pguiPreview{Token: "t", ID: "demo", Name: "Demo", Version: "1.0", Desc: "A demo plug-in"}
		}, []string{"关闭", "取消"}, false},
		{"plugin risk", func(t *testing.T, a *App) {
			a.pguiAskRisk(&pguiRisk{title: "第三方代码", body: "插件会以你的身份运行代码。", yes: "继续", tick: "我明白风险", onYes: func() {}})
		}, []string{"取消", "继续"}, false},
		{"proxy edit", func(t *testing.T, a *App) { a.pxgOpenEdit(pxgProxy{}) }, []string{"关闭", "取消", "保存"}, true},
		{"rdp help", func(t *testing.T, a *App) {
			sv, _ := a.Core.Server("tokyo-web-01")
			a.showRDPHelp(sv, "")
		}, []string{"关闭"}, false},
		{"update", func(t *testing.T, a *App) {
			self := &updSelf{found: &appupdate.Found{Version: "0.2.0", Notes: "- 新增自动更新\n- 修复若干问题",
				Install: func(context.Context, func(int64, int64)) error { return nil }}}
			svc := useUpdates(t, a, appupdate.Options{Build: appupdate.Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: self})
			if _, err := svc.Check(context.Background()); err != nil {
				t.Fatal(err)
			}
			a.upd.dlg, a.upd.manual = true, true
		}, []string{"关闭", "稍后提醒", "跳过这个版本"}, false},
	}
	bothPhones(t, func(t *testing.T) {
		for _, d := range dialogs {
			for _, kb := range []bool{false, true} {
				if kb && !d.field {
					continue
				}
				t.Run(fmt.Sprintf("%s/kb=%v", d.name, kb), func(t *testing.T) {
					a, tt := phoneStage(t, kb)
					a.testUpdate = func(func()) {}
					d.open(t, a)
					settle(tt)
					settle(tt)
					for _, k := range d.keys {
						sees(t, fmt.Sprintf("button %q", k), accessOf(t, tt, ui.RoleButton, k), kb)
					}
					// the body scrolls inside the room: only its visible part counts, so the scroller itself is checked
					var scroll ui.Rect
					for _, n := range tt.AccessAll() {
						if n.Role == ui.RoleScroll && n.Bounds.H > 0 {
							sees(t, "the scrolling body", n.Bounds, kb)
							scroll = n.Bounds
						}
					}
					if d.field {
						in := accessOf(t, tt, ui.RoleTextField, "")
						if (in.H <= 0 || in.Y+in.H > roomEnd(kb)+phoneEdgeSlack) && scroll.H > 0 { // (a field scrolled out of sight has no size)
							// below the fold of the body: a swipe brings it into the room
							tt.Wheel(scroll.X+scroll.W/2, scroll.Y+scroll.H/2, 0, in.Y-scroll.Y)
							settle(tt)
							in = accessOf(t, tt, ui.RoleTextField, "")
						}
						sees(t, "the input", in, kb)
					}
				})
			}
		}
	})
}

// In landscape the system covers the sides too (a cutout, the navigation bar): the covering sheet of a phone keeps clear
// of them.
func TestPhoneLandscapeSheetKeepsOutOfTheSideInsets(t *testing.T) {
	old := onPhone
	onPhone = func() bool { return true }
	t.Cleanup(func() { onPhone = old })
	const w, h, side = 780, 360, 48
	a, _, _ := aiApp(t)
	tt := ui.NewTesterWith(a.View, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.SetInsets(0, side, 0, side)
	settle(tt)
	a.openDetail("fra-db-01")
	settle(tt)
	settle(tt)
	if a.safeLeft != side || a.safeRight != side {
		t.Fatalf("side insets not read: left %v right %v", a.safeLeft, a.safeRight)
	}
	n := 0
	for _, nd := range tt.AccessAll() {
		switch nd.Role {
		case ui.RoleButton, ui.RoleTextField, ui.RoleText:
		default:
			continue
		}
		b := nd.Bounds
		if b.W <= 0 || b.H <= 0 || strings.Contains(nd.Name, "\n") {
			continue
		}
		n++
		if b.X < side-phoneEdgeSlack || b.X+b.W > w-side+phoneEdgeSlack {
			t.Errorf("%v %q %+v is under a side inset", nd.Role, nd.Name, b)
		}
	}
	if n < 3 {
		t.Errorf("the sheet is not on screen: %q", tt.Texts())
	}
}
