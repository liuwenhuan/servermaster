package gui

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

	"github.com/vpsmaster/app-mygo/internal/geoip"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// End to end: the settings page and the server form on the real core and the real netproxy, with a SOCKS5 proxy, an
// HTTP CONNECT proxy and an SSH server running in this process. Every proxy counts what went through it.

type pxeProxy struct {
	addr    string
	mu      sync.Mutex
	targets []string
	backend string // everything is really connected here
	user    string
	pass    string
}

func (p *pxeProxy) note(s string) { p.mu.Lock(); p.targets = append(p.targets, s); p.mu.Unlock() }
func (p *pxeProxy) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...)
}

func pxeListen(t *testing.T) net.Listener {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func pxePipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() { io.Copy(a, b); done <- struct{}{} }()
	go func() { io.Copy(b, a); done <- struct{}{} }()
	<-done
}

func pxeSSHServer(t *testing.T, password string) string {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if string(pw) == password {
			return nil, nil
		}
		return nil, io.ErrUnexpectedEOF
	}}
	cfg.AddHostKey(signer)
	ln := pxeListen(t)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					c.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, creqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() { // every command succeeds and answers like the system information script
						for r := range creqs {
							r.Reply(true, nil)
							if r.Type == "exec" || r.Type == "shell" {
								io.Copy(io.Discard, ch) // the script on stdin, up to the client's EOF
								io.WriteString(ch, remote.Marker+`{"v":1,"kind":"sysinfo","os":{"name":"Proxy Test OS"}}`+"\n")
								ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
								ch.Close()
							}
						}
					}()
				}
				sc.Close()
			}()
		}
	}()
	return ln.Addr().String()
}

// pxeSocks is a SOCKS5 proxy with user name and password.
func pxeSocks(t *testing.T, user, pass, backend string) *pxeProxy {
	ln := pxeListen(t)
	p := &pxeProxy{addr: ln.Addr().String(), backend: backend, user: user, pass: pass}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.socks(c)
		}
	}()
	return p
}

func (p *pxeProxy) socks(c net.Conn) {
	defer c.Close()
	b := make([]byte, 262)
	if _, err := io.ReadFull(c, b[:2]); err != nil || b[0] != 5 {
		return
	}
	io.ReadFull(c, b[:int(b[1])])
	c.Write([]byte{5, 2})
	io.ReadFull(c, b[:2])
	u := make([]byte, int(b[1]))
	io.ReadFull(c, u)
	io.ReadFull(c, b[:1])
	pw := make([]byte, int(b[0]))
	io.ReadFull(c, pw)
	if string(u) != p.user || string(pw) != p.pass {
		c.Write([]byte{1, 1})
		return
	}
	c.Write([]byte{1, 0})
	io.ReadFull(c, b[:4])
	var host string
	switch b[3] {
	case 1:
		io.ReadFull(c, b[:4])
		host = net.IP(b[:4]).String()
	case 3:
		io.ReadFull(c, b[:1])
		h := make([]byte, int(b[0]))
		io.ReadFull(c, h)
		host = string(h)
	case 4:
		io.ReadFull(c, b[:16])
		host = net.IP(b[:16]).String()
	}
	io.ReadFull(c, b[:2])
	p.note(net.JoinHostPort(host, strconv.Itoa(int(b[0])<<8|int(b[1]))))
	up, err := net.Dial("tcp", p.backend)
	if err != nil {
		c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	pxePipe(c, up)
}

// pxeConnect is an HTTP proxy: CONNECT tunnels to the backend, plain requests are answered by the proxy itself.
func pxeConnect(t *testing.T, user, pass, backend string) *pxeProxy {
	p := &pxeProxy{backend: backend, user: user, pass: pass}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user != "" && r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pass)) {
			w.Header().Set("Proxy-Authenticate", `Basic realm="x"`)
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		if r.Method != http.MethodConnect {
			p.note(r.URL.String())
			io.WriteString(w, "via proxy")
			return
		}
		p.note(r.Host)
		up, err := net.Dial("tcp", backend)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
		pxePipe(c, up)
		c.Close()
		up.Close()
	}))
	t.Cleanup(srv.Close)
	p.addr = srv.Listener.Addr().String()
	return p
}

