package updates

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/netproxy"
)

const manifest = `{"version":"0.2.0","notes":"## 0.2.0\n\n- 新功能","date":"2026-11-20T08:00:00Z","url":"https://dl.example.com/sm/servermaster-0.2.0-linux-amd64.tar.gz","size":10,"signature":"x"}`

// memKV is the settings table.
type memKV struct {
	mu sync.Mutex
	m  map[string]string
}

func (k *memKV) Setting(_ context.Context, key, def string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if v, ok := k.m[key]; ok {
		return v
	}
	return def
}
func (k *memKV) SetSetting(_ context.Context, key, v string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]string{}
	}
	k.m[key] = v
	return nil
}

// fakeSelf is an app that can update itself.
type fakeSelf struct {
	enabled bool
	found   *Found
	err     error
	checks  int
}

func (f *fakeSelf) Enabled() bool { return f.enabled }
func (f *fakeSelf) Check(context.Context) (*Found, error) {
	f.checks++
	return f.found, f.err
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.1.0", "0.1", 0}, {"0.2.0", "0.1.9", 1}, {"v1.0.0", "1.0.0", 0}, {"1.3.0-beta.2", "1.3.0-beta.10", -1},
		{"1.3.0-beta.10", "1.3.0", -1}, {"1.3.0", "1.3.0-rc.1", 1}, {"1.10.0", "1.9.0", 1}, {"1.0.0+build.5", "1.0.0", 0},
	} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestParseBuildAndPackageURL(t *testing.T) {
	b := ParseBuild([]byte(`{"name":"ServerMaster","version":"0.1.0","updates":{"publicKey":"k","url":"https://dl.example.com/servermaster/"}}`))
	if b.Slug != "servermaster" || b.Version != "0.1.0" || b.FeedURL != "https://dl.example.com/servermaster" {
		t.Fatalf("%+v", b)
	}
	if got := b.PackageURL("linux", "amd64", "0.2.0-beta.1"); got != "https://dl.example.com/servermaster/servermaster_0.2.0~beta.1_amd64.deb" {
		t.Error(got)
	}
	if got := b.PackageURL("windows", "amd64", "0.2.0"); got != "https://dl.example.com/servermaster/servermaster-setup-0.2.0-amd64.exe" {
		t.Error(got)
	}
	if b := ParseBuild([]byte(`{"name":"ServerMaster","version":"0.1.0"}`)); b.FeedURL != "" || b.PackageURL("linux", "amd64", "1") != "" {
		t.Errorf("no updates: %+v", b)
	}
	if b := ParseBuild([]byte(`not json`)); b != (Build{}) {
		t.Errorf("damaged: %+v", b)
	}
}

// A build without a channel, and a development build, answer without a request.
func TestCheckWithoutChannelMakesNoRequest(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	for _, o := range []Options{
		{Build: Build{Version: "0.1.0"}},
		{Build: Build{Version: "0.1.0", FeedURL: srv.URL}, Dev: func() bool { return true }},
	} {
		s := &Service{}
		s.Configure(o)
		st, err := s.Check(context.Background())
		if err != nil || st.CanSelfUpdate || st.Available() || (st.Reason != ReasonNotConfigured && st.Reason != ReasonDev) {
			t.Fatalf("%+v %v", st, err)
		}
		if st.ReasonText() == "" {
			t.Error("no reason text")
		}
		if _, err := s.Install(context.Background(), ""); err == nil {
			t.Error("install without a channel")
		}
	}
	if hits != 0 {
		t.Fatalf("%d requests", hits)
	}
}

// The Debian package cannot replace itself: the check reads the manifest itself and points at the new package.
func TestPackageBuildReadsManifestAndLinksTheDeb(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/sm/update-linux-amd64.json" {
			io.WriteString(w, manifest)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	kv := &memKV{}
	s := &Service{goos: "linux", goarch: "amd64"}
	s.Configure(Options{Build: Build{Version: "0.1.0", Slug: "servermaster", FeedURL: srv.URL + "/sm"}, Self: &fakeSelf{}, KV: kv,
		Exe: func() string { return "/opt/servermaster/servermaster" }})
	s.src.GOOS, s.src.GOARCH = "linux", "amd64"
	st, err := s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Latest != "0.2.0" || st.CanSelfUpdate || st.Reason != ReasonPackage || st.Download != srv.URL+"/sm/servermaster_0.2.0_amd64.deb" {
		t.Fatalf("%+v", st)
	}
	if !strings.Contains(st.Notes, "新功能") || st.CheckedAt.IsZero() {
		t.Fatalf("%+v", st)
	}
	_, err = s.Install(context.Background(), "0.2.0")
	if err == nil || !strings.Contains(err.Error(), ".deb") {
		t.Fatalf("install of a package build: %v", err)
	}
	// up to date
	s.Configure(Options{Build: Build{Version: "0.2.0", FeedURL: srv.URL + "/sm"}, KV: kv})
	s.src.GOOS, s.src.GOARCH = "linux", "amd64"
	if st, err := s.Check(context.Background()); err != nil || st.Available() {
		t.Fatalf("%+v %v", st, err)
	}
	if strings.Join(paths, ",") != "/sm/update-linux-amd64.json,/sm/update-linux-amd64.json" {
		t.Fatal(paths)
	}
}

