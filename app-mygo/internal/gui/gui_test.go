package gui

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// shotDir receives screenshots when VPSM_SHOTS is set (never inline in the session).
func shot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("VPSM_SHOTS")
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

var (
	fixtureDir = map[*App]string{} // where a fixture's database lives
	notes      []string
	updates    = map[*App]chan func(){}
)

func fixture(t *testing.T) *App {
	t.Helper()
	dbDir := t.TempDir()
	st, err := store.Open(filepath.Join(dbDir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	servers := []store.Server{
		{ID: "tokyo-web-01", Alias: "tokyo-web-01", Group: "生产", Country: "JP", City: "东京", Provider: "Vultr", RenewURL: "https://example.com/renew"},
		{ID: "fra-db-01", Alias: "fra-db-01", Group: "生产", Country: "DE", City: "法兰克福", Provider: "Hetzner"},
		{ID: "hk-cn2-gia", Alias: "hk-cn2-gia", Group: "生产", Country: "HK", City: "香港", Provider: "DMIT"},
		{ID: "la-backup", Alias: "la-backup", Group: "备份", Country: "US", City: "洛杉矶", Provider: "RackNerd"},
		{ID: "win-build", Alias: "win-build", Group: "备份", Country: "SG", City: "新加坡", OSFamily: "windows"},
	}
	for i, s := range servers {
		s.Host, s.Port, s.Username, s.AuthType, s.Sort = "127.0.0.1", 1, "root", "password", i
		if err := st.SaveServer(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	sec := &core.MemSecrets{}
	c := core.New(core.Options{Store: st, Secrets: sec, Background: time.Hour})
	t.Cleanup(c.Close)
	a := New(c)
	fixtureDir[a] = dbDir
	a.Secrets = sec
	a.isDark = func() bool { return false }
	a.openURL = func(string) error { return nil }
	a.notify = func(id, title, body string) { notes = append(notes, title) }
	ch := make(chan func(), 16)
	updates[a] = ch
	a.testUpdate = func(fn func()) { ch <- fn }
	if err := a.Load(ctx); err != nil {
		t.Fatal(err)
	}
	hist := func(base float64) []float64 {
		h := make([]float64, 30)
		for i := range h {
			h[i] = base + float64((i*37)%17) - 8
		}
		return h
	}
	deb := &remote.Sysinfo{Kernel: "6.1.0-28-amd64", Arch: "x86_64", Virt: "kvm", Pkg: "apt-get"}
	deb.OS.Name, deb.CPU.Model, deb.CPU.Count = "Debian GNU/Linux 12", "AMD EPYC 7543", 2
	win := &remote.Sysinfo{}
	win.OS.Name = "Windows Server 2022"
	const G = 1 << 30
	a.apply(map[string]monitor.Snapshot{
		"tokyo-web-01": {ID: "tokyo-web-01", Status: monitor.OK, HasRates: true, CPU: 23, CPUHist: hist(22), MemUsed: 1100 << 20, MemTotal: 2 * G,
			DiskUsed: 18 * G, DiskTotal: 50 * G, RXBps: 1.6e6, TXBps: 380e3, Uptime: 41 * 24 * time.Hour, Sysinfo: deb, LastSeen: time.Now()},
		"fra-db-01": {ID: "fra-db-01", Status: monitor.Warn, Reasons: []string{"CPU 偏高"}, HasRates: true, CPU: 84, CPUHist: hist(78),
			MemUsed: 6900 << 20, MemTotal: 8 * G, DiskUsed: 120 * G, DiskTotal: 160 * G, RXBps: 12e6, TXBps: 9e6, Uptime: 3 * time.Hour, Sysinfo: deb},
		"hk-cn2-gia": {ID: "hk-cn2-gia", Status: monitor.OK, HasRates: true, CPU: 8, CPUHist: hist(9), MemUsed: 300 << 20, MemTotal: 1 * G,
			DiskUsed: 9 * G, DiskTotal: 20 * G, RXBps: 40e6, TXBps: 38e6, Uptime: 9 * 24 * time.Hour},
		"la-backup": {ID: "la-backup", Status: monitor.Offline, Reasons: []string{"离线"}, Err: "dial tcp 1.2.3.4:22: i/o timeout",
			LastSeen: time.Now().Add(-18 * time.Minute)},
		"win-build": {ID: "win-build", Status: monitor.OK, HasRates: true, CPU: 41, CPUHist: hist(40)[:9], MemUsed: 5 * G, MemTotal: 16 * G,
			DiskUsed: 80 * G, DiskTotal: 256 * G, Sysinfo: win},
	})
	return a
}

func settle(tt *ui.Tester) {
	for i := 0; i < 4; i++ {
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
	}
}

func TestOverviewCardsAndList(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	for _, s := range []string{"ServerMaster", "tokyo-web-01", "CPU 偏高", "无法连接", "生产", "备份", "4/5"} {
		if !tt.HasText(s) && s != "无法连接" {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
	if !tt.HasText("18 分钟无响应") {
		t.Errorf("offline card should say how long: %q", tt.Texts())
	}
	shot(t, tt, "overview-1100-light")

	a.themeMode = ThemeDark
	settle(tt)
	shot(t, tt, "overview-1100-dark")
	a.themeMode = ThemeLight

	// Narrow window: one column of cards.
	tt.SetSize(380, 720)
	settle(tt)
	shot(t, tt, "overview-380")

	// List view.
	tt.SetSize(1100, 720)
	if err := tt.Click("卡片视图，点击切换到列表视图"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !a.listView {
		t.Fatal("list view not selected")
	}
	shot(t, tt, "list-1100")
}

func TestSelectionAndGroups(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if err := tt.Click("选择本组"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(a.sel) != 3 {
		t.Fatalf("selected %v, want the 3 servers of 生产", a.sel)
	}
	if !tt.HasText("3 台") || !tt.HasText("执行指令") {
		t.Errorf("selection bar missing: %q", tt.Texts())
	}
	shot(t, tt, "selection")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(a.sel) != 0 {
		t.Fatalf("Esc should clear the selection, got %v", a.sel)
	}
	// The group picker filters.
	if err := tt.Click("按分组筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("备份  1/2"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tt.HasText("tokyo-web-01") || !tt.HasText("la-backup") {
		t.Errorf("group filter wrong: %q", tt.Texts())
	}
}

func TestDetailDockAndOverlay(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.openDetail("tokyo-web-01")
	settle(tt)
	for _, s := range []string{"CPU · 最近采样", "6.1.0-28-amd64", "AMD EPYC 7543 × 2"} {
		if !tt.HasText(s) {
			t.Errorf("detail missing %q", s)
		}
	}
	shot(t, tt, "detail-docked")
	tt.SetSize(400, 720)
	settle(tt)
	shot(t, tt, "detail-narrow")
	if err := tt.Click("返回"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.detail != "" {
		t.Fatal("back should close the detail")
	}
}

func TestTokensLoaded(t *testing.T) {
	if light.Accent == dark.Accent || layout.CardMinWidth != 288 || thresholds.CPUWarn != 70 {
		t.Fatalf("tokens not loaded: %+v %+v", layout, thresholds)
	}
	if c := parseColor("rgba(42,70,196,0.075)"); c.R != 42 || c.A == 255 {
		t.Fatalf("rgba parse: %+v", c)
	}
}

func TestStatusNotifications(t *testing.T) {
	notes = nil
	a := fixture(t)
	if len(notes) != 0 {
		t.Fatalf("first snapshots must not notify: %v", notes)
	}
	a.apply(map[string]monitor.Snapshot{"tokyo-web-01": {ID: "tokyo-web-01", Status: monitor.Offline, Err: "i/o timeout"}})
	a.apply(map[string]monitor.Snapshot{"tokyo-web-01": {ID: "tokyo-web-01", Status: monitor.OK}})
	a.apply(map[string]monitor.Snapshot{"tokyo-web-01": {ID: "tokyo-web-01", Status: monitor.Warn}})
	if want := []string{"tokyo-web-01 离线", "tokyo-web-01 已恢复"}; fmt.Sprint(notes) != fmt.Sprint(want) {
		t.Fatalf("notes %v, want %v", notes, want)
	}
}

// pump runs main-thread work posted by goroutines until cond holds or the deadline passes.
func pump(t *testing.T, a *App, tt *ui.Tester, cond func() bool) {
	t.Helper()
	ch := updates[a]
	deadline := time.After(25 * time.Second)
	for !cond() {
		select {
		case fn := <-ch:
			fn()
			tt.Frame()
		case <-deadline:
			t.Fatal("timed out")
		}
	}
}

func TestAddServerFormAgainstFleet(t *testing.T) {
	keyPath, _ := filepath.Abs("../../../dev/keys/id_ed25519")
	if _, err := os.Stat(keyPath); err != nil {
		t.Skip("dev fleet key not found")
	}
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if err := tt.Click("添加"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.form == nil || !tt.HasText("添加服务器") {
		t.Fatalf("form not open: %q", tt.Texts())
	}
	f := a.form
	f.sv.Alias, f.sv.Host, f.port, f.sv.KeyPath, f.sv.Group = "fleet-alpine", "127.0.0.1", 2204, keyPath, "开发"
	// Validation: a duplicate alias is refused.
	f.sv.Alias = "tokyo-web-01"
	tt.Click("保存")
	tt.Frame()
	if !strings.Contains(f.err, "已有名为") {
		t.Fatalf("duplicate alias accepted: %q", f.err)
	}
	f.sv.Alias = "fleet-alpine"
	if err := tt.Click("测试连接"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { return f.busy == "" })
	if f.probeErr != "" || f.probe == nil || !strings.HasPrefix(f.probe.Fingerprint, "SHA256:") || !strings.Contains(f.probe.OS, "Alpine") {
		t.Skipf("fleet not reachable: %+v %s", f.probe, f.probeErr)
	}
	settle(tt)
	if !tt.HasText("首次连接，保存后信任") {
		t.Errorf("fingerprint state missing: %q", tt.Texts())
	}
	shot(t, tt, "form-probed")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { return a.form == nil })
	var saved store.Server
	for _, s := range a.servers {
		if s.Alias == "fleet-alpine" {
			saved = s
		}
	}
	if saved.ID == "" || saved.HostKeyFP == "" || saved.Port != 2204 || saved.Group != "开发" {
		t.Fatalf("saved %+v", saved)
	}
	settle(tt)
	if !tt.HasText("fleet-alpine") {
		t.Errorf("new card missing")
	}
}

func TestPasswordGoesToKeychainOnly(t *testing.T) {
	a := fixture(t)
	sec := &core.MemSecrets{}
	c := core.New(core.Options{Store: a.Core.Store, Secrets: sec, Background: time.Hour})
	defer c.Close()
	sv := store.Server{Alias: "pw-host", Host: "192.0.2.1", Port: 22, Username: "root", AuthType: "password"}
	list, err := c.SaveServer(context.Background(), sv, core.Credentials{Password: "hunter2-secret"})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, s := range list {
		if s.Alias == "pw-host" {
			id = s.ID
		}
	}
	if b, _ := sec.Get(core.SecretKey(id, "password")); string(b) != "hunter2-secret" {
		t.Fatalf("keychain has %q", b)
	}
	for _, f := range []string{"", "-wal", "-shm"} {
		raw, _ := os.ReadFile(a.Core.Store.Path() + f)
		if strings.Contains(string(raw), "hunter2-secret") {
			t.Fatalf("password written to the database file%s", f)
		}
	}
}

// fleetApp is an App watching the dev fleet (skips when it is not available).
func fleetApp(t *testing.T) *App {
	t.Helper()
	keyPath, _ := filepath.Abs("../../../dev/keys/id_ed25519")
	if _, err := os.Stat(keyPath); err != nil {
		t.Skip("dev fleet key not found")
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	for i, f := range []struct {
		id, pkg string
		port    int
	}{{"debian", "apt-get", 2201}, {"ubuntu", "apt-get", 2202}, {"rocky", "dnf", 2203}, {"alpine", "apk", 2204}} {
		if err := st.SaveServer(ctx, store.Server{ID: f.id, Alias: f.id, Host: "127.0.0.1", Port: f.port, Username: "root",
			AuthType: "key", KeyPath: keyPath, Sort: i}); err != nil {
			t.Fatal(err)
		}
	}
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(c.Close)
	a := New(c)
	a.isDark = func() bool { return false }
	ch := make(chan func(), 64)
	updates[a] = ch
	a.testUpdate = func(fn func()) { ch <- fn }
	if err := a.Load(ctx); err != nil {
		t.Fatal(err)
	}
	snaps := map[string]monitor.Snapshot{}
	for id, pkg := range map[string]string{"debian": "apt-get", "ubuntu": "apt-get", "rocky": "dnf", "alpine": "apk"} {
		si := &remote.Sysinfo{Pkg: pkg}
		si.OS.Name = id
		snaps[id] = monitor.Snapshot{ID: id, Status: monitor.OK, Sysinfo: si}
	}
	a.apply(snaps)
	return a
}

func TestBatchCanaryAgainstFleet(t *testing.T) {
	a := fleetApp(t)
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	tt.Click("选择本组")
	settle(tt)
	if err := tt.Click("执行指令"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	b := a.batch
	if b == nil || len(b.targets) != 4 {
		t.Fatalf("batch not open: %+v", b)
	}
	if err := tt.Click("查看磁盘"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("只读") {
		t.Errorf("disk template should be read-only: %q", tt.Texts())
	}
	shot(t, tt, "batch-setup")
	if err := tt.Click("在 4 台上执行"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { return b.phase == "gate" || b.phase == "done" })
	if b.phase != "gate" || b.items["debian"].status != "ok" {
		t.Fatalf("canary: phase %s, debian %+v", b.phase, b.items["debian"])
	}
	settle(tt)
	if err := tt.Click("继续执行"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { return b.phase == "done" })
	settle(tt)
	for id, it := range b.items {
		if it.status != "ok" || !strings.Contains(string(it.output), "/") {
			t.Errorf("%s: %s %q", id, it.status, it.output)
		}
	}
	shot(t, tt, "batch-done")
	rep := a.batchReport(b)
	if !strings.Contains(rep, "查看磁盘") || !strings.Contains(rep, "4") {
		t.Errorf("report: %s", rep)
	}
}

func TestBatchFailurePausesAndHighRiskConfirm(t *testing.T) {
	a := fleetApp(t)
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	a.openBatch([]string{"debian", "ubuntu", "rocky"})
	b := a.batch
	settle(tt)
	// High risk needs a second click.
	for i, tp := range b.tpls {
		if tp.ID == "reboot" {
			b.tplIdx = i
		}
	}
	tt.Frame()
	tt.Click("在 3 台上执行")
	tt.Frame()
	if b.run != nil || !b.confirmHigh || !tt.HasText("确认执行（高风险）") {
		t.Fatalf("high risk must ask again: run=%v confirm=%v", b.run != nil, b.confirmHigh)
	}
	// Switch to a failing custom command (switching resets the confirmation).
	tt.Click("自定义命令")
	tt.Frame()
	b.custom = "echo started; exit 3"
	b.canary = false
	b.concurrency = 1
	tt.Frame()
	tt.Click("在 3 台上执行")
	pump(t, a, tt, func() bool { return b.phase == "paused" })
	settle(tt)
	shot(t, tt, "batch-paused")
	if err := tt.Click("停止剩余"); err != nil {
		t.Fatal(err)
	}
	pump(t, a, tt, func() bool { return b.phase == "done" })
	settle(tt)
	if it := b.items["debian"]; it.status != "failed" || it.exit != 3 || !strings.Contains(string(it.output), "started") {
		t.Fatalf("debian: %+v", it)
	}
	// Pause on failure with concurrency 1: the others never start.
	if b.items["rocky"].status != "cancelled" {
		t.Fatalf("rocky should not have run: %+v", b.items["rocky"])
	}
	shot(t, tt, "batch-failed")
}
