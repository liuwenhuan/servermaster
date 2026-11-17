package gui

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// fakeIP is a scripted ipBackend: instant and offline.
type fakeIP struct {
	mu      sync.Mutex
	srcs    []repSourceInfo
	on      map[string]bool
	calls   []string
	repErr  error
	mediaOK bool
	rep     map[int]nettest.RepResult
	media   map[int]nettest.MediaResult
	catalog []nettest.MediaItem
	ft      *fakeTests
	silent  bool          // report nothing while running (a backend that cannot stream)
	early   int           // with gate: how many sources / items are reported before the run waits
	gate    chan struct{} // when set, runs wait for it to be closed (a run that stays in progress)
}

func intp(v int) *int { return &v }

func newFakeIP(ft *fakeTests) *fakeIP {
	f := &fakeIP{ft: ft, on: map[string]bool{}, rep: map[int]nettest.RepResult{}, media: map[int]nettest.MediaResult{}}
	f.srcs = []repSourceInfo{
		{ID: "dnsbl", Name: "DNSBL", Privacy: "只发 IP 的反向域名查询给各黑名单服务。", Site: "https://www.spamhaus.org/"},
		{ID: "ip-api", Name: "ip-api", Privacy: "把 IP 发给 ip-api.com，用来判断类型和地区。", Site: "https://ip-api.com/"},
		{ID: "cymru", Name: "Team Cymru", InfoOnly: true, Privacy: "只把 IP 发给 Team Cymru 的 DNS 服务，查询 ASN 和网段。", Site: "https://www.team-cymru.com/"},
		{ID: "rdns", Name: "反向解析", InfoOnly: true, Privacy: "向 DNS 查询这个 IP 的反向解析记录。"},
		{ID: "ippure", Name: "IPPure", Privacy: "把 IP 发给 ippure.com，用来判断 IP 性质。", Site: "https://ippure.com/"},
	}
	for _, s := range f.srcs {
		f.on[s.ID] = true
	}
	f.catalog = []nettest.MediaItem{
		{ID: "netflix", Name: "Netflix", Group: "video"}, {ID: "disney", Name: "Disney+", Group: "video"},
		{ID: "spotify", Name: "Spotify", Group: "music"}, {ID: "chatgpt", Name: "ChatGPT", Group: "ai"},
	}
	return f
}

func (f *fakeIP) note(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fakeIP) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeIP) RepSources() []repSourceInfo { return f.srcs }
func (f *fakeIP) RepEnabled(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on[id]
}
func (f *fakeIP) SetRepEnabled(id string, on bool) {
	f.mu.Lock()
	f.on[id] = on
	f.mu.Unlock()
	f.note("enable " + id)
}
func (f *fakeIP) MediaCatalog() []nettest.MediaItem { return f.catalog }

func (f *fakeIP) Reputation(ctx context.Context, id string, v int, onSource func(nettest.RepSource)) (nettest.RepResult, error) {
	f.note("rep " + id)
	if f.repErr != nil {
		return nettest.RepResult{}, f.repErr
	}
	r, ok := f.rep[v]
	if !ok {
		r = repFixture("clean", v)
	}
	r.At = time.Now()
	for i, s := range r.Sources {
		if i == f.early && f.gate != nil {
			<-f.gate
		}
		if onSource != nil && !f.silent {
			onSource(s)
		}
	}
	if f.gate != nil && f.early >= len(r.Sources) {
		<-f.gate
	}
	if f.ft != nil {
		f.ft.put(id, testRecord{Kind: kindRep, At: r.At, Rep: &r})
	}
	return r, nil
}

func (f *fakeIP) Media(ctx context.Context, id string, v int, only []string, onItem func(nettest.MediaItem, int, int)) (nettest.MediaResult, error) {
	f.note("media " + id + " " + joinIDs(only))
	r, ok := f.media[v]
	if !ok {
		r = mediaFixture(v)
	}
	if len(only) > 0 {
		var keep []nettest.MediaItem
		for _, it := range r.Items {
			for _, o := range only {
				if o == it.ID {
					keep = append(keep, it)
				}
			}
		}
		r.Items = keep
	}
	for i, it := range r.Items {
		if i == f.early && f.gate != nil {
			<-f.gate
		}
		if onItem != nil && !f.silent {
			onItem(it, i+1, len(r.Items))
		}
	}
	if f.gate != nil && f.early >= len(r.Items) {
		<-f.gate
	}
	r.At = time.Now()
	r.Summary = mediaCount(r.Items)
	if f.ft != nil {
		f.ft.put(id, testRecord{Kind: kindMedia, At: r.At, Media: &r})
	}
	return r, nil
}

