package nettest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Result kind and setting keys of the reputation test (see spec/design/ip-quality.md, section 信誉).
const (
	KindReputation = "reputation"
	// KeyRepSources holds a JSON object {"source-id": true|false}: only the entries that differ from the default.
	KeyRepSources = "net.rep.sources"
)

const (
	repSourceTimeout = 8 * time.Second
	repCacheTTL      = 10 * time.Minute
	repUserAgent     = "Mozilla/5.0 (compatible; ip-reputation-check)"
)

// RepSourceInfo describes a source for the settings page and for the assistant.
// Every source works without an account or key; keys are not supported on purpose.
type RepSourceInfo struct {
	ID, Name  string
	Enabled   bool   // currently enabled (filled in by the Core)
	DefaultOn bool   // enabled unless the user switched it off
	Site      string // the service's home page
	Quota     string // free quota, Chinese one-liner
	Privacy   string // what is sent where, Chinese one-liner
	V6        bool   // can answer for IPv6 addresses
	// InfoOnly: only provides network information (ASN, prefix, reverse DNS), never a score or a vote on reputation.
	InfoOnly bool
}

// repOut is what one source returns: its RepSource row plus hints for the combined result.
type repOut struct {
	RepSource
	ASN, Org, Country, City string
	Votes                   []repVote // evidence about the nature of the address
	Net                     repNetInfo
}

// repVote is one piece of evidence for the IP's nature. Class is one of: "idc" (the source says data center /
// hosting), "resi" (says residential / end-user range), "mobile", "business", "proxy" (proxy/VPN/relay).
// W is the weight of the evidence (1 = a source's own judgement, 0.5 = a weak hint such as a reverse-DNS pattern).
type repVote struct {
	Class string
	Why   string
	W     float64
}

// repNetInfo is what a source knows about the network the address belongs to.
type repNetInfo struct {
	ASNumber         int
	ASName, Prefix   string
	Registry, CC     string
	Region, Timezone string
	RDNS             string
}

type repQuery struct {
	env *RepEnv
	ip  netip.Addr
}

type repProvider struct {
	Info  RepSourceInfo
	Query func(ctx context.Context, q repQuery) repOut
}

// RepOptions are the per-run options of the Core's reputation methods.
type RepOptions struct {
	Force    bool            // skip the 10-minute result cache ("重测")
	OnStart  func(RepSource) // progress: a source is about to be asked (ID and Name only)
	OnSource func(RepSource) // progress: called for every source's row as it arrives (from several goroutines)
}

// RepEnv is everything the reputation check needs from the outside; tests replace the pieces.
type RepEnv struct {
	// HTTP is the client for the HTTP sources (nil: a plain client). The Core gives the one that follows the app's proxy.
	HTTP *http.Client
	// LookupHost resolves a DNSBL name (nil: the system resolver).
	LookupHost func(ctx context.Context, host string) ([]string, error)
	// LookupTXT and LookupAddr are the DNS lookups of the Team Cymru and reverse-DNS sources (nil: system resolver).
	LookupTXT  func(ctx context.Context, name string) ([]string, error)
	LookupAddr func(ctx context.Context, ip string) ([]string, error)
	// Enabled says whether a source is switched on (nil: every source on its default).
	Enabled func(id string) bool
	// Now is the clock (nil: time.Now).
	Now func() time.Time
	// Force skips the 10-minute result cache.
	Force bool
	// OnStart, when set, is told when a source is about to be asked (ID and Name filled, nothing else).
	OnStart func(RepSource)
	// OnSource, when set, receives every source's row as soon as it is known.
	OnSource func(RepSource)
}

func (e *RepEnv) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *RepEnv) client() *http.Client {
	if e.HTTP != nil {
		return e.HTTP
	}
	return &http.Client{}
}

func (e *RepEnv) lookupTXT(ctx context.Context, name string) ([]string, error) {
	if e.LookupTXT != nil {
		return e.LookupTXT(ctx, name)
	}
	return net.DefaultResolver.LookupTXT(ctx, name)
}

func (e *RepEnv) lookupAddr(ctx context.Context, ip string) ([]string, error) {
	if e.LookupAddr != nil {
		return e.LookupAddr(ctx, ip)
	}
	return net.DefaultResolver.LookupAddr(ctx, ip)
}

func (e *RepEnv) lookup(ctx context.Context, host string) ([]string, error) {
	if e.LookupHost != nil {
		return e.LookupHost(ctx, host)
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(ips))
	for i, a := range ips {
		out[i] = a.String()
	}
	return out, nil
}

