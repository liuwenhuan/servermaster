package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// pumpN runs updates and frames until cond holds.
func ipWait(t *testing.T, a *App, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	pumpUntil(t, a, tt, what, cond)
	settle(tt)
}

func r0(p *testPanel) *serverRun { return p.runs["hk-cn2-gia"] }

func TestIPRepCardShowsProgress(t *testing.T) {
	a, _, fi := ipApp(t)
	fi.gate, fi.early = make(chan struct{}), 2
	tt := openIPPanel(t, a, 1100, 2000)
	p := a.test
	if err := tt.Click("检测纯净度"); err != nil {
		t.Fatal(err)
	}
	r := p.runs["hk-cn2-gia"]
	ipWait(t, a, tt, "two sources", func() bool { return len(r.repRows) == 2 })
	wantTexts(t, tt, "检测中…", "汇总中…", "查询中…", "DNSBL", "ip-api", "每个来源最多等 8 秒，同时查询。")
	line := func() string {
		for _, x := range tt.Texts() {
			if strings.HasPrefix(x, "正在查询信誉来源 · 已完成 2/3 · 已用 ") {
				return x
			}
		}
		return ""
	}
	before := line()
	if before == "" {
		t.Fatalf("no n/m line: %q", tt.Texts())
	}
	tt.Advance(30 * time.Second)
	tt.Frame()
	if after := line(); after == "" || after == before || !strings.Contains(after, "秒") {
		t.Fatalf("elapsed time does not move: %q -> %q", before, after)
	}
	// no second run can be started from the busy card
	if err := tt.Click("重新检测纯净度"); err == nil {
		t.Fatal("the run button is still there while running")
	}
	if len(fi.Calls()) != 1 {
		t.Fatalf("calls %v", fi.Calls())
	}
	shot(t, tt, "ip-run-rep")
	close(fi.gate)
	ipWait(t, a, tt, "done", func() bool { return p.phase == "done" })
	wantTexts(t, tt, "重新检测纯净度", "92", "来源明细")
	noTexts(t, tt, "检测中…", "汇总中…")
}

func TestIPMediaCardShowsProgress(t *testing.T) {
	a, _, fi := ipApp(t)
	fi.gate, fi.early = make(chan struct{}), 2
	tt := openIPPanel(t, a, 1100, 2000)
	p := a.test
	tt.Click("检测解锁")
	r := p.runs["hk-cn2-gia"]
	ipWait(t, a, tt, "two items", func() bool { return len(r.mItems) == 2 })
	if !strings.Contains(strings.Join(tt.Texts(), "|"), "已完成 2/4") {
		t.Fatalf("no n/m line: %q", tt.Texts())
	}
	// finished services show their badge at once, the others a spinner placeholder
	wantTexts(t, tt, "检测中…", "Netflix", "完整解锁", "Disney+", "仅部分", "Spotify", "ChatGPT", "探测中…")
	noTexts(t, tt, "该地区不可用（HK）")
	shot(t, tt, "ip-run-media")
	close(fi.gate)
	ipWait(t, a, tt, "done", func() bool { return p.phase == "done" })
	wantTexts(t, tt, "重新检测解锁", "该地区不可用（HK）")
	noTexts(t, tt, "探测中…", "检测中…")
}

func TestIPMediaProgressWithoutStreaming(t *testing.T) {
	a, _, fi := ipApp(t)
	fi.gate, fi.early, fi.silent = make(chan struct{}), 0, true
	tt := openIPPanel(t, a, 1100, 2000)
	p := a.test
	tt.Click("检测解锁")
	ipWait(t, a, tt, "running", func() bool { return r0(p).stage == kindMedia && len(fi.Calls()) == 1 })
	wantTexts(t, tt, "检测中…", "探测中…", "共 4 项，每项最多 10 秒，多项并行探测，全部完成后一起显示结果。")
	if !strings.Contains(strings.Join(tt.Texts(), "|"), "共 4 项 · 已用") {
		t.Fatalf("no unknown-length line: %q", tt.Texts())
	}
	close(fi.gate)
	ipWait(t, a, tt, "done", func() bool { return p.phase == "done" })
}

func TestIPLiveCardWhenStartedFromSetup(t *testing.T) {
	a, _, fi := ipApp(t)
	fi.gate, fi.early = make(chan struct{}), 1
	tt := openIPPanel(t, a, 1100, 1400)
	p := a.test
	p.cfg.Latency, p.cfg.Route = true, false
	p.cfg.Rep = true
	settle(tt)
	tt.Click("开始测试")
	r := p.runs["hk-cn2-gia"]
	ipWait(t, a, tt, "rep step", func() bool { return r.stage == kindRep && len(r.repRows) == 1 })
	wantTexts(t, tt, "汇总中…", "查询中…", "IP 纯净度")
	close(fi.gate)
	ipWait(t, a, tt, "done", func() bool { return p.phase == "done" })
}

func TestIPRunFailureAndRetry(t *testing.T) {
	a, _, fi := ipApp(t)
	fi.repErr = errIPFake
	tt := openIPPanel(t, a, 1100, 1400)
	p := a.test
	tt.Click("检测纯净度")
	ipWait(t, a, tt, "done", func() bool { return p.phase == "done" })
	wantTexts(t, tt, "IP 纯净度检测失败：fake ip failure", "检测纯净度")
	fi.repErr = nil
	tt.Click("检测纯净度")
	ipWait(t, a, tt, "done again", func() bool { return p.phase == "done" && p.runs["hk-cn2-gia"].rep != nil })
	noTexts(t, tt, "IP 纯净度检测失败：fake ip failure")
	wantTexts(t, tt, "92")
}

func TestIPProgressLayoutMatrix(t *testing.T) {
	const h = 3000
	for _, lang := range flcLangs() {
		for _, s := range flcScales() {
			for _, w := range flcWidths(s) {
				t.Run(flcName(lang, w, s), func(t *testing.T) {
					a, tt := flcSetup(t, w, h, s, lang)
					ft := newFakeTests()
					fi := newFakeIP(ft)
					fi.gate, fi.early = make(chan struct{}), 2
					a.svc = guiServices{tests: ft, ip: fi}
					a.openTests([]string{"hk-cn2-gia"})
					settle(tt)
					defer close(fi.gate)
					p := a.test
					a.startKind(p, kindRep, nil)
					r := p.runs["hk-cn2-gia"]
					pumpUntil(t, a, tt, "sources", func() bool { return len(r.repRows) == 2 })
					settle(tt)
					flcAudit(t, tt, w, h, s, flcName(lang, w, s)+" rep running")
					if !raceOn && s == maxTextScale && w == minWindowFor(s) {
						shot(t, tt, "ip-run-rep-"+lang)
					}
				})
			}
		}
	}
}
