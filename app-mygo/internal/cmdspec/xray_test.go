package cmdspec

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/templates"
)

func xrayTemplate(t *testing.T) templates.Template {
	t.Helper()
	all, err := templates.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, tp := range all {
		if tp.ID == "xray" {
			return tp
		}
	}
	t.Fatal("no xray template")
	return templates.Template{}
}

// The Xray command shows its fields by protocol.
func TestXrayParamsFollowTheProtocol(t *testing.T) {
	x := xrayTemplate(t)
	visible := func(proto, name string) bool {
		p, _ := x.Param(name)
		return x.Visible(p, map[string]any{"协议": proto})
	}
	for proto, want := range map[string][2]bool{"VLESS+Reality": {true, false}, "Shadowsocks": {false, false}, "VMess+WebSocket": {false, true}} {
		if visible(proto, "伪装域名") != want[0] || visible(proto, "WS路径") != want[1] {
			t.Errorf("%s: sni %v ws %v", proto, visible(proto, "伪装域名"), visible(proto, "WS路径"))
		}
		if !visible(proto, "端口") || !visible(proto, "节点名称") {
			t.Errorf("%s hides a common field", proto)
		}
	}
}

// harness renders the Xray script and runs it with sh against a real xray binary: root, systemd, the firewall, the
// installer download and the network self-test are stubbed; the config is written, checked by `xray run -test`,
// and the result line is read back. Skipped when there is no binary at $CLAUDE_JOB_DIR/tmp/xr/xray.
func runXray(t *testing.T, bin string, vals map[string]any, uid string) (string, error) {
	t.Helper()
	x := xrayTemplate(t)
	_, sc, _ := x.ScriptFor("apt")
	script, err := x.Render(sc, vals, false)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cut := func(from, to string) {
		i, j := strings.Index(script, from), strings.Index(script, to)
		if i < 0 || j < i {
			t.Fatalf("harness: %q..%q not found", from, to)
		}
		script = script[:i] + script[j:]
	}
	sub := func(old, new string) {
		if !strings.Contains(script, old) {
			t.Fatalf("harness: %q not found", old)
		}
		script = strings.Replace(script, old, new, 1)
	}
	cut(`step "下载并安装`, `[ -x "$XRAY" ] ||`)
	sub("CONF=/usr/local/etc/xray/config.json", "CONF="+filepath.Join(dir, "conf", "config.json"))
	sub("XRAY=/usr/local/bin/xray", "XRAY="+bin)
	sub("if command -v curl >/dev/null 2>&1; then\n  CP=", "if false; then\n  CP=")
	stubs := filepath.Join(dir, "stubs")
	if err := os.MkdirAll(stubs, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"id": "echo " + uid, "systemctl": "exit 0", "ufw": "exit 1", "firewall-cmd": "exit 1",
		"ss": "for p in 24500 24501 24502; do echo \"LISTEN 0 0 0.0.0.0:$p 0.0.0.0:*\"; done",
	} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+stubs+":"+os.Getenv("PATH"))
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestXrayScriptAgainstRealBinary(t *testing.T) {
	bin := filepath.Join(os.Getenv("CLAUDE_JOB_DIR"), "tmp", "xr", "xray")
	if _, err := os.Stat(bin); err != nil {
		t.Skip("no xray binary at " + bin)
	}
	const host = "203.0.113.9"
	for i, tc := range []struct {
		proto, prefix string
	}{{"VLESS+Reality", "vless://"}, {"Shadowsocks", "ss://"}, {"VMess+WebSocket", "vmess://"}} {
		out, err := runXray(t, bin, map[string]any{"协议": tc.proto, "端口": 24500 + i, "节点名称": "东京 1"}, "0")
		if err != nil {
			t.Fatalf("%s: %v\n%s", tc.proto, err, out)
		}
		r, ok := Parse([]byte(out), host, "alias")
		if !ok || !r.OK {
			t.Fatalf("%s: no ok result\n%s", tc.proto, out)
		}
		if p := r.Problems(); len(p) != 0 {
			t.Errorf("%s: %v", tc.proto, p)
		}
		var link Block
		for _, b := range r.Blocks {
			if b.Kind == KindLink {
				link = b
			}
		}
		if !link.QR || !strings.HasPrefix(link.URL, tc.prefix) || strings.Contains(link.URL, "{{") {
			t.Fatalf("%s: link %+v", tc.proto, link)
		}
		switch tc.proto {
		case "VLESS+Reality":
			if !strings.Contains(link.URL, "@"+host+":24500?") || !strings.Contains(link.URL, "pbk=") || !strings.HasSuffix(link.URL, "#%E4%B8%9C%E4%BA%AC%201") {
				t.Errorf("vless link %s", link.URL)
			}
		case "Shadowsocks":
			if !strings.Contains(link.URL, "@"+host+":24501#") {
				t.Errorf("ss link %s", link.URL)
			}
		case "VMess+WebSocket":
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(link.URL, "vmess://"))
			if err != nil || !strings.Contains(string(raw), `"add":"`+host+`"`) || !strings.Contains(string(raw), `"port":"24502"`) {
				t.Errorf("vmess payload %q %v", raw, err)
			}
		}
		if r.Summary == "" || r.Blocks[0].Kind != KindKV {
			t.Errorf("%s: %+v", tc.proto, r)
		}
	}
	// not root: the script says so in a result line
	out, err := runXray(t, bin, nil, "1000")
	r, ok := Parse([]byte(out), host, "a")
	if err == nil || !ok || r.OK || !strings.Contains(r.Error, "root") {
		t.Fatalf("non-root: %v %+v\n%s", err, r, out)
	}
	if strings.Contains(LogTail([]byte(out)), Marker) {
		t.Error("the log shows the result line")
	}
}