// get does a GET and returns the status and (at most 1 MB of) the body.
func (e *RepEnv) get(ctx context.Context, url string, hdr map[string]string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", repUserAgent)
	req.Header.Set("Accept", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, err
}

// getJSON GETs and decodes a 200 answer into v. It returns the HTTP status; a status other than 200 leaves v alone.
func (e *RepEnv) getJSON(ctx context.Context, url string, hdr map[string]string, v any) (int, error) {
	code, body, err := e.get(ctx, url, hdr)
	if err != nil || code != http.StatusOK {
		return code, err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return code, errBadReply
	}
	return code, nil
}

var errBadReply = errors.New("bad reply")

// failOut turns a transport/parse error into an unavailable row.
func failOut(o *repOut, err error) {
	o.Status = RepUnavailable
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		o.Detail = i18n.Tr("查询超时")
	case errors.Is(err, errBadReply):
		o.Detail = i18n.Tr("返回内容无法解析")
	default:
		o.Detail = i18n.Tr("查询失败：") + shortErr(err)
	}
}

func shortErr(err error) string {
	var ue interface{ Unwrap() error }
	for errors.As(err, &ue) {
		inner := ue.Unwrap()
		if inner == nil {
			break
		}
		err = inner
	}
	s := err.Error()
	if len([]rune(s)) > 80 {
		s = string([]rune(s)[:80]) + "…"
	}
	return s
}

// httpOut maps a non-200 status to a row; it returns true when it did (the caller stops).
func httpOut(o *repOut, code int) bool {
	switch {
	case code == http.StatusOK:
		return false
	case code == http.StatusTooManyRequests:
		o.Status = RepLimited
		o.Detail = i18n.Tr("请求过于频繁或额度已用完（HTTP 429）")
	case code == http.StatusForbidden:
		o.Status = RepUnavailable
		o.Detail = fmt.Sprintf(i18n.Tr("来源拒绝了请求（HTTP %d）"), code)
	default:
		o.Status = RepUnavailable
		o.Detail = fmt.Sprintf(i18n.Tr("来源返回 HTTP %d"), code)
	}
	return true
}

func sc(n int) *int {
	n = max(0, min(100, n))
	return &n
}

// ---- result cache (per source and IP, only good answers)

type repCacheEntry struct {
	out repOut
	at  time.Time
}

var (
	repCacheMu sync.Mutex
	repCache   = map[string]repCacheEntry{}
)

func repCacheKey(id string, ip netip.Addr) string { return id + "|" + ip.String() }

func (e *RepEnv) cached(id string, ip netip.Addr) (repOut, bool) {
	if e.Force {
		return repOut{}, false
	}
	repCacheMu.Lock()
	defer repCacheMu.Unlock()
	c, ok := repCache[repCacheKey(id, ip)]
	if !ok || e.now().Sub(c.at) > repCacheTTL {
		return repOut{}, false
	}
	return c.out, true
}

func (e *RepEnv) remember(id string, ip netip.Addr, o repOut) {
	if o.Status != RepOK {
		return
	}
	repCacheMu.Lock()
	defer repCacheMu.Unlock()
	if len(repCache) > 500 {
		clear(repCache)
	}
	repCache[repCacheKey(id, ip)] = repCacheEntry{o, e.now()}
}

// ResetRepCaches drops the result cache (tests; the settings page after keys change).
func ResetRepCaches() {
	repCacheMu.Lock()
	clear(repCache)
	repCacheMu.Unlock()
}

// ---- IP validation

// ParsePublicIP parses s and rejects addresses that no outside service can know anything about.
func ParsePublicIP(s string) (netip.Addr, error) {
	s = strings.TrimSpace(s)
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, fmt.Errorf(i18n.Tr("不是有效的 IP 地址：%s"), s)
	}
	a = a.Unmap().WithZone("")
	switch {
	case a.IsUnspecified():
		return a, fmt.Errorf(i18n.Tr("%s 是未指定地址，无法查询信誉"), a)
	case a.IsLoopback():
		return a, fmt.Errorf(i18n.Tr("%s 是本机环回地址，无法查询信誉"), a)
	case a.IsPrivate():
		return a, fmt.Errorf(i18n.Tr("%s 是内网地址，无法查询信誉"), a)
	case a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast():
		return a, fmt.Errorf(i18n.Tr("%s 是链路本地地址，无法查询信誉"), a)
	case a.IsMulticast():
		return a, fmt.Errorf(i18n.Tr("%s 是组播地址，无法查询信誉"), a)
	}
	for _, p := range reservedPrefixes {
		if p.Contains(a) {
			return a, fmt.Errorf(i18n.Tr("%s 属于保留地址段 %s，无法查询信誉"), a, p)
		}
	}
	return a, nil
}

var reservedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32", "100::/64", "64:ff9b::/96",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()
