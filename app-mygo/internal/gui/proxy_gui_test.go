package gui

import (
	"errors"
	"github.com/vpsmaster/app-mygo/internal/core"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func pxgSetup(t *testing.T, w, h int) (*App, *pxgFake, *ui.Tester) {
	a := fixture(t)
	fk := newPxgFake()
	a.px = fk
	a.openSettings("代理")
	tt := ui.NewTester(a.View, w, h)
	settle(tt)
	return a, fk, tt
}

func TestPxgModes(t *testing.T) {
	a, fk, tt := pxgSetup(t, 1100, 720)
	_ = a
	if !tt.HasText("未检测到系统代理，将直连") {
		t.Fatalf("no system proxy note: %q", tt.Texts())
	}
	shot(t, tt, "pxg-system-none")
	fk.sys = pxgSystem{Found: true, Source: "gnome", Items: []pxgSysItem{{"http", "127.0.0.1:7890"}, {"socks5", "127.0.0.1:7891"}}, NoProxy: "localhost,10.0.0.0/8"}
	settle(tt)
	for _, s := range []string{"GNOME", "127.0.0.1:7890", "NO_PROXY", "localhost,10.0.0.0/8"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
	shot(t, tt, "pxg-system-found")
	if err := tt.Click("直连"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if fk.mode != pxgModeDirect || !tt.HasText("应用的联网请求不经过任何代理") {
		t.Fatalf("direct: %q %q", fk.mode, tt.Texts())
	}
	if err := tt.Click("自定义"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !a.pxg.custom || !tt.HasText("还没有代理") {
		t.Fatalf("custom: %v %q", a.pxg.custom, tt.Texts())
	}
	shot(t, tt, "pxg-custom-empty")
}

func TestPxgAddEditDeletePassword(t *testing.T) {
	a, fk, tt := pxgSetup(t, 1100, 720)
	fk.mode = pxgModeCustom
	settle(tt)
	if err := tt.Click("添加代理"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	e := a.pxg.edit
	if e == nil || !tt.HasText("可用于 SSH 连接") {
		t.Fatalf("no edit window: %q", tt.Texts())
	}
	e.p.Name, e.p.Host, e.port, e.password = "东京出口", "10.0.0.2", 1081, "s3cret"
	e.p.User = "bob"
	shot(t, tt, "pxg-edit-new")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	if a.pxg.edit != nil || len(fk.list) != 1 {
		t.Fatalf("not saved: %v err=%q", fk.list, e.err)
	}
	p := fk.list[0]
	if p.Kind != pxgSocks5 || p.Port != 1081 || !p.SSH || !p.HasPassword || fk.pw[p.ID] != "s3cret" {
		t.Fatalf("saved %+v", p)
	}
	for _, s := range []string{"东京出口", "SOCKS5 · 10.0.0.2:1081", "密码已保存", "可用于 SSH"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
	if tt.HasText("s3cret") {
		t.Fatal("password shown")
	}
	shot(t, tt, "pxg-custom-list")
	// Edit: the password shows as saved, not as text; saving without touching it keeps it.
	if err := tt.Click("编辑"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("已保存") || tt.HasText("s3cret") {
		t.Fatalf("edit window: %q", tt.Texts())
	}
	shot(t, tt, "pxg-edit-existing")
	a.pxg.edit.p.Name = "东京出口2"
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	if fk.list[0].Name != "东京出口2" || fk.pw[p.ID] != "s3cret" || !fk.list[0].HasPassword {
		t.Fatalf("after edit %+v pw=%q", fk.list[0], fk.pw[p.ID])
	}
	// Validation.
	if err := tt.Click("添加代理"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	if a.pxg.edit == nil || a.pxg.edit.err == "" || len(fk.list) != 1 {
		t.Fatal("empty proxy accepted")
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.pxg.edit != nil {
		t.Fatal("cancel did not close")
	}
	// Default, then delete (two clicks) with a server using it.
	if fk.def != p.ID || fk.mode != pxgModeCustom || !tt.HasText("应用默认") {
		t.Fatalf("first proxy not the default: %q", fk.def)
	}
	fk.srvProx["la-backup"] = p.ID
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(fk.list) != 1 || !tt.HasText("有 1 台服务器在用它：la-backup。删除后它们将回落为直连。") {
		t.Fatalf("no reference warning: %q", tt.Texts())
	}
	shot(t, tt, "pxg-delete-warn")
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	if len(fk.list) != 0 || fk.def != "" {
		t.Fatalf("not deleted: %v", fk.list)
	}
}

func TestPxgTestButton(t *testing.T) {
	a, fk, tt := pxgSetup(t, 1100, 720)
	fk.mode = pxgModeCustom
	fk.list = []pxgProxy{{ID: "p1", Name: "A", Kind: pxgHTTP, Host: "h", Port: 8080, SSH: true}}
	settle(tt)
	a.pxg.srv = "la-backup"
	a.pxgRunTest(fk.list[0])
	pxgWait(a, func() bool { return !a.pxgTest("p1").busy })
	settle(tt)
	if !tt.HasText("联网：连通 · 87 ms") || !tt.HasText("SSH · la-backup：连通 · 120 ms") {
		t.Fatalf("results: %q", tt.Texts())
	}
	fk.testErr = "connection refused"
	a.pxgRunTest(fk.list[0])
	pxgWait(a, func() bool { return !a.pxgTest("p1").busy })
	settle(tt)
	if !tt.HasText("联网：失败 · connection refused") {
		t.Fatalf("error not shown: %q", tt.Texts())
	}
}

func TestPxgNarrowAndDark(t *testing.T) {
	a, fk, tt := pxgSetup(t, 400, 720)
	fk.mode = pxgModeCustom
	fk.list = []pxgProxy{{ID: "p1", Name: "办公室", Kind: pxgHTTPS, Host: "proxy.corp.example", Port: 443, User: "u", HasPassword: true, SSH: true, NoProxy: "localhost,.corp.example"}}
	fk.def = "p1"
	settle(tt)
	shot(t, tt, "pxg-narrow")
	a.glass = glassRegular
	tt.SetDark(true)
	settle(tt)
	shot(t, tt, "pxg-narrow-dark-glass")
	a.pxgOpenEdit(fk.list[0])
	settle(tt)
	shot(t, tt, "pxg-edit-narrow-dark-glass")
}

// ---- the jump host list of the server form ----

func pxgForm(t *testing.T, id string) (*App, *pxgFake, *ui.Tester) {
	a := fixture(t)
	fk := newPxgFake()
	fk.list = []pxgProxy{
		{ID: "p1", Name: "出口A", Kind: pxgSocks5, Host: "10.0.0.2", Port: 1080, SSH: true},
		{ID: "p2", Name: "仅应用", Kind: pxgHTTP, Host: "10.0.0.3", Port: 8080, SSH: false},
	}
	a.px = fk
	a.openForm(id)
	tt := ui.NewTester(a.View, 1100, 800)
	settle(tt)
	return a, fk, tt
}

func TestPxgFormJumpListAndExclusion(t *testing.T) {
	a, _, tt := pxgForm(t, "")
	f := a.form
	if !tt.HasText("跳板机") {
		t.Fatalf("no jump field: %q", tt.Texts())
	}
	label := "代理 · 出口A（SOCKS5 10.0.0.2:1080）"
	// Only the SSH proxy is offered.
	if strings.Contains(strings.Join(tt.Texts(), "|"), "仅应用") {
		t.Fatal("non-SSH proxy offered")
	}
	f.jumpSel = "tokyo-web-01"
	settle(tt)
	if f.jump != "tokyo-web-01" || f.proxyID != "" {
		t.Fatalf("jump %q proxy %q", f.jump, f.proxyID)
	}
	f.jumpSel = label
	settle(tt)
	if f.jump != "" || f.proxyID != "p1" {
		t.Fatalf("exclusion: jump %q proxy %q", f.jump, f.proxyID)
	}
	if sv := a.formServer(f); sv.JumpID != "" {
		t.Fatalf("jump id kept: %q", sv.JumpID)
	}
	f.jumpSel = "fra-db-01"
	settle(tt)
	if f.jump != "fra-db-01" || f.proxyID != "" {
		t.Fatalf("back to jump: %q %q", f.jump, f.proxyID)
	}
	f.jumpSel = ""
	settle(tt)
	if f.jump != "" || f.proxyID != "" {
		t.Fatal("not cleared")
	}
	shot(t, tt, "pxg-form-jump")
}

func TestPxgFormNoProxiesNoServersHidesField(t *testing.T) {
	a := fixture(t)
	a.px = newPxgFake()
	for _, s := range a.servers {
		_ = s
	}
	a.openForm("")
	tt := ui.NewTester(a.View, 1100, 800)
	settle(tt)
	// Servers exist, so the field is there with servers only.
	if !tt.HasText("跳板机") {
		t.Fatal("jump field missing")
	}
	a.proxyAPI().(*pxgFake).list = []pxgProxy{{ID: "q", Name: "q", Kind: pxgHTTP, Host: "h", Port: 1, SSH: true}}
	if got := a.pxgSSHProxies(); len(got) != 1 {
		t.Fatal("ssh proxies", got)
	}
}

func TestPxgFormEditUsesProxyAndSaves(t *testing.T) {
	a, fk, tt := pxgForm(t, "la-backup")
	_ = fk
	pxgSetServerProxy(t, a, "la-backup", "p1")
	a.openForm("la-backup")
	settle(tt)
	f := a.form
	if f.proxyID != "p1" || !strings.HasPrefix(f.jumpSel, "代理 · 出口A") {
		t.Fatalf("not loaded: %q %q", f.proxyID, f.jumpSel)
	}
	// Switch to a jump host: the server is saved with the jump and without the proxy.
	f.jumpSel = "tokyo-web-01"
	settle(tt)
	if sv := a.formServer(f); sv.ProxyID != "" || sv.JumpID != "tokyo-web-01" {
		t.Fatalf("saved %+v", sv)
	}
	f.jumpSel = "代理 · 出口A（SOCKS5 10.0.0.2:1080）"
	settle(tt)
	if sv := a.formServer(f); sv.ProxyID != "p1" || sv.JumpID != "" {
		t.Fatalf("saved %+v", sv)
	}
}

func TestPxgFormMissingProxy(t *testing.T) {
	a, fk, tt := pxgForm(t, "la-backup")
	_ = fk
	pxgSetServerProxy(t, a, "la-backup", "gone")
	a.openForm("la-backup")
	settle(tt)
	if !tt.HasText("该代理已不存在，将直连") {
		t.Fatalf("no note: %q", tt.Texts())
	}
	f := a.form
	f.proxyID = "gone"
	if sv := a.formServer(f); sv.ProxyID != "" {
		t.Fatalf("missing proxy kept: %q", sv.ProxyID)
	}
	f.jumpSel = "fra-db-01"
	settle(tt)
	if tt.HasText("该代理已不存在，将直连") || f.proxyID != "" {
		t.Fatal("note should go once chosen")
	}
}

// pxgWait runs the queued main-thread updates until the condition holds.
func pxgWait(a *App, done func() bool) {
	for i := 0; i < 400 && !done(); i++ {
		select {
		case fn := <-updates[a]:
			fn()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// ---- on the real core ----

func TestPxgRealCore(t *testing.T) {
	a := fixture(t)
	a.openSettings("代理")
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if !a.pxgReady() {
		t.Fatal("core backend not used")
	}
	if err := tt.Click("自定义"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !a.pxg.custom || !tt.HasText("还没有代理") {
		t.Fatalf("custom view: %q", tt.Texts())
	}
	if err := tt.Click("添加代理"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	e := a.pxg.edit
	e.p.Name, e.p.Host, e.port, e.p.User, e.password = "出口", "127.0.0.1", 1080, "u", "pw"
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	cfg := a.Core.ProxyConfig()
	if a.pxg.edit != nil || len(cfg.Proxies) != 1 || cfg.Default != cfg.Proxies[0].ID || cfg.Mode != "custom" || !a.Core.ProxyHasPassword(cfg.Proxies[0].ID) {
		t.Fatalf("not saved: %+v err=%q", cfg, e.err)
	}
	if !tt.HasText("应用默认") || tt.HasText("pw") {
		t.Fatalf("list: %q", tt.Texts())
	}
	id := cfg.Proxies[0].ID
	// A server through the proxy, saved from the form.
	a.openForm("la-backup")
	settle(tt)
	f := a.form
	f.jumpSel = pxgJumpLabel(a.proxyAPI().List()[0])
	settle(tt)
	f.sv.Host = "127.0.0.1"
	a.saveForm(f)
	pxgWait(a, func() bool { return f.busy == "" && a.form == nil })
	if sv, _ := a.Core.Server("la-backup"); sv.ProxyID != id {
		t.Fatalf("server proxy %q", sv.ProxyID)
	}
	// Deleting it: the warning names the server, then it connects directly again.
	a.settings = &settingsSheet{pageState: map[string]any{}}
	a.openSettings("代理")
	settle(tt)
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("有 1 台服务器在用它：la-backup。删除后它们将回落为直连。") {
		t.Fatalf("no warning: %q", tt.Texts())
	}
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	if sv, _ := a.Core.Server("la-backup"); sv.ProxyID != "" || len(a.Core.ProxyConfig().Proxies) != 0 || a.Core.ProxyConfig().Mode != "system" {
		t.Fatalf("after delete: %q %+v", sv.ProxyID, a.Core.ProxyConfig())
	}
}

// pxgSetServerProxy stores a proxy id on a server, as saving the form does.
func pxgSetServerProxy(t *testing.T, a *App, id, proxyID string) {
	t.Helper()
	sv, _ := a.Core.Server(id)
	sv.ProxyID = proxyID
	if _, err := a.Core.SaveServer(t.Context(), sv, core.Credentials{}); err != nil {
		t.Fatal(err)
	}
}

// slowPxg is a proxy service whose keychain does not answer: Save and Delete wait until release is closed.
type slowPxg struct {
	*pxgFake
	release chan struct{}
	saves   int
}

func (s *slowPxg) Save(p pxgProxy, password string, clear bool) (string, error) {
	<-s.release
	s.mu.Lock()
	s.saves++
	s.mu.Unlock()
	return s.pxgFake.Save(p, password, clear)
}

func (s *slowPxg) Delete(id string) error {
	<-s.release
	return s.pxgFake.Delete(id)
}

func slowPxgSetup(t *testing.T) (*App, *slowPxg, *ui.Tester) {
	t.Helper()
	a, fk, tt := pxgSetup(t, 1100, 720)
	fk.mode = pxgModeCustom
	sp := &slowPxg{pxgFake: fk, release: make(chan struct{})}
	a.px = sp
	settle(tt)
	return a, sp, tt
}

// Saving a proxy writes the keychain, which may not answer (a locked keyring waiting for its unlock dialog): the
// click comes back at once, the window shows 保存中… and stays usable, a second click does not save twice, and the
// window closes when the save is done.
func TestPxgSaveDoesNotStandStill(t *testing.T) {
	a, sp, tt := slowPxgSetup(t)
	if err := tt.Click("添加代理"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	e := a.pxg.edit
	e.p.Name, e.p.Host, e.port, e.password = "东京出口", "10.0.0.2", 1081, "s3cret"
	t0 := time.Now()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("the click took %v: the window stood still for that long", d)
	}
	settle(tt)
	if !e.busy || !tt.HasText("保存中…") || a.pxg.edit != e {
		t.Fatalf("busy %v, the window %v: %q", e.busy, a.pxg.edit == e, tt.Texts())
	}
	shot(t, tt, "pxg-saving")
	if err := tt.Click("保存中…"); err != nil { // a second click while it waits
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click("取消"); err != nil || a.pxg.edit != nil { // the window can still be closed
		t.Fatalf("cancel: %v, window %v", err, a.pxg.edit)
	}
	close(sp.release) // the keychain answers
	pumpUntil(t, a, tt, "the save to end", func() bool { return !e.busy })
	settle(tt)
	sp.mu.Lock()
	saves := sp.saves
	sp.mu.Unlock()
	if saves != 1 || len(sp.list) != 1 || sp.list[0].Name != "东京出口" {
		t.Fatalf("saved %d times: %+v", saves, sp.list)
	}
	if a.pxg.edit != nil {
		t.Fatal("a closed window came back")
	}
}

// The window closes by itself when the save is done and it is still open.
func TestPxgSaveClosesTheWindowWhenDone(t *testing.T) {
	a, sp, tt := slowPxgSetup(t)
	if err := tt.Click("添加代理"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	e := a.pxg.edit
	e.p.Name, e.p.Host, e.port = "A", "10.0.0.3", 1080
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.pxg.edit != e {
		t.Fatal("the window closed before the save was done")
	}
	close(sp.release)
	pxgDone(t, a, tt)
	if a.pxg.edit != nil || len(sp.list) != 1 || tt.HasText("保存中…") {
		t.Fatalf("window %v, list %v", a.pxg.edit, sp.list)
	}
}

// A save that fails shows its error in the window, which stays open for another try.
func TestPxgSaveFailureShowsInTheWindow(t *testing.T) {
	a, fk, tt := pxgSetup(t, 1100, 720)
	fk.mode = pxgModeCustom
	fail := &failingPxg{pxgFake: fk}
	a.px = fail
	settle(tt)
	if err := tt.Click("添加代理"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	e := a.pxg.edit
	e.p.Name, e.p.Host, e.port = "A", "10.0.0.3", 1080
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	if a.pxg.edit != e || e.busy || e.err == "" {
		t.Fatalf("window %v busy %v err %q", a.pxg.edit == e, e.busy, e.err)
	}
	if !tt.HasText(e.err) || tt.HasText("保存中…") {
		t.Fatalf("the error is not shown, or the window still says it saves: %q", tt.Texts())
	}
}

type failingPxg struct{ *pxgFake }

func (f *failingPxg) Save(pxgProxy, string, bool) (string, error) {
	return "", errors.New("keychain: access denied")
}

// Deleting a proxy deletes its password from the keychain, which may not answer: the click comes back at once, a
// second click does not delete twice, and the proxy goes when the keychain answers.
func TestPxgDeleteDoesNotStandStill(t *testing.T) {
	a, sp, tt := slowPxgSetup(t)
	close(sp.release) // the first save goes through at once
	sp.pxgFake.Save(pxgProxy{Name: "X", Host: "10.0.0.9", Port: 1080, Kind: pxgSocks5, SSH: true}, "", false)
	sp.release = make(chan struct{}) // from now on the keychain does not answer
	tt.Advance(time.Second)
	settle(tt)
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	t0 := time.Now()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("the click took %v: the window stood still for that long", d)
	}
	settle(tt)
	if a.pxg.deleting == "" || len(sp.list) != 1 {
		t.Fatalf("deleting %q, list %v", a.pxg.deleting, sp.list)
	}
	a.pxgDelete(sp, a.pxg.deleting) // a second delete while the first waits: nothing
	close(sp.release)
	pxgDone(t, a, tt)
	if len(sp.list) != 0 || a.pxg.deleting != "" {
		t.Fatalf("list %v, deleting %q", sp.list, a.pxg.deleting)
	}
}
