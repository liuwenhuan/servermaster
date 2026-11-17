package netproxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func npxDial(t *testing.T, p Proxy, pw, target string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := DialVia(ctx, p, pw, "tcp", target)
	if err != nil {
		return "", err
	}
	defer c.Close()
	io.WriteString(c, "hi\n")
	b, _ := io.ReadAll(c)
	return string(b), nil
}

func TestNpxDialViaAllTypes(t *testing.T) {
	echo := npxEcho(t)
	for _, tc := range []struct {
		name string
		typ  string
		mk   func() *npxProxy
		user string
		pass string
	}{
		{"socks5", TypeSOCKS5, func() *npxProxy { return npxSocks(t, "", "") }, "", ""},
		{"socks5-auth", TypeSOCKS5, func() *npxProxy { return npxSocks(t, "u", "s3cret") }, "u", "s3cret"},
		{"http", TypeHTTP, func() *npxProxy { return npxConnect(t, "", "", false) }, "", ""},
		{"http-auth", TypeHTTP, func() *npxProxy { return npxConnect(t, "u", "s3cret", false) }, "u", "s3cret"},
		{"https", TypeHTTPS, func() *npxProxy { return npxConnect(t, "", "", true) }, "", ""},
		{"https-auth", TypeHTTPS, func() *npxProxy { return npxConnect(t, "u", "s3cret", true) }, "u", "s3cret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := tc.mk()
			got, err := npxDial(t, npxProxyOf(t, tc.typ, srv, tc.user), tc.pass, echo)
			if err != nil || got != "echo:hi\n" {
				t.Fatalf("got %q, %v", got, err)
			}
			if !npxHas(srv.Targets(), echo) {
				t.Fatalf("proxy saw %v, want %s", srv.Targets(), echo)
			}
		})
	}
}

func TestNpxDialViaAuthFailure(t *testing.T) {
	echo := npxEcho(t)
	for name, mk := range map[string]func() (*npxProxy, string){
		"socks5": func() (*npxProxy, string) { return npxSocks(t, "u", "right-pw"), TypeSOCKS5 },
		"http":   func() (*npxProxy, string) { return npxConnect(t, "u", "right-pw", false), TypeHTTP },
		"https":  func() (*npxProxy, string) { return npxConnect(t, "u", "right-pw", true), TypeHTTPS },
	} {
		t.Run(name, func(t *testing.T) {
			srv, typ := mk()
			_, err := npxDial(t, npxProxyOf(t, typ, srv, "u"), "wrong-pw", echo)
			if err == nil || ErrKind(err) != KindAuth {
				t.Fatalf("err = %v kind %s, want auth", err, ErrKind(err))
			}
			for _, leak := range []string{"wrong-pw", "right-pw"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error leaks the password: %v", err)
				}
			}
			// no credentials at all against a server that wants them
			_, err = npxDial(t, npxProxyOf(t, typ, srv, ""), "", echo)
			if ErrKind(err) != KindAuth {
				t.Fatalf("no credentials: %v kind %s", err, ErrKind(err))
			}
		})
	}
}

func TestNpxDialViaRefusedAndTimeout(t *testing.T) {
	echo := npxEcho(t)
	for name, mk := range map[string]func(deny bool, delay time.Duration) (*npxProxy, string){
		"socks5": func(d bool, dl time.Duration) (*npxProxy, string) {
			p := npxSocks(t, "", "")
			p.Deny, p.Delay = d, dl
			return p, TypeSOCKS5
		},
		"http": func(d bool, dl time.Duration) (*npxProxy, string) {
			p := npxConnect(t, "", "", false)
			p.Deny, p.Delay = d, dl
			return p, TypeHTTP
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, typ := mk(true, 0)
			_, err := npxDial(t, npxProxyOf(t, typ, srv, ""), "", echo)
			if ErrKind(err) != KindRefused {
				t.Fatalf("deny: %v kind %s", err, ErrKind(err))
			}
			srv, typ = mk(false, 2*time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			start := time.Now()
			_, err = DialVia(ctx, npxProxyOf(t, typ, srv, ""), "", "tcp", echo)
			if ErrKind(err) != KindTimeout || time.Since(start) > time.Second {
				t.Fatalf("slow: %v kind %s after %v", err, ErrKind(err), time.Since(start))
			}
		})
	}
	// nothing listens on the proxy port
	p := Proxy{ID: "x", Type: TypeSOCKS5, Host: "127.0.0.1", Port: 1}
	_, err := npxDial(t, p, "", echo)
	if ErrKind(err) != KindRefused {
		t.Fatalf("closed port: %v kind %s", err, ErrKind(err))
	}
}

