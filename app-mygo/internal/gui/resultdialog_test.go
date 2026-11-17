package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

func resultBatch(t *testing.T, a *App, id, out string, st jobs.Status) *batchSheet {
	t.Helper()
	tpls, err := templates.All(t.Context(), a.Core.Store)
	if err != nil {
		t.Fatal(err)
	}
	b := &batchSheet{targets: []string{"tokyo-web-01"}, tpls: tpls, phase: "done",
		items: map[string]*batchItem{"tokyo-web-01": {status: st, output: []byte(out)}}}
	found := false
	for i, tp := range tpls {
		if tp.ID == id {
			b.tplIdx, found = i, true
		}
	}
	if !found {
		t.Fatalf("no template %s", id)
	}
	return b
}

// A good run of the legacy Xray result opens the window with the share link and the QR code; a bad one shows the
// error and the log.
func TestXrayResultWindow(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 900, 760)
	good := "==> 自测\n✓ 自测通过\n__VPSM_XRAY__{\"ok\":true,\"version\":\"25.1.1\",\"uuid\":\"11111111-2222-3333-4444-555555555555\",\"port\":443,\"sni\":\"www.microsoft.com\",\"pbk\":\"AbC\",\"sid\":\"0123abcd\",\"flow\":\"xtls-rprx-vision\",\"name\":\"tokyo\",\"checks\":\"服务运行、端口监听\"}\n"
	a.checkResult(resultBatch(t, a, "xray", good, jobs.OK))
	if a.result == nil {
		t.Fatal("no result window")
	}
	settle(tt)
	if !tt.HasText("分享链接") || !tt.HasText("vless://11111111-2222-3333-4444-555555555555@127.0.0.1:443") {
		t.Fatalf("no share link in the window: %v", tt.Texts())
	}
	if a.result.entries[0].firstQR() == nil {
		t.Fatal("no QR code")
	}
	shot(t, tt, "xray-ok")
	a.result = nil

	bad := "==> 检查环境\n✗ 需要 root 权限：请用 root 登录这台主机\n__VPSM_XRAY__{\"ok\":false,\"error\":\"需要 root 权限：请用 root 登录这台主机\"}\n"
	a.checkResult(resultBatch(t, a, "xray", bad, jobs.Failed))
	settle(tt)
	if !tt.HasText("错误日志") || !tt.HasText("需要 root 权限") {
		t.Fatalf("no error log: %v", tt.Texts())
	}
	if e := a.result.entries[0]; e.ok || strings.Contains(e.log, "__VPSM_XRAY__") {
		t.Fatalf("entry %+v", e)
	}
	shot(t, tt, "xray-fail")
}

// The result line of the current protocol is read the same way, for the Xray command and for any other.
func TestGenericResultWindow(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 900, 760)
	good := "==> 自测\n__VPSM_RESULT__{\"ok\":true,\"title\":\"Xray\",\"summary\":\"安装成功，自测通过\",\"blocks\":[{\"kind\":\"kv\",\"pairs\":[[\"版本\",\"25.1.1\"],[\"端口\",\"443\"]]},{\"kind\":\"link\",\"title\":\"分享链接\",\"url\":\"vless://id@{{host}}:443#n\",\"qr\":true}]}\n"
	a.checkResult(resultBatch(t, a, "xray", good, jobs.OK))
	if a.result == nil {
		t.Fatal("no result window")
	}
	settle(tt)
	if !tt.HasText("vless://id@127.0.0.1:443#n") || !tt.HasText("25.1.1") || !tt.HasText("安装成功，自测通过") || a.result.entries[0].firstQR() == nil {
		t.Fatalf("window: %v", tt.Texts())
	}
	a.result = nil

	// another command: a table and a log, a failed server shows its error and log
	table := "x\n__VPSM_RESULT__{\"ok\":true,\"blocks\":[{\"kind\":\"table\",\"columns\":[\"挂载点\",\"使用率\"],\"rows\":[[\"/\",\"41%\"],[\"/data\",\"90%\"]]},{\"kind\":\"text\",\"text\":\"共两项\"}]}\n"
	b := resultBatch(t, a, "disk", table, jobs.OK)
	b.tpls[b.tplIdx].Result = true
	a.checkResult(b)
	settle(tt)
	if a.result == nil || !tt.HasText("/data") || !tt.HasText("90%") || !tt.HasText("共两项") {
		t.Fatalf("table window: %v", tt.Texts())
	}
	a.result = nil

	fail := "boom happened\n__VPSM_RESULT__{\"ok\":false,\"error\":\"检查没有通过\",\"blocks\":[{\"kind\":\"kv\",\"pairs\":[[\"a\",\"b\"]]}]}\n"
	a.checkResult(resultBatch(t, a, "disk", fail, jobs.Failed))
	settle(tt)
	if a.result == nil || !tt.HasText("检查没有通过") || !tt.HasText("boom happened") || !tt.HasText("错误日志") {
		t.Fatalf("fail window: %v", tt.Texts())
	}
}

// A command that does not report a result opens no window, and the window opens once per run.
func TestNoResultNoWindow(t *testing.T) {
	a := fixture(t)
	b := resultBatch(t, a, "disk", "Filesystem Size\n/dev/vda1 40G\n", jobs.OK)
	a.checkResult(b)
	if a.result != nil {
		t.Fatal("a window for a plain run")
	}
	b2 := resultBatch(t, a, "disk", "__VPSM_RESULT__{\"ok\":true,\"blocks\":[{\"kind\":\"text\",\"text\":\"hi\"}]}\n", jobs.OK)
	a.checkResult(b2)
	if a.result == nil {
		t.Fatal("no window")
	}
	a.result = nil
	a.checkResult(b2)
	if a.result != nil {
		t.Fatal("opened twice for one run")
	}
}
