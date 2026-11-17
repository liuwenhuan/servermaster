package xray

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseAndLink(t *testing.T) {
	out := []byte("installing…\n__VPSM_XRAY__{\"ok\":true,\"uuid\":\"11111111-2222-3333-4444-555555555555\",\"port\":443,\"sni\":\"www.microsoft.com\",\"pbk\":\"AbC-_xyz\",\"sid\":\"0123456789abcdef\",\"flow\":\"xtls-rprx-vision\",\"name\":\"东京 01\"}\n")
	r, ok := Parse(out)
	if !ok || !r.OK {
		t.Fatalf("not parsed: %+v", r)
	}
	want := "vless://11111111-2222-3333-4444-555555555555@203.0.113.9:443?encryption=none&flow=xtls-rprx-vision&security=reality&sni=www.microsoft.com&fp=chrome&pbk=AbC-_xyz&sid=0123456789abcdef&type=tcp#%E4%B8%9C%E4%BA%AC%2001"
	if got := r.Link("203.0.113.9", "x"); got != want {
		t.Fatalf("link\n got %s\nwant %s", got, want)
	}
	if got := r.Link("2001:db8::1", ""); got[:len("vless://11111111-2222-3333-4444-555555555555@[2001:db8::1]:443")] != "vless://11111111-2222-3333-4444-555555555555@[2001:db8::1]:443" {
		t.Fatalf("ipv6 host not bracketed: %s", got)
	}
	if _, ok := Parse([]byte("no marker here")); ok {
		t.Fatal("parsed text without a marker")
	}
	f, ok := Parse([]byte("__VPSM_XRAY__{\"ok\":false,\"error\":\"boom\"}"))
	if !ok || f.OK || f.Error != "boom" {
		t.Fatalf("failure not parsed: %+v", f)
	}

	ss := Result{Proto: "ss", Method: "aes-256-gcm", Pass: "pw123", Port: 8388}
	if got, want := ss.Link("203.0.113.9", "n"), "ss://YWVzLTI1Ni1nY206cHcxMjM@203.0.113.9:8388#n"; got != want {
		t.Fatalf("ss link %s, want %s", got, want)
	}
	vm := Result{Proto: "vmess", UUID: "u", Port: 80, Path: "/ws"}
	got := vm.Link("example.com", "n")
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got, "vmess://"))
	if err != nil || !strings.Contains(string(raw), `"net":"ws"`) || !strings.Contains(string(raw), `"path":"/ws"`) || !strings.Contains(string(raw), `"port":"80"`) {
		t.Fatalf("vmess link %s -> %s %v", got, raw, err)
	}
}