func TestSelfUpdateInstallSkipAndErrors(t *testing.T) {
	var progress []int64
	installed := ""
	self := &fakeSelf{enabled: true, found: &Found{Version: "0.2.0", Notes: "n", Install: func(_ context.Context, p func(int64, int64)) error {
		for _, d := range []int64{0, 5, 10} {
			p(d, 10)
			progress = append(progress, d)
		}
		installed = "0.2.0"
		return nil
	}}}
	kv := &memKV{}
	relaunched := 0
	s := &Service{}
	s.Configure(Options{Build: Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: self, KV: kv, Relaunch: func() { relaunched++ }})
	changes := 0
	s.OnChange(func() { changes++ })
	if _, err := s.Install(context.Background(), ""); err == nil {
		t.Fatal("install before a check")
	}
	st, err := s.Check(context.Background())
	if err != nil || !st.CanSelfUpdate || st.Latest != "0.2.0" || st.Download != "" {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := s.Install(context.Background(), "0.3.0"); err == nil {
		t.Fatal("installed another version than the one approved")
	}
	st, err = s.Install(context.Background(), "0.2.0")
	if err != nil || st.Phase != PhaseReady || st.Ready != "0.2.0" || installed != "0.2.0" || len(progress) != 3 {
		t.Fatalf("%+v %v %v", st, err, progress)
	}
	s.Relaunch()
	if relaunched != 1 || changes == 0 {
		t.Fatal(relaunched, changes)
	}
	if err := s.Skip(context.Background(), "0.2.0"); err != nil || s.Status().Skipped != "0.2.0" {
		t.Fatal(err, s.Status())
	}

	self.err = errors.New("offline")
	s.Configure(Options{Build: Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: self, KV: kv})
	if st, err := s.Check(context.Background()); err == nil || !strings.Contains(st.Error, "offline") {
		t.Fatalf("%+v %v", st, err)
	}
	self.err = nil
	self.found.Install = func(context.Context, func(int64, int64)) error { return errors.New("bad signature") }
	s.Check(context.Background())
	if st, err := s.Install(context.Background(), ""); err == nil || st.Phase != PhaseFailed {
		t.Fatalf("%+v %v", st, err)
	}
}

// The background loop: checks soon after launch, offers what is not skipped, installs it when auto_install is on,
// and stays quiet when auto_check is off.
func TestBackground(t *testing.T) {
	ctx := context.Background()
	inst := 0
	self := &fakeSelf{enabled: true, found: &Found{Version: "0.2.0", Install: func(context.Context, func(int64, int64)) error { inst++; return nil }}}
	kv := &memKV{}
	s := &Service{}
	s.Configure(Options{Build: Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: self, KV: kv})
	var shown []Status
	prompt := func(st Status) { shown = append(shown, st) }

	kv.SetSetting(ctx, KeyAutoCheck, "false")
	s.background(ctx, prompt)
	if self.checks != 0 {
		t.Fatal("checked with auto_check off")
	}
	kv.SetSetting(ctx, KeyAutoCheck, "true")
	s.background(ctx, prompt)
	if self.checks != 1 || len(shown) != 1 || shown[0].Latest != "0.2.0" || inst != 0 {
		t.Fatalf("%d %+v %d", self.checks, shown, inst)
	}
	// checked a moment ago: the next turn waits
	if w := s.background(ctx, prompt); self.checks != 1 || w <= time.Hour {
		t.Fatalf("checked again at once (%v)", w)
	}
	// skipped: a background check does not offer it
	s2 := &Service{}
	s2.Configure(Options{Build: Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: self, KV: kv})
	kv.SetSetting(ctx, KeySkipped, "0.2.0")
	shown = nil
	s2.background(ctx, prompt)
	if len(shown) != 0 {
		t.Fatalf("offered a skipped version: %+v", shown)
	}
	// auto install
	kv.SetSetting(ctx, KeySkipped, "")
	kv.SetSetting(ctx, KeyAutoInstall, "true")
	s3 := &Service{}
	s3.Configure(Options{Build: Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: self, KV: kv})
	s3.background(ctx, prompt)
	if inst != 1 || len(shown) != 1 || shown[0].Ready != "0.2.0" {
		t.Fatalf("%d %+v", inst, shown)
	}
}

// --- proxies -------------------------------------------------------------------------------------------------

// httpForwardProxy is an HTTP proxy that answers every absolute-URI GET with the backend's handler and notes the
// hosts asked for.
func httpForwardProxy(t *testing.T, backend http.Handler) (*httptest.Server, *[]string) {
	var mu sync.Mutex
	var hosts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() {
			http.Error(w, "not a proxy request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		hosts = append(hosts, r.URL.Host)
		mu.Unlock()
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &hosts
}

// socks5Proxy is a SOCKS5 proxy without authentication that connects every request to target and notes the
// addresses asked for.
func socks5Proxy(t *testing.T, target string) (string, *[]string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var asked []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				head := make([]byte, 2)
				if _, err := io.ReadFull(r, head); err != nil {
					return
				}
				methods := make([]byte, head[1])
				io.ReadFull(r, methods)
				c.Write([]byte{5, 0})
				req := make([]byte, 4)
				if _, err := io.ReadFull(r, req); err != nil {
					return
				}
				var host string
				switch req[3] {
				case 1:
					b := make([]byte, 4)
					io.ReadFull(r, b)
					host = net.IP(b).String()
				case 3:
					n, _ := r.ReadByte()
					b := make([]byte, n)
					io.ReadFull(r, b)
					host = string(b)
				case 4:
					b := make([]byte, 16)
					io.ReadFull(r, b)
					host = net.IP(b).String()
				}
				pb := make([]byte, 2)
				io.ReadFull(r, pb)
				mu.Lock()
				asked = append(asked, net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(pb)))))
				mu.Unlock()
				up, err := net.Dial("tcp", target)
				if err != nil {
					c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				go io.Copy(up, r)
				io.Copy(c, up)
			}(c)
		}
	}()
	return ln.Addr().String(), &asked
}

