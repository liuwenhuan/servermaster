package plugin

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Errors of the engine. All can be matched with errors.Is / errors.As.
var (
	ErrNotConfigured = errors.New("plugin_not_configured")
	ErrRateLimited   = errors.New("plugin_rate_limited")
	ErrNetworkDenied = errors.New("plugin_network_denied")
	ErrTooLarge      = errors.New("plugin_response_too_large")
	ErrNotFound      = errors.New("plugin_not_found")
	ErrChanged       = errors.New("plugin_changed_since_preview")
)

// HTTPError is a non-2xx answer. Message has had the secrets removed.
type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("HTTP %d", e.Status)
	}
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message)
}

// NetOptions configure the network of the engine.
type NetOptions struct {
	// Proxy is the proxy of the app's settings; nil connects directly.
	Proxy func(*http.Request) (*url.URL, error)
	// Resolver looks a name up; nil uses the system resolver.
	Resolver func(ctx context.Context, host string) ([]net.IP, error)
	// Timeout of one request (30 s when zero); MaxBody is the largest response (2 MB when zero).
	Timeout time.Duration
	MaxBody int64

	// Only tests set these.
	AllowLoopbackForTests bool
	DialForTests          func(ctx context.Context, network, addr string) (net.Conn, error)
	InsecureTLSForTests   bool
	// Now is the clock of the rate limiter in tests.
	Now func() time.Time
}

func (o NetOptions) timeout() time.Duration {
	if o.Timeout > 0 {
		return o.Timeout
	}
	return 30 * time.Second
}

func (o NetOptions) maxBody() int64 {
	if o.MaxBody > 0 {
		return o.MaxBody
	}
	return 2 << 20
}

var privateNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24",
		"192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8", "2001:db8::/32",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// publicIP says whether an address is one the plugin may connect to: not private, loopback, link-local, multicast,
// unspecified, shared (CGNAT), documentation or reserved; addresses that embed an IPv4 address (mapped, NAT64, 6to4)
// are judged by it.
func publicIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	if a.Is6() {
		b := a.As16()
		switch {
		case b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && allZero(b[4:12]): // 64:ff9b::/96 NAT64
			if !publicIP(net.IP(b[12:16])) {
				return false
			}
		case b[0] == 0x20 && b[1] == 0x02: // 6to4
			if !publicIP(net.IP(b[2:6])) {
				return false
			}
		case allZero(b[:12]) && !(a == netip.IPv6Unspecified()): // IPv4-compatible ::a.b.c.d
			if !publicIP(net.IP(b[12:16])) {
				return false
			}
		}
	}
	for _, p := range privateNets {
		if p.Contains(a) {
			return false
		}
	}
	return a.IsGlobalUnicast()
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

func denied(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrNetworkDenied, fmt.Sprintf(format, a...))
}

// guard is the network policy of one plugin: which hosts, which addresses.
type guard struct {
	opt        NetOptions
	hosts      map[string]bool
	proxyAddrs sync.Map // host:port of the proxies in use
}

