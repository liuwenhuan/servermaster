package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

const (
	manageTip = "管理模式：可以进行所有操作。点击切换到查看模式"
	viewTip   = "查看模式：只能查看主机和运行状态。点击切换到管理模式"
)

func accessNode(tt *ui.Tester, name string) (ui.AccessInfo, bool) {
	for _, n := range tt.AccessAll() {
		if n.Name == name {
			return n, true
		}
	}
	return ui.AccessInfo{}, false
}

// The mode button sits between the attention filter and the view switch; the card and list buttons are one.
func TestModeButtonPlacementAndMergedViewButton(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 760)
	settle(tt)
	attn, ok1 := accessNode(tt, "有 1 台主机需关注")
	mode, ok2 := accessNode(tt, manageTip)
	view, ok3 := accessNode(tt, "卡片视图，点击切换到列表视图")
	add, ok4 := accessNode(tt, "添加")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("toolbar buttons missing: %v %v %v %v", ok1, ok2, ok3, ok4)
	}
	if !(attn.Bounds.X < mode.Bounds.X && mode.Bounds.X < view.Bounds.X && view.Bounds.X < add.Bounds.X) {
		t.Errorf("order: attention %v, mode %v, view %v, add %v", attn.Bounds.X, mode.Bounds.X, view.Bounds.X, add.Bounds.X)
	}
	if _, old := accessNode(tt, "列表"); old {
		t.Error("the separate list button is still there")
	}
	if err := tt.Click("卡片视图，点击切换到列表视图"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !a.listView {
		t.Fatal("one click should show the list")
	}
	if _, ok := accessNode(tt, "列表视图，点击切换到卡片视图"); !ok {
		t.Error("the button should now offer the cards")
	}
}

// In 查看 mode the controls that operate on a host are grey and do nothing.
func TestViewModeGreysOperations(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 1100)
	settle(tt)
	if err := tt.Click(manageTip); err != nil { // no session is open: it switches at once
		t.Fatal(err)
	}
	settle(tt)
	if !a.viewOnly() {
		t.Fatal("not in view mode")
	}
	if _, ok := accessNode(tt, viewTip); !ok {
		t.Error("the button should now say view mode")
	}
	grey := func() {
		for _, name := range []string{"问助手（只操作这台）", "打开终端", "文件传输（双栏文件窗口）", "设置", "添加", "选择", "编辑连接信息", "指令", "网络测试", "问助手", "传文件", "校准", "重连"} {
			found := false
			for _, n := range tt.AccessAll() {
				if n.Name != name {
					continue
				}
				found = true
				if !n.Disabled {
					t.Errorf("%q is not grey in view mode (%+v)", name, n.Bounds)
				}
			}
			_ = found
		}
	}
	grey()
	shot(t, tt, "mode-view-cards")
	a.openDetail("tokyo-web-01") // looking at a host is allowed
	settle(tt)
	if a.detail != "tokyo-web-01" {
		t.Fatal("the detail of a host can be looked at")
	}
	grey()
	shot(t, tt, "mode-view-detail")
	for _, n := range []string{"问助手（只操作这台）", "打开终端", "添加", "编辑连接信息"} {
		if _, ok := accessNode(tt, n); !ok {
			t.Errorf("%q should still be shown, grey", n)
		}
	}
}

