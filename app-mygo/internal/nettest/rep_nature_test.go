package nettest

import (
	"context"
	"strings"
	"testing"
)

func TestClassifyASN(t *testing.T) {
	cases := []struct {
		asn   int
		name  string
		class string
	}{
		{16509, "", asnHosting},
		{6134, "XNNET - XNNET LLC, US", asnHosting},
		{0, "Nearoute Limited", asnHosting},
		{0, "AMAZON-02, US", asnHosting},
		{0, "DIGITALOCEAN-ASN, US", asnHosting},
		{0, "Hetzner Online GmbH", asnHosting},
		{0, "Shenzhen Tencent Computer Systems", asnHosting},
		{0, "Contabo GmbH", asnHosting},
		{0, "Some IDC Co., Ltd", asnHosting},
		{0, "Bidcorp Trading", ""}, // "idc" inside a word is not the word
		{0, "COMCAST-7922, US", asnISP},
		{0, "Google Fiber Inc.", asnISP}, // checked before the generic Google hosting match
		{0, "Deutsche Telekom AG", asnISP},
		{0, "T-Mobile USA, Inc.", asnMobile},
		{0, "China Mobile Communications Group", asnMobile},
		{0, "CHINANET-BACKBONE No.31,Jin-rong Street", asnMixed},
		{0, "China Unicom Beijing Province Network", asnMixed},
		{0, "Massachusetts Institute of Technology University", asnEdu},
		{0, "Ministry of Finance", asnGov},
		{0, "Acme Widgets Ltd", ""},
		{0, "", ""},
	}
	for _, c := range cases {
		if got, _ := ClassifyASN(c.asn, c.name); got != c.class {
			t.Errorf("%d %q: %q want %q", c.asn, c.name, got, c.class)
		}
	}
}

func TestRDNSStyle(t *testing.T) {
	for ptr, want := range map[string]string{
		"ec2-1-2-3-4.compute-1.amazonaws.com.":  "idc",
		"static.1.2.3.4.clients.your-server.de": "idc",
		"vps123.example.net":                    "idc",
		"c-73-1-2-3.hsd1.ca.comcast.net":        "",
		"dynamic-1-2-3-4.pool.telecom.example":  "resi",
		"1-2-3-4.cust.example.com":              "resi",
		"adsl-77.example.org":                   "resi",
		"dns.google":                            "",
		"dynamic-vps-9.example.net":             "idc", // hosting wins
		"":                                      "",
	} {
		if got := rdnsStyle(ptr); got != want {
			t.Errorf("%q: %q want %q", ptr, got, want)
		}
	}
}

func TestCymruSource(t *testing.T) {
	env, _, d := newRepTestEnv(t)
	d.txt["4.4.8.8.origin.asn.cymru.com"] = []string{"15169 | 8.8.4.0/24 | US | arin | 2023-12-28"}
	d.txt["AS15169.asn.cymru.com"] = []string{"15169 | US | arin | 2000-03-30 | GOOGLE - Google LLC, US"}
	o := query(t, env, "cymru", "8.8.4.4", "")
	if o.Status != RepOK || o.Net.ASNumber != 15169 || o.Net.Prefix != "8.8.4.0/24" || o.Net.Registry != "arin" || o.Net.CC != "US" || o.Net.ASName != "GOOGLE - Google LLC, US" {
		t.Fatalf("%+v", o)
	}
	// multi-origin prefix: the first AS
	d.txt["5.4.3.2.origin.asn.cymru.com"] = []string{"64500 64501 | 2.3.4.0/24 | DE | ripencc | 2020-01-01"}
	if o = query(t, env, "cymru", "2.3.4.5", ""); o.Net.ASNumber != 64500 {
		t.Fatalf("multi-origin %+v", o)
	}
	// the name lookup fails: still a result without the name
	if o = query(t, env, "cymru", "2.3.4.5", ""); o.Status != RepOK || o.Net.ASName != "" {
		t.Fatalf("no name %+v", o)
	}
	// not announced / DNS failure
	if o = query(t, env, "cymru", "9.9.9.9", ""); o.Status != RepUnavailable {
		t.Fatalf("unrouted %+v", o)
	}
	d.txt["9.9.9.9.origin.asn.cymru.com"] = []string{"garbage"}
	if o = query(t, env, "cymru", "9.9.9.9", ""); o.Status != RepUnavailable {
		t.Fatalf("garbage %+v", o)
	}
	// IPv6 uses origin6 and nibbles
	name := dnsblName(mustIP(t, "2606:4700:4700::1111"), "origin6.asn.cymru.com")
	d.txt[name] = []string{"13335 | 2606:4700:4700::/48 | US | arin | 2011-11-01"}
	if o = query(t, env, "cymru", "2606:4700:4700::1111", ""); o.Status != RepOK || o.Net.Prefix != "2606:4700:4700::/48" {
		t.Fatalf("v6 %+v", o)
	}
}