func TestNpxDialViaCancel(t *testing.T) {
	srv := npxSocks(t, "", "")
	srv.Delay = 3 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := DialVia(ctx, npxProxyOf(t, TypeSOCKS5, srv, ""), "", "tcp", "127.0.0.1:9")
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("cancel: %v after %v", err, time.Since(start))
	}
}

func TestNpxTest(t *testing.T) {
	echo := npxEcho(t)
	srv := npxSocks(t, "u", "pw")
	p := npxProxyOf(t, TypeSOCKS5, srv, "u")
	if r := Test(context.Background(), p, "pw", echo); !r.OK || r.Target != echo || r.Elapsed <= 0 {
		t.Fatalf("%+v", r)
	}
	r := Test(context.Background(), p, "bad", echo)
	if r.OK || r.Kind != KindAuth || strings.Contains(r.Err, "bad") {
		t.Fatalf("%+v", r)
	}
	// default target
	srv.Deny = true
	if r := Test(context.Background(), p, "pw", ""); r.Target != DefaultTestTarget || r.OK {
		t.Fatalf("%+v", r)
	}
}

func TestNpxValidate(t *testing.T) {
	ok := Proxy{ID: "a", Type: "socks5", Host: "h", Port: 1080}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Proxy{
		{Type: "socks5", Host: "h", Port: 1},
		{ID: "a", Type: "ftp", Host: "h", Port: 1},
		{ID: "a", Type: "http", Host: "", Port: 1},
		{ID: "a", Type: "http", Host: "a b", Port: 1},
		{ID: "a", Type: "http", Host: "h", Port: 0},
		{ID: "a", Type: "http", Host: "h", Port: 70000},
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v should be invalid", bad)
		}
	}
	c := Config{Mode: ModeCustom, Default: "zz", Proxies: []Proxy{ok}}
	if c.Check() == nil {
		t.Error("custom without a valid default must fail")
	}
	if n := c.Normalize(); n.Mode != ModeSystem {
		t.Errorf("normalize: %+v", n)
	}
	if (Config{Proxies: []Proxy{ok, ok}}).Check() == nil {
		t.Error("duplicate ids must fail")
	}
	if got := (Config{}).Normalize().Mode; got != ModeSystem {
		t.Errorf("default mode = %q", got)
	}
	if l := ok.Label(); strings.Contains(l, "pass") || !strings.Contains(l, "socks5://h:1080") {
		t.Errorf("label %q", l)
	}
	cfg := Config{Proxies: []Proxy{ok, {ID: "b", Type: "http", Host: "h", Port: 1, SSH: true}}}
	if got := cfg.SSHProxies(); len(got) != 1 || got[0].ID != "b" {
		t.Errorf("SSHProxies = %+v", got)
	}
}

// ---- HTTP clients