func TestViewModeStopsTheOperations(t *testing.T) {
	a := fixture(t)
	a.viewMode.Store(true)
	a.openTerminal("tokyo-web-01")
	a.askServer("tokyo-web-01")
	a.openForm("")
	a.openForm("tokyo-web-01")
	a.openTests([]string{"tokyo-web-01"})
	a.openBatch([]string{"tokyo-web-01"})
	a.openSettings("")
	a.openFiles("tokyo-web-01")
	a.runCarrierTest("tokyo-web-01")
	a.deleteServer("tokyo-web-01")
	a.toggleSel("tokyo-web-01")
	if a.terms != nil && len(a.terms.tabs) > 0 || a.ai != nil || a.form != nil || a.test != nil || a.batch != nil || a.settings != nil ||
		len(a.netRun) > 0 || len(a.sel) > 0 {
		t.Fatalf("something opened in view mode: terms=%v ai=%v form=%v test=%v batch=%v settings=%v net=%v sel=%v",
			a.terms, a.ai != nil, a.form != nil, a.test != nil, a.batch != nil, a.settings != nil, a.netRun, a.sel)
	}
	if _, ok := a.Core.Server("tokyo-web-01"); !ok {
		t.Fatal("the host was deleted in view mode")
	}
	if a.toastMsg == "" {
		t.Error("the refusal says why")
	}
	if err := a.newGroup("x"); err == nil {
		t.Error("a group was created in view mode")
	}
	// the actions of the window and the assistant: reads pass, anything else is refused
	if _, err := a.formAction("server.list", map[string]any{}); err != nil {
		t.Errorf("a read is allowed: %v", err)
	}
	for _, name := range []string{"server.delete", "ops.run_command", "nettest.carrier", "terminal.run", "settings.set"} {
		if _, err := a.formAction(name, map[string]any{"server": "tokyo-web-01"}); err == nil || !strings.Contains(err.Error(), "查看模式") {
			t.Errorf("%s in view mode: %v", name, err)
		}
	}
	a.viewMode.Store(false)
	if _, err := a.formAction("server.list", map[string]any{}); err != nil {
		t.Error(err)
	}
}

// Switching to 管理: without a password the first switch says one can be set, later ones just switch; with a password
// it is asked for, a wrong one does not switch, and too many wrong ones make it wait.
func TestSwitchToManageAndThePassword(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1300, 900)
	settle(tt)
	a.viewMode.Store(true)
	settle(tt)
	if err := tt.Click(viewTip); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("现在还没有设置管理密码，任何人都可以切换。可以在「设置 › 外观 › 管理模式」里设置管理密码：之后从查看模式切换到管理模式要输入它，导出配置时也会用它加密。") || !a.viewOnly() {
		t.Fatalf("the first switch tells about the password: %q", tt.Texts())
	}
	if err := tt.Click("直接切换"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.viewOnly() || a.setting(actions.KeyModeHint, "") != "true" {
		t.Fatal("it should have switched and remembered the note")
	}
	a.enterView()
	a.toggleMode() // the second time: no question
	if a.viewOnly() || a.modeAsk != nil {
		t.Fatal("without a password a later switch needs no question")
	}

	if err := a.setManagePassword("managepass1"); err != nil {
		t.Fatal(err)
	}
	a.enterView()
	a.toggleMode()
	settle(tt)
	if a.modeAsk == nil || a.modeAsk.kind != "password" || !a.viewOnly() {
		t.Fatal("a password should be asked for")
	}
	a.modeAsk.pw = "wrong"
	if ok, _ := a.checkManagePassword(a.modeAsk.pw); ok || !a.viewOnly() {
		t.Fatal("a wrong password switched")
	}
	ok, _ := a.checkManagePassword("managepass1")
	if !ok {
		t.Fatal("the right password was refused")
	}
	a.enterManage()
	if a.viewOnly() {
		t.Fatal("still in view mode")
	}
	// five wrong ones in a row: it waits, even for the right one
	for i := 0; i < modeMaxFails; i++ {
		a.checkManagePassword("nope")
	}
	if ok, wait := a.checkManagePassword("managepass1"); ok || wait <= 0 {
		t.Errorf("after too many wrong passwords the right one waits: %v %v", ok, wait)
	}
	a.modeLockedUntil = time.Now().Add(-time.Second)
	if ok, _ := a.checkManagePassword("managepass1"); !ok {
		t.Error("after the wait it works again")
	}
}

