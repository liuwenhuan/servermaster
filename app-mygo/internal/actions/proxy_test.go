package actions

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

const pxaPass = "px-pass-9f3"

// pxaEnv is a test env with two proxies (hk: SSH + password, web: not for SSH) in custom mode.
func pxaEnv(t *testing.T) (*Env, *fakeHost) {
	t.Helper()
	e, h, _ := testEnv(t)
	ctx := context.Background()
	cfg := netproxy.Config{Mode: netproxy.ModeCustom, Default: "hk", Proxies: []netproxy.Proxy{
		{ID: "hk", Name: "香港", Type: "socks5", Host: "198.51.100.9", Port: 1080, Username: "u", SSH: true},
		{ID: "web", Name: "web-only", Type: "http", Host: "198.51.100.10", Port: 8080},
	}}
	if err := e.Core.SetProxyConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := e.Core.SetProxyPassword("hk", pxaPass); err != nil {
		t.Fatal(err)
	}
	return e, h
}

func pxaCall(t *testing.T, e *Env, name string, args map[string]any) (Result, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	asked := 0
	return Default(e).Call(context.Background(), approveAll(&asked), name, raw)
}

func pxaJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestPxaListGet(t *testing.T) {
	e, _ := pxaEnv(t)
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "proxy": "香港"}); err != nil {
		t.Fatal(err)
	}
	res, err := pxaCall(t, e, "proxy.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := pxaJSON(res.Data)
	for _, want := range []string{`"mode":"custom"`, `"default":"香港"`, `"has_password":true`, `"used_by":["web-1"]`, `"web-only"`} {
		if !strings.Contains(s, want) {
			t.Errorf("proxy.list lacks %s: %s", want, s)
		}
	}
	if strings.Contains(s, pxaPass) {
		t.Fatalf("password in proxy.list: %s", s)
	}
	res, err = pxaCall(t, e, "proxy.get", map[string]any{"proxy": "hk"}) // by id
	if err != nil || !strings.Contains(pxaJSON(res.Data), `"name":"香港"`) {
		t.Fatalf("get by id: %v %v", res, err)
	}
	if _, err = pxaCall(t, e, "proxy.get", map[string]any{"proxy": "nope"}); err == nil {
		t.Fatal("unknown proxy accepted")
	}
	for _, n := range []string{"proxy.list", "proxy.get", "proxy.test"} {
		a, _ := Default(e).Get(n)
		if a.Level(Args{}) != risk.Low {
			t.Errorf("%s is not low risk", n)
		}
	}
}

func TestPxaAIcannotChangeProxies(t *testing.T) {
	e, _ := pxaEnv(t)
	before := pxaJSON(e.Core.ProxyConfig())
	reg := Default(e)
	for _, a := range reg.List() {
		if a.Domain == "proxy" && a.Op != "list" && a.Op != "get" && a.Op != "test" {
			t.Errorf("a writing proxy action exists: %s", a.Name())
		}
	}
	if _, ok := SettingByKey(netproxy.SettingKey); ok {
		t.Error("net.proxy is registered as a setting")
	}
	newCfg := pxaJSON(netproxy.Config{Mode: netproxy.ModeDirect})
	for _, key := range []string{netproxy.SettingKey, " net.proxy "} {
		if _, err := pxaCall(t, e, "settings.set", map[string]any{"key": key, "value": newCfg}); err == nil {
			t.Fatalf("settings.set accepted %q", key)
		}
	}
	if _, err := pxaCall(t, e, "settings.get", map[string]any{"key": netproxy.SettingKey}); err == nil {
		t.Error("settings.get returns the raw proxy setting")
	}
	if got := pxaJSON(e.Core.ProxyConfig()); got != before {
		t.Fatalf("proxy config changed:\n%s\n%s", before, got)
	}
	if why := NotOpen[netproxy.SettingKey]; strings.TrimSpace(why) == "" {
		t.Error("net.proxy has no reason in NotOpen")
	}
	if list, err := pxaCall(t, e, "settings.list", nil); err == nil && strings.Contains(pxaJSON(list.Data), "net.proxy") {
		t.Error("settings.list shows net.proxy")
	}
}