func splitAddr(t *testing.T, addr string) (string, int) {
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(p)
	return h, n
}

// Checks and downloads go through the app's proxy setting, SOCKS5 and HTTP alike: the made-up host of the channel
// can only be reached through the proxy.
func TestSourceFollowsAppProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	files := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sm/update-linux-amd64.json":
			io.WriteString(w, manifest)
		case "/sm/archive.tar.gz":
			io.WriteString(w, "ARCHIVE")
		default:
			http.NotFound(w, r)
		}
	})
	backend := httptest.NewServer(files)
	defer backend.Close()
	httpProxy, httpHosts := httpForwardProxy(t, files)
	socksAddr, socksAsked := socks5Proxy(t, strings.TrimPrefix(backend.URL, "http://"))

	m := netproxy.NewManager()
	src := Source{Base: "http://dl.servermaster.invalid/sm", Clients: m, GOOS: "linux", GOARCH: "amd64", insecure: true}
	ctx := context.Background()
	read := func() (string, error) {
		rc, err := src.Manifest(ctx, false)
		if err != nil {
			return "", err
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		return string(b), err
	}

	// direct: the made-up host does not resolve
	if err := m.Set(ctx, netproxy.Config{Mode: netproxy.ModeDirect}); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err == nil {
		t.Fatal("reached the made-up host without a proxy")
	}

	ph, pp := splitAddr(t, strings.TrimPrefix(httpProxy.URL, "http://"))
	sh, sp := splitAddr(t, socksAddr)
	proxies := []netproxy.Proxy{
		{ID: "h", Name: "http", Type: netproxy.TypeHTTP, Host: ph, Port: pp},
		{ID: "s", Name: "socks", Type: netproxy.TypeSOCKS5, Host: sh, Port: sp},
	}
	for _, id := range []string{"h", "s"} {
		if err := m.Set(ctx, netproxy.Config{Mode: netproxy.ModeCustom, Default: id, Proxies: proxies}); err != nil {
			t.Fatal(err)
		}
		got, err := read()
		if err != nil || !strings.Contains(got, `"version":"0.2.0"`) {
			t.Fatalf("%s: %q %v", id, got, err)
		}
		rc, err := src.Open(ctx, "http://dl.servermaster.invalid/sm/archive.tar.gz")
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		if string(b) != "ARCHIVE" {
			t.Fatalf("%s: %q", id, b)
		}
	}
	if len(*httpHosts) != 2 || (*httpHosts)[0] != "dl.servermaster.invalid" {
		t.Errorf("http proxy saw %v", *httpHosts)
	}
	if len(*socksAsked) == 0 || (*socksAsked)[0] != "dl.servermaster.invalid:80" {
		t.Errorf("socks proxy saw %v", *socksAsked)
	}

	// (the SOCKS connection is kept alive between the two requests, so it may be asked once)
	// a missing file is an error, and only HTTPS leaves the machine
	if _, err := src.Open(ctx, "http://dl.servermaster.invalid/sm/nope"); err == nil {
		t.Error("404 accepted")
	}
	plain := Source{Base: "http://dl.example.com/sm", Clients: m}
	if _, err := plain.Manifest(ctx, false); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Errorf("plain http accepted: %v", err)
	}
}
