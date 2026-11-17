package templates

import (
	"os/exec"
	"strings"
	"testing"
)

// The Xray command renders for any parameters the dialog can produce, and the result is valid shell.
func TestXrayTemplateRenders(t *testing.T) {
	all, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	var x Template
	for _, tp := range all {
		if tp.ID == "xray" {
			x = tp
		}
	}
	if x.ID == "" {
		t.Fatal("no xray template")
	}
	if _, _, ok := x.ScriptFor("windows"); ok {
		t.Fatal("xray must not apply to Windows")
	}
	for _, vals := range []map[string]any{
		nil,
		{"端口": 8443, "伪装域名": "www.apple.com", "节点名称": "东京 01 号", "UUID": "11111111-2222-3333-4444-555555555555", "保留现有配置": true},
		{"节点名称": "it's \"odd\" $(x)"},
		{"协议": "Shadowsocks", "UUID或密码": "pw-123"},
		{"协议": "VMess+WebSocket", "WS路径": "/ws"},
	} {
		_, sc, _ := x.ScriptFor("apt")
		out, err := x.Render(sc, vals, false)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-n")
		cmd.Stdin = strings.NewReader(out)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("rendered script is not valid shell for %v: %v\n%s", vals, err, b)
		}
	}
}