// proxyAddr is the host:port the transport dials for a proxy URL.
func proxyAddr(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func newGuard(opt NetOptions, hosts []string) *guard {
	g := &guard{opt: opt, hosts: map[string]bool{}}
	for _, h := range hosts {
		g.hosts[hostKey(h)] = true
	}
	return g
}

func (g *guard) lookup(ctx context.Context, host string) ([]net.IP, error) {
	if g.opt.Resolver != nil {
		return g.opt.Resolver(ctx, host)
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	return out, nil
}

func (g *guard) ipAllowed(ip net.IP) bool {
	if g.opt.AllowLoopbackForTests && ip.IsLoopback() {
		return true
	}
	return publicIP(ip)
}

// fakeIPRange is the benchmarking range (RFC 2544) that Clash / mihomo / sing-box / Surge hand out as "fake IPs"
// in their TUN or fake-ip DNS mode: every name resolves to an address there, and a connection to it is carried by the
// proxy to the name that was looked up. No real service lives in it, so for a declared host that resolves into it
// the connection goes where the plugin asked; refusing it made every plugin request fail on such computers.
var fakeIPRange = netip.MustParsePrefix("198.18.0.0/15")

// resolvedAllowed judges an address a declared host name resolved to: ipAllowed, plus the fake-IP range. An address
// written in the URL never gets this exception (checkURL refuses IP literals anyway).
func (g *guard) resolvedAllowed(ip net.IP) bool {
	if g.ipAllowed(ip) {
		return true
	}
	a, ok := netip.AddrFromSlice(ip)
	return ok && fakeIPRange.Contains(a.Unmap())
}

// checkURL applies the rules that need no network: https, declared host, no IP literal, no user info, port.
func (g *guard) checkURL(u *url.URL) error {
	if u.Scheme != "https" {
		return denied("only https is allowed")
	}
	if u.User != nil {
		return denied("no credentials in the address")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return denied("no host")
	}
	if net.ParseIP(host) != nil && !(g.opt.AllowLoopbackForTests && net.ParseIP(host).IsLoopback() && g.hosts[hostKey(u.Host)]) {
		return denied("IP addresses are not allowed")
	}
	if !g.hosts[hostKey(host+portSuffix(u))] {
		return denied("host %s is not declared in the plugin", u.Host)
	}
	return nil
}

func portSuffix(u *url.URL) string {
	if p := u.Port(); p != "" {
		return ":" + p
	}
	return ""
}

// checkResolved resolves the host and refuses non-public addresses (used when a proxy resolves for us, so the dial
// check does not see the target).
func (g *guard) checkResolved(ctx context.Context, host string) error {
	if net.ParseIP(host) != nil {
		if !g.ipAllowed(net.ParseIP(host)) {
			return denied("address %s is not public", host)
		}
		return nil
	}
	ips, err := g.lookup(ctx, host)
	if err != nil {
		return err
	}
	if len(ips) == 0 {
		return fmt.Errorf("no address for %s", host)
	}
	for _, ip := range ips {
		if !g.resolvedAllowed(ip) {
			return denied("%s resolves to a non-public address (%s)", host, ip)
		}
	}
	return nil
}

// dial resolves once, checks every address, and connects to the checked address itself (so a second lookup cannot
// answer differently: DNS rebinding).
func (g *guard) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else if ips, err = g.lookup(ctx, host); err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no address for %s", host)
	}
	literal := net.ParseIP(host) != nil
	for _, ip := range ips {
		if literal && !g.ipAllowed(ip) || !literal && !g.resolvedAllowed(ip) {
			return nil, denied("%s resolves to a non-public address (%s)", host, ip)
		}
	}
	d := g.opt.DialForTests
	if d == nil {
		nd := &net.Dialer{Timeout: 10 * time.Second}
		d = nd.DialContext
	}
	// The checked addresses are dialled one by one (a second lookup could answer differently), so the dual-stack
	// fallback of net.Dialer does not happen: alternate the families and give each attempt but the last a short
	// time, or a computer whose IPv6 is broken waits 10 s for each of a dozen IPv6 addresses and times out.
	ips = interleaveFamilies(ips)
	var last error
	for i, ip := range ips {
		actx, cancel := ctx, context.CancelFunc(func() {})
		if i < len(ips)-1 {
			actx, cancel = context.WithTimeout(ctx, dialAttemptTimeout)
		}
		c, err := d(actx, network, net.JoinHostPort(ip.String(), port))
		cancel()
		if err == nil {
			return c, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, last
}

// dialAttemptTimeout bounds each connection attempt but the last (a variable for tests).
var dialAttemptTimeout = 3 * time.Second

// interleaveFamilies orders addresses IPv6, IPv4, IPv6, ... (or starting with IPv4 when the list does), keeping the
// order within each family.
func interleaveFamilies(ips []net.IP) []net.IP {
	if len(ips) < 2 {
		return ips
	}
	var v4, v6 []net.IP
	for _, ip := range ips {
		if ip.To4() != nil {
			v4 = append(v4, ip)
		} else {
			v6 = append(v6, ip)
		}
	}
	first, second := v6, v4
	if ips[0].To4() != nil {
		first, second = v4, v6
	}
	out := make([]net.IP, 0, len(ips))
	for i := 0; i < len(first) || i < len(second); i++ {
		if i < len(first) {
			out = append(out, first[i])
		}
		if i < len(second) {
			out = append(out, second[i])
		}
	}
	return out
}

// client builds the HTTP client of a plugin: the guarded dialer, redirects only inside the same host.
func (g *guard) client() *http.Client {
	tr := &http.Transport{
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: g.opt.InsecureTLSForTests},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: g.opt.timeout(),
	}
	// The dialer is always guarded. The one exception is the connection to the proxy itself (the user's own
	// setting, which may well be 127.0.0.1): its address is noted when the transport asks for the proxy of a
	// request. Through a proxy the proxy resolves the target name, so the target is also resolved and checked here
	// before the request (see call.do); the two lookups can differ, which is a residual risk (plugins-contract.md).
	if g.opt.Proxy != nil {
		tr.Proxy = func(r *http.Request) (*url.URL, error) {
			u, err := g.opt.Proxy(r)
			if u != nil && err == nil {
				g.proxyAddrs.Store(proxyAddr(u), true)
			}
			return u, err
		}
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if _, isProxy := g.proxyAddrs.Load(addr); isProxy {
			d := g.opt.DialForTests
			if d == nil {
				nd := &net.Dialer{Timeout: 10 * time.Second}
				d = nd.DialContext
			}
			return d(ctx, network, addr)
		}
		return g.dial(ctx, network, addr)
	}
	return &http.Client{
		Transport: tr,
		Timeout:   g.opt.timeout(),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return denied("too many redirects")
			}
			if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				return denied("redirect to another host (%s) is not allowed", req.URL.Host)
			}
			if err := g.checkURL(req.URL); err != nil {
				return err
			}
			if g.opt.Proxy != nil {
				return g.checkResolved(req.Context(), req.URL.Hostname())
			}
			return nil
		},
	}
}

