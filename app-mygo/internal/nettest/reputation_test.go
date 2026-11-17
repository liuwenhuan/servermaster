package nettest

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// None of these tests reaches a real third party: HTTP goes to handlers below through a RoundTripper keyed by host,
// DNS to a map. A host without a handler is an error, so a forgotten route cannot leak a request.

type repFake struct {
	mu       sync.Mutex
	handlers map[string]http.HandlerFunc // by URL host
	hits     map[string]int
	hdr      map[string]http.Header // last request headers by host
	paths    map[string]string      // last request URL (path?query) by host
}

func newRepFake() *repFake {
	return &repFake{handlers: map[string]http.HandlerFunc{}, hits: map[string]int{}, hdr: map[string]http.Header{}, paths: map[string]string{}}
}

func (f *repFake) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	h := f.handlers[req.URL.Host]
	f.hits[req.URL.Host]++
	f.hdr[req.URL.Host] = req.Header.Clone()
	f.paths[req.URL.Host] = req.URL.RequestURI()
	f.mu.Unlock()
	if h == nil {
		return nil, errors.New("no fake route for " + req.URL.Host)
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec.Result(), nil
}

func (f *repFake) serve(host string, code int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[host] = func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

func (f *repFake) hit(host string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[host]
}

// dnsFake answers DNSBL names from a map; a name that is not in it is NXDOMAIN, "!" makes it a SERVFAIL-like failure.
type dnsFake struct {
	mu    sync.Mutex
	zones map[string][]string
	names []string
	txt   map[string][]string // Team Cymru TXT answers by exact name
	ptr   map[string][]string // PTR answers by IP
}

func (d *dnsFake) lookupTXT(_ context.Context, name string) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.names = append(d.names, name)
	if a, ok := d.txt[name]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func (d *dnsFake) lookupAddr(_ context.Context, ip string) ([]string, error) {
	if a, ok := d.ptr[ip]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: ip, IsNotFound: true}
}

