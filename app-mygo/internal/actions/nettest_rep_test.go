package actions

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

func fakeRep(ip string, score int) nettest.RepResult {
	s := score
	return nettest.RepResult{IP: ip, Version: 4, Score: score, Level: "clean", Kind: "idc", Flags: []string{"hosting"}, ASN: "AS64500", Org: "Example",
		Notes: []string{"n"}, Sources: []nettest.RepSource{{ID: "dnsbl", Name: "DNSBL", Status: nettest.RepOK, Score: &s, Listed: 0, Total: 6, Detail: "ok"},
			{ID: "abuseipdb", Name: "AbuseIPDB", Status: nettest.RepDisabled, URL: "https://x"}}}
}

type repFakeRunner struct {
	mu    sync.Mutex
	calls []string
	opts  []nettest.RepOptions
}

func useRepFake(t *testing.T) *repFakeRunner {
	t.Helper()
	f := &repFakeRunner{}
	oldS, oldI := repRunner.Server, repRunner.IP
	repRunner.Server = func(_ context.Context, _ *Env, id string, opt nettest.RepOptions) ([]nettest.RepResult, error) {
		f.mu.Lock()
		f.calls = append(f.calls, "server:"+id)
		f.opts = append(f.opts, opt)
		f.mu.Unlock()
		if id == "db-1" {
			return nil, errors.New("no egress")
		}
		return []nettest.RepResult{fakeRep("203.0.113.77", 91)}, nil
	}
	repRunner.IP = func(_ context.Context, _ *Env, ip string, opt nettest.RepOptions) (nettest.RepResult, error) {
		f.mu.Lock()
		f.calls = append(f.calls, "ip:"+ip)
		f.opts = append(f.opts, opt)
		f.mu.Unlock()
		if _, err := nettest.ParsePublicIP(ip); err != nil {
			return nettest.RepResult{}, err
		}
		return fakeRep(ip, 55), nil
	}
	t.Cleanup(func() { repRunner.Server, repRunner.IP = oldS, oldI })
	return f
}

func TestReputationActionRegistered(t *testing.T) {
	r, _ := opsTestReg(t)
	a, ok := r.Get("nettest.reputation")
	if !ok || a.Risk != risk.Low || len(a.Covers) == 0 || a.Describe == nil {
		t.Fatalf("%+v", a)
	}
	for _, n := range []string{"nettest.reputation_sources", "nettest.reputation_source_enable"} {
		if _, ok := r.Get(n); !ok {
			t.Errorf("%s missing", n)
		}
	}
	if s, ok := SettingByKey(nettest.KeyRepSources); !ok || s.AIWritable {
		t.Errorf("setting %v %v: the source switches must not be AI-writable", s, ok)
	}
	if err := validateRepSources(`{"nope":true}`); err == nil {
		t.Error("unknown source id accepted")
	}
	if err := validateRepSources(`{"proxycheck":false}`); err != nil {
		t.Error(err)
	}
	if err := validateRepSources(`[1]`); err == nil {
		t.Error("non-object accepted")
	}
}

func TestReputationActionByServers(t *testing.T) {
	f := useRepFake(t)
	r, _ := opsTestReg(t)
	var asked int
	c := approveAll(&asked)
	m, err := opsCall(t, r, c, "nettest.reputation", `{"servers":["web-1","db-1"],"force":true}`)
	if err != nil || asked != 0 {
		t.Fatalf("err=%v asked=%d (a read-only test must not ask)", err, asked)
	}
	web := m["web-1"].([]any)[0].(map[string]any)
	if web["ip"] != "203.0.113.77" || web["score"].(float64) != 91 || web["kind"] != "idc" {
		t.Errorf("%v", web)
	}
	srcs := web["sources"].([]any)
	if len(srcs) != 2 || srcs[1].(map[string]any)["status"] != "disabled" {
		t.Errorf("sources %v", srcs)
	}
	if _, has := srcs[1].(map[string]any)["url"]; has {
		t.Error("source urls are not part of the result")
	}
	if e, _ := m["db-1"].(map[string]any); e == nil || !strings.Contains(e["error"].(string), "no egress") {
		t.Errorf("db-1 %v", m["db-1"])
	}
	for _, o := range f.opts {
		if !o.Force {
			t.Error("force not passed on")
		}
	}
	// the call is Low risk: without any approver it still runs
	if _, err := opsCall(t, r, Caller{Source: "test"}, "nettest.reputation", `{"servers":["web-1"]}`); err != nil {
		t.Errorf("low risk call: %v", err)
	}
}

func TestReputationActionByIP(t *testing.T) {
	useRepFake(t)
	r, _ := opsTestReg(t)
	c := Caller{Source: "test"}
	m, err := opsCall(t, r, c, "nettest.reputation", `{"ip":"8.8.8.8"}`)
	if err != nil || m["ip"] != "8.8.8.8" || m["score"].(float64) != 55 {
		t.Fatalf("%v %v", m, err)
	}
	if _, err := opsCall(t, r, c, "nettest.reputation", `{"ip":"10.0.0.8"}`); Code(err) != "bad_args" || !strings.Contains(err.Error(), "内网") {
		t.Errorf("private ip: %v", err)
	}
	if _, err := opsCall(t, r, c, "nettest.reputation", `{"ip":"::ffff:192.168.1.1"}`); Code(err) != "bad_args" {
		t.Errorf("mapped private ip: %v", err)
	}
	for _, args := range []string{`{}`, `{"ip":"8.8.8.8","servers":["web-1"]}`, `{"servers":["nope"]}`} {
		if _, err := opsCall(t, r, c, "nettest.reputation", args); Code(err) != "bad_args" {
			t.Errorf("%s: %v", args, err)
		}
	}
}