// ---- rate limit

// RateLimiter allows a number of requests per minute (a sliding window). One per plugin.
type RateLimiter struct {
	mu    sync.Mutex
	per   int
	times []time.Time
	now   func() time.Time
}

// NewRateLimiter makes a limiter; perMinute <= 0 means the default of 120.
func NewRateLimiter(perMinute int) *RateLimiter {
	if perMinute <= 0 {
		perMinute = 120
	}
	return &RateLimiter{per: perMinute, now: time.Now}
}

// SetClock replaces the clock (tests).
func (r *RateLimiter) SetClock(now func() time.Time) { r.mu.Lock(); r.now = now; r.mu.Unlock() }

// Allow records a request and says whether it is within the limit.
func (r *RateLimiter) Allow() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	cut := now.Add(-time.Minute)
	i := 0
	for i < len(r.times) && !r.times[i].After(cut) {
		i++
	}
	r.times = r.times[i:]
	if len(r.times) >= r.per {
		return false
	}
	r.times = append(r.times, now)
	return true
}

// ---- test kit

// FakeNet is a local HTTPS server standing in for every host: the engine of a plugin whose NetOptions came from
// NewFakeNet reaches it whatever host the manifest names (the check of the declared hosts still applies). Tests of
// plugins, and RunTests, use it; nothing leaves the machine.
type FakeNet struct {
	srv *httptest.Server
}

// NewFakeNet starts the server with a handler. The handler sees the requested host in r.Host.
func NewFakeNet(h http.Handler) (*FakeNet, NetOptions) {
	srv := httptest.NewTLSServer(h)
	addr := srv.Listener.Addr().String()
	return &FakeNet{srv: srv}, NetOptions{
		AllowLoopbackForTests: true,
		InsecureTLSForTests:   true,
		Resolver: func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		},
		DialForTests: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}
}

// Close stops the server.
func (f *FakeNet) Close() { f.srv.Close() }