func joinIDs(l []string) string {
	out := ""
	for i, s := range l {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

var errIPFake = errors.New("fake ip failure")

// repFixture is a result of the given level with a mix of source states.
func repFixture(level string, v int) nettest.RepResult {
	r := nettest.RepResult{IP: "203.0.113.9", Version: v, At: time.Now(), Level: level, ASN: "AS64500", Org: "Example Hosting Ltd.",
		Country: "HK", City: "Hong Kong", Kind: "idc", Flags: []string{nettest.RepFlagHosting}}
	if v == 6 {
		r.IP = "2001:db8::9"
	}
	switch level {
	case "clean":
		r.Score = 92
	case "fair":
		r.Score = 68
		r.Flags = append(r.Flags, nettest.RepFlagProxy)
	case "risky":
		r.Score = 41
		r.Flags = append(r.Flags, nettest.RepFlagVPN, nettest.RepFlagSpam)
	case "bad":
		r.Score = 12
		r.Flags = append(r.Flags, nettest.RepFlagAbuse, nettest.RepFlagAttack)
	default:
		r.Score, r.Kind = -1, "unknown"
		r.Flags = nil
	}
	r.Sources = []nettest.RepSource{
		{ID: "dnsbl", Name: "DNSBL", Status: nettest.RepOK, Score: intp(88), Listed: 1, Total: 24, Detail: "24 个黑名单里命中 1 个", URL: "https://www.spamhaus.org/"},
		{ID: "ip-api", Name: "ip-api", Status: nettest.RepOK, Score: intp(70), Detail: "托管机房 IP，非住宅", Flags: []string{nettest.RepFlagHosting}, URL: "https://ip-api.com/"},
		{ID: "ippure", Name: "IPPure", Status: nettest.RepLimited, Detail: "请求过于频繁（HTTP 429）"},
		{ID: "scamalytics", Name: "Scamalytics", Status: nettest.RepUnavailable, Detail: "请求超时"},
		{ID: "cymru", Name: "Team Cymru", Status: nettest.RepOK, InfoOnly: true, Detail: "AS64500 · 203.0.113.0/24"},
		{ID: "rdns", Name: "反向解析", Status: nettest.RepOK, InfoOnly: true, Detail: "server9.example.net"},
		{ID: "ipqs", Name: "IPQS", Status: nettest.RepDisabled, Detail: "在设置里关闭了"},
	}
	r.Notes = []string{"黑名单命中扣 8 分", "机房 IP 扣 5 分"}
	r.Nature, r.NatureLabel = "idc", "机房 IP"
	r.NatureWhy = []string{"AS64500 是机房网络", "反向解析含 server 字样"}
	r.Network = nettest.RepNetwork{Version: v, ASN: "AS64500", ASNumber: 64500, ASName: "EXAMPLE-HK", Org: "Example Hosting Ltd.", Prefix: "203.0.113.0/24",
		Type: "hosting", Country: "HK", Region: "Hong Kong", City: "Hong Kong", Timezone: "Asia/Hong_Kong", RDNS: "server9.example.net"}
	if v == 6 {
		r.Network.Prefix = "2001:db8::/32"
		r.Network.RDNS = ""
	}
	return r
}

// mediaFixture covers every status and group.
func mediaFixture(v int) nettest.MediaResult {
	r := nettest.MediaResult{IP: "203.0.113.9", Version: v, At: time.Now()}
	old := time.Now().AddDate(0, 0, -200).Format("2006-01-02")
	fresh := time.Now().AddDate(0, 0, -3).Format("2006-01-02")
	r.Items = []nettest.MediaItem{
		{ID: "netflix", Name: "Netflix", Group: "video", Status: nettest.MediaUnlocked, Region: "us", Detail: "完整解锁", Ms: 412, Checked: fresh},
		{ID: "disney", Name: "Disney+", Group: "video", Status: nettest.MediaPartial, Region: "hk", Detail: "仅解锁自制剧", Ms: 530, Checked: old},
		{ID: "spotify", Name: "Spotify", Group: "music", Status: nettest.MediaBlocked, Detail: "该地区不可用（HK）", Ms: 300, Checked: fresh},
		{ID: "chatgpt", Name: "ChatGPT", Group: "ai", Status: nettest.MediaFailed, Detail: "探测超时", Ms: 8000, Checked: fresh, Diag: "HTTP 200\nhost chatgpt.com\nheaders: server"},
	}
	r.Summary = mediaCount(r.Items)
	r.Notes = []string{"主机没有 curl 以外的探测工具"}
	return r
}

// repNatureFixture is a result of one of the natures, with the network block as complete or as bare as asked.
func repNatureFixture(nature string, bare, long bool) nettest.RepResult {
	r := repFixture("fair", 4)
	r.Nature = nature
	switch nature {
	case "idc-resi":
		r.NatureWhy = []string{"AS64500 是机房网络，但网段按家宽广播"}
	case "resi":
		r.NatureWhy = []string{"AS7922 是住宅宽带运营商"}
	}
	if bare {
		r.Network = nettest.RepNetwork{}
		r.ASN, r.Org, r.City, r.Country = "", "", "", ""
		r.NatureWhy = nil
	}
	if long {
		r.Network.Org = "A Very Long Organisation Name For Telecommunications And Hosting Services Of The Greater Region Ltd."
		r.Network.RDNS = "a-very-long-reverse-dns-name-for-the-host.customer.region.example-telecom-network.example.net"
		r.Network.ASName = "VERYLONGASNAME-EXAMPLE-TELECOM-NETWORK-BACKBONE"
	}
	return r
}