func TestPxaServerProxyParam(t *testing.T) {
	e, h := pxaEnv(t)
	// add with a proxy by name
	res, err := pxaCall(t, e, "server.add", map[string]any{"alias": "p1", "host": "198.51.100.50", "password": "pw", "proxy": "香港"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pxaJSON(res.Data), `"proxy":"香港"`) {
		t.Fatalf("server.add result: %s", pxaJSON(res.Data))
	}
	res, err = pxaCall(t, e, "server.get", map[string]any{"alias": "p1"})
	if err != nil || !strings.Contains(pxaJSON(res.Data), `"proxy":"香港"`) {
		t.Fatalf("server.get: %v %v", res, err)
	}
	res, _ = pxaCall(t, e, "server.list", nil)
	if !strings.Contains(pxaJSON(res.Data), `"proxy":"香港"`) {
		t.Fatalf("server.list: %s", pxaJSON(res.Data))
	}
	if s, _, _ := findServer(context.Background(), e, "p1"); s.ProxyID != "hk" {
		t.Fatalf("stored proxy id %q", s.ProxyID)
	}
	// the approval text names the proxy
	var req Request
	c := Caller{Source: "test", Approve: func(_ context.Context, r Request) error { req = r; return nil }}
	raw := json.RawMessage(`{"alias":"p2","host":"198.51.100.51","proxy":"香港"}`)
	if _, err := Default(e).Call(context.Background(), c, "server.add", raw); err != nil || !strings.Contains(req.Describe, "香港") {
		t.Fatalf("describe %q err %v", req.Describe, err)
	}
	// not for SSH, unknown
	for _, bad := range []string{"web-only", "no-such"} {
		if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "p1", "proxy": bad}); err == nil {
			t.Errorf("proxy %q accepted", bad)
		} else if bad == "no-such" && !strings.Contains(err.Error(), "香港") {
			t.Errorf("error does not list the usable proxies: %v", err)
		}
	}
	// proxy and jump exclude each other
	if _, err := pxaCall(t, e, "server.add", map[string]any{"alias": "p3", "host": "h3", "password": "pw", "proxy": "香港", "jump": "web-1"}); err == nil {
		t.Error("add with proxy and jump accepted")
	}
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "p1", "jump": "web-1"}); err == nil {
		t.Error("jump set on a server that has a proxy")
	}
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "proxy": "香港"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "jump": "db-1"}); err == nil {
		t.Error("jump accepted next to proxy")
	}
	// switching: clear one, set the other in one call
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "proxy": "", "jump": "db-1"}); err != nil {
		t.Fatalf("switch proxy to jump: %v", err)
	}
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "jump": "", "proxy": "香港"}); err != nil {
		t.Fatalf("switch jump to proxy: %v", err)
	}
	// an unrelated update keeps the proxy; an empty value removes it
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "note": "x"}); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := findServer(context.Background(), e, "web-1"); s.ProxyID != "hk" {
		t.Fatalf("an update of the note changed the proxy: %q", s.ProxyID)
	}
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "proxy": ""}); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := findServer(context.Background(), e, "web-1"); s.ProxyID != "" {
		t.Fatalf("proxy not cleared: %q", s.ProxyID)
	}
	a, _ := Default(e).Get("server.update")
	if a.Level(Args{"alias": "web-1", "proxy": "香港"}) < risk.Medium {
		t.Error("changing the proxy is below medium risk")
	}
	_ = h
}

func TestPxaServerGetMissingProxy(t *testing.T) {
	e, _ := pxaEnv(t)
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "proxy": "香港"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Core.DeleteProxy(context.Background(), "hk"); err != nil {
		t.Fatal(err)
	}
	res, err := pxaCall(t, e, "server.get", map[string]any{"alias": "web-1"})
	if err != nil || strings.Contains(pxaJSON(res.Data), `"proxy":"香港"`) {
		t.Fatalf("%v %v", res, err)
	}
}

// pxaConnectProxy is a tiny HTTP CONNECT proxy; it returns its host and port.
func pxaConnectProxy(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback listener")
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "no", 405)
			return
		}
		up, err := net.Dial("tcp", r.Host)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		hj, _ := w.(http.Hijacker)
		c, _, _ := hj.Hijack()
		_, _ = c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() { _, _ = io.Copy(up, c); up.Close() }()
		go func() { _, _ = io.Copy(c, up); c.Close() }()
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	a := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", a.Port
}