func TestRDNSSource(t *testing.T) {
	env, _, d := newRepTestEnv(t)
	d.ptr["1.2.3.4"] = []string{"dynamic-1-2-3-4.pool.isp.example."}
	o := query(t, env, "rdns", "1.2.3.4", "")
	if o.Status != RepOK || o.Net.RDNS != "dynamic-1-2-3-4.pool.isp.example" || !hasVote(o, "resi") {
		t.Fatalf("%+v", o)
	}
	d.ptr["1.2.3.5"] = []string{"ec2-1-2-3-5.compute.amazonaws.com."}
	if o = query(t, env, "rdns", "1.2.3.5", ""); !hasVote(o, "idc") || o.Votes[0].W != 0.5 {
		t.Fatalf("%+v", o)
	}
	if o = query(t, env, "rdns", "1.2.3.6", ""); o.Status != RepOK || o.Net.RDNS != "" || len(o.Votes) != 0 {
		t.Fatalf("no ptr %+v", o)
	}
}

// ---- the nature matrix

func cym(asn int, name string) repOut {
	return repOut{RepSource: RepSource{ID: "cymru", Name: "cymru", Status: RepOK}, Net: repNetInfo{ASNumber: asn, ASName: name, Prefix: "192.0.2.0/24"}}
}

func voter(id string, votes ...repVote) repOut {
	return repOut{RepSource: RepSource{ID: id, Name: id, Status: RepOK}, Votes: votes}
}

func v(class string) repVote { return repVote{class, class + " evidence", 1} }