func (d *dnsFake) lookup(_ context.Context, host string) ([]string, error) {
	d.mu.Lock()
	d.names = append(d.names, host)
	d.mu.Unlock()
	for suffix, ans := range d.zones {
		if strings.HasSuffix(host, "."+suffix) {
			if len(ans) == 1 && ans[0] == "!" {
				return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
			}
			if len(ans) == 0 {
				return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
			}
			return ans, nil
		}
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func newRepTestEnv(t *testing.T) (*RepEnv, *repFake, *dnsFake) {
	t.Helper()
	ResetRepCaches()
	t.Cleanup(ResetRepCaches)
	f, d := newRepFake(), &dnsFake{zones: map[string][]string{}, txt: map[string][]string{}, ptr: map[string][]string{}}
	env := &RepEnv{HTTP: &http.Client{Transport: f}, LookupHost: d.lookup, LookupTXT: d.lookupTXT, LookupAddr: d.lookupAddr}
	return env, f, d
}

func mustIP(t *testing.T, s string) netip.Addr {
	t.Helper()
	a, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func query(t *testing.T, env *RepEnv, id, ip, key string) repOut {
	t.Helper()
	for _, p := range repProviders() {
		if p.Info.ID == id {
			return p.Query(context.Background(), repQuery{env: env, ip: mustIP(t, ip)})
		}
	}
	t.Fatalf("no source %s", id)
	return repOut{}
}

// ---- IP validation

func TestParsePublicIP(t *testing.T) {
	for _, bad := range []string{"", "abc", "10.0.0.1", "192.168.1.5", "172.20.0.1", "127.0.0.1", "169.254.1.1", "100.64.0.1", "0.0.0.0",
		"224.0.0.1", "255.255.255.255", "192.0.2.1", "198.51.100.7", "::1", "fe80::1", "fd00::1", "2001:db8::1", "::ffff:10.0.0.1", "::"} {
		if _, err := ParsePublicIP(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	for _, good := range []string{"8.8.8.8", " 1.1.1.1 ", "2606:4700:4700::1111", "::ffff:8.8.4.4"} {
		a, err := ParsePublicIP(good)
		if err != nil {
			t.Errorf("%q: %v", good, err)
		} else if strings.Contains(a.String(), "ffff") {
			t.Errorf("%q not unmapped: %s", good, a)
		}
	}
}

// ---- DNSBL

func TestDNSBLClean(t *testing.T) {
	env, _, d := newRepTestEnv(t)
	o := query(t, env, "dnsbl", "8.8.4.4", "")
	if o.Status != RepOK || o.Listed != 0 || o.Total != 6 || o.Score == nil || *o.Score != 100 {
		t.Fatalf("%+v", o)
	}
	found := false
	for _, n := range d.names {
		if n == "4.4.8.8.zen.spamhaus.org" {
			found = true
		}
	}
	if !found {
		t.Errorf("reversed name not queried: %v", d.names)
	}
}

func TestDNSBLListed(t *testing.T) {
	env, _, d := newRepTestEnv(t)
	d.zones["zen.spamhaus.org"] = []string{"127.0.0.2", "127.0.0.10"}
	d.zones["dnsbl.dronebl.org"] = []string{"127.0.0.9"}
	o := query(t, env, "dnsbl", "8.8.4.4", "")
	if o.Status != RepOK || o.Listed != 2 || o.Total != 6 || *o.Score != 100-35-25 {
		t.Fatalf("%+v", o)
	}
	if !strings.Contains(o.Detail, "Spamhaus ZEN(SBL)") || !strings.Contains(o.Detail, "DroneBL") {
		t.Errorf("detail %q", o.Detail)
	}
	has := map[string]bool{}
	for _, f := range o.Flags {
		has[f] = true
	}
	if !has[RepFlagSpam] || !has[RepFlagProxy] {
		t.Errorf("flags %v", o.Flags)
	}
}

func TestDNSBLSpamhausRefusedIsNotAHit(t *testing.T) {
	env, _, d := newRepTestEnv(t)
	d.zones["zen.spamhaus.org"] = []string{"127.255.255.254"}
	o := query(t, env, "dnsbl", "8.8.4.4", "")
	if o.Listed != 0 || o.Total != 5 || o.Status != RepOK || *o.Score != 100 || !strings.Contains(o.Detail, "拒绝") {
		t.Fatalf("%+v", o)
	}
	// only Spamhaus can answer: limited, no score
	d.zones = map[string][]string{"zen.spamhaus.org": {"127.255.255.252"}}
	for _, z := range []string{"bl.spamcop.net", "b.barracudacentral.org", "psbl.surriel.com", "dnsbl-1.uceprotect.net", "dnsbl.dronebl.org"} {
		d.zones[z] = []string{"!"}
	}
	o = query(t, env, "dnsbl", "8.8.4.4", "")
	if o.Status != RepLimited || o.Score != nil || o.Listed != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestDNSBLPBLIsResidentialNotListing(t *testing.T) {
	env, _, d := newRepTestEnv(t)
	d.zones["zen.spamhaus.org"] = []string{"127.0.0.11"}
	o := query(t, env, "dnsbl", "8.8.4.4", "")
	if o.Listed != 0 || *o.Score != 100 || !hasVote(o, "resi") {
		t.Fatalf("%+v", o)
	}
}

func TestDNSBLHijackedAndBrokenAnswers(t *testing.T) {
	env, _, d := newRepTestEnv(t)
	// an ISP resolver that answers every name with a non-127 address is not an answer
	for _, z := range []string{"zen.spamhaus.org", "bl.spamcop.net", "b.barracudacentral.org", "psbl.surriel.com", "dnsbl-1.uceprotect.net", "dnsbl.dronebl.org"} {
		d.zones[z] = []string{"203.0.113.9"}
	}
	o := query(t, env, "dnsbl", "8.8.4.4", "")
	if o.Status != RepUnavailable || o.Score != nil || o.Total != 0 {
		t.Fatalf("hijack: %+v", o)
	}
	// timeouts everywhere
	for z := range d.zones {
		d.zones[z] = []string{"!"}
	}
	if o = query(t, env, "dnsbl", "8.8.4.4", ""); o.Status != RepUnavailable {
		t.Fatalf("servfail: %+v", o)
	}
	// fewer than half of the lists answer: limited, but the score is there
	d.zones["zen.spamhaus.org"] = nil
	d.zones["bl.spamcop.net"] = nil
	if o = query(t, env, "dnsbl", "8.8.4.4", ""); o.Status != RepLimited || o.Score == nil || o.Total != 2 {
		t.Fatalf("partial: %+v", o)
	}
}

func TestDNSBLv6UsesNibblesAndOnlyV6Lists(t *testing.T) {
	env, _, d := newRepTestEnv(t)
	o := query(t, env, "dnsbl", "2606:4700:4700::1111", "")
	if o.Total != 2 || o.Status != RepOK {
		t.Fatalf("%+v", o)
	}
	want := "1.1.1.1." + strings.Repeat("0.", 18) + "7.4.0.0.7.4.6.0.6.2.zen.spamhaus.org"
	got := false
	for _, n := range d.names {
		if n == want {
			got = true
		}
		if strings.HasSuffix(n, "spamcop.net") {
			t.Errorf("v4-only list queried for v6: %s", n)
		}
	}
	if !got {
		t.Errorf("nibble name %s not queried: %v", want, d.names)
	}
}

// ---- ip-api

const ipapiOK = `{"status":"success","country":"United States","countryCode":"US","city":"Ashburn","isp":"Amazon","org":"AWS","as":"AS14618 Amazon.com, Inc.","mobile":false,"proxy":false,"hosting":true,"query":"1.2.3.4"}`

// a real reply (HK VPS, 2026-11-14, address replaced): proxy without the hosting flag, the ISP differs from the AS holder
const ipapiHK = `{"status":"success","country":"Hong Kong","countryCode":"HK","regionName":"Kowloon City","city":"Ho Man Tin","timezone":"Asia/Hong_Kong","isp":"Cogent Communications","org":"Nearoute Limited","as":"AS6134 XNNET LLC","asname":"XNNET","mobile":false,"proxy":true,"hosting":false,"query":"1.2.3.9"}`

func TestIPAPIRealHK(t *testing.T) {
	env, f, _ := newRepTestEnv(t)
	f.serve("ip-api.com", 200, ipapiHK)
	o := query(t, env, "ip-api", "1.2.3.9", "")
	if o.Status != RepOK || *o.Score != 35 || !hasVote(o, "proxy") || hasVote(o, "idc") || o.ASN != "AS6134" || o.Org != "XNNET LLC" || o.Net.Region != "Kowloon City" {
		t.Fatalf("%+v", o)
	}
}

func TestIPAPI(t *testing.T) {
	env, f, _ := newRepTestEnv(t)
	f.serve("ip-api.com", 200, ipapiOK)
	o := query(t, env, "ip-api", "1.2.3.4", "")
	if o.Status != RepOK || *o.Score != 100 || !hasVote(o, "idc") || o.ASN != "AS14618" || o.Org != "Amazon.com, Inc." || o.City != "Ashburn" {
		t.Fatalf("%+v", o)
	}
	if !strings.Contains(f.paths["ip-api.com"], "/json/1.2.3.4?fields=") {
		t.Errorf("path %s", f.paths["ip-api.com"])
	}
	f.serve("ip-api.com", 200, `{"status":"success","proxy":true,"mobile":true,"as":"AS1 x"}`)
	o = query(t, env, "ip-api", "1.2.3.5", "")
	if *o.Score != 35 || !hasVote(o, "mobile") || len(o.Flags) != 2 {
		t.Fatalf("%+v", o)
	}
	f.serve("ip-api.com", 429, `rate`)
	if o = query(t, env, "ip-api", "1.2.3.6", ""); o.Status != RepLimited {
		t.Fatalf("429: %+v", o)
	}
	f.serve("ip-api.com", 200, `{"status":"fail","message":"reserved range"}`)
	if o = query(t, env, "ip-api", "1.2.3.7", ""); o.Status != RepUnavailable || !strings.Contains(o.Detail, "reserved range") {
		t.Fatalf("fail: %+v", o)
	}
	f.serve("ip-api.com", 200, `<html>`)
	if o = query(t, env, "ip-api", "1.2.3.8", ""); o.Status != RepUnavailable {
		t.Fatalf("malformed: %+v", o)
	}
}

func TestSourceTimeoutIsUnavailable(t *testing.T) {
	env, f, _ := newRepTestEnv(t)
	f.handlers["ip-api.com"] = func(w http.ResponseWriter, r *http.Request) {}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	o := queryIPAPI(ctx, repQuery{env: env, ip: mustIP(t, "1.2.3.4")})
	if o.Status != RepUnavailable || !strings.Contains(o.Detail, "超时") {
		t.Fatalf("%+v", o)
	}
}

// ---- proxycheck

func TestProxycheck(t *testing.T) {
	env, f, _ := newRepTestEnv(t)
	f.serve("proxycheck.io", 200, `{"status":"ok","1.2.3.4":{"asn":"AS1","provider":"P","country":"Germany","city":"Berlin","proxy":"yes","type":"VPN","risk":66}}`)
	o := query(t, env, "proxycheck", "1.2.3.4", "")
	if o.Status != RepOK || *o.Score != 34 || o.ASN != "AS1" || !contains(o.Flags, RepFlagVPN) {
		t.Fatalf("%+v", o)
	}
	f.serve("proxycheck.io", 200, `{"status":"ok","1.2.3.5":{"proxy":"no","type":"Residential","risk":0}}`)
	o = query(t, env, "proxycheck", "1.2.3.5", "")
	if *o.Score != 100 || !hasVote(o, "resi") {
		t.Fatalf("%+v", o)
	}
	f.serve("proxycheck.io", 200, `{"status":"ok","1.2.3.6":{"proxy":"yes","type":"SOCKS5"}}`)
	if o = query(t, env, "proxycheck", "1.2.3.6", ""); *o.Score != 30 || !contains(o.Flags, RepFlagProxy) {
		t.Fatalf("no risk: %+v", o)
	}
	f.serve("proxycheck.io", 200, `{"status":"denied","message":"You have exceeded your daily query limit"}`)
	if o = query(t, env, "proxycheck", "1.2.3.7", ""); o.Status != RepLimited {
		t.Fatalf("denied: %+v", o)
	}
	f.serve("proxycheck.io", 200, `{"status":"ok"}`)
	if o = query(t, env, "proxycheck", "1.2.3.8", ""); o.Status != RepUnavailable {
		t.Fatalf("missing entry: %+v", o)
	}
	f.serve("proxycheck.io", 200, `not json`)
	if o = query(t, env, "proxycheck", "1.2.3.9", ""); o.Status != RepUnavailable {
		t.Fatalf("malformed: %+v", o)
	}
}

func hasVote(o repOut, class string) bool {
	for _, v := range o.Votes {
		if v.Class == class {
			return true
		}
	}
	return false
}

func contains(l []string, s string) bool {
	for _, v := range l {
		if v == s {
			return true
		}
	}
	return false
}

// ---- ipwho

func TestIPWho(t *testing.T) {
	env, f, _ := newRepTestEnv(t)
	f.serve("ipwho.is", 200, `{"ip":"8.8.8.8","success":true,"country":"United States","city":"San Jose","connection":{"asn":15169,"org":"Google LLC","isp":"Google LLC"}}`)
	o := query(t, env, "ipwho", "8.8.8.8", "")
	if o.Status != RepOK || o.Score != nil || o.ASN != "AS15169" || o.Org != "Google LLC" {
		t.Fatalf("%+v", o)
	}
	f.serve("ipwho.is", 200, `{"success":false,"message":"Rate limit exceeded"}`)
	if o = query(t, env, "ipwho", "8.8.4.4", ""); o.Status != RepLimited {
		t.Fatalf("%+v", o)
	}
}

// ---- GreyNoise

func TestGreyNoise(t *testing.T) {
	env, f, _ := newRepTestEnv(t)
	f.serve("api.greynoise.io", 404, `{"ip":"1.2.3.4","noise":false,"riot":false,"message":"IP not observed scanning the internet."}`)
	o := query(t, env, "greynoise", "1.2.3.4", "")
	if o.Status != RepOK || *o.Score != 100 {
		t.Fatalf("404: %+v", o)
	}
	f.serve("api.greynoise.io", 200, `{"noise":true,"riot":false,"classification":"malicious","name":"unknown"}`)
	o = query(t, env, "greynoise", "1.2.3.5", "")
	if *o.Score != 20 || !contains(o.Flags, RepFlagAttack) {
		t.Fatalf("malicious: %+v", o)
	}
	f.serve("api.greynoise.io", 200, `{"noise":false,"riot":true,"classification":"benign","name":"Google Public DNS"}`)
	if o = query(t, env, "greynoise", "1.2.3.6", ""); *o.Score != 100 || !strings.Contains(o.Detail, "Google Public DNS") {
		t.Fatalf("riot: %+v", o)
	}
	f.serve("api.greynoise.io", 200, `{"noise":true,"riot":false,"classification":"unknown"}`)
	if o = query(t, env, "greynoise", "1.2.3.7", ""); *o.Score != 60 || !contains(o.Flags, RepFlagBot) {
		t.Fatalf("unknown: %+v", o)
	}
	f.serve("api.greynoise.io", 429, `{}`)
	if o = query(t, env, "greynoise", "1.2.3.8", ""); o.Status != RepLimited {
		t.Fatalf("429: %+v", o)
	}
	if o = query(t, env, "greynoise", "2606:4700:4700::1111", ""); o.Status != RepUnavailable {
		t.Fatalf("v6: %+v", o)
	}
}

// ---- Check: orchestration

func fakeEverything(f *repFake, d *dnsFake) {
	f.serve("ip-api.com", 200, ipapiOK)
	f.serve("proxycheck.io", 200, `{"status":"ok","8.8.4.4":{"asn":"AS15169","provider":"Google","country":"US","city":"MV","proxy":"no","type":"Business","risk":0}}`)
	f.serve("ipwho.is", 200, `{"success":true,"country":"US","city":"MV","connection":{"asn":15169,"org":"Google LLC"}}`)
	f.serve("api.greynoise.io", 404, `{"noise":false,"riot":false}`)
	d.txt["4.4.8.8.origin.asn.cymru.com"] = []string{"15169 | 8.8.4.0/24 | US | arin | 2023-12-28"}
	d.txt["AS15169.asn.cymru.com"] = []string{"15169 | US | arin | 2000-03-30 | GOOGLE - Google LLC, US"}
	d.ptr["8.8.4.4"] = []string{"dns.google."}
}

func TestCheckDefaultsAllSources(t *testing.T) {
	env, f, d := newRepTestEnv(t)
	fakeEverything(f, d)
	var mu sync.Mutex
	var seen []string
	env.OnSource = func(s RepSource) { mu.Lock(); seen = append(seen, s.ID); mu.Unlock() }
	r := env.Check(context.Background(), mustIP(t, "8.8.4.4"))
	if len(r.Sources) != 7 || len(seen) != 7 {
		t.Fatalf("sources %d progress %d", len(r.Sources), len(seen))
	}
	st := map[string]RepSourceStatus{}
	for _, s := range r.Sources {
		st[s.ID] = s.Status
	}
	for _, id := range []string{"dnsbl", "ip-api", "proxycheck", "ipwho", "greynoise", "cymru", "rdns"} {
		if st[id] != RepOK {
			t.Errorf("%s: %s", id, st[id])
		}
	}
	if r.Score != 100 || r.Level != "clean" || r.Version != 4 || r.ASN != "AS15169" || r.Kind != "idc" || r.Nature != "idc" || r.Network.Prefix != "8.8.4.0/24" || r.Network.RDNS != "dns.google" {
		t.Errorf("%+v", r)
	}
	if !contains(r.Flags, RepFlagHosting) {
		t.Errorf("flags %v", r.Flags)
	}
}

func TestCheckDisabledSourceIsNeverCalled(t *testing.T) {
	env, f, d := newRepTestEnv(t)
	fakeEverything(f, d)
	env.Enabled = func(id string) bool { return id != "ip-api" }
	before := f.hit("ip-api.com")
	r := env.Check(context.Background(), mustIP(t, "8.8.4.4"))
	if f.hit("ip-api.com") != before {
		t.Error("disabled source was queried")
	}
	for _, s := range r.Sources {
		if s.ID == "ip-api" && s.Status != RepDisabled {
			t.Errorf("%+v", s)
		}
	}
}

func TestCheckCacheAndForce(t *testing.T) {
	env, f, d := newRepTestEnv(t)
	fakeEverything(f, d)
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	env.Now = func() time.Time { return now }
	ip := mustIP(t, "8.8.4.4")
	env.Check(context.Background(), ip)
	env.Check(context.Background(), ip)
	if f.hit("ip-api.com") != 1 {
		t.Errorf("second run should come from the cache, hits %d", f.hit("ip-api.com"))
	}
	env.Force = true
	env.Check(context.Background(), ip)
	if f.hit("ip-api.com") != 2 {
		t.Errorf("force must ask again, hits %d", f.hit("ip-api.com"))
	}
	env.Force = false
	now = now.Add(11 * time.Minute)
	env.Check(context.Background(), ip)
	if f.hit("ip-api.com") != 3 {
		t.Errorf("expired entry must be asked again, hits %d", f.hit("ip-api.com"))
	}
}

func TestCheckIPv6(t *testing.T) {
	env, f, d := newRepTestEnv(t)
	fakeEverything(f, d)
	f.serve("ip-api.com", 200, `{"status":"success","as":"AS13335 Cloudflare","hosting":true}`)
	r := env.Check(context.Background(), mustIP(t, "2606:4700:4700::1111"))
	if r.Version != 6 || r.IP != "2606:4700:4700::1111" {
		t.Fatalf("%+v", r)
	}
	for _, s := range r.Sources {
		if s.ID == "greynoise" && s.Status != RepUnavailable {
			t.Errorf("%s should be unavailable for v6: %s", s.ID, s.Status)
		}
	}
	if r.Score != 100 {
		t.Errorf("score %d notes %v", r.Score, r.Notes)
	}
}

// ---- combine

func out(id string, status RepSourceStatus, score int, kind string, flags ...string) repOut {
	o := repOut{RepSource: RepSource{ID: id, Name: id, Status: status, Flags: flags}}
	if c := map[string]string{"idc": "idc", "residential": "resi", "mobile": "mobile", "business": "business"}[kind]; c != "" {
		o.Votes = []repVote{{c, id + " says " + kind, 1}}
	}
	if score >= 0 {
		o.Score = sc(score)
	}
	return o
}

func TestCombineAllAvailable(t *testing.T) {
	r := combineRep(mustIP(t, "1.2.3.4"), []repOut{
		out("dnsbl", RepOK, 100, ""), out("proxycheck", RepOK, 90, ""), out("ip-api", RepOK, 100, "idc", RepFlagHosting), out("greynoise", RepOK, 80, ""),
	})
	// (3*100 + 2*90 + 1.5*100 + 1.5*80) / 8 = 93.75
	if r.Score != 94 || r.Level != "clean" || r.Kind != "idc" {
		t.Fatalf("%+v", r)
	}
}

func TestCombineMissingSourcesAreNotZero(t *testing.T) {
	all := []repOut{out("dnsbl", RepOK, 90, ""), out("proxycheck", RepOK, 90, ""), out("ip-api", RepOK, 90, "")}
	full := combineRep(mustIP(t, "1.2.3.4"), all)
	part := combineRep(mustIP(t, "1.2.3.4"), append(append([]repOut{}, all[:2]...),
		out("ip-api", RepUnavailable, -1, ""), out("greynoise", RepUnavailable, -1, "")))
	if full.Score != 90 || part.Score != 90 {
		t.Fatalf("full %d part %d", full.Score, part.Score)
	}
	if !containsNote(part.Notes, "未能给出") {
		t.Errorf("notes %v", part.Notes)
	}
}

func containsNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func TestCombineNoUsableSource(t *testing.T) {
	r := combineRep(mustIP(t, "1.2.3.4"), []repOut{out("dnsbl", RepUnavailable, -1, ""), out("ipwho", RepOK, -1, "")})
	if r.Score != -1 || r.Level != "unknown" || r.Kind != "unknown" {
		t.Fatalf("%+v", r)
	}
	if r2 := combineRep(mustIP(t, "1.2.3.4"), nil); r2.Score != -1 {
		t.Fatalf("%+v", r2)
	}
}

func TestCombineStrongSourceCapsTheAverage(t *testing.T) {
	r := combineRep(mustIP(t, "1.2.3.4"), []repOut{
		out("dnsbl", RepOK, 100, ""), out("ip-api", RepOK, 100, ""), out("greynoise", RepOK, 100, ""),
		out("proxycheck", RepOK, 5, "", RepFlagAbuse),
	})
	// the plain average is 76; the strong source (abuseipdb, 5) caps it at 35
	if r.Score != 35 || r.Level != "risky" || !containsNote(r.Notes, "上限") {
		t.Fatalf("%+v", r)
	}
}

func TestCombineDNSBLManyHits(t *testing.T) {
	env, _, d := newRepTestEnv(t)
	for _, z := range []string{"zen.spamhaus.org", "bl.spamcop.net", "b.barracudacentral.org", "psbl.surriel.com", "dnsbl-1.uceprotect.net", "dnsbl.dronebl.org"} {
		d.zones[z] = []string{"127.0.0.2"}
	}
	o := query(t, env, "dnsbl", "1.2.3.4", "")
	if o.Listed != 6 || *o.Score != 0 {
		t.Fatalf("%+v", o)
	}
	r := combineRep(mustIP(t, "1.2.3.4"), []repOut{o, out("ip-api", RepOK, 100, ""), out("proxycheck", RepOK, 100, "")})
	if r.Score > 30 || r.Level != "risky" && r.Level != "bad" {
		t.Fatalf("six blocklist hits must hurt: %+v", r)
	}
}

func TestCombineProxyPenalties(t *testing.T) {
	base := []repOut{out("dnsbl", RepOK, 100, ""), out("greynoise", RepOK, 100, "")}
	one := combineRep(mustIP(t, "1.2.3.4"), append(append([]repOut{}, base...), out("ip-api", RepOK, 100, "", RepFlagProxy)))
	two := combineRep(mustIP(t, "1.2.3.4"), append(append([]repOut{}, base...), out("ip-api", RepOK, 100, "", RepFlagProxy), out("proxycheck", RepOK, 100, "", RepFlagVPN)))
	if one.Score != 92 || two.Score != 85 {
		t.Fatalf("one %d two %d", one.Score, two.Score)
	}
	if !contains(two.Flags, RepFlagVPN) {
		t.Errorf("%v", two.Flags)
	}
}

func TestCombineFewSourcesCannotBeClean(t *testing.T) {
	r := combineRep(mustIP(t, "1.2.3.4"), []repOut{out("ip-api", RepOK, 100, "")})
	if r.Score != 79 || r.Level != "fair" || !containsNote(r.Notes, "来源太少") {
		t.Fatalf("%+v", r)
	}
}

func TestCombineLimitedSourceCountsHalf(t *testing.T) {
	r := combineRep(mustIP(t, "1.2.3.4"), []repOut{out("dnsbl", RepLimited, 0, ""), out("proxycheck", RepOK, 100, "")})
	// weights 1.5 and 2 -> (0 + 200) / 3.5 = 57; the strong source dnsbl (0) caps at 30
	if r.Score != 30 {
		t.Fatalf("%+v", r)
	}
}

func TestLevels(t *testing.T) {
	for score, want := range map[int]string{-1: "unknown", 100: "clean", 80: "clean", 79: "fair", 60: "fair", 59: "risky", 30: "risky", 29: "bad", 0: "bad"} {
		if got := repLevel(score); got != want {
			t.Errorf("%d: %s want %s", score, got, want)
		}
	}
}

// ---- egress IP and the stored test

func runnerSaying(out string, err error) remote.Runner {
	return func(ctx context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
		return []byte(out), 0, err
	}
}

func TestParseEgress(t *testing.T) {
	ips, err := parseEgress([]byte("VPSM_IP4=203.0.113.9x\nVPSM_IP6=2606:4700:4700::1111\nVPSM_IP4=8.8.8.8\r\n"))
	if err != nil || len(ips) != 2 || ips[0].String() != "8.8.8.8" || ips[1].String() != "2606:4700:4700::1111" {
		t.Fatalf("%v %v", ips, err)
	}
	if _, err := parseEgress([]byte("VPSM_IP4=10.1.2.3\n")); err == nil || !strings.Contains(err.Error(), "内网") {
		t.Errorf("private egress: %v", err)
	}
	if _, err := parseEgress([]byte("")); !errors.Is(err, ErrNoEgressIP) {
		t.Errorf("nothing: %v", err)
	}
	if _, err := parseEgress([]byte("VPSM_NOFETCH=1\n")); !errors.Is(err, ErrNoEgressIP) || !strings.Contains(err.Error(), "curl") {
		t.Errorf("no curl: %v", err)
	}
}

func TestEgressScriptsPerFamily(t *testing.T) {
	var got remote.Script
	run := func(ctx context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
		got = sc
		return []byte("VPSM_IP4=8.8.8.8\n"), 0, nil
	}
	if ips, err := EgressIPs(context.Background(), run, remote.Linux); err != nil || len(ips) != 1 || got.Command != "sh -s" || !strings.Contains(string(got.Stdin), "api.ipify.org") {
		t.Fatalf("linux: %v %v %+v", ips, err, got)
	}
	if _, err := EgressIPs(context.Background(), run, remote.Windows); err != nil || !strings.Contains(got.Command, "powershell") {
		t.Fatalf("windows: %v %+v", err, got)
	}
	if _, err := EgressIPs(context.Background(), runnerSaying("", errors.New("ssh down")), remote.Linux); err == nil || !strings.Contains(err.Error(), "ssh down") {
		t.Errorf("run error: %v", err)
	}
}

func TestTesterReputationStoresOneRowPerAddress(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveServer(context.Background(), store.Server{ID: "s1", Alias: "web-1", Host: "h", Port: 22, Username: "u", AuthType: "password"}); err != nil {
		t.Fatal(err)
	}
	env, f, d := newRepTestEnv(t)
	fakeEverything(f, d)
	f.serve("proxycheck.io", 200, `{"status":"ok","8.8.4.4":{"proxy":"no","risk":0},"2606:4700:4700::1111":{"proxy":"no","risk":0}}`)
	tester := NewTester(st)
	rs, err := tester.Reputation(context.Background(), "s1", runnerSaying("VPSM_IP4=8.8.4.4\nVPSM_IP6=2606:4700:4700::1111\n", nil), remote.Linux, env)
	if err != nil || len(rs) != 2 || rs[0].Version != 4 || rs[1].Version != 6 {
		t.Fatalf("%v %+v", err, rs)
	}
	rows, err := tester.History(context.Background(), "s1", KindReputation, 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("history %v %v", rows, err)
	}
	var back RepResult
	if err := json.Unmarshal([]byte(rows[0].JSON), &back); err != nil || back.IP == "" || len(back.Sources) != 7 {
		t.Fatalf("stored %v %+v", err, back)
	}
	if line := SummaryLine(KindReputation, rows[0].JSON); !strings.Contains(line, back.IP) || !strings.Contains(line, "信誉") {
		t.Errorf("summary %q", line)
	}
	ch, ok, err := tester.CompareLatest(context.Background(), "s1", KindReputation)
	if err != nil || !ok || len(ch) != 1 || ch[0].Metric != "rep_score" {
		t.Errorf("compare %v %v %v", ch, ok, err)
	}
}

func TestTesterReputationCancelledStoresNothing(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	env, _, _ := newRepTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewTester(st).Reputation(ctx, "s1", runnerSaying("VPSM_IP4=8.8.8.8\n", context.Canceled), remote.Linux, env); !errors.Is(err, ErrCancelled) {
		t.Fatalf("%v", err)
	}
	if rows, _ := NewTester(st).History(context.Background(), "s1", KindReputation, 10); len(rows) != 0 {
		t.Errorf("stored %v", rows)
	}
}

func TestRepSourceListIsComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range RepSourceList() {
		if s.ID == "" || s.Name == "" || s.Privacy == "" || s.Quota == "" || seen[s.ID] {
			t.Errorf("incomplete or duplicate: %+v", s)
		}
		seen[s.ID] = true
	}
	for _, id := range []string{"dnsbl", "ip-api", "proxycheck", "ipwho", "greynoise", "cymru", "rdns"} {
		if !seen[id] {
			t.Errorf("source %s missing", id)
		}
	}
	for id := range repWeights {
		if !seen[id] {
			t.Errorf("weight for unknown source %s", id)
		}
	}
}