func TestPxaTestAction(t *testing.T) {
	e, h := pxaEnv(t)
	host, port := pxaConnectProxy(t)
	cfg := e.Core.ProxyConfig()
	cfg.Proxies[0].Host, cfg.Proxies[0].Port = "127.0.0.1", 1 // refuses at once instead of timing out
	cfg.Proxies = append(cfg.Proxies, netproxy.Proxy{ID: "local", Name: "local", Type: "http", Host: host, Port: port, SSH: true})
	if err := e.Core.SetProxyConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	target, _ := net.Listen("tcp", "127.0.0.1:0")
	defer target.Close()
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	res, err := pxaCall(t, e, "proxy.test", map[string]any{"proxy": "local", "target": target.Addr().String()})
	if err != nil || !strings.Contains(pxaJSON(res.Data), `"ok":true`) {
		t.Fatalf("test through a working proxy: %v %v", res, err)
	}
	// a dead target reports a failure, not an error of the call
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := dead.Addr().String()
	dead.Close()
	res, err = pxaCall(t, e, "proxy.test", map[string]any{"proxy": "local", "target": addr})
	if err != nil || !strings.Contains(pxaJSON(res.Data), `"ok":false`) {
		t.Fatalf("dead target: %v %v", res, err)
	}
	// the proxy with a password: a closed port on it fails, and the password appears nowhere
	res, err = pxaCall(t, e, "proxy.test", map[string]any{"proxy": "香港", "target": "127.0.0.1:9"})
	if err != nil {
		t.Fatal(err)
	}
	all := pxaJSON(res.Data) + res.Summary
	h.mu.Lock()
	for _, ev := range h.Events {
		all += pxaJSON(ev)
	}
	h.mu.Unlock()
	if strings.Contains(all, pxaPass) {
		t.Fatalf("password leaked: %s", all)
	}
	for _, bad := range []string{"nohostport", "host:0", ":22"} {
		if _, err := pxaCall(t, e, "proxy.test", map[string]any{"proxy": "local", "target": bad}); err == nil {
			t.Errorf("target %q accepted", bad)
		}
	}
	// a server alias becomes its ssh address
	tp := target.Addr().(*net.TCPAddr).Port
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "host": "127.0.0.1", "port": tp}); err != nil {
		t.Fatal(err)
	}
	res, err = pxaCall(t, e, "proxy.test", map[string]any{"proxy": "local", "target": "web-1"})
	if err != nil || !strings.Contains(pxaJSON(res.Data), `"ok":true`) {
		t.Fatalf("test of a server alias: %v %v", res, err)
	}
}

func TestPxaDataExportImport(t *testing.T) {
	e, _ := pxaEnv(t)
	if _, err := pxaCall(t, e, "server.update", map[string]any{"alias": "web-1", "proxy": "香港"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.json")
	res, err := pxaCall(t, e, "data.export", map[string]any{"path": plain})
	if err != nil || !strings.Contains(pxaJSON(res.Data), `"proxies":2`) {
		t.Fatalf("export: %v %v", res, err)
	}
	sealed := filepath.Join(dir, "sealed.vpsm")
	if _, err := pxaCall(t, e, "data.export", map[string]any{"path": sealed, "password": dataPw}); err != nil {
		t.Fatal(err)
	}
	// into a second app
	e2, _, _ := testEnv(t)
	if _, err := pxaCall(t, e2, "data.import", map[string]any{"path": sealed, "password": dataPw}); err != nil {
		t.Fatal(err)
	}
	cfg := e2.Core.ProxyConfig()
	if cfg.Mode != netproxy.ModeCustom || len(cfg.Proxies) != 2 {
		t.Fatalf("imported config: %+v", cfg)
	}
	if !e2.Core.ProxyHasPassword("hk") && !e2.Core.ProxyHasPassword(cfg.Default) {
		t.Fatal("proxy password not restored from the encrypted export")
	}
	if s, _, _ := findServer(context.Background(), e2, "web-1"); s.ProxyID == "" {
		t.Fatal("server lost its proxy")
	}
	// the plain file never holds the password
	if data, _ := readCapped(plain); strings.Contains(string(data), pxaPass) {
		t.Fatal("password in the plain export")
	}
}
