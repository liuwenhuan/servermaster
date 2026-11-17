package gui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// ipApp is the fixture with the fake network-test and IP backends.
func ipApp(t *testing.T) (*App, *fakeTests, *fakeIP) {
	t.Helper()
	a, ft, _, _ := m34App(t)
	fi := newFakeIP(ft)
	a.svc.ip = fi
	return a, ft, fi
}

func openIPPanel(t *testing.T, a *App, w, h int) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(a.View, w, h)
	settle(tt)
	a.openTests([]string{"hk-cn2-gia"})
	settle(tt)
	return tt
}

func TestIPPanelDefaultsAndConsent(t *testing.T) {
	a, _, fi := ipApp(t)
	tt := openIPPanel(t, a, 1100, 900)
	wantTexts(t, tt, "IP 纯净度", "流媒体解锁", "检测纯净度", "检测解锁")
	if a.test.cfg.Rep || a.test.cfg.Media {
		t.Fatal("third-party tests must start unchecked")
	}
	noTexts(t, tt, "IP 纯净度：主机的公网 IP 会发给")
	if err := tt.Click("IP 纯净度"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.test.cfg.Rep {
		t.Fatal("tick did not toggle")
	}
	wantTexts(t, tt, "IP 纯净度：主机的公网 IP 会发给设置里启用的第三方信誉服务，只发 IP，不发其他信息。")
	if len(fi.Calls()) != 0 {
		t.Fatal("ran without confirmation")
	}
}

func TestIPRepCardRunsAndShowsResult(t *testing.T) {
	a, _, fi := ipApp(t)
	tt := openIPPanel(t, a, 1100, 1400)
	p := a.test
	if err := tt.Click("检测纯净度"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return p.phase == "done" })
	settle(tt)
	if got := fi.Calls(); len(got) != 1 || got[0] != "rep hk-cn2-gia" {
		t.Fatalf("calls %v", got)
	}
	wantTexts(t, tt, "92", "干净", "203.0.113.9", "AS64500 EXAMPLE-HK", "机房 IP", "HK Hong Kong", "所在网络", "来源明细",
		"DNSBL", "ip-api", "IPPure", "已限流", "不可用", "已禁用", "DNSBL 命中 1/24", "评分依据", "重新检测纯净度")
	noTexts(t, tt, "黑名单命中扣 8 分") // the basis is folded
	if err := tt.Click("评分依据"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	wantTexts(t, tt, "· 黑名单命中扣 8 分")
	shot(t, tt, "ip-rep-light")
	tt.SetDark(true)
	a.themeMode = ThemeDark
	settle(tt)
	shot(t, tt, "ip-rep-dark")
	if rs := p.results("hk-cn2-gia"); rs.Rep[4] == nil || rs.Rep[6] != nil {
		t.Fatalf("results %+v", rs.Rep)
	}
}

func TestIPRepLevelsAndVersions(t *testing.T) {
	a, ft, fi := ipApp(t)
	for _, lv := range []struct{ level, word string }{{"clean", "干净"}, {"fair", "一般"}, {"risky", "有风险"}, {"bad", "较差"}, {"unknown", "未知"}} {
		r := repFixture(lv.level, 4)
		ft.put("hk-cn2-gia", testRecord{Kind: kindRep, At: r.At, Rep: &r})
		tt := openIPPanel(t, a, 1100, 1400)
		wantTexts(t, tt, lv.word, "来源明细")
		if lv.level == "unknown" {
			wantTexts(t, tt, "—")
		} else {
			wantTexts(t, tt, fmt.Sprint(r.Score))
		}
	}
	fi.rep[6] = repFixture("risky", 6)
	tt := openIPPanel(t, a, 1100, 1400)
	if err := tt.Click("IPv6"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	wantTexts(t, tt, "还没有测过 IPv6 的纯净度。会把主机的公网 IP 发给第三方信誉服务（见设置的「测试」页），不会登录任何账号。")
	tt.Click("检测纯净度")
	pumpUntil(t, a, tt, "done", func() bool { return a.test.phase == "done" })
	settle(tt)
	wantTexts(t, tt, "2001:db8::9", "有风险", "41", "VPN", "垃圾邮件")
	tt.Click("IPv4")
	tt.Frame()
	wantTexts(t, tt, "未知") // the stored IPv4 result of the last level in the loop
}

func TestIPRepErrorShown(t *testing.T) {
	a, _, fi := ipApp(t)
	fi.repErr = errIPFake
	tt := openIPPanel(t, a, 1100, 900)
	tt.Click("检测纯净度")
	pumpUntil(t, a, tt, "done", func() bool { return a.test.phase == "done" })
	settle(tt)
	wantTexts(t, tt, "IP 纯净度检测失败：fake ip failure")
}

func TestIPMediaCardRetestSelected(t *testing.T) {
	a, _, fi := ipApp(t)
	tt := openIPPanel(t, a, 1100, 1600)
	p := a.test
	tt.Click("检测解锁")
	pumpUntil(t, a, tt, "done", func() bool { return p.phase == "done" })
	settle(tt)
	wantTexts(t, tt, "解锁 1", "部分 1", "不可用 1", "失败 1", "视频", "音乐", "AI", "Netflix", "Disney+", "Spotify", "ChatGPT",
		"完整解锁", "仅部分", "失败", "仅解锁自制剧", "该地区不可用（HK）", "US", "412 ms", "规则可能已过期", "重新检测解锁")
	if n := strings.Count(strings.Join(tt.Texts(), "|"), "规则可能已过期"); n != 1 {
		t.Fatalf("stale hint shown %d times, want 1 (only Disney+ is old)", n)
	}
	wantTexts(t, tt, "复制诊断信息")
	shot(t, tt, "ip-media-light")

	tt.Click("选择 Disney+")
	tt.Click("选择 ChatGPT")
	tt.Frame()
	wantTexts(t, tt, "只重测选中的 2 项", "清除选择")
	if err := tt.Click("只重测选中的 2 项"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "retest", func() bool { return p.phase == "done" && len(fi.Calls()) == 2 })
	settle(tt)
	if got := fi.Calls()[1]; got != "media hk-cn2-gia chatgpt,disney" {
		t.Fatalf("partial run call %q", got)
	}
	// the others are kept
	wantTexts(t, tt, "Netflix", "Spotify", "Disney+", "ChatGPT")
	if got := len(p.results("hk-cn2-gia").Media[4].Items); got != 4 {
		t.Fatalf("merged items %d", got)
	}
}

func TestIPMediaSkippedFromCatalog(t *testing.T) {
	a, ft, fi := ipApp(t)
	r := mediaFixture(4)
	r.Items = r.Items[:2] // only netflix and disney were run
	ft.put("hk-cn2-gia", testRecord{Kind: kindMedia, At: r.At, Media: &r})
	_ = fi
	tt := openIPPanel(t, a, 1100, 1600)
	wantTexts(t, tt, "未执行", "Spotify", "ChatGPT")
}

func TestIPSettingsSwitches(t *testing.T) {
	a, _, fi := ipApp(t)
	tt := ui.NewTester(a.View, 1100, 2000)
	settle(tt)
	a.openSettings("测试")
	settle(tt)
	wantTexts(t, tt, "IP 纯净度来源", "检查 IP 信誉会把主机的公网 IP 发给下列第三方服务：DNSBL、ip-api、Team Cymru、反向解析、IPPure", "流媒体解锁", "IPPure 官网", "Team Cymru")
	noTexts(t, tt, "申请 Key", "保存 Key", "需要 API Key", "Key 已保存")
	wantTexts(t, tt, "探测会在主机上用 curl 访问这些服务的公开页面，不登录、不注册，每项只有几 KB 流量。结果只代表测试那一刻的出口 IP。")
	if err := tt.Click("启用 ip-api"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fi.RepEnabled("ip-api") {
		t.Fatal("switch did not reach the backend")
	}
	if err := tt.Click("IPPure 官网"); err != nil {
		t.Fatal(err)
	}
}

func TestIPDetailSummaryLine(t *testing.T) {
	a, ft, _ := ipApp(t)
	tt := ui.NewTester(a.View, 1300, 900)
	settle(tt)
	a.openDetail("hk-cn2-gia")
	settle(tt)
	noTexts(t, tt, "IP 与流媒体")
	r := repFixture("fair", 4)
	m := mediaFixture(4)
	ft.put("hk-cn2-gia", testRecord{Kind: kindRep, At: r.At, Rep: &r})
	ft.put("hk-cn2-gia", testRecord{Kind: kindMedia, At: m.At, Media: &m})
	a.ipsum = nil
	settle(tt)
	wantTexts(t, tt, "IP 与流媒体", "信誉 68 · 一般 · 机房 IP", "解锁 1 · 不可用 1")
	if err := tt.Click("IP 纯净度与流媒体解锁，打开网络测试"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.test == nil {
		t.Fatal("did not open the test panel")
	}
}

func TestIPHistoryListsNewKinds(t *testing.T) {
	a, ft, _ := ipApp(t)
	r := repFixture("clean", 4)
	m := mediaFixture(6)
	ft.put("hk-cn2-gia", testRecord{Kind: kindRep, At: r.At, Rep: &r})
	ft.put("hk-cn2-gia", testRecord{Kind: kindMedia, At: m.At, Media: &m})
	if recordSummary(testRecord{Rep: &r}) != "IPv4 信誉 92 · 干净 · 机房 IP" {
		t.Fatalf("%q", recordSummary(testRecord{Rep: &r}))
	}
	if got := recordSummary(testRecord{Media: &m}); got != "IPv6 解锁 1 · 部分 1 · 不可用 1 · 失败 1" {
		t.Fatalf("%q", got)
	}
	_ = a
}

func TestIPRuleAge(t *testing.T) {
	n, ok := ruleAgeDays("2026-01-01", mustTime("2026-11-14"))
	if !ok || n != 317 {
		t.Fatalf("%d %v", n, ok)
	}
	if _, ok := ruleAgeDays("", mustTime("2026-11-14")); ok {
		t.Fatal("empty date")
	}
}

func TestMergeMediaKeepsOthers(t *testing.T) {
	old := mediaFixture(4)
	fresh := &nettest.MediaResult{Version: 4, Items: []nettest.MediaItem{{ID: "disney", Name: "Disney+", Group: "video", Status: nettest.MediaUnlocked}}}
	got := mergeMedia(&old, fresh, []string{"disney"})
	if len(got.Items) != 4 || got.Items[1].Status != nettest.MediaUnlocked || got.Summary.Unlocked != 2 {
		t.Fatalf("%+v", got)
	}
}

func mustTime(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestIPNatureBadgesAndNetwork(t *testing.T) {
	a, ft, _ := ipApp(t)
	for _, c := range []struct{ nature, word string }{{"idc", "机房 IP"}, {"idc-resi", "机房广播家宽 IP"}, {"resi", "纯家宽 IP"}, {"mobile", "移动网络"}, {"business", "商业专线"}, {"unknown", "性质未知"}} {
		r := repNatureFixture(c.nature, false, false)
		ft.hist = map[string][]testRecord{}
		ft.put("hk-cn2-gia", testRecord{Kind: kindRep, At: r.At, Rep: &r})
		tt := openIPPanel(t, a, 1100, 2000)
		wantTexts(t, tt, c.word, "所在网络", "IPv4", "AS64500 EXAMPLE-HK", "203.0.113.0/24", "机房 / 托管", "HK · Hong Kong · Hong Kong", "Asia/Hong_Kong", "server9.example.net", "Example Hosting Ltd.")
		if c.nature == "idc-resi" {
			noTexts(t, tt, "· AS64500 是机房网络，但网段按家宽广播")
			if err := tt.Click("判定依据"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			wantTexts(t, tt, "· AS64500 是机房网络，但网段按家宽广播")
			a.test.natureWhy = false
			shot(t, tt, "ip-nature-idc-resi")
		}
	}
	// bare result: no empty rows, no network block header when nothing is known
	r := repNatureFixture("unknown", true, false)
	ft.hist = map[string][]testRecord{}
	ft.put("hk-cn2-gia", testRecord{Kind: kindRep, At: r.At, Rep: &r})
	tt := openIPPanel(t, a, 1100, 2000)
	noTexts(t, tt, "时区", "反向解析", "网段", "判定依据")
	// an older result without the new fields falls back to Kind
	old := repFixture("clean", 4)
	old.Nature, old.NatureLabel, old.NatureWhy, old.Network = "", "", nil, nettest.RepNetwork{}
	old.Kind = "residential"
	ft.hist = map[string][]testRecord{}
	ft.put("hk-cn2-gia", testRecord{Kind: kindRep, At: old.At, Rep: &old})
	tt = openIPPanel(t, a, 1100, 2000)
	wantTexts(t, tt, "纯家宽 IP", "所在网络", "AS64500 Example Hosting Ltd.")
}

func TestInfoOnlySourcesAreNotTableRows(t *testing.T) {
	a, _, fi := ipApp(t)
	tt := openIPPanel(t, a, 1100, 2200)
	tt.Click("检测纯净度")
	pumpUntil(t, a, tt, "done", func() bool { return a.test.phase == "done" })
	settle(tt)
	wantTexts(t, tt, "DNSBL", "ip-api", "IPPure", "来源：Team Cymru", "来源：反向解析", "所在网络")
	noTexts(t, tt, "Team Cymru 折算分 —", "反向解析 折算分 —", "AS64500 · 203.0.113.0/24")
	// the settings page keeps their switches, with the note
	a.openSettings("测试")
	settle(tt)
	wantTexts(t, tt, "Team Cymru", "启用 Team Cymru", "启用 反向解析", "仅提供网络信息，不参与评分")
	if err := tt.Click("启用 Team Cymru"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fi.RepEnabled("cymru") {
		t.Fatal("the switch did not reach the backend")
	}
}

func TestRepProgressCountsOnlyScoredSources(t *testing.T) {
	a, _, fi := ipApp(t)
	fi.gate, fi.early = make(chan struct{}), 5 // dnsbl, ip-api, ippure, scamalytics, cymru have answered
	tt := openIPPanel(t, a, 1100, 2400)
	p := a.test
	tt.Click("检测纯净度")
	r := p.runs["hk-cn2-gia"]
	ipWait(t, a, tt, "five", func() bool { return len(r.repRows) == 5 })
	// scored sources of the fake: dnsbl, ip-api, ippure are enabled -> 3 of 3; cymru has no row of its own
	wantTexts(t, tt, "汇总中…", "所在网络：查询中…")
	if !strings.Contains(strings.Join(tt.Texts(), "|"), "已完成 3/3") {
		t.Fatalf("count: %q", tt.Texts())
	}
	noTexts(t, tt, "Team Cymru 折算分 —", "Team Cymru 查询中")
	close(fi.gate)
	ipWait(t, a, tt, "done", func() bool { return p.phase == "done" })
	noTexts(t, tt, "所在网络：查询中…")
}

func TestOldResultWithoutInfoOnlyFlagStillHidesNetworkSources(t *testing.T) {
	a, ft, _ := ipApp(t)
	r := repFixture("clean", 4)
	for i := range r.Sources {
		r.Sources[i].InfoOnly = false // a result stored before the flag
	}
	ft.put("hk-cn2-gia", testRecord{Kind: kindRep, At: r.At, Rep: &r})
	tt := openIPPanel(t, a, 1100, 2200)
	noTexts(t, tt, "Team Cymru 折算分 —", "反向解析 折算分 —")
	wantTexts(t, tt, "DNSBL 折算分 88")
}