func TestReputationDescribeMentionsThirdParties(t *testing.T) {
	r, _ := opsTestReg(t)
	a, _ := r.Get("nettest.reputation")
	d1 := a.Describe(Args{"ip": "8.8.8.8"})
	d2 := a.Describe(Args{"servers": []any{"web-1"}})
	if !strings.Contains(d1, "8.8.8.8") || !strings.Contains(d1, "第三方") || !strings.Contains(d2, "web-1") {
		t.Errorf("%q %q", d1, d2)
	}
}

func TestReputationSourcesAndEnable(t *testing.T) {
	r, _ := opsTestReg(t)
	c := Caller{Source: "test"}
	m, err := opsCall(t, r, c, "nettest.reputation_sources", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	rows := m["sources"].([]any)
	if len(rows) != 7 {
		t.Fatalf("%d sources", len(rows))
	}
	for _, x := range rows {
		row := x.(map[string]any)
		for k := range row {
			if strings.Contains(strings.ToLower(k), "key") {
				t.Errorf("field %s: sources have no keys", k)
			}
		}
	}
	// enabling asks the user; without an approver it is denied
	if _, err := opsCall(t, r, c, "nettest.reputation_source_enable", `{"source":"ip-api","enabled":false}`); Code(err) != "denied" {
		t.Fatalf("want denied, got %v", err)
	}
	var asked int
	ok := approveAll(&asked)
	if _, err := opsCall(t, r, ok, "nettest.reputation_source_enable", `{"source":"ip-api","enabled":false}`); err != nil || asked != 1 {
		t.Fatalf("err=%v asked=%d", err, asked)
	}
	m, _ = opsCall(t, r, c, "nettest.reputation_sources", `{}`)
	for _, x := range m["sources"].([]any) {
		if row := x.(map[string]any); row["id"] == "ip-api" && row["enabled"] != false {
			t.Errorf("not switched off: %v", row)
		}
	}
	if _, err := opsCall(t, r, ok, "nettest.reputation_source_enable", `{"source":"nope","enabled":true}`); Code(err) != "bad_args" || !strings.Contains(err.Error(), "ip-api") {
		t.Errorf("unknown source: %v", err)
	}
}

// The real Core path with fake HTTP and DNS (no SSH needed for an IP given directly); nothing goes to a real third party.
func TestReputationActionUsesCoreWithFakes(t *testing.T) {
	env, _, _ := testEnv(t)
	reg := Default(env)
	nettest.ResetRepCaches()
	t.Cleanup(nettest.ResetRepCaches)
	env.Core.RepEnvHook = func(e *nettest.RepEnv) {
		e.HTTP = &http.Client{Transport: roundTripFn(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "proxycheck.io" {
				return jsonResp(`{"status":"ok","1.2.3.4":{"asn":"AS16509","provider":"Amazon","country":"Germany","proxy":"no","type":"Residential","risk":10}}`), nil
			}
			return nil, errors.New("offline")
		})}
		e.LookupHost = func(context.Context, string) ([]string, error) { return nil, &net.DNSError{IsNotFound: true} }
		e.LookupTXT = func(_ context.Context, name string) ([]string, error) {
			if strings.HasPrefix(name, "4.3.2.1.origin") {
				return []string{"16509 | 1.2.0.0/16 | DE | ripencc | 2020-01-01"}, nil
			}
			if strings.HasPrefix(name, "AS16509") {
				return []string{"16509 | US | arin | 2000-01-01 | AMAZON-02, US"}, nil
			}
			return nil, &net.DNSError{IsNotFound: true}
		}
		e.LookupAddr = func(context.Context, string) ([]string, error) { return nil, &net.DNSError{IsNotFound: true} }
	}
	res, err := reg.Call(context.Background(), Caller{Source: "test"}, "nettest.reputation", json.RawMessage(`{"ip":"1.2.3.4","force":true}`))
	if err != nil {
		t.Fatal(err)
	}
	d := res.Data.(repJSON)
	var pc repSourceJSON
	for _, s := range d.Sources {
		if s.ID == "proxycheck" {
			pc = s
		}
	}
	if pc.Status != "ok" || pc.Score == nil || *pc.Score != 90 {
		t.Errorf("proxycheck %+v", pc)
	}
	if d.Version != 4 || d.Score < 0 || len(d.Sources) != 7 {
		t.Errorf("%+v", d)
	}
	if d.Nature != "idc-resi" || d.NatureLabel != "机房广播家宽 IP" || len(d.NatureWhy) == 0 || d.Network.ASN != "AS16509" || d.Network.Prefix != "1.2.0.0/16" {
		t.Errorf("nature %s %s %v network %+v", d.Nature, d.NatureLabel, d.NatureWhy, d.Network)
	}
	js, _ := json.Marshal(res.Data)
	for _, k := range []string{`"nature":"idc-resi"`, `"nature_label"`, `"nature_why"`, `"network":{`, `"prefix":"1.2.0.0/16"`} {
		if !strings.Contains(string(js), k) {
			t.Errorf("result JSON lacks %s: %s", k, js)
		}
	}
}

type roundTripFn func(*http.Request) (*http.Response, error)

func (f roundTripFn) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: nopCloser{strings.NewReader(body)}}
}

type nopCloser struct{ *strings.Reader }

func (nopCloser) Close() error { return nil }