func npxReq(t *testing.T, rawurl string) *http.Request {
	r, err := http.NewRequest("GET", rawurl, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNpxProxyFuncModes(t *testing.T) {
	custom := Proxy{ID: "c", Type: "http", Host: "proxy.example", Port: 8080, Username: "u", NoProxy: "internal.example,10.0.0.0/8"}
	pw := func(id string) string { return "pw" }
	f := ProxyFunc(Config{Mode: ModeCustom, Default: "c", Proxies: []Proxy{custom}}, pw)
	u, err := f(npxReq(t, "https://api.example.com/x"))
	if err != nil || u == nil || u.Host != "proxy.example:8080" || u.Scheme != "http" {
		t.Fatalf("custom: %v %v", u, err)
	}
	if p, _ := u.User.Password(); u.User.Username() != "u" || p != "pw" {
		t.Fatalf("credentials lost: %v", u.User)
	}
	for _, direct := range []string{"https://internal.example/", "http://10.1.2.3/", "http://localhost:11434/v1", "http://127.0.0.1:1234/", "http://[::1]:80/"} {
		if u, _ := f(npxReq(t, direct)); u != nil {
			t.Errorf("%s should bypass the proxy, got %v", direct, u)
		}
	}
	if u, _ := ProxyFunc(Config{Mode: ModeDirect}, nil)(npxReq(t, "https://a.example/")); u != nil {
		t.Errorf("direct mode used %v", u)
	}
	s5 := Proxy{ID: "s", Type: "socks5", Host: "h", Port: 1080}
	u, _ = ProxyFunc(Config{Mode: ModeCustom, Default: "s", Proxies: []Proxy{s5}}, nil)(npxReq(t, "https://a.example/"))
	if u == nil || u.Scheme != "socks5" {
		t.Errorf("socks5: %v", u)
	}
}

func TestNpxSystemModeFollowsEnv(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://envproxy:3128")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "skip.example")
	t.Setenv("no_proxy", "")
	f := ProxyFunc(Config{}, nil)
	if u, _ := f(npxReq(t, "https://a.example/")); u == nil || u.Host != "envproxy:3128" {
		t.Fatalf("system: %v", u)
	}
	if u, _ := f(npxReq(t, "https://skip.example/")); u != nil {
		t.Fatalf("NO_PROXY ignored: %v", u)
	}
	if u, _ := f(npxReq(t, "http://localhost:8080/")); u != nil {
		t.Fatalf("localhost must be direct: %v", u)
	}
}

// A request for a made-up host goes through a SOCKS5 proxy which really connects to the test backend.
func TestNpxManagerClientSocksAndChange(t *testing.T) {
	back := newBackend(t, "backend-ok")
	srv := npxSocks(t, "u", "pw")
	npxBackend.Store(srv.Addr, back)
	t.Cleanup(func() { npxBackend.Delete(srv.Addr) })
	h, port := npxSplit(t, srv.Addr)

	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	m := NewManager()
	cl := m.HTTPClient(5 * time.Second)

	// direct: the made-up name cannot be resolved
	if err := m.Set(context.Background(), Config{Mode: ModeDirect}); err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Get("http://made-up.invalid/"); err == nil {
		t.Fatal("direct to an invalid host should fail")
	}

	// switch to the custom proxy: the same client works at once
	cfg := Config{Mode: ModeCustom, Default: "p1", Proxies: []Proxy{{ID: "p1", Type: TypeSOCKS5, Host: h, Port: port, Username: "u", SSH: true}}}
	if err := m.Set(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	m.pw["p1"] = "pw" // no keychain in this test
	resp, err := cl.Get("http://made-up.invalid/")
	if err != nil {
		t.Fatalf("through socks5: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "backend-ok" || !npxHas(srv.Targets(), "made-up.invalid:80") {
		t.Fatalf("body %q targets %v", b, srv.Targets())
	}

	// and back to direct, immediately
	m.Set(context.Background(), Config{Mode: ModeDirect, Proxies: cfg.Proxies})
	if _, err := cl.Get("http://made-up.invalid/"); err == nil {
		t.Fatal("after switching to direct the proxy must not be used")
	}
}

func TestNpxManagerHTTPForwardProxy(t *testing.T) {
	srv := npxConnect(t, "u", "pw", false)
	h, port := npxSplit(t, srv.Addr)
	m := NewManager()
	m.Set(context.Background(), Config{Mode: ModeCustom, Default: "p1", Proxies: []Proxy{{ID: "p1", Type: TypeHTTP, Host: h, Port: port, Username: "u"}}})
	m.pw["p1"] = "pw"
	resp, err := m.HTTPClient(5 * time.Second).Get("http://some.example/path")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "forwarded:some.example" {
		t.Fatalf("body %q", b)
	}
	// wrong password: 407
	m.pw["p1"] = "nope"
	resp, err = m.HTTPClient(5 * time.Second).Get("http://some.example/path")
	if err != nil || resp.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("want 407, got %v %v", resp, err)
	}
	resp.Body.Close()
}

func TestNpxManagerStoreAndPasswords(t *testing.T) {
	kv := &npxKV{m: map[string]string{}}
	sec := &npxSecrets{m: map[string][]byte{}}
	m := NewManager()
	m.Attach(kv, sec)
	if m.Config().Mode != ModeSystem {
		t.Fatalf("default mode %q", m.Config().Mode)
	}
	cfg := Config{Mode: ModeCustom, Default: "a", Proxies: []Proxy{{ID: "a", Name: "A", Type: "http", Host: "h", Port: 3128, Username: "u", SSH: true}}}
	if err := m.Set(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if raw := kv.m[SettingKey]; !strings.Contains(raw, `"mode":"custom"`) || strings.Contains(raw, "pass") {
		t.Fatalf("stored %q", raw)
	}
	if err := m.SetPassword("a", "hunter2"); err != nil {
		t.Fatal(err)
	}
	if string(sec.m["proxy:a:password"]) != "hunter2" || !m.HasPassword("a") {
		t.Fatal("password not in the keychain")
	}
	if strings.Contains(kv.m[SettingKey], "hunter2") {
		t.Fatal("password in the settings table")
	}
	// a second manager over the same storage sees the same setting
	m2 := NewManager()
	m2.Attach(kv, sec)
	if m2.Config().Default != "a" || m2.Password("a") != "hunter2" {
		t.Fatalf("reload: %+v", m2.Config())
	}
	if err := m.SetPassword("a", ""); err != nil || m.HasPassword("a") {
		t.Fatalf("delete password: %v", err)
	}
	// invalid config is refused and leaves the old one
	if err := m.Set(context.Background(), Config{Mode: ModeCustom, Default: "zz"}); err == nil {
		t.Fatal("invalid config accepted")
	}
	if m.Config().Default != "a" {
		t.Fatal("config changed by a refused Set")
	}
	// damaged setting falls back to system
	kv.m[SettingKey] = "{not json"
	m.Reload(context.Background())
	if m.Config().Mode != ModeSystem {
		t.Fatalf("damaged setting: %+v", m.Config())
	}
	if !strings.Contains(m.Effective(), "") {
		t.Fatal()
	}
}

type npxKV struct{ m map[string]string }

func (k *npxKV) Setting(_ context.Context, key, def string) string {
	if v, ok := k.m[key]; ok {
		return v
	}
	return def
}
func (k *npxKV) SetSetting(_ context.Context, key, v string) error { k.m[key] = v; return nil }

type npxSecrets struct{ m map[string][]byte }

func (s *npxSecrets) Get(k string) ([]byte, error) {
	if v, ok := s.m[k]; ok {
		return v, nil
	}
	return nil, errors.New("secret not found")
}
func (s *npxSecrets) Set(k string, v []byte) error { s.m[k] = v; return nil }
func (s *npxSecrets) Delete(k string) error {
	if _, ok := s.m[k]; !ok {
		return errors.New("secret not found")
	}
	delete(s.m, k)
	return nil
}

// ---- system proxy detection

func TestNpxFromEnv(t *testing.T) {
	env := map[string]string{"http_proxy": "10.0.0.1:8080", "ALL_PROXY": "socks5://s:1080", "no_proxy": "a.example, b.example"}
	s := fromEnv(func(k string) string { return env[k] })
	if s.HTTP != "http://10.0.0.1:8080" || s.All != "socks5://s:1080" || s.NoProxy != "a.example, b.example" || s.Source != "env" {
		t.Fatalf("%+v", s)
	}
	u, _ := s.ProxyFor(mustURL("https://x.example/"))
	if u == nil || u.Scheme != "socks5" {
		t.Fatalf("ALL_PROXY should serve https: %v", u)
	}
	u, _ = s.ProxyFor(mustURL("http://a.example/"))
	if u != nil {
		t.Fatalf("no_proxy ignored: %v", u)
	}
	if !fromEnv(func(string) string { return "" }).Empty() {
		t.Fatal("empty env")
	}
	if d := (SystemProxy{HTTP: "http://u:secret@h:1", Source: "env"}).Describe(); strings.Contains(d, "secret") || !strings.Contains(d, "h:1") {
		t.Fatalf("describe leaks or is empty: %q", d)
	}
	if (SystemProxy{}).Describe() == "" {
		t.Fatal("empty describe")
	}
}

func mustURL(s string) *url.URL { u, _ := url.Parse(s); return u }

func TestNpxGSettings(t *testing.T) {
	vals := map[string]string{
		"org.gnome.system.proxy mode":                         "'manual'",
		"org.gnome.system.proxy.http host":                    "'192.168.1.2'",
		"org.gnome.system.proxy.http port":                    "8080",
		"org.gnome.system.proxy.https host":                   "'192.168.1.2'",
		"org.gnome.system.proxy.https port":                   "8443",
		"org.gnome.system.proxy.socks host":                   "'192.168.1.3'",
		"org.gnome.system.proxy.socks port":                   "1080",
		"org.gnome.system.proxy ignore-hosts":                 "['localhost', '127.0.0.0/8', '::1', '*.corp']",
		"org.gnome.system.proxy.http use-authentication":      "true",
		"org.gnome.system.proxy.http authentication-user":     "'bob'",
		"org.gnome.system.proxy.http authentication-password": "'pw'",
	}
	s := parseGSettings(func(schema, key string) string { return vals[schema+" "+key] })
	if s.HTTP != "http://bob:pw@192.168.1.2:8080" || s.HTTPS != "http://192.168.1.2:8443" || s.All != "socks5://192.168.1.3:1080" {
		t.Fatalf("%+v", s)
	}
	if s.NoProxy != "localhost,127.0.0.0/8,::1,*.corp" || s.Source != "gsettings" {
		t.Fatalf("%+v", s)
	}
	vals["org.gnome.system.proxy mode"] = "'none'"
	if !parseGSettings(func(a, b string) string { return vals[a+" "+b] }).Empty() {
		t.Fatal("mode none should be empty")
	}
	vals["org.gnome.system.proxy mode"] = "'auto'"
	vals["org.gnome.system.proxy autoconfig-url"] = "'http://wpad/wpad.dat'"
	if s := parseGSettings(func(a, b string) string { return vals[a+" "+b] }); s.PAC != "http://wpad/wpad.dat" || !s.Empty() {
		t.Fatalf("pac: %+v", s)
	}
}

func TestNpxScutilAndWindowsParsers(t *testing.T) {
	out := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
  }
  HTTPEnable : 1
  HTTPPort : 8888
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 8888
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 1086
  SOCKSProxy : 127.0.0.1
}`
	s := parseScutil(out)
	if s.HTTP != "http://127.0.0.1:8888" || s.HTTPS != "http://127.0.0.1:8888" || s.All != "socks5://127.0.0.1:1086" || s.NoProxy != "*.local,169.254/16" {
		t.Fatalf("%+v", s)
	}
	if !parseScutil("<dictionary> {\n  HTTPEnable : 0\n}").Empty() {
		t.Fatal("disabled should be empty")
	}

	w := parseWinProxy(true, "http=a:80;https=b:443;socks=c:1080", "localhost;10.*;<local>", "")
	if w.HTTP != "http://a:80" || w.HTTPS != "http://b:443" || w.All != "socks5://c:1080" || w.NoProxy != "localhost,10.*,localhost" {
		t.Fatalf("%+v", w)
	}
	if w := parseWinProxy(true, "p:8080", "", ""); w.HTTP != "http://p:8080" || w.HTTPS != "http://p:8080" {
		t.Fatalf("%+v", w)
	}
	if !parseWinProxy(false, "p:8080", "", "").Empty() {
		t.Fatal("disabled")
	}
}

func TestNpxKioslaverc(t *testing.T) {
	rc := "[Proxy Settings]\nProxyType=2\nProxy Config Script=http://pac/x.pac\n"
	f := filepath.Join(t.TempDir(), "rc")
	os.WriteFile(f, []byte(rc), 0o600)
	h, _ := os.Open(f)
	defer h.Close()
	if s := parseKioslaverc(h); s.PAC != "http://pac/x.pac" || !s.Empty() {
		t.Fatalf("%+v", s)
	}
	if s := kdeFromMap(map[string]string{"ProxyType": "1", "socksProxy": "socks://k 1080"}); s.All != "socks5://k:1080" {
		t.Fatalf("%+v", s)
	}
}