func TestNatureMatrix(t *testing.T) {
	weak := repVote{"idc", "rdns hosting style", 0.5}
	cases := []struct {
		name string
		outs []repOut
		want string
		why  string // substring that must be in NatureWhy
	}{
		{"pure data center (ASN)", []repOut{cym(16509, "AMAZON-02, US")}, "idc", "托管"},
		{"data center by ip-api only", []repOut{voter("ip-api", v("idc"))}, "idc", ""},
		{"data center ASN + residential claim = broadcast", []repOut{cym(16509, "AMAZON-02"), voter("proxycheck", v("resi"))}, "idc-resi", "广播"},
		{"data center ASN + PBL/rdns residential", []repOut{cym(20473, "AS-VULTR"), voter("rdns", v("resi"))}, "idc-resi", ""},
		{"native residential", []repOut{cym(7922, "COMCAST-7922, US"), voter("ip-api")}, "resi", "家庭宽带"},
		{"residential ASN but a source says proxy", []repOut{cym(7922, "COMCAST-7922, US"), voter("proxycheck", v("proxy"))}, "unknown", "代理"},
		{"residential ASN but ip-api says hosting", []repOut{cym(7922, "COMCAST-7922"), voter("ip-api", v("idc"))}, "idc", ""},
		{"mobile by ip-api", []repOut{voter("ip-api", v("mobile"))}, "mobile", ""},
		{"mobile by ASN", []repOut{cym(0, "T-Mobile USA, Inc.")}, "mobile", ""},
		{"mobile vs data center conflict", []repOut{cym(16509, "AMAZON-02"), voter("ip-api", v("mobile"))}, "unknown", "冲突"},
		{"only an unknown ASN", []repOut{cym(64500, "Acme Widgets Ltd")}, "unknown", "不足"},
		{"no source at all", nil, "unknown", "不足"},
		{"two residential claims, unknown ASN", []repOut{cym(64500, "Acme Widgets"), voter("proxycheck", v("resi")), voter("rdns", v("resi"))}, "resi", ""},
		{"one residential claim, unknown ASN", []repOut{cym(64500, "Acme Widgets"), voter("proxycheck", v("resi"))}, "unknown", "只有一个"},
		{"two residential claims but proxy", []repOut{voter("proxycheck", v("resi"), v("proxy")), voter("rdns", v("resi"))}, "unknown", ""},
		{"mixed ASN without evidence", []repOut{cym(4134, "CHINANET-BACKBONE")}, "unknown", "混合"},
		{"mixed ASN with residential claim", []repOut{cym(4134, "CHINANET-BACKBONE"), voter("rdns", v("resi"))}, "resi", "混合"},
		{"mixed ASN, claim and proxy", []repOut{cym(4134, "CHINANET-BACKBONE"), voter("rdns", v("resi")), voter("ip-api", v("proxy"))}, "unknown", ""},
		{"weak rdns idc hint only", []repOut{voter("rdns", weak)}, "unknown", "弱提示"},
		{"residential ASN + weak rdns idc hint", []repOut{cym(7922, "COMCAST-7922"), voter("rdns", weak)}, "unknown", "弱提示"},
		{"weak + proxycheck hosting = data center", []repOut{voter("rdns", weak), voter("proxycheck", v("idc"))}, "idc", ""},
		{"business by proxycheck", []repOut{voter("proxycheck", v("business"))}, "business", ""},
		{"business vs residential conflict", []repOut{voter("proxycheck", v("business"), v("resi"))}, "unknown", ""},
	}
	for _, c := range cases {
		r := combineRep(mustIP(t, "192.0.2.55"), c.outs)
		if r.Nature != c.want {
			t.Errorf("%s: nature %s want %s (why %v)", c.name, r.Nature, c.want, r.NatureWhy)
			continue
		}
		if r.NatureLabel == "" || len(r.NatureWhy) == 0 {
			t.Errorf("%s: label %q why %v", c.name, r.NatureLabel, r.NatureWhy)
		}
		if c.why != "" && !strings.Contains(strings.Join(r.NatureWhy, "\n"), c.why) {
			t.Errorf("%s: why %v lacks %q", c.name, r.NatureWhy, c.why)
		}
	}
}

func TestNatureLabelsKindsAndFlags(t *testing.T) {
	for nat, want := range map[string][2]string{
		"idc": {"机房 IP", "idc"}, "idc-resi": {"机房广播家宽 IP", "idc"}, "resi": {"纯家宽 IP", "residential"},
		"mobile": {"移动网络", "mobile"}, "business": {"商业专线", "business"}, "unknown": {"未知", "unknown"},
	} {
		if natureLabel(nat) != want[0] || natureKind(nat) != want[1] {
			t.Errorf("%s: %s %s", nat, natureLabel(nat), natureKind(nat))
		}
	}
	r := combineRep(mustIP(t, "192.0.2.55"), []repOut{cym(16509, "AMAZON-02"), voter("proxycheck", v("resi"))})
	if !contains(r.Flags, RepFlagHosting) || !contains(r.Flags, RepFlagResidential) || r.Kind != "idc" {
		t.Errorf("broadcast IP flags %v kind %s", r.Flags, r.Kind)
	}
	r = combineRep(mustIP(t, "192.0.2.55"), []repOut{cym(7922, "COMCAST-7922"), {RepSource: RepSource{ID: "ip-api", Status: RepOK, Flags: []string{RepFlagHosting}}}})
	if r.Nature != "resi" || contains(r.Flags, RepFlagHosting) || !contains(r.Flags, RepFlagResidential) {
		t.Errorf("a residential result must not carry hosting: %s %v", r.Nature, r.Flags)
	}
}

// ---- network facts

