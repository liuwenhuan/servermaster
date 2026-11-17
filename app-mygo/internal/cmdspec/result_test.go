package cmdspec

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseResultBlocksAndHost(t *testing.T) {
	out := "==> work\n__VPSM_RESULT__{\"ok\":true,\"title\":\"T {{name}}\",\"blocks\":[" +
		"{\"kind\":\"link\",\"url\":\"vless://id@{{host}}:443#{{name}}\",\"qr\":true}," +
		"{\"kind\":\"kv\",\"pairs\":[[\"a\",\"b\"],{\"k\":\"c\",\"v\":2}]}," +
		"{\"kind\":\"table\",\"columns\":[\"x\",\"y\"],\"rows\":[[1,\"z\"],[true,null]]}," +
		"{\"kind\":\"log\",\"text\":\"on {{host}}\"}]}\n"
	r, ok := Parse([]byte(out), "2001:db8::1", "东京 01")
	if !ok || !r.OK || r.Title != "T 东京 01" {
		t.Fatalf("%+v %v", r, ok)
	}
	if u := r.Blocks[0].URL; u != "vless://id@[2001:db8::1]:443#%E4%B8%9C%E4%BA%AC%2001" || !r.Blocks[0].QR {
		t.Errorf("url %q", u)
	}
	if p := r.Blocks[1].Pairs; len(p) != 2 || p[1].K != "c" || p[1].V != "2" {
		t.Errorf("pairs %v", p)
	}
	if row := r.Blocks[2].Rows; row[0][0] != "1" || row[1][0] != "true" || row[1][1] != "" {
		t.Errorf("rows %v", row)
	}
	if r.Blocks[3].Text != "on 2001:db8::1" {
		t.Errorf("text %q", r.Blocks[3].Text)
	}
	if p := r.Problems(); len(p) != 0 {
		t.Errorf("%v", p)
	}
}

func TestVmessPayloadGetsTheHost(t *testing.T) {
	payload := base64.StdEncoding.EncodeToString([]byte(`{"add":"{{host}}","ps":"{{name}}"}`))
	out := `__VPSM_RESULT__{"ok":true,"blocks":[{"kind":"link","url":"vmess://` + payload + `"}]}`
	r, _ := Parse([]byte(out), "[2001:db8::1]", "n")
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(r.Blocks[0].URL, "vmess://"))
	if err != nil || string(raw) != `{"add":"2001:db8::1","ps":"n"}` {
		t.Fatalf("%q %v", raw, err)
	}
}

func TestParseLastLineWinsAndLegacy(t *testing.T) {
	out := "__VPSM_RESULT__{\"ok\":false,\"error\":\"first\"}\nnoise\n__VPSM_RESULT__{\"ok\":true}\n"
	if r, ok := Parse([]byte(out), "h", "n"); !ok || !r.OK {
		t.Errorf("last: %+v", r)
	}
	leg := "__VPSM_XRAY__{\"ok\":true,\"version\":\"1.2\",\"proto\":\"ss\",\"method\":\"aes-256-gcm\",\"password\":\"pw\",\"port\":8388,\"checks\":\"服务运行\"}\n"
	r, ok := Parse([]byte(leg), "203.0.113.5", "node")
	if !ok || !r.OK || r.Summary == "" {
		t.Fatalf("%+v", r)
	}
	var link Block
	for _, b := range r.Blocks {
		if b.Kind == KindLink {
			link = b
		}
	}
	if !link.QR || !strings.HasPrefix(link.URL, "ss://") || !strings.Contains(link.URL, "@203.0.113.5:8388#node") {
		t.Errorf("legacy link %+v", link)
	}
	fail, _ := Parse([]byte("__VPSM_XRAY__{\"ok\":false,\"error\":\"boom\"}"), "h", "n")
	if fail.OK || fail.Error != "boom" || len(fail.Blocks) != 0 {
		t.Errorf("%+v", fail)
	}
	if Has([]byte("nothing")) || !Has([]byte(leg)) {
		t.Error("Has")
	}
	if s := LogTail([]byte("a\n__VPSM_RESULT__{}\nb\n__VPSM_XRAY__{}\n")); s != "a\nb" {
		t.Errorf("tail %q", s)
	}
}