// Switching to 查看 with a terminal, a conversation or a window open asks first and then closes them.
func TestSwitchToViewClosesTheSessions(t *testing.T) {
	a, tt := swapRig(t, true)
	if a.liveSessions() == 0 {
		t.Fatal("the rig has a terminal")
	}
	a.toggleMode()
	settle(tt)
	if a.modeAsk == nil || a.modeAsk.kind != "close" || a.viewOnly() {
		t.Fatal("it should ask before closing")
	}
	if !tt.HasText("切换后会关闭所有终端、助手对话、文件窗口和正在运行的测试与指令（共 1 项），之后只能查看。") {
		t.Fatalf("the question says what closes: %q", tt.Texts())
	}
	if err := tt.Click("关闭并切换"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !a.viewOnly() || len(a.terms.tabs) != 0 {
		t.Fatalf("view=%v tabs=%d", a.viewOnly(), len(a.terms.tabs))
	}
}

// The mode the app starts in is a setting, read once.
func TestStartingMode(t *testing.T) {
	a := fixture(t)
	if a.viewOnly() {
		t.Fatal("manage by default")
	}
	a.saveSetting(actions.KeyDefaultMode, actions.ModeView)
	a.modeLoaded = false
	a.loadPrefs()
	if !a.viewOnly() {
		t.Fatal("the setting says view")
	}
	a.enterManage()
	a.loadPrefs() // a reload after an action must not flip the mode the user chose
	if a.viewOnly() {
		t.Fatal("the mode was reset by a reload")
	}
	if _, err := a.formAction("settings.set", map[string]any{"key": actions.KeyDefaultMode, "value": "view"}); err == nil {
		t.Error("the assistant must not change the starting mode")
	}
}

func TestSetAndClearThePassword(t *testing.T) {
	a := fixture(t)
	f := &modeForm{pw: "short", pw2: "short"}
	a.saveManagePassword(f)
	if f.err == "" || a.managePassword() != "" {
		t.Fatalf("a short password was accepted: %q", f.err)
	}
	f = &modeForm{pw: "longenough1", pw2: "different11"}
	a.saveManagePassword(f)
	if f.err == "" || a.managePassword() != "" {
		t.Fatal("a mismatch was accepted")
	}
	f = &modeForm{pw: "longenough1", pw2: "longenough1"}
	a.saveManagePassword(f)
	if f.err != "" || a.managePassword() != "longenough1" {
		t.Fatalf("not saved: %q", f.err)
	}
	// changing or clearing needs the current one
	f = &modeForm{pw: "another-pass-2", pw2: "another-pass-2", cur: "wrong"}
	a.saveManagePassword(f)
	if f.err == "" || a.managePassword() != "longenough1" {
		t.Fatal("changed without the current password")
	}
	f = &modeForm{cur: "wrong"}
	a.clearManagePassword(f)
	if f.err == "" || a.managePassword() == "" {
		t.Fatal("cleared without the current password")
	}
	f = &modeForm{cur: "longenough1"}
	a.clearManagePassword(f)
	if f.err != "" || a.managePassword() != "" {
		t.Fatalf("not cleared: %q", f.err)
	}
}

// The card's "…" menu: in 查看 mode every item that does something is grey, the detail is not; in 管理 mode they work.
func TestCardMenuInViewMode(t *testing.T) {
	for _, view := range []bool{true, false} {
		a := fixture(t)
		a.viewMode.Store(view)
		tt := ui.NewTester(a.View, 1300, 900)
		settle(tt)
		if err := tt.Click("更多操作"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		for _, name := range []string{"安装主机监控服务…", "执行指令…", "网络测试…", "编辑连接信息", "删除主机", "文件传输…"} {
			n, ok := accessNode(tt, name)
			if !ok {
				t.Errorf("view=%v: no %q in the menu: %q", view, name, tt.Texts())
				continue
			}
			if n.Disabled != view {
				t.Errorf("view=%v: %q disabled=%v", view, name, n.Disabled)
			}
		}
		if n, ok := accessNode(tt, "查看详情"); !ok || n.Disabled {
			t.Errorf("view=%v: looking at the detail is always allowed: %+v %v", view, n, ok)
		}
	}
}