func pxeSplit(addr string) (string, int) {
	h, ps, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(ps)
	return h, n
}

// pxeReal is a window on the real core, with nothing of the user's configuration.
func pxeReal(t *testing.T) (*App, *ui.Tester) {
	a := fixture(t)
	t.Cleanup(func() {
		netproxy.Default.Attach(nil, nil)
		netproxy.Default.Set(t.Context(), netproxy.Config{})
	})
	if a.px != nil {
		t.Fatal("the real service is expected")
	}
	a.openSettings("代理")
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	return a, tt
}

// pxeAdd adds a proxy through the window.
func pxeAdd(t *testing.T, a *App, tt *ui.Tester, name string, kind int, addr, user, pw string) string {
	t.Helper()
	if err := tt.Click("添加代理"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	e := a.pxg.edit
	h, p := pxeSplit(addr)
	e.p.Name, e.kindIdx, e.p.Host, e.port, e.p.User, e.password = name, kind, h, float64(p), user, pw
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	if a.pxg.edit != nil {
		t.Fatalf("not saved: %s", e.err)
	}
	for _, q := range a.Core.ProxyConfig().Proxies {
		if q.Name == name {
			return q.ID
		}
	}
	t.Fatalf("%s not in the config", name)
	return ""
}

func pxeTest(t *testing.T, a *App, tt *ui.Tester, id string) {
	t.Helper()
	for _, p := range a.proxyAPI().List() {
		if p.ID == id {
			a.pxgRunTest(p)
		}
	}
	pxgWait(a, func() bool { return !a.pxgTest(id).busy })
	settle(tt)
}

func TestPxeSocks5SSHFlow(t *testing.T) {
	sshAddr := pxeSSHServer(t, "sshpw")
	sx := pxeSocks(t, "pu", "ppw", sshAddr)
	a, tt := pxeReal(t)

	if err := tt.Click("自定义"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	id := pxeAdd(t, a, tt, "出口", 0, sx.addr, "pu", "ppw")
	cfg := a.Core.ProxyConfig()
	if cfg.Mode != netproxy.ModeCustom || cfg.Default != id || !cfg.Proxies[0].SSH || cfg.Proxies[0].Type != "socks5" {
		t.Fatalf("config %+v", cfg)
	}
	// The password is in the keychain only: not in the settings table, not on the page.
	if raw := a.Core.Store.Setting(t.Context(), netproxy.SettingKey, ""); raw == "" || strings.Contains(raw, "ppw") {
		t.Fatalf("settings table: %q", raw)
	}
	if got, err := a.Secrets.Get(netproxy.SecretKey(id)); err != nil || string(got) != "ppw" {
		t.Fatalf("keychain: %q %v", got, err)
	}
	if tt.HasText("ppw") {
		t.Fatal("password on the page")
	}

	// The test button goes through the proxy (and checks the SSH port of a server).
	a.pxg.srv = "la-backup"
	pxeTest(t, a, tt, id)
	if !hasPrefixText(tt, "联网：连通") {
		t.Fatalf("no result: %q", tt.Texts())
	}
	if !hasPrefixText(tt, "SSH · la-backup：连通") {
		t.Fatalf("no ssh result: %q", tt.Texts())
	}
	if len(sx.seen()) < 2 {
		t.Fatalf("proxy saw %v", sx.seen())
	}
	shot(t, tt, "pxe-socks-tested")

	// The server form offers it as a jump host.
	a.openForm("")
	settle(tt)
	f := a.form
	label := pxgJumpLabel(a.proxyAPI().List()[0])
	if got := a.pxgSSHProxies(); len(got) != 1 || got[0].ID != id {
		t.Fatalf("ssh proxies %v", got)
	}
	host, port := pxeSplit(sshAddr)
	f.sv.Alias, f.sv.Host, f.port, f.sv.Username, f.authIdx, f.password = "via-socks", host, float64(port), "u", 0, "sshpw"
	f.jumpSel = label
	settle(tt)
	if f.proxyID != id || f.jump != "" {
		t.Fatalf("form %q %q", f.proxyID, f.jump)
	}
	before := len(sx.seen())
	a.probeForm(f)
	pxgWait(a, func() bool { return f.busy == "" })
	if f.probeErr != "" || f.probe == nil || f.probe.Fingerprint == "" {
		t.Fatalf("probe: %q %+v", f.probeErr, f.probe)
	}
	if got := sx.seen(); len(got) <= before || got[len(got)-1] != sshAddr {
		t.Fatalf("the probe did not go through the proxy: %v", got)
	}
	a.saveForm(f)
	pxgWait(a, func() bool { return a.form == nil })
	if a.form != nil {
		t.Fatalf("not saved: %q", f.err)
	}
	sv, ok := pxeServer(a, "via-socks")
	if !ok || sv.ProxyID != id || sv.JumpID != "" {
		t.Fatalf("saved %+v %v", sv, ok)
	}
	// Edit: the form shows the proxy again.
	a.openForm(pxeID(a, "via-socks"))
	settle(tt)
	if a.form.proxyID != id || a.form.jumpSel != label {
		t.Fatalf("edit form %q %q", a.form.proxyID, a.form.jumpSel)
	}
	a.form = nil

	// A wrong password at the proxy is said in plain words and never printed.
	if err := a.Core.SetProxyPassword(id, "WRONG-ONE"); err != nil {
		t.Fatal(err)
	}
	r := a.Core.TestProxy(t.Context(), id, "")
	if r.OK || strings.Contains(r.Err, "WRONG-ONE") || strings.Contains(r.Err, "ppw") {
		t.Fatalf("%+v", r)
	}
	if err := a.Core.SetProxyPassword(id, "ppw"); err != nil {
		t.Fatal(err)
	}

	// Switching SSH off in the window: the server goes direct, with a warning before and a note after.
	a.settings = nil
	a.openSettings("代理")
	settle(tt)
	if err := tt.Click("编辑"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	a.pxg.edit.p.SSH = false
	settle(tt)
	if !tt.HasText("有 1 台服务器在用它：via-socks。关掉后它们将回落为直连。") {
		t.Fatalf("no warning: %q", tt.Texts())
	}
	shot(t, tt, "pxe-ssh-off-warning")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	if sv, _ := pxeServer(a, "via-socks"); sv.ProxyID != "" {
		t.Fatalf("still on the proxy: %+v", sv)
	}
	if got := a.pxgSSHProxies(); len(got) != 0 {
		t.Fatalf("a proxy without SSH is offered: %v", got)
	}
	for _, s := range a.servers {
		if s.Alias == "via-socks" && s.ProxyID != "" {
			t.Fatal("the window still holds the old server")
		}
	}
	if !a.Core.ProxyHasPassword(id) {
		t.Fatal("the password must stay when only SSH is switched off")
	}
}

func TestPxeHTTPProxyAndDelete(t *testing.T) {
	sshAddr := pxeSSHServer(t, "sshpw")
	hx := pxeConnect(t, "hu", "hpw", sshAddr)
	a, tt := pxeReal(t)
	if err := tt.Click("自定义"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	id := pxeAdd(t, a, tt, "网页", 1, hx.addr, "hu", "hpw")
	pxeTest(t, a, tt, id)
	if !hasPrefixText(tt, "联网：连通") || len(hx.seen()) == 0 {
		t.Fatalf("http proxy test: %q %v", tt.Texts(), hx.seen())
	}
	a.openForm("")
	settle(tt)
	f := a.form
	host, port := pxeSplit(sshAddr)
	f.sv.Alias, f.sv.Host, f.port, f.sv.Username, f.authIdx, f.password = "via-http", host, float64(port), "u", 0, "sshpw"
	f.jumpSel = pxgJumpLabel(a.proxyAPI().List()[0])
	settle(tt)
	a.probeForm(f)
	pxgWait(a, func() bool { return f.busy == "" })
	if f.probeErr != "" || f.probe == nil {
		t.Fatalf("probe: %q", f.probeErr)
	}
	if got := hx.seen(); got[len(got)-1] != sshAddr {
		t.Fatalf("proxy saw %v", got)
	}
	a.saveForm(f)
	pxgWait(a, func() bool { return a.form == nil })
	if a.form != nil {
		t.Fatalf("not saved: %q", f.err)
	}
	if sv, _ := pxeServer(a, "via-http"); sv.ProxyID != id {
		t.Fatalf("saved %+v", sv)
	}

	// Delete: the warning names the server; after it the server is direct again and the mode is system.
	a.settings = nil
	a.openSettings("代理")
	settle(tt)
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("有 1 台服务器在用它：via-http。删除后它们将回落为直连。") {
		t.Fatalf("no warning: %q", tt.Texts())
	}
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	pxgDone(t, a, tt)
	if sv, _ := pxeServer(a, "via-http"); sv.ProxyID != "" {
		t.Fatalf("server still on the proxy: %+v", sv)
	}
	for _, s := range a.servers {
		if s.Alias == "via-http" && s.ProxyID != "" {
			t.Fatal("the window still holds the old server")
		}
	}
	if cfg := a.Core.ProxyConfig(); len(cfg.Proxies) != 0 || cfg.Mode != netproxy.ModeSystem {
		t.Fatalf("config %+v", cfg)
	}
	if a.Core.ProxyHasPassword(id) {
		t.Fatal("password survived the deletion")
	}
	// The form of the server now shows no proxy and the old one is not offered.
	a.openForm(pxeID(a, "via-http"))
	settle(tt)
	if a.form.proxyID != "" {
		t.Fatalf("form %q", a.form.proxyID)
	}
	a.form = nil
}

func TestPxeHTTPSProxyConfig(t *testing.T) {
	a, tt := pxeReal(t)
	if err := tt.Click("自定义"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	id := pxeAdd(t, a, tt, "加密", 2, "127.0.0.1:8443", "", "")
	cfg := a.Core.ProxyConfig()
	if p, _ := cfg.Find(id); p.Type != "https" {
		t.Fatalf("%+v", p)
	}
	if !tt.HasText("HTTPS · 127.0.0.1:8443") {
		t.Fatalf("%q", tt.Texts())
	}
}

func TestPxeSystemModeFollowsEnvironment(t *testing.T) {
	hx := pxeConnect(t, "", "", "127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://"+hx.addr)
	t.Setenv("http_proxy", "http://"+hx.addr)
	t.Setenv("HTTPS_PROXY", "http://"+hx.addr)
	t.Setenv("https_proxy", "http://"+hx.addr)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	a, tt := pxeReal(t)
	settle(tt)
	sys := a.Core.SystemProxy()
	if sys.Empty() || sys.Source != "env" {
		t.Skipf("the environment proxy is not what the system settings say here: %+v", sys)
	}
	if !tt.HasText("http://"+hx.addr) || !tt.HasText(pxgSourceName("env")) {
		t.Fatalf("page does not show the system proxy: %q", tt.Texts())
	}
	shot(t, tt, "pxe-system-env")
	// An application request goes through it; a local one does not.
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "direct") }))
	defer local.Close()
	resp, err := geoip.Client.Get(local.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "direct" || len(hx.seen()) != 0 {
		t.Fatalf("local request went through the proxy: %q %v", b, hx.seen())
	}
	client := &http.Client{Transport: netproxy.Default.Transport(), Timeout: 5 * time.Second}
	resp, err = client.Get("http://203.0.113.7/lookup")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "via proxy" || len(hx.seen()) != 1 {
		t.Fatalf("request not through the proxy: %q %v", b, hx.seen())
	}

	// Direct mode: no proxy at all, immediately.
	if err := tt.Click("直连"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.Core.ProxyConfig().Mode != netproxy.ModeDirect {
		t.Fatal("mode not direct")
	}
	client.CloseIdleConnections()
	client.Timeout = time.Second
	if _, err := client.Get("http://127.0.0.1:1/"); err == nil || len(hx.seen()) != 1 {
		t.Fatalf("direct mode still used the proxy: %v %v", err, hx.seen())
	}
	// Back to the system: it follows again.
	if err := tt.Click("跟随系统"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	resp, err = client.Get("http://203.0.113.7/again")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(hx.seen()) != 2 {
		t.Fatalf("system mode not followed again: %v", hx.seen())
	}
}

func TestPxeAssistantAndSettings(t *testing.T) {
	sx := pxeSocks(t, "pu", "secretpw", "127.0.0.1:1")
	a, tt := pxeReal(t)
	if err := tt.Click("自定义"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	id := pxeAdd(t, a, tt, "出口", 0, sx.addr, "pu", "secretpw")
	m, err := a.formAction("proxy.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmtAny(m), "secretpw") || !strings.Contains(fmtAny(m), "出口") {
		t.Fatalf("proxy.list: %v", m)
	}
	if _, err := a.formAction("proxy.test", map[string]any{"proxy": "出口"}); err != nil {
		t.Logf("proxy.test: %v", err) // an unreachable backend is an answer, not an error of the action
	}
	if _, err := a.formAction("settings.set", map[string]any{"key": netproxy.SettingKey, "value": `{"mode":"direct"}`}); err == nil {
		t.Fatal("net.proxy must not be writable through the actions")
	}
	if a.Core.ProxyConfig().Mode != netproxy.ModeCustom {
		t.Fatal("the setting changed")
	}
	// A change made behind the window's back (an import, the actions) shows once the settings are reloaded.
	raw := `{"mode":"direct","default":"","proxies":[]}`
	if err := a.Core.Store.SetSetting(t.Context(), netproxy.SettingKey, raw); err != nil {
		t.Fatal(err)
	}
	_ = a.ReloadSettings(t.Context())
	pxgWait(a, func() bool { return a.Core.ProxyConfig().Mode == netproxy.ModeDirect })
	settle(tt)
	if a.Core.ProxyConfig().Mode != netproxy.ModeDirect || !tt.HasText("应用的联网请求不经过任何代理") {
		t.Fatalf("settings not reloaded: %+v %q", a.Core.ProxyConfig(), tt.Texts())
	}
	_ = id
	for _, e := range a.actionLog() {
		if strings.Contains(fmtAny(e), "secretpw") {
			t.Fatalf("password in the audit trail: %v", e)
		}
	}
}

func fmtAny(v any) string { return fmt.Sprint(v) }

// pxeServer is the server with this alias, as the core has it.
func pxeServer(a *App, alias string) (store.Server, bool) {
	list, _ := a.Core.Reload(context.Background())
	for _, s := range list {
		if s.Alias == alias {
			return s, true
		}
	}
	return store.Server{}, false
}

func pxeID(a *App, alias string) string { s, _ := pxeServer(a, alias); return s.ID }

// pxeLogs captures the standard logger while a test runs.
type pxeLogs struct {
	mu  sync.Mutex
	buf []byte
}

func (l *pxeLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	l.buf = append(l.buf, p...)
	l.mu.Unlock()
	return len(p), nil
}

func (l *pxeLogs) String() string { l.mu.Lock(); defer l.mu.Unlock(); return string(l.buf) }

func TestPxeDirectCountsZeroAndSecretsNeverLeak(t *testing.T) {
	const secret = "Zq9-proxy-secret-pw"
	logs := &pxeLogs{}
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	sshAddr := pxeSSHServer(t, "sshpw")
	sx := pxeSocks(t, "pu", secret, sshAddr)
	a, tt := pxeReal(t)
	if err := tt.Click("自定义"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	id := pxeAdd(t, a, tt, "出口", 0, sx.addr, "pu", secret)

	// Without the proxy the server is reached directly: the proxy sees nothing.
	host, port := pxeSplit(sshAddr)
	a.openForm("")
	settle(tt)
	f := a.form
	f.sv.Alias, f.sv.Host, f.port, f.sv.Username, f.authIdx, f.password = "direct", host, float64(port), "u", 0, "sshpw"
	a.probeForm(f)
	pxgWait(a, func() bool { return f.busy == "" })
	if f.probeErr != "" || f.probe == nil {
		t.Fatalf("direct probe: %q", f.probeErr)
	}
	if n := len(sx.seen()); n != 0 {
		t.Fatalf("a direct connection reached the proxy %d times", n)
	}
	// With it, the count goes up by one.
	f.jumpSel = pxgJumpLabel(a.proxyAPI().List()[0])
	settle(tt)
	a.probeForm(f)
	pxgWait(a, func() bool { return f.busy == "" })
	if f.probeErr != "" || len(sx.seen()) != 1 {
		t.Fatalf("via proxy: %q %v", f.probeErr, sx.seen())
	}
	a.form = nil
	a.openSettings("代理")
	settle(tt)

	// The test button shows the time; with a wrong password it says so in plain words, without the password.
	pxeTest(t, a, tt, id)
	if !hasPrefixText(tt, "联网：连通 · ") || !hasPrefixText(tt, " ms") {
		t.Fatalf("no time shown: %q", tt.Texts())
	}
	if err := a.Core.SetProxyPassword(id, "wrong-"+secret[:3]); err != nil {
		t.Fatal(err)
	}
	pxeTest(t, a, tt, id)
	if !hasPrefixText(tt, "联网：失败") {
		t.Fatalf("no failure shown: %q", tt.Texts())
	}
	for _, s := range tt.Texts() {
		if strings.Contains(s, secret) || strings.Contains(s, "wrong-") {
			t.Fatalf("password on the page: %q", s)
		}
	}
	if err := a.Core.SetProxyPassword(id, secret); err != nil {
		t.Fatal(err)
	}

	// The assistant's actions.
	m, err := a.formAction("proxy.test", map[string]any{"proxy": "出口"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmtAny(m), secret) {
		t.Fatalf("proxy.test result: %v", m)
	}
	if _, err := a.formAction("proxy.list", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.formAction("settings.set", map[string]any{"key": "net.proxy", "value": "{}"}); err == nil {
		t.Fatal("net.proxy must be refused")
	}

	// The secret is in no file of the database directory, not in the audit trail, not in the log.
	files, _ := os.ReadDir(fixtureDir[a])
	if len(files) == 0 {
		t.Fatal("no database files")
	}
	all := ""
	for _, de := range files {
		b, _ := os.ReadFile(filepath.Join(fixtureDir[a], de.Name()))
		if strings.Contains(string(b), secret) {
			t.Fatalf("password found in %s", de.Name())
		}
		all += string(b)
	}
	if !strings.Contains(all, "net.proxy") {
		t.Fatal("the proxy setting was not stored at all (the search would prove nothing)")
	}
	for _, e := range a.actionLog() {
		if strings.Contains(fmtAny(e), secret) {
			t.Fatalf("password in the audit trail: %v", e)
		}
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("password in the log: %s", logs.String())
	}
}
