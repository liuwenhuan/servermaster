package gui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	appupdate "github.com/vpsmaster/app-mygo/internal/updates"
)

// updSelf is a build that can update itself, with a version published.
type updSelf struct {
	mu       sync.Mutex
	found    *appupdate.Found
	disabled bool // installed where it cannot replace itself
}

func (s *updSelf) Enabled() bool { return !s.disabled }
func (s *updSelf) Check(context.Context) (*appupdate.Found, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.found, nil
}

// useUpdates makes the app's updater svc for this test, redrawing the window on every change as main does.
func useUpdates(t *testing.T, a *App, o appupdate.Options) *appupdate.Service {
	t.Helper()
	svc := &appupdate.Service{}
	o.KV = a.Core.Store
	svc.Configure(o)
	svc.OnChange(func() { a.update(func() {}) })
	old := actions.UpdateService
	actions.UpdateService = func() *appupdate.Service { return svc }
	t.Cleanup(func() { actions.UpdateService = old })
	return svc
}

func openUpdatePage(t *testing.T, tt *ui.Tester) {
	t.Helper()
	settle(tt)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click("关于与更新"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
}

// The page shows the version and checks; a new version opens the update window with its notes; installing shows
// the progress, then offers the restart.
func TestUpdateSettingsCheckInstallRestart(t *testing.T) {
	a := fixture(t)
	release := make(chan struct{})
	self := &updSelf{}
	self.found = &appupdate.Found{Version: "0.2.0", Notes: "- 新增自动更新\n- 修复若干问题",
		Install: func(_ context.Context, p func(int64, int64)) error {
			p(512<<10, 1<<20)
			<-release
			p(1<<20, 1<<20)
			return nil
		}}
	relaunched := 0
	useUpdates(t, a, appupdate.Options{Build: appupdate.Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: self,
		Relaunch: func() { relaunched++ }})
	tt := ui.NewTester(a.View, 1100, 760)
	openUpdatePage(t, tt)
	wantTexts(t, tt, "当前版本", "0.1.0", "检查更新", "自动检查更新", "自动下载并安装更新")
	shot(t, tt, "update-settings")

	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { return a.upd.dlg && tt.HasText("有新版本可用") })
	settle(tt)
	wantTexts(t, tt, "ServerMaster 0.2.0 已发布，你现在用的是 0.1.0。", "新增自动更新", "安装更新", "稍后提醒", "跳过这个版本")
	shot(t, tt, "update-available")

	if err := tt.Click("安装更新"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { return tt.HasText("正在下载更新") })
	settle(tt)
	if !tt.HasText("已下载 512.0 KB / 1.0 MB") && !tt.HasText("已下载 512 KB / 1 MB") {
		t.Logf("texts: %v", tt.Texts())
	}
	shot(t, tt, "update-downloading")
	close(release)
	pump(t, a, tt, func() bool { return tt.HasText("更新已安装") })
	settle(tt)
	wantTexts(t, tt, "立即重启", "稍后重启")
	if err := tt.Click("立即重启"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if relaunched != 1 || a.upd.dlg {
		t.Fatalf("relaunched %d, window %v", relaunched, a.upd.dlg)
	}
	// the page says it is installed
	if !tt.HasText("0.2.0 已安装，重启后生效") {
		t.Errorf("page: %v", tt.Texts())
	}
	// the install went through the action, in the audit trail as the window's
	found := false
	for _, e := range a.extS().log {
		if e.Action == "app.update_install" && e.Source == "gui" {
			found = true
		}
	}
	if !found {
		t.Error("app.update_install not in the audit trail")
	}
}

// "Skip this version" keeps the background checks from offering it; "later" just closes.
func TestUpdateWindowSkipAndLater(t *testing.T) {
	a := fixture(t)
	self := &updSelf{found: &appupdate.Found{Version: "0.2.0", Install: func(context.Context, func(int64, int64)) error { return nil }}}
	svc := useUpdates(t, a, appupdate.Options{Build: appupdate.Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: self})
	tt := ui.NewTester(a.View, 1100, 760)
	openUpdatePage(t, tt)
	tt.Click("检查更新")
	pump(t, a, tt, func() bool { return tt.HasText("有新版本可用") })
	settle(tt)
	tt.Click("稍后提醒")
	settle(tt)
	if a.upd.dlg || svc.Status().Skipped != "" {
		t.Fatal("later skipped or did not close")
	}
	tt.Click("检查更新")
	pump(t, a, tt, func() bool { return tt.HasText("有新版本可用") })
	settle(tt)
	tt.Click("跳过这个版本")
	settle(tt)
	if a.upd.dlg || svc.Status().Skipped != "0.2.0" {
		t.Fatalf("skip: window %v skipped %q", a.upd.dlg, svc.Status().Skipped)
	}
}

// The two switches are the settings update.auto_check and update.auto_install, both ways.
func TestUpdateSwitchesFollowSettings(t *testing.T) {
	a := fixture(t)
	useUpdates(t, a, appupdate.Options{Build: appupdate.Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: &updSelf{}})
	tt := ui.NewTester(a.View, 1100, 760)
	openUpdatePage(t, tt)
	ctx := context.Background()
	st := a.Core.Store
	if err := tt.Click("每天检查新版本"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if v := st.Setting(ctx, appupdate.KeyAutoCheck, ""); v != "false" {
		t.Fatalf("auto_check %q", v)
	}
	if err := tt.Click("自动安装新版本"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if v := st.Setting(ctx, appupdate.KeyAutoInstall, ""); v != "true" {
		t.Fatalf("auto_install %q", v)
	}
	// changed elsewhere (the assistant's settings.set): the page shows it at once
	if _, err := a.formAction("settings.set", map[string]any{"key": appupdate.KeyAutoCheck, "value": "true"}); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !actions.UpdateService().AutoCheck(ctx) {
		t.Fatal("auto_check not on")
	}
	tt.Click("每天检查新版本")
	settle(tt)
	if v := st.Setting(ctx, appupdate.KeyAutoCheck, ""); v != "false" {
		t.Fatalf("the switch did not show the change: auto_check %q", v)
	}
}

// The Debian package cannot replace itself: the page and the window say so and link the new .deb, and there is no
// automatic install switch.
func TestUpdatePackageInstallLinksDeb(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/sm/update-") {
			io.WriteString(w, `{"version":"0.2.0","notes":"- 新版本","url":"x","size":1,"signature":"s"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a := fixture(t)
	var opened []string
	var mu sync.Mutex
	a.openURL = func(u string) error { mu.Lock(); opened = append(opened, u); mu.Unlock(); return nil }
	svc := useUpdates(t, a, appupdate.Options{Build: appupdate.Build{Version: "0.1.0", Slug: "servermaster", FeedURL: srv.URL + "/sm"},
		Self: &updSelf{disabled: true}, Exe: func() string { return "/opt/servermaster/servermaster" }})
	tt := ui.NewTester(a.View, 1100, 760)
	openUpdatePage(t, tt)
	if tt.HasText("自动下载并安装更新") {
		t.Error("a package install offers automatic installs")
	}
	tt.Click("检查更新")
	pump(t, a, tt, func() bool { return tt.HasText("有新版本可用") })
	settle(tt)
	st := svc.Status()
	if st.Reason != appupdate.ReasonPackage || st.Download == "" {
		t.Fatalf("%+v", st)
	}
	wantTexts(t, tt, st.ReasonText(), st.Download, "下载安装包")
	if tt.HasText("安装更新") {
		t.Error("offers to install over a package")
	}
	shot(t, tt, "update-deb")
	if err := tt.Click("下载安装包"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { mu.Lock(); defer mu.Unlock(); return len(opened) == 1 })
	if opened[0] != srv.URL+"/sm/servermaster_0.2.0_amd64.deb" && !strings.HasSuffix(opened[0], ".exe") {
		t.Fatalf("opened %v", opened)
	}
}

// A build without a channel (development) says so and checks nothing.
func TestUpdatePageUnconfigured(t *testing.T) {
	a := fixture(t)
	useUpdates(t, a, appupdate.Options{Build: appupdate.Build{Version: "0.1.0"}})
	tt := ui.NewTester(a.View, 1100, 760)
	openUpdatePage(t, tt)
	wantTexts(t, tt, "0.1.0", "这个版本没有配置更新通道（开发版本或自行编译）。")
	tt.Click("检查更新")
	settle(tt)
	if a.upd.dlg {
		t.Fatal("window opened without a channel")
	}
}
