package gui

import (
	"fmt"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/monitor"
)

func credSnaps(a *App) {
	a.snaps["tokyo-web-01"] = monitor.Snapshot{ID: "tokyo-web-01", Status: monitor.NoCred, Cred: "password", Reasons: []string{"缺少密码"}}
	a.snaps["fra-db-01"] = monitor.Snapshot{ID: "fra-db-01", Status: monitor.NoCred, Cred: "key", Reasons: []string{"缺少私钥"}}
	a.snaps["hk-cn2-gia"] = monitor.Snapshot{ID: "hk-cn2-gia", Status: monitor.Offline, AuthFail: true, Failures: 3, Reasons: []string{"认证失败"},
		Err: "ssh: handshake failed: ssh: unable to authenticate", LastSeen: time.Now().Add(-time.Hour)}
}

// A server without its password or private key says so (in the card, the list row, the detail page and the 需要处理
// bar) instead of "offline", at the narrowest window and the largest zoom, in light and dark.
func TestMissingCredentialShown(t *testing.T) {
	for _, s := range []float32{1, maxTextScale} {
		for _, w := range []int{minWindowFor(s), 900} {
			for _, list := range []bool{false, true} {
				t.Run(fmt.Sprintf("w%d/s%.2f/list=%v", w, s, list), func(t *testing.T) {
					const h = 760
					a, tt := flaSetup(t, w, h, s, "zh", list)
					credSnaps(a)
					a.attnOpen = true
					settle(tt)
					for _, txt := range []string{"缺少密码", "缺少私钥"} {
						found := false
						for _, x := range tt.Texts() {
							if x == txt || len(x) > len(txt) && x[:len(txt)] == txt {
								found = true
							}
						}
						if !found {
							t.Errorf("%q not shown: %q", txt, tt.Texts())
						}
					}
					if !list && !tt.HasText("去填写") {
						t.Errorf("card has no 去填写: %q", tt.Texts())
					}
					if tt.HasText("tokyo-web-01 离线") || tt.HasText("fra-db-01 离线") {
						t.Error("a server with no credential is reported as offline")
					}
					if !tt.HasText("tokyo-web-01 缺少密码，无法连接") || !tt.HasText("hk-cn2-gia 认证失败") {
						t.Errorf("attention texts: %q", tt.Texts())
					}
					if r, ok := tt.Find("缺少密码"); ok && !flaInside(r, w, h) {
						t.Errorf("badge outside the window: %+v", r)
					}
					if s == maxTextScale && w == minWindowFor(s) {
						shot(t, tt, fmt.Sprintf("cred-missing-list%v", list))
					}
				})
			}
		}
	}
}

func TestMissingCredentialFillAndDetail(t *testing.T) {
	a, tt := flaSetup(t, 1100, 760, 1, "zh", false)
	credSnaps(a)
	settle(tt)
	if err := tt.Click("去填写"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.form == nil || a.form.sv.ID == "" || !a.form.editing {
		t.Fatalf("form not opened on the server: %+v", a.form)
	}
	if !a.snapNoCred(a.form.sv.ID) {
		t.Fatalf("opened the wrong server %q", a.form.sv.ID)
	}
	shot(t, tt, "cred-missing-form")
	a.form = nil
	a.openDetail("fra-db-01")
	settle(tt)
	if !tt.HasText("缺少私钥") || !tt.HasText("没有可用的私钥，所以没有尝试连接。") {
		t.Errorf("detail: %q", tt.Texts())
	}
	shot(t, tt, "cred-missing-detail")
	// the credential arrives: the next snapshot clears it
	a.snaps["fra-db-01"] = monitor.Snapshot{ID: "fra-db-01", Status: monitor.OK}
	a.closeDetail()
	settle(tt)
	for _, x := range tt.Texts() {
		if x == "缺少私钥" {
			t.Errorf("still shown after the credential arrived")
		}
	}
}

func (a *App) snapNoCred(id string) bool { return a.snap(id).Status == monitor.NoCred }