func TestNetworkFacts(t *testing.T) {
	ipapi := repOut{RepSource: RepSource{ID: "ip-api", Status: RepOK}, ASN: "AS7922", Org: "Comcast Cable", Country: "United States", City: "Boston", Net: repNetInfo{Region: "Massachusetts", Timezone: "America/New_York"}}
	ipwho := repOut{RepSource: RepSource{ID: "ipwho", Status: RepOK}, Org: "Comcast", Country: "United States", City: "Cambridge", Net: repNetInfo{Region: "Massachusetts", Timezone: "America/New_York"}}
	pc := repOut{RepSource: RepSource{ID: "proxycheck", Status: RepOK}, Country: "Canada", City: "Boston", Net: repNetInfo{Region: "Massachusetts"}}
	rd := repOut{RepSource: RepSource{ID: "rdns", Status: RepOK}, Net: repNetInfo{RDNS: "c-1-2-3-4.hsd1.ma.comcast.net"}}
	r := combineRep(mustIP(t, "192.0.2.55"), []repOut{ipapi, ipwho, pc, rd, cym(7922, "COMCAST-7922, US")})
	n := r.Network
	if n.ASN != "AS7922" || n.ASNumber != 7922 || n.ASName != "COMCAST-7922, US" || n.Prefix != "192.0.2.0/24" || n.Version != 4 || n.RDNS != "c-1-2-3-4.hsd1.ma.comcast.net" {
		t.Errorf("%+v", n)
	}
	if n.Country != "United States" || n.City != "Boston" || n.Region != "Massachusetts" || n.Timezone != "America/New_York" || n.Type != "isp" {
		t.Errorf("%+v", n)
	}
	if n.Org != "Comcast Cable" || r.ASN != n.ASN || r.Org != n.Org || r.Country != n.Country || r.City != n.City {
		t.Errorf("compat fields %+v / %s %s", n, r.ASN, r.Org)
	}
	if !containsNote(r.Notes, "国家") || !containsNote(r.Notes, "城市") {
		t.Errorf("disagreements must be noted: %v", r.Notes)
	}
	// without Cymru the ASN comes from the other sources
	r = combineRep(mustIP(t, "192.0.2.55"), []repOut{ipapi})
	if r.Network.ASNumber != 7922 || r.Network.Prefix != "" {
		t.Errorf("%+v", r.Network)
	}
	// v6
	if r = combineRep(mustIP(t, "2606:4700:4700::1111"), nil); r.Network.Version != 6 {
		t.Errorf("%+v", r.Network)
	}
}

func TestNetworkProxySummary(t *testing.T) {
	r := combineRep(mustIP(t, "192.0.2.55"), []repOut{
		voter("ip-api", v("idc")), voter("proxycheck", v("proxy")), {RepSource: RepSource{ID: "dnsbl", Status: RepOK, Score: sc(100)}},
	})
	if !strings.Contains(r.Network.Summary, "2/3") {
		t.Errorf("%q", r.Network.Summary)
	}
}

func TestRepLineMentionsNatureAndASN(t *testing.T) {
	r := combineRep(mustIP(t, "192.0.2.55"), []repOut{cym(7922, "COMCAST-7922, US"),
		{RepSource: RepSource{ID: "dnsbl", Status: RepOK, Score: sc(100)}}, {RepSource: RepSource{ID: "proxycheck", Status: RepOK, Score: sc(100)}}})
	line := RepLine(r)
	for _, want := range []string{"192.0.2.55", "信誉 100", "纯家宽 IP", "AS7922"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q lacks %q", line, want)
		}
	}
	if RepLine(RepResult{IP: "1.1.1.1", Score: -1}) == "" {
		t.Error("empty line")
	}
}

func TestInfoOnlySources(t *testing.T) {
	info := map[string]bool{}
	for _, s := range RepSourceList() {
		info[s.ID] = s.InfoOnly
	}
	if !info["cymru"] || !info["rdns"] || info["dnsbl"] || info["ipwho"] {
		t.Errorf("%v", info)
	}
	env, f, d := newRepTestEnv(t)
	fakeEverything(f, d)
	r := env.Check(context.Background(), mustIP(t, "8.8.4.4"))
	n := 0
	for _, s := range r.Sources {
		if s.InfoOnly != info[s.ID] {
			t.Errorf("%s InfoOnly=%v", s.ID, s.InfoOnly)
		}
		if s.InfoOnly {
			n++
		}
	}
	if n != 2 || len(r.Sources) != 7 {
		t.Errorf("rows must be kept: %d info-only of %d", n, len(r.Sources))
	}
}
