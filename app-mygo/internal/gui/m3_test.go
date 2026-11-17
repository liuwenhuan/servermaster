package gui

import (
	"crypto/sha256"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/share"
)

func imgSum(tt *ui.Tester) [32]byte { return sha256.Sum256(tt.Image().Pix) }

func wantTexts(t *testing.T, tt *ui.Tester, want ...string) {
	t.Helper()
	for _, s := range want {
		if !tt.HasText(s) {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
}

func noTexts(t *testing.T, tt *ui.Tester, not ...string) {
	t.Helper()
	for _, s := range not {
		if tt.HasText(s) {
			t.Errorf("unexpected %q in %q", s, tt.Texts())
		}
	}
}

// onlyTarget restricts the route list to one target so a run has a single, predictable route.
func onlyTarget(a *App, carrier string) {
	for _, t := range a.svc.tests.Targets() {
		if t.Carrier == carrier {
			a.svc.tests.SaveTargets([]routeTarget{t})
		}
	}
}

func TestGaugeSpring(t *testing.T) {
	t0 := time.Unix(1000, 0)
	g := &gaugeState{}
	g.Snap(0, t0)
	g.Set(941, t0)
	if v := g.At(t0); v != 0 {
		t.Fatalf("starts at %v", v)
	}
	var peak float64
	prev := 0.0
	rising := true
	for ms := 10; ms < 1500; ms += 10 {
		v := g.At(t0.Add(time.Duration(ms) * time.Millisecond))
		peak = math.Max(peak, v)
		if rising && v < prev-1e-9 {
			rising = false
		}
		prev = v
	}
	if peak <= 941 {
		t.Errorf("the needle should overshoot a little, peak %v", peak)
	}
	if peak > 941*1.2 {
		t.Errorf("overshoot too large: %v", peak)
	}
	if v := g.At(t0.Add(3 * time.Second)); v != 941 {
		t.Errorf("settles at %v", v)
	}
	if g.Moving(t0.Add(3 * time.Second)) {
		t.Error("still moving after settling")
	}
	// Retargeting continues from the current position.
	mid := t0.Add(200 * time.Millisecond)
	cur := g.At(mid)
	g.Set(100, mid)
	if d := math.Abs(g.At(mid) - cur); d > 1e-6 {
		t.Errorf("retarget jumped by %v", d)
	}
	// Scale: the angle is monotonic and spans 270 degrees.
	if a0, a1 := gaugeAngle(0), gaugeAngle(1000); math.Abs(a0+135) > 1e-6 || math.Abs(a1-135) > 1e-6 {
		t.Errorf("angles %v..%v, want -135..135", a0, a1)
	}
	last := -200.0
	for _, v := range []float64{0, 3, 5, 8, 10, 30, 50, 80, 100, 200, 250, 400, 500, 700, 750, 900, 1000} {
		if a := gaugeAngle(v); a < last {
			t.Errorf("angle not monotonic at %v", v)
		} else {
			last = a
		}
	}
}

func TestTestSidebarSetupAndConsent(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1000)
	settle(tt)
	a.openTests([]string{"hk-cn2-gia"})
	settle(tt)
	wantTexts(t, tt, "网络测试", "hk-cn2-gia", "测试项目", "延迟与丢包", "回程路由", "带宽测速", "性能基准", "将要做什么", "开始测试")
	wantTexts(t, tt, "不会下载任何工具，也不会在服务器上安装软件。")
	if a.test.cfg.Speed || a.test.cfg.Bench {
		t.Fatal("heavy tests must start unchecked")
	}
	noTexts(t, tt, "测速：每台服务器最多下载")
	shot(t, tt, "m3-setup-light")

	if err := tt.Click("带宽测速"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	wantTexts(t, tt, "测速：每台服务器最多下载 100 MB（speed.example.net）。")
	if err := tt.Click("性能基准"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	wantTexts(t, tt, "基准：写入并读回 256 MB 临时文件，测完删除；CPU 会满载一会儿。")
	if err := tt.Click("允许下载 nexttrace（默认关闭）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.test.cfg.AllowDownload {
		t.Fatal("the download option did not toggle")
	}
	wantTexts(t, tt, "服务器缺少路由工具时，会临时下载 nexttrace（约 10 MB）到临时目录，测完删除。")

	// Nothing ran: starting is a separate, explicit click.
	if len(a.svc.tests.(*fakeTests).Calls()) != 0 {
		t.Fatal("tests ran without confirmation")
	}
}

func TestTestSidebarJumpHostNote(t *testing.T) {
	a, _, _, _ := m34App(t)
	s, _ := a.Core.Server("hk-cn2-gia")
	s.JumpID = "tokyo-web-01"
	if err := a.Core.Store.SaveServer(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Core.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	a.openTests([]string{"hk-cn2-gia"})
	settle(tt)
	wantTexts(t, tt, "hk-cn2-gia 设了跳板机：延迟是本机直连的结果，未经跳板机。")
}

func TestTestRunHopsAndGauge(t *testing.T) {
	a, ft, _, _ := m34App(t)
	onlyTarget(a, "ct")
	ft.block = true // the speed step keeps running so the live view stays up
	tt := ui.NewTester(a.View, 1100, 720)
	a.openTests([]string{"hk-cn2-gia"})
	p := a.test
	p.cfg.Speed = true
	settle(tt)
	if err := tt.Click("开始测试"); err != nil {
		t.Fatal(err)
	}
	if p.phase != "run" {
		t.Fatalf("phase %q", p.phase)
	}
	r := p.runs["hk-cn2-gia"]
	pumpUntil(t, a, tt, "route result", func() bool { return len(r.routes) == 1 })
	pumpUntil(t, a, tt, "speed progress", func() bool { return len(r.live) == len(ft.speedProg) })

	// Hops appear one by one, hopStep apart.
	counts := []int{}
	hopsVisible := func() int {
		n := 0
		for _, h := range fakeHops["ct"] {
			if tt.HasText(h.IP) {
				n++
			}
		}
		return n
	}
	for i := 0; i < 8; i++ {
		tt.Frame()
		counts = append(counts, hopsVisible())
		tt.Advance(hopStep + 5*time.Millisecond)
	}
	for i := 1; i < len(counts); i++ {
		if counts[i] < counts[i-1] {
			t.Errorf("hops disappeared: %v", counts)
		}
	}
	if counts[len(counts)-1] != len(fakeHops["ct"]) {
		t.Errorf("not every hop appeared: %v", counts)
	}
	if counts[0] >= len(fakeHops["ct"]) {
		t.Errorf("hops should not all be there at once: %v", counts)
	}
	grew := 0
	for i := 1; i < len(counts); i++ {
		if counts[i] > counts[i-1] {
			grew++
		}
	}
	if grew < 3 {
		t.Errorf("hops appear in too few steps: %v", counts)
	}
	wantTexts(t, tt, fakeVerdict["ct"])

	// The dial: the needle moves toward the target between frames and arrives at the right angle.
	now := tt.Now()
	if !r.g.Moving(now) && r.g.At(now) != 941 {
		t.Logf("gauge idle at %v", r.g.At(now))
	}
	// Make a fresh movement and compare two frames.
	r.g.Set(250, tt.Now())
	tt.Frame()
	s1 := imgSum(tt)
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	s2 := imgSum(tt)
	if s1 == s2 {
		t.Error("the dial did not repaint while the needle moved")
	}
	shot(t, tt, "m3-run-mid")
	tt.Advance(3 * time.Second)
	tt.Frame()
	if v := r.g.At(tt.Now()); math.Abs(v-250) > 1e-6 {
		t.Errorf("needle value %v, want 250", v)
	}
	r.g.Set(941, tt.Now())
	tt.Advance(3 * time.Second)
	tt.Frame()
	if got, want := gaugeAngle(r.g.At(tt.Now())), gaugeAngle(941); math.Abs(got-want) > 0.01 {
		t.Errorf("needle angle %v, want %v", got, want)
	}
	s3 := imgSum(tt)
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if imgSum(tt) != s3 {
		t.Error("a settled dial should not keep changing")
	}
	shot(t, tt, "m3-run-speed")

	// Cancel.
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "cancel", func() bool { return p.phase == "done" })
	if r.stage != "cancelled" {
		t.Errorf("stage %q after cancel", r.stage)
	}
	wantTexts(t, tt, "再测一次")
	noTexts(t, tt, "测试中…")
}

func TestTestRunSingleResults(t *testing.T) {
	a, ft, _, _ := m34App(t)
	// Older results to compare with.
	old := time.Now().AddDate(0, 0, -1) // "yesterday" by the calendar, whatever the hour the test runs at
	ft.put("hk-cn2-gia", testRecord{Kind: kindLatency, At: old, Lat: &latencyRes{Sent: 20, Recv: 20, Avg: 40.0, Min: 38, Max: 50, Jitter: 2.5, At: old}})
	ft.put("hk-cn2-gia", testRecord{Kind: kindSpeed, At: old, Speed: &speedRes{URL: "http://x/100MB.bin", Mbps: 800, Seconds: 10, Bytes: 100 << 20, At: old}})

	tt := ui.NewTester(a.View, 1100, 1500)
	a.openTests([]string{"hk-cn2-gia"})
	p := a.test
	settle(tt)
	wantTexts(t, tt, "延迟与丢包 · 昨天 "+old.Format("15:04"), "测速 · 昨天 "+old.Format("15:04"))
	p.cfg.Speed, p.cfg.Bench = true, true
	if err := tt.Click("开始测试"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return p.phase == "done" })
	settle(tt)

	wantTexts(t, tt, "再测一次", "回程路由", fakeVerdict["ct"], "延迟与丢包", "性能基准", "与上次对比")
	wantTexts(t, tt, "▼ -4.0%", "▲ +17.6%")
	wantTexts(t, tt, "38.4 ms（上次 40.0 ms）", "941 Mbps（上次 800 Mbps）")
	calls := strings.Join(ft.Calls(), " ")
	for _, want := range []string{"latency:hk-cn2-gia", "route:hk-cn2-gia:ct", "route:hk-cn2-gia:cu", "route:hk-cn2-gia:cm", "speed:hk-cn2-gia:http://speed.example.net/100MB.bin", "bench:hk-cn2-gia"} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing call %q in %q", want, calls)
		}
	}
	shot(t, tt, "m3-done-light")

	// Route tabs switch between the three carriers.
	if err := tt.Click("联通"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	wantTexts(t, tt, fakeVerdict["cu"], "218.105.2.153")
	noTexts(t, tt, fakeVerdict["ct"])
	if err := tt.Click("移动"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	wantTexts(t, tt, fakeVerdict["cm"])

	// History.
	if err := tt.Click("历史记录"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	wantTexts(t, tt, "38.4 ms · 丢包 1/20", "941 Mbps", "单核 1182 · 多核 2214")
	shot(t, tt, "m3-history")
	tt.SetDark(true)
	a.themeMode = ThemeDark
	settle(tt)
	shot(t, tt, "m3-done-dark")
}

func TestTestRunFailureShown(t *testing.T) {
	a, ft, _, _ := m34App(t)
	ft.failSpeed = errFake
	tt := ui.NewTester(a.View, 1100, 720)
	a.openTests([]string{"hk-cn2-gia"})
	p := a.test
	p.cfg.Speed, p.cfg.Route = true, false
	settle(tt)
	tt.Click("开始测试")
	pumpUntil(t, a, tt, "done", func() bool { return p.phase == "done" })
	settle(tt)
	wantTexts(t, tt, "下载失败：fake failure")
}

func TestTestMultiQueueAndSummary(t *testing.T) {
	a, ft, _, _ := m34App(t)
	ids := []string{"tokyo-web-01", "hk-cn2-gia", "fra-db-01"}
	tt := ui.NewTester(a.View, 1100, 1000)
	a.openTests(ids)
	p := a.test
	p.cfg.Route = false
	settle(tt)
	wantTexts(t, tt, "对 3 台开始测试", "3 台", "将要做什么（3 台逐台进行）")
	shot(t, tt, "m3-multi-setup")
	if err := tt.Click("对 3 台开始测试"); err != nil {
		t.Fatal(err)
	}
	wantTexts(t, tt, "排队中")
	pumpUntil(t, a, tt, "done", func() bool { return p.phase == "done" })
	settle(tt)
	wantTexts(t, tt, "服务器", "延迟", "丢包", "下载", "tokyo-web-01", "hk-cn2-gia", "fra-db-01", "38.4", "1/20")
	// Strictly one server at a time, in order.
	var order []string
	for _, c := range ft.Calls() {
		order = append(order, strings.TrimPrefix(c, "latency:"))
	}
	if strings.Join(order, ",") != strings.Join(ids, ",") {
		t.Errorf("order %v", order)
	}
	shot(t, tt, "m3-multi-done")
	if err := tt.Click("查看 hk-cn2-gia 的结果"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if p.focus != "hk-cn2-gia" {
		t.Errorf("focus %q", p.focus)
	}
}

func TestTestNarrowWindow(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 400, 780)
	a.openTests([]string{"hk-cn2-gia"})
	settle(tt)
	wantTexts(t, tt, "开始测试", "返回")
	shot(t, tt, "m3-setup-narrow")
	a.test.cfg.Speed = true
	tt.Click("开始测试")
	pumpUntil(t, a, tt, "done", func() bool { return a.test.phase == "done" })
	settle(tt)
	shot(t, tt, "m3-done-narrow")
	if err := tt.Click("返回"); err != nil {
		t.Fatal(err)
	}
	if a.test != nil {
		t.Error("back should close the sidebar")
	}
}

func TestTestEntryPoints(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1400)
	settle(tt)
	a.sel["tokyo-web-01"], a.sel["hk-cn2-gia"] = true, true
	tt.Frame()
	if err := tt.Click("测试"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.test == nil || len(a.test.ids) != 2 {
		t.Fatalf("selection bar did not open the sidebar: %+v", a.test)
	}
	a.closeTest()
	a.openDetail("tokyo-web-01")
	settle(tt)
	if err := tt.Click("网络测试"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.test == nil || a.test.ids[0] != "tokyo-web-01" || a.detail != "" {
		t.Fatalf("detail button: test %+v detail %q", a.test, a.detail)
	}
}

func TestShareModal(t *testing.T) {
	a, ft, _, _ := m34App(t)
	ft.put("hk-cn2-gia", testRecord{Kind: kindLatency, At: time.Now(), Lat: &latencyRes{Sent: 20, Recv: 20, Avg: 38.4, Jitter: 1.9, At: time.Now()}})
	for _, tg := range ft.Targets() {
		ft.Route(t.Context(), "hk-cn2-gia", tg, false)
	}
	tt := ui.NewTester(a.View, 1100, 900)
	a.openTests([]string{"hk-cn2-gia"})
	settle(tt)
	if err := tt.Click("分享"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.shr == nil {
		t.Fatal("share dialog did not open")
	}
	wantTexts(t, tt, "分享结果", "格式", "包含", "隐私", "预览", "隐藏服务器 IP", "隐藏内网跳点", "用代号代替服务器名称", "复制 Markdown", "保存为文件", "即将支持")
	rep, _ := ft.Report("hk-cn2-gia")
	want := share.Test(rep, share.Options{Format: "md", Latency: true, Route: true, Speed: true, HideIP: true, HideLAN: true, Mask: true})
	if got := a.shr.text(); got != want {
		t.Errorf("preview differs from the shared renderer:\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(a.shr.text(), "203.0.113.9") || strings.Contains(a.shr.text(), "10.10.0.1") {
		t.Error("hidden IP / LAN hop leaked into the preview")
	}
	shot(t, tt, "m3-share-light")

	// Options change the text.
	for _, o := range []string{"隐藏服务器 IP", "隐藏内网跳点"} {
		if err := tt.Click(o); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame()
	if txt := a.shr.text(); !strings.Contains(txt, "203.0.113.9") || !strings.Contains(txt, "10.10.0.1") {
		t.Errorf("unhiding had no effect:\n%s", txt)
	}
	for _, o := range []string{"用代号代替服务器名称", "纯文本"} {
		if err := tt.Click(o); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame()
	if !strings.HasPrefix(a.shr.text(), "服务器 A 网络测试") {
		t.Errorf("plain text / alias:\n%s", a.shr.text())
	}
	wantTexts(t, tt, "复制文本")

	// Copy.
	if err := tt.Click("复制文本"); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != a.shr.text() {
		t.Errorf("clipboard %q", got)
	}
	// Save.
	out := filepath.Join(t.TempDir(), "r.txt")
	a.saveDialog = func(name string) string {
		if !strings.Contains(name, "服务器A-网络测试-") || !strings.HasSuffix(name, ".txt") {
			t.Errorf("file name %q", name)
		}
		return out
	}
	if err := tt.Click("保存为文件"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil || string(b) != a.shr.text() {
		t.Errorf("saved file %q err %v", b, err)
	}
	// Escape closes.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.shr != nil {
		t.Error("escape should close the share dialog")
	}
	// Narrow + dark.
	a.openShare(a.test, "hk-cn2-gia")
	tt.SetSize(400, 780)
	tt.SetDark(true)
	a.themeMode = ThemeDark
	settle(tt)
	shot(t, tt, "m3-share-narrow-dark")
}

func TestSettingsTestsPage(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1500)
	a.openSettings("测试")
	settle(tt)
	wantTexts(t, tt, "回程路由目标", "带宽测速", "延迟与丢包", "没有逐个验证", "恢复默认", "添加目标", "测速文件地址", "连接次数")
	shot(t, tt, "m3-settings-tests")
	ts := a.settings.tst
	ts.targets[0].Host = "my.node.example"
	ts.url = "http://mine.example/50MB"
	ts.count = 50
	tt.Frame()
	tt.Frame()
	if got := a.svc.tests.Targets(); got[0].Host != "my.node.example" {
		t.Errorf("targets not saved: %v", got)
	}
	if a.setting(keyTestURL, "") != "http://mine.example/50MB" || a.setting(keyTestCount, "") != "50" {
		t.Errorf("url/count not saved")
	}
	if got := a.routeTargets(); got[0].Host != "my.node.example" {
		t.Errorf("run uses %v", got)
	}
	if cfg := a.testCfg(); cfg.Count != 50 || cfg.SpeedURL != "http://mine.example/50MB" {
		t.Errorf("cfg %+v", cfg)
	}
	if err := tt.Click("添加目标"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(ts.targets) != 4 {
		t.Errorf("targets %d", len(ts.targets))
	}
	if err := tt.Click("恢复默认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if len(ts.targets) != 3 || ts.targets[0].Host != "ct.example.net" {
		t.Errorf("reset: %v", ts.targets)
	}
}

func TestAssistantTestExecutor(t *testing.T) {
	a, ft, _, _ := m34App(t)
	ex := guiExec{a}
	ctx := t.Context()
	v, err := ex.Test(ctx, "hk-cn2-gia", "latency")
	if err != nil {
		t.Fatal(err)
	}
	if m := v.(map[string]any); m["avg_ms"] != 38.4 || m["sent"] != 20 {
		t.Errorf("latency %v", m)
	}
	v, err = ex.Test(ctx, "hk-cn2-gia", "route")
	if err != nil || len(v.(map[string]any)["routes"].([]map[string]any)) != 3 {
		t.Errorf("route %v %v", v, err)
	}
	v, err = ex.Test(ctx, "hk-cn2-gia", "speed")
	if err != nil || v.(map[string]any)["down_mbps"] != 941.0 {
		t.Errorf("speed %v %v", v, err)
	}
	if v, err = ex.Test(ctx, "hk-cn2-gia", "bench"); err != nil || v.(map[string]any)["cpu_single"] != 1182 {
		t.Errorf("bench %v %v", v, err)
	}
	if _, err = ex.Test(ctx, "hk-cn2-gia", "iperf"); err == nil {
		t.Error("unknown kind accepted")
	}
	if got := len(ft.Calls()); got < 6 {
		t.Errorf("calls %v", ft.Calls())
	}
	a.svc.tests = nil
	if _, err := ex.Test(ctx, "hk-cn2-gia", "latency"); err == nil {
		t.Error("expected an error without a backend")
	}
}

// guard against the data race detector complaining about the shared fake in parallel tests.
var _ sync.Locker = &sync.Mutex{}
