package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/templates"
)

func selectTemplate(t *testing.T, a *App, id string) *batchSheet {
	t.Helper()
	a.openBatch([]string{"tokyo-web-01"})
	b := a.batch
	for i, tp := range b.tpls {
		if tp.ID == id {
			b.tplIdx = i
			return b
		}
	}
	t.Fatalf("no template %s", id)
	return nil
}

// `when` hides the parameters that do not apply: the Xray form shows the disguise domain only for VLESS+Reality
// and the WebSocket path only for VMess.
func TestBatchFormHidesParamsByWhen(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 900)
	b := selectTemplate(t, a, "xray")
	settle(tt)
	if !shows(tt, "伪装域名") || shows(tt, "WS路径") || !shows(tt, "端口") {
		t.Fatalf("reality: batch=%v idx=%d sni=%v ws=%v port=%v %q", tt.HasText("执行指令"), b.tplIdx, shows(tt, "伪装域名"), shows(tt, "WS路径"), shows(tt, "端口"), tt.Texts())
	}
	sp := b.strVals["协议"]
	if sp == nil {
		t.Fatalf("no protocol value: %v", b.strVals)
	}
	*sp = "Shadowsocks"
	settle(tt)
	if shows(tt, "伪装域名") || shows(tt, "WS路径") || !shows(tt, "端口") {
		t.Fatalf("ss: %q", tt.Texts())
	}
	*sp = "VMess+WebSocket"
	settle(tt)
	if shows(tt, "伪装域名") || !shows(tt, "WS路径") {
		t.Fatalf("vmess: %q", tt.Texts())
	}
	// a hidden parameter does not stop the run: the script is rendered with its default
	if _, _, err := a.plan(b); err != nil {
		t.Fatal(err)
	}
}

// A secret parameter is a password field, reaches the script, and is left out of the execution history.
func TestSecretParamNeverReachesHistory(t *testing.T) {
	a := fixture(t)
	ctx := context.Background()
	err := templates.Save(ctx, a.Core.Store, templates.Template{ID: "sec", Name: "带口令的指令", Group: "测试", Risk: "medium",
		Params:  []templates.Param{{Name: "口令", Type: "secret", Required: true}, {Name: "标签", Type: "string", Default: "x"}},
		Scripts: map[string]string{"linux": "echo {{标签}} {{口令}}\n"}})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(a.View, 1100, 900)
	b := selectTemplate(t, a, "sec")
	b.canary = false
	settle(tt)
	if !shows(tt, "口令") {
		t.Fatalf("no secret field: %q", tt.Texts())
	}
	pw := false
	for _, n := range tt.AccessAll() {
		if n.Password {
			pw = true
		}
	}
	if !pw {
		t.Error("the secret is not a password field")
	}
	if _, _, err := a.plan(b); err == nil {
		t.Fatal("a required secret was accepted empty")
	}
	*b.strVals["口令"] = "p4ss w0rd"
	items, _, err := a.plan(b)
	if err != nil || !strings.Contains(string(items[0].Stdin), "echo x 'p4ss w0rd'") {
		t.Fatalf("script %q %v", items[0].Stdin, err)
	}
	a.startBatch(b)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && b.phase != "done" {
		time.Sleep(50 * time.Millisecond)
	}
	job, _, err := a.Core.Store.GetJob(ctx, b.jobID)
	if err != nil {
		t.Fatal(err)
	}
	if _, has := job.Params["口令"]; has || job.Params["标签"] != "x" {
		t.Fatalf("history params %v", job.Params)
	}
}

// shows says whether a text element reads exactly s (HasText also matches inside the script preview).
func shows(tt *ui.Tester, s string) bool {
	for _, x := range tt.Texts() {
		if x == s {
			return true
		}
	}
	return false
}
