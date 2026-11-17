package gui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/geoip"
	"github.com/vpsmaster/app-mygo/internal/i18n"
)

func hasPrefixText(tt *ui.Tester, prefix string) bool {
	for _, s := range tt.Texts() {
		if strings.Contains(s, prefix) {
			return true
		}
	}
	return false
}

func openCardMenu(t *testing.T, tt *ui.Tester) []string {
	t.Helper()
	if err := tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return tt.Menu()
}

func containsItem(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// The "…" menu offers to install the service where it is not, and its log and submenu where it is.
func TestAgentMenuFollowsState(t *testing.T) {
	a, fa := agentApp(t)
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	m := openCardMenu(t, tt)
	if !containsItem(m, "安装主机监控服务…") || containsItem(m, "历史运行日志") || containsItem(m, "主机监控服务") {
		t.Fatalf("not installed: %q", m)
	}
	tt.CloseMenu()

	fa.install("tokyo-web-01", agent.State{Scheduler: "systemd", LastSample: time.Now().Add(-3 * time.Minute)})
	a.refreshAgentStates()
	settle(tt)
	m = openCardMenu(t, tt)
	if containsItem(m, "安装主机监控服务…") || !containsItem(m, "历史运行日志") || !containsItem(m, "主机监控服务") {
		t.Fatalf("installed: %q", m)
	}
	// Up to date: the upgrade item is there but cannot be chosen.
	if err := tt.ChooseMenuItem("主机监控服务", "升级…"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("upgrade chosen while up to date: %v", err)
	}
	tt.CloseMenu()

	fa.install("tokyo-web-01", agent.State{Scheduler: "systemd", Outdated: true})
	a.refreshAgentStates()
	settle(tt)
	openCardMenu(t, tt)
	if err := tt.ChooseMenuItem("主机监控服务", "升级…"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.agt.dlg == nil || a.agt.dlg.kind != "upgrade" {
		t.Fatalf("dialog %+v", a.agt.dlg)
	}
	if !tt.HasText("升级主机监控服务") {
		t.Fatalf("no upgrade window: %q", tt.Texts())
	}
}

// Install: the confirmation lists what will be created and probed; confirming calls the Core in the background and the
// result opens in the result window; a failure shows the error log.
func TestAgentInstallConfirmAndResult(t *testing.T) {
	a, fa := agentApp(t)
	fa.global.CustomTargets = []string{"db.example.com"}
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	openCardMenu(t, tt)
	if err := tt.ChooseMenuItem("安装主机监控服务…"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	for _, s := range []string{"将创建", "/usr/local/lib/vpsmaster/agent.sh", "占用估算", "将探测的目标", "8.8.8.8", "db.example.com", "需要的权限"} {
		if !hasPrefixText(tt, s) {
			t.Errorf("confirmation lacks %q: %q", s, tt.Texts())
		}
	}
	if !hasPrefixText(tt, "会向这些地址发少量 ping") && !hasPrefixText(tt, "安装后会向这些地址发少量 ping") {
		t.Errorf("no ping notice: %q", tt.Texts())
	}
	shot(t, tt, "agent-install-confirm")
	if len(fa.installs) != 0 {
		t.Fatal("installed before confirming")
	}
	if err := tt.Click("安装"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "result window", func() bool { return a.result != nil })
	settle(tt)
	if len(fa.installs) != 1 || fa.installs[0][0] != "tokyo-web-01" {
		t.Fatalf("installs %v", fa.installs)
	}
	if a.agt.dlg != nil || !a.agentState("tokyo-web-01").Installed {
		t.Fatalf("dialog %v, state %+v", a.agt.dlg, a.agentState("tokyo-web-01"))
	}
	if !tt.HasText("已安装") || !tt.HasText("systemd") {
		t.Errorf("result lacks facts: %q", tt.Texts())
	}
	shot(t, tt, "agent-install-result")

	// A failure: the error and its log.
	a.result = nil
	fa.failOps = true
	a.openAgentDialog("install", []string{"fra-db-01"})
	settle(tt)
	if err := tt.Click("安装"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "failure result", func() bool { return a.result != nil })
	settle(tt)
	if !tt.HasText("失败") || !tt.HasText("sudo: a password is required") || !tt.HasText("错误日志") {
		t.Errorf("failure not shown: %q", tt.Texts())
	}
	shot(t, tt, "agent-install-failed")
}

// Uninstall asks twice, and deleting the data is an option that defaults to off.
func TestAgentUninstallAsksTwice(t *testing.T) {
	a, fa := agentApp(t)
	fa.install("tokyo-web-01", agent.State{Scheduler: "systemd"})
	a.refreshAgentStates()
	tt := ui.NewTester(a.View, 1100, 760)
	settle(tt)
	openCardMenu(t, tt)
	if err := tt.ChooseMenuItem("主机监控服务", "卸载…"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.agt.dlg == nil || a.agt.dlg.deleteData {
		t.Fatalf("dialog %+v", a.agt.dlg)
	}
	a.agt.dlg.deleteData = true
	settle(tt)
	if !tt.HasText("主机上的流量、系统采样和事件记录会被删除，无法恢复。") {
		t.Errorf("no warning about the data: %q", tt.Texts())
	}
	if err := tt.Click("卸载"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(fa.uninstalls) != 0 || !tt.HasText("确认卸载") {
		t.Fatalf("the first click already uninstalled: %v / %q", fa.uninstalls, tt.Texts())
	}
	shot(t, tt, "agent-uninstall-armed")
	if err := tt.Click("确认卸载"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "uninstalled", func() bool { return a.result != nil })
	if len(fa.uninstalls) != 1 || !fa.uninstalls[0].data || fa.uninstalls[0].ids[0] != "tokyo-web-01" {
		t.Fatalf("uninstalls %+v", fa.uninstalls)
	}
	if a.agentState("tokyo-web-01").Installed {
		t.Error("state still says installed")
	}
}

// The strip in the detail's traffic card shows where traffic is estimated from the counters, and only there.
func TestAgentTrafficHint(t *testing.T) {
	a, fa := agentApp(t)
	tt := ui.NewTester(a.View, 1100, 1300)
	hint := "未安装主机监控服务：流量由网卡计数估算"
	a.openDetail("tokyo-web-01") // counters
	settle(tt)
	if !hasPrefixText(tt, hint) || !tt.HasText("安装") {
		t.Fatalf("counters, no service: no hint in %q", tt.Texts())
	}
	shot(t, tt, "agent-hint")
	// The button is the same action as the menu item.
	if err := tt.Click("安装"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.agt.dlg == nil || a.agt.dlg.kind != "install" || a.agt.dlg.ids[0] != "tokyo-web-01" {
		t.Fatalf("dialog %+v", a.agt.dlg)
	}
	a.agt.dlg = nil

	// With the service installed, or with traffic from the service, there is no hint.
	fa.install("tokyo-web-01", agent.State{})
	a.refreshAgentStates()
	settle(tt)
	if hasPrefixText(tt, hint) {
		t.Error("hint although the service is installed")
	}
	// vnstat: no hint.
	a.closeDetail()
	a.openDetail("hk-cn2-gia")
	settle(tt)
	if hasPrefixText(tt, hint) || !tt.HasText("来源 vnstat") {
		t.Errorf("vnstat host: %q", tt.Texts())
	}
	// The service as the traffic source says so.
	a.svc.traffic.(*fakeTraffic).info["fra-db-01"] = trafficInfo{Used: 5 * gbyte, Source: "agent", Start: time.Now().AddDate(0, -1, 0), End: time.Now().AddDate(0, 1, 0), Mode: "both"}
	a.refreshTraffic()
	a.closeDetail()
	a.openDetail("fra-db-01")
	settle(tt)
	if hasPrefixText(tt, hint) || !tt.HasText("来源 主机监控服务") {
		t.Errorf("agent source: %q", tt.Texts())
	}
	// Tooltips on cards and rows carry the short sentence for hosts that need it.
	if tip := a.agentTipSuffix("la-backup", trafficInfo{Source: "counters"}); !strings.Contains(tip, "未安装主机监控服务") {
		t.Errorf("tip %q", tip)
	}
	if tip := a.agentTipSuffix("hk-cn2-gia", trafficInfo{Source: "vnstat"}); tip != "" {
		t.Errorf("vnstat tip %q", tip)
	}
	if tip := a.agentTipSuffix("tokyo-web-01", trafficInfo{Source: "counters"}); tip != "" {
		t.Errorf("installed tip %q", tip)
	}
}

// The settings page saves what is edited and reads it back; targets are checked.
func TestAgentSettingsPage(t *testing.T) {
	a, fa := agentApp(t)
	fa.install("tokyo-web-01", agent.State{})
	fa.install("fra-db-01", agent.State{})
	a.refreshAgentStates()
	a.openSettings("主机监控")
	tt := ui.NewTester(a.View, 1100, 2600)
	settle(tt)
	for _, s := range []string{"联网检查", "路由检查", "系统采样", "阈值告警", "下发到主机", "前往「监控与告警」"} {
		if !tt.HasText(s) {
			t.Errorf("page lacks %q: %q", s, tt.Texts())
		}
	}
	f := a.settings.agf
	if f == nil || f.routeCycle != 720 || f.netInterval != 60 {
		t.Fatalf("form %+v", f)
	}
	shot(t, tt, "agent-settings-light")

	f.inCustom = "db.example.com"
	f.add(&f.custom, &f.inCustom, maxCustomTargets)
	f.inCustom = "bad target!"
	f.add(&f.custom, &f.inCustom, maxCustomTargets)
	if f.err == "" || len(f.custom) != 1 {
		t.Fatalf("invalid target accepted: %v %q", f.custom, f.err)
	}
	f.inCustom = "ok.example"
	f.add(&f.custom, &f.inCustom, maxCustomTargets)
	f.routeCycle, f.netInterval, f.sysMin = 60, 300, 10
	f.internet = []string{"1.1.1.1"}
	for _, r := range []string{"a.example", "b.example", "c.example", "d.example"} {
		f.inRoute = r
		f.add(&f.route, &f.inRoute, maxRouteTargets)
	}
	f.inRoute = "toomany.example"
	f.add(&f.route, &f.inRoute, maxRouteTargets)
	if len(f.route) != 5 || !strings.Contains(f.err, "最多 5") {
		t.Fatalf("route targets %v, err %q", f.route, f.err)
	}
	settle(tt)
	got := fa.globalCfg()
	if len(got.CustomTargets) != 2 || got.CustomTargets[0] != "db.example.com" || got.RouteIntervalMin != 60 || got.NetIntervalS != 300 ||
		got.SysIntervalS != 600 || len(got.InternetTargets) != 1 || len(got.RouteTargets) != 5 {
		t.Fatalf("saved %+v", got)
	}
	if got.ThCPU != a.th.CPU || got.ThMem != a.th.Mem || got.ThDisk != a.th.Disk {
		t.Errorf("thresholds are not the monitoring page's: %+v vs %+v", got, a.th)
	}
	// Reading it back: a new page shows what was saved, and the hosts are marked pending.
	a.settings.agf = nil
	settle(tt)
	if g := a.settings.agf; g == nil || g.routeCycle != 60 || len(g.custom) != 2 {
		t.Fatalf("reloaded form %+v", g)
	}
	if !hasPrefixText(tt, "2 台的配置待同步") && !hasPrefixText(tt, "其中 2 台的配置待同步") {
		t.Errorf("pending hosts not shown: %q", tt.Texts())
	}
	// Apply to all: the confirmation, then the call with both hosts.
	if err := tt.Click("应用到所有已安装的主机"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.agt.dlg == nil || a.agt.dlg.kind != "push" || len(a.agt.dlg.ids) != 2 {
		t.Fatalf("dialog %+v", a.agt.dlg)
	}
	if err := tt.Click("下发"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "pushed", func() bool { return a.result != nil })
	if len(fa.pushes) != 1 || len(fa.pushes[0]) != 2 {
		t.Fatalf("pushes %v", fa.pushes)
	}
	// The jump to the monitoring page.
	a.result = nil
	settle(tt)
	if err := tt.Click("前往「监控与告警」"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("告警阈值") {
		t.Errorf("did not jump to the monitoring page: %q", tt.Texts())
	}

	// A failing save is shown, not lost.
	a.openSettings("主机监控")
	settle(tt)
	fa.setErr = fmt.Errorf("disk full")
	a.settings.agf.routeCycle = 1440
	settle(tt)
	if !tt.HasText("disk full") {
		t.Errorf("save error not shown: %q", tt.Texts())
	}
}

// One host's own configuration: edit, save, restore the default.
func TestAgentHostConfigOverride(t *testing.T) {
	a, fa := agentApp(t)
	fa.install("tokyo-web-01", agent.State{})
	a.refreshAgentStates()
	tt := ui.NewTester(a.View, 1100, 900)
	settle(tt)
	openCardMenu(t, tt)
	if err := tt.ChooseMenuItem("主机监控服务", "配置…"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	d := a.agt.dlg
	if d == nil || d.kind != "config" || d.form.override {
		t.Fatalf("dialog %+v", d)
	}
	shot(t, tt, "agent-host-config")
	d.form.routeCycle = 60
	d.form.custom = []string{"gw.local"}
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.agt.dlg != nil {
		t.Fatal("dialog still open after saving")
	}
	cfg, ov, _ := fa.AgentConfig(context.Background(), "tokyo-web-01")
	if !ov || cfg.RouteIntervalMin != 60 || len(cfg.CustomTargets) != 1 {
		t.Fatalf("override %+v %v", cfg, ov)
	}
	if g := fa.globalCfg(); g.RouteIntervalMin != 720 {
		t.Errorf("the global configuration changed: %+v", g)
	}
	a.openAgentDialog("config", []string{"tokyo-web-01"})
	settle(tt)
	if !a.agt.dlg.form.override || !tt.HasText("恢复默认") {
		t.Fatalf("override not shown: %q", tt.Texts())
	}
	if err := tt.Click("恢复默认"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if _, ov, _ := fa.AgentConfig(context.Background(), "tokyo-web-01"); ov || a.agt.dlg.form.routeCycle != 720 {
		t.Errorf("default not restored: %v %+v", ov, a.agt.dlg.form)
	}
	// Save and send goes straight to the push.
	a.agt.dlg.form.routeCycle = 360
	if err := tt.Click("保存并下发"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "push result", func() bool { return a.result != nil })
	if len(fa.pushes) != 1 || fa.pushes[0][0] != "tokyo-web-01" {
		t.Fatalf("pushes %v", fa.pushes)
	}
}

// ---- the history ----

func logFixture(t *testing.T) (*App, *fakeAgent, *ui.Tester) {
	a, fa := agentApp(t)
	fa.install("tokyo-web-01", agent.State{Scheduler: "systemd", LastSample: time.Now().Add(-2 * time.Minute)})
	now := time.Now()
	fa.ov = agent.Overview{Recorded: 10*24*time.Hour + 3*time.Hour, Availability: 0.9982, Outages: 2, OutageSec: 840, RouteChanges: 1, Alerts: 3, Boots: 1}
	hop := func(n int, ip string, rtt float64) map[string]any {
		if ip == "*" {
			return map[string]any{"n": n, "ip": ip}
		}
		return map[string]any{"n": n, "ip": ip, "rtt": rtt}
	}
	old := []map[string]any{hop(1, "10.0.0.1", 0.8), hop(2, "203.0.113.1", 3.1), hop(3, "*", 0), hop(4, "1.1.1.1", 12.5)}
	nw := []map[string]any{hop(1, "10.0.0.1", 0.9), hop(2, "198.51.100.9", 4.2), hop(3, "198.51.100.77", 8.8), hop(4, "192.0.2.50", 11), hop(5, "1.1.1.1", 13.4)}
	started := now.Add(-3 * time.Hour).Unix()
	fa.events = []agent.Event{
		ev(30*time.Minute, agent.EvThresholdStart, "cpu", agent.LevelWarn, "cpu above threshold", map[string]any{"value": 93.2, "threshold": 85}),
		ev(20*time.Minute, agent.EvThresholdEnd, "cpu", agent.LevelInfo, "cpu back", map[string]any{"peak": 97.0, "duration_s": 600, "threshold": 85}),
		ev(2*time.Hour, agent.EvRouteChange, "1.1.1.1", agent.LevelWarn, "route changed", map[string]any{"hops": nw, "reached": true, "old": old, "old_reached": true,
			"changes": []map[string]any{{"hop": 2, "from": "203.0.113.1", "to": "198.51.100.9"}, {"hop": 3, "from": "*", "to": "198.51.100.77"}, {"hop": 4, "from": "1.1.1.1", "to": "192.0.2.50"}},
			"old_len": 4, "new_len": 5, "flaps": 0}),
		ev(3*time.Hour-2*time.Minute, agent.EvNetDown, "internet", agent.LevelCritical, "internet unreachable", map[string]any{"started": started,
			"targets": map[string]string{"1.1.1.1": "timeout", "8.8.8.8": "timeout", "223.5.5.5": "dns_fail"}, "tool": "ping"}),
		ev(2*time.Hour+48*time.Minute, agent.EvNetUp, "internet", agent.LevelInfo, "internet back", map[string]any{"started": started, "duration_s": 720}),
		ev(26*time.Hour, agent.EvBoot, "-", agent.LevelInfo, "boot", map[string]any{"prev_uptime_s": 86400 * 12, "gap_s": 90, "unclean": true}),
		ev(27*time.Hour, agent.EvRouteBaseline, "1.1.1.1", agent.LevelInfo, "baseline", map[string]any{"hops": old, "reached": true}),
	}
	fa.samples = nil
	for i := 0; i < 60; i++ {
		ts := now.Add(-time.Duration(60-i) * 5 * time.Minute)
		cpu := 30.0
		if d := now.Sub(ts); d > 18*time.Minute && d < 40*time.Minute {
			cpu = 92
		}
		fa.samples = append(fa.samples, agent.SysPoint{TS: ts, CPU: cpu, Load: 0.5, Mem: 40, Disk: 50})
	}
	a.refreshAgentStates()
	a.geoLookup = func(ctx context.Context, host string) (geoip.Info, error) {
		return map[string]geoip.Info{"198.51.100.9": {Country: "JP", City: "东京"}, "203.0.113.1": {Country: "US", City: "洛杉矶"}}[host], nil
	}
	tt := ui.NewTester(a.View, 1400, 2400)
	settle(tt)
	return a, fa, tt
}

func TestAgentLogShowsCacheThenSyncs(t *testing.T) {
	a, fa := agentApp(t)
	fa.install("tokyo-web-01", agent.State{Scheduler: "systemd", LastSync: time.Now().Add(-time.Hour)})
	fa.events = []agent.Event{ev(time.Hour, agent.EvNetDown, "internet", agent.LevelCritical, "x", map[string]any{"targets": map[string]string{"1.1.1.1": "timeout"}})}
	fa.syncGate = make(chan struct{})
	tt := ui.NewTester(a.View, 1400, 900)
	settle(tt)
	a.openAgentLog("tokyo-web-01")
	settle(tt)
	// The cache is there at once, the sync is running and said so.
	if !tt.HasText("历史运行日志") || !hasPrefixText(tt, "互联网中断") || !tt.HasText("同步中…") {
		t.Fatalf("texts %q", tt.Texts())
	}
	fa.mu.Lock()
	n := len(fa.syncs)
	fa.mu.Unlock()
	if n != 1 {
		t.Fatalf("syncs %d", n)
	}
	// What the sync brings shows when it is over.
	fa.mu.Lock()
	fa.events = append(fa.events, ev(5*time.Minute, agent.EvRouteChange, "8.8.8.8", agent.LevelWarn, "r", map[string]any{"old_len": 5, "new_len": 6}))
	fa.mu.Unlock()
	close(fa.syncGate)
	pumpUntil(t, a, tt, "sync done", func() bool { return !a.agt.log.syncing })
	settle(tt)
	if !hasPrefixText(tt, "到 8.8.8.8 的路径变了（5 跳 → 6 跳）") || tt.HasText("同步中…") {
		t.Errorf("after the sync: %q", tt.Texts())
	}
	// Fresh cache: no new sync on opening; the button syncs again.
	a.agt.log = nil
	a.openAgentLog("tokyo-web-01")
	settle(tt)
	fa.mu.Lock()
	n = len(fa.syncs)
	fa.mu.Unlock()
	if n != 1 {
		t.Errorf("synced again within five minutes: %d", n)
	}
	fa.syncGate = nil
	if err := tt.Click("重新同步"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "second sync", func() bool { fa.mu.Lock(); defer fa.mu.Unlock(); return len(fa.syncs) == 2 })
}

func TestAgentLogTimelineFiltersAndDetails(t *testing.T) {
	a, fa, tt := logFixture(t)
	a.openAgentLog("tokyo-web-01")
	settle(tt)
	for _, s := range []string{"安装时间", "99.82%", "2 次 · 14 分钟", "CPU 超过 85%（达到 93%）", "到 1.1.1.1 的路径变了（4 跳 → 5 跳）", "互联网中断（3 个检查目标都不通）"} {
		if !hasPrefixText(tt, s) {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
	// Information level is folded away, and "显示全部" brings it.
	if hasPrefixText(tt, "互联网恢复") || hasPrefixText(tt, "主机重启") || hasPrefixText(tt, "记录了到") {
		t.Errorf("information level shown by default: %q", tt.Texts())
	}
	// The fixture's events are minutes to hours before now: shortly after midnight they all fall on yesterday.
	if !hasPrefixText(tt, "今天 · ") && !hasPrefixText(tt, "昨天 · ") {
		t.Errorf("no day heading: %q", tt.Texts())
	}
	shot(t, tt, "agent-log-light")
	// The alert shows how long it lasted (its end is found among the information-level events).
	if !hasPrefixText(tt, "10 分钟") {
		t.Errorf("alert duration missing: %q", tt.Texts())
	}

	if err := tt.Click("显示全部"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	for _, s := range []string{"互联网恢复（中断了 12 分钟）", "主机重启（疑似异常重启）", "记录了到 1.1.1.1 的初始路径（4 跳）", "CPU 回落（峰值 97%，持续 10 分钟）"} {
		if !hasPrefixText(tt, s) {
			t.Errorf("show all lacks %q: %q", s, tt.Texts())
		}
	}
	if fa.lastQuery().MinLevel != "" {
		t.Errorf("query %+v", fa.lastQuery())
	}
	if err := tt.Click("显示全部"); err != nil {
		t.Fatal(err)
	}

	// The kind filters and the range send their own queries.
	if err := tt.Click("网络中断"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if hasPrefixText(tt, "CPU 超过") || hasPrefixText(tt, "到 1.1.1.1 的路径") || !hasPrefixText(tt, "互联网中断（") {
		t.Errorf("outage filter: %q", tt.Texts())
	}
	if err := tt.Click("路由变化"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if hasPrefixText(tt, "互联网中断（") || !hasPrefixText(tt, "到 1.1.1.1 的路径变了") {
		t.Errorf("route filter: %q", tt.Texts())
	}
	if err := tt.Click("24 小时"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if q := fa.lastQuery(); time.Since(q.Since) > 25*time.Hour || time.Since(q.Since) < 23*time.Hour {
		t.Errorf("24 hours: since %v", q.Since)
	}
	if err := tt.Click("安装以来"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if q := fa.lastQuery(); !q.Since.Equal(a.agentState("tokyo-web-01").InstalledAt) {
		t.Errorf("since install: %v", q.Since)
	}
	if err := tt.Click("全部"); err != nil {
		t.Fatal(err)
	}
	// Search.
	a.agt.log.search = "223.5.5.5"
	settle(tt)
	if q := fa.lastQuery(); q.Text != "223.5.5.5" || hasPrefixText(tt, "CPU 超过") {
		t.Errorf("search: %+v %q", q, tt.Texts())
	}
	a.agt.log.search = "没有这个词"
	settle(tt)
	if !tt.HasText("这段时间没有告警、网络中断或路由变化") {
		t.Errorf("empty state: %q", tt.Texts())
	}
}

func TestAgentLogExpandedEntries(t *testing.T) {
	a, _, tt := logFixture(t)
	a.openAgentLog("tokyo-web-01")
	settle(tt)
	p := a.agt.log

	// Route change: both paths hop by hop, the changed hops, where the new nodes are, and the explanation.
	var route, outage, alert string
	for _, e := range p.events {
		switch e.Kind {
		case agent.EvRouteChange:
			route = eventKey(e)
		case agent.EvNetDown:
			outage = eventKey(e)
		case agent.EvThresholdStart:
			alert = eventKey(e)
		}
	}
	if err := tt.Click("到 1.1.1.1 的路径变了（4 跳 → 5 跳）"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "places of the hops", func() bool { return p.geo["198.51.100.9"] != "" && p.geo["203.0.113.1"] != "" })
	settle(tt)
	if !p.expanded[route] {
		t.Fatal("route entry not open")
	}
	for _, s := range []string{"变化前", "变化后", "203.0.113.1", "198.51.100.9", "198.51.100.77", "192.0.2.50", "JP 东京", "US 洛杉矶", "4.2 ms"} {
		if !hasPrefixText(tt, s) {
			t.Errorf("route table lacks %q: %q", s, tt.Texts())
		}
	}
	want := "第 2 跳 203.0.113.1 → 198.51.100.9；第 3 跳 无响应 → 198.51.100.77；第 4 跳 1.1.1.1 → 192.0.2.50；跳数 4 → 5；目标仍可达。"
	if !tt.HasText(want) {
		t.Errorf("explanation %q not in %q", want, tt.Texts())
	}
	shot(t, tt, "agent-log-route")

	// Outage: start, recovery, duration and the reason of each target.
	if err := tt.Click("互联网中断（3 个检查目标都不通）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !p.expanded[outage] {
		t.Fatal("outage entry not open")
	}
	for _, s := range []string{"开始", "恢复", "12 分钟", "超时，没有回应", "域名解析失败", "223.5.5.5"} {
		if !hasPrefixText(tt, s) {
			t.Errorf("outage lacks %q: %q", s, tt.Texts())
		}
	}
	// Alert: the numbers, and the curve is there (the cache holds samples of that time).
	if err := tt.Click("CPU 超过 85%（达到 93%）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !p.expanded[alert] || !p.samplesLoaded {
		t.Fatal("alert entry not open or samples not loaded")
	}
	for _, s := range []string{"指标", "阈值", "峰值", "97%"} {
		if !hasPrefixText(tt, s) {
			t.Errorf("alert lacks %q: %q", s, tt.Texts())
		}
	}
	if _, ok := tt.Find("缓存里没有这段时间的采样，画不出曲线。"); ok {
		t.Error("no curve although there are samples")
	}
	shot(t, tt, "agent-log-expanded")
	// Folding again.
	if err := tt.Click("互联网中断（3 个检查目标都不通）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if p.expanded[outage] {
		t.Error("outage entry did not fold")
	}
	// Reboot, under "显示全部".
	if err := tt.Click("显示全部"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click("主机重启（疑似异常重启）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	for _, s := range []string{"上次运行了", "12 天", "疑似"} {
		if !hasPrefixText(tt, s) {
			t.Errorf("reboot lacks %q: %q", s, tt.Texts())
		}
	}
}

func TestAgentLogPaging(t *testing.T) {
	a, fa := agentApp(t)
	fa.install("tokyo-web-01", agent.State{})
	for i := 0; i < 120; i++ {
		fa.events = append(fa.events, ev(time.Duration(i+1)*time.Minute, agent.EvTargetDown, fmt.Sprintf("host%03d.example", i), agent.LevelWarn, "x",
			map[string]any{"targets": map[string]string{"x": "timeout"}}))
	}
	tt := ui.NewTester(a.View, 1400, 5000)
	settle(tt)
	a.openAgentLog("tokyo-web-01")
	settle(tt)
	p := a.agt.log
	if len(p.events) != 50 || p.total != 120 || !tt.HasText("第 1 / 3 页 · 共 120 条") {
		t.Fatalf("page 1: %d events of %d: %q", len(p.events), p.total, tt.Texts())
	}
	if !hasPrefixText(tt, "目标 host000.example 不通") || hasPrefixText(tt, "目标 host050.example 不通") {
		t.Errorf("first page: %q", tt.Texts())
	}
	if err := tt.Click("下一页"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if q := fa.lastQuery(); q.Offset != 50 && q.Offset != 0 {
		t.Errorf("query %+v", q)
	}
	if !tt.HasText("第 2 / 3 页 · 共 120 条") || !hasPrefixText(tt, "目标 host050.example 不通") {
		t.Errorf("page 2: %q", tt.Texts())
	}
	if err := tt.Click("下一页"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(p.events) != 20 || !tt.HasText("第 3 / 3 页 · 共 120 条") {
		t.Errorf("page 3: %d events: %q", len(p.events), tt.Texts())
	}
	// A filter goes back to the first page.
	if err := tt.Click("告警"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if p.page != 0 {
		t.Errorf("page %d after a filter", p.page)
	}
}

// Narrow window: the sidebar fills the window, nothing is squeezed out of shape, the batch bar of a selection stays
// above it, and the selection's actions close the panel.
func TestAgentLogNarrowWindow(t *testing.T) {
	a, _, _ := logFixture(t)
	tt := ui.NewTester(a.View, 380, 760)
	settle(tt)
	a.sel["fra-db-01"], a.sel["hk-cn2-gia"] = true, true
	a.openAgentLog("tokyo-web-01")
	settle(tt)
	if !tt.HasText("历史运行日志") || !tt.HasText("执行指令") || !a.panelOpen() {
		t.Fatalf("narrow: %q", tt.Texts())
	}
	shot(t, tt, "agent-log-380")
	if r, ok := tt.Find("历史运行日志"); !ok || r.X < 0 || r.X+r.W > 380 {
		t.Errorf("title out of the window: %v", r)
	}
	for _, e := range a.agt.log.events {
		if err := tt.Click(eventTitle(e, a.agt.log.closers[eventKey(e)])); err == nil {
			break
		}
	}
	settle(tt)
	shot(t, tt, "agent-log-380-open")
	if err := tt.Click("执行指令"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.agt.log != nil || a.batch == nil {
		t.Errorf("log %v batch %v", a.agt.log != nil, a.batch != nil)
	}
	// The back button of the narrow panel closes it.
	a.closePanel()
	a.agt.dlg = nil
	a.openAgentLog("tokyo-web-01")
	settle(tt)
	if err := tt.Click("返回"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.agt.log != nil {
		t.Error("back did not close the log")
	}
	// The forms too.
	a.openAgentDialog("install", []string{"tokyo-web-01"})
	settle(tt)
	shot(t, tt, "agent-install-380")
	a.agt.dlg = nil
	a.openSettings("主机监控")
	settle(tt)
	shot(t, tt, "agent-settings-380")
	if !tt.HasText("检查间隔") {
		t.Errorf("settings page at 380: %q", tt.Texts())
	}
}

func TestAgentScreensDarkAndEnglish(t *testing.T) {
	defer i18n.Set(i18n.ZH)
	a, _, tt := logFixture(t)
	a.themeMode = ThemeDark
	a.openAgentLog("tokyo-web-01")
	settle(tt)
	for _, e := range a.agt.log.events {
		if e.Kind == agent.EvRouteChange {
			a.agt.log.toggle(a, e)
		}
	}
	settle(tt)
	shot(t, tt, "agent-log-dark")
	a.agt.log = nil
	a.openSettings("主机监控")
	settle(tt)
	shot(t, tt, "agent-settings-dark")
	a.openAgentDialog("install", []string{"tokyo-web-01"})
	settle(tt)
	shot(t, tt, "agent-install-dark")
	a.agt.dlg = nil
	a.themeMode = ThemeLight

	// English: no Chinese on any of the screens (the fixture's own data excepted).
	a.setLang("en")
	data := map[string]bool{"东京": true, "洛杉矶": true, "生产": true, "备份": true, "法兰克福": true, "香港": true, "新加坡": true, "离线": true, "CPU 偏高": true, "简体中文": true}
	screens := map[string]func(){
		"log": func() {
			a.settings = nil
			a.openAgentLog("tokyo-web-01")
			for _, e := range a.agt.log.events {
				a.agt.log.toggle(a, e)
			}
			a.agt.log.showAll = true
			a.agt.log.reload(a)
		},
		"settings": func() { a.agt.log = nil; a.openSettings("Host monitoring") },
		"install":  func() { a.settings = nil; a.openAgentDialog("install", []string{"tokyo-web-01"}) },
		"upgrade":  func() { a.openAgentDialog("upgrade", []string{"win-build"}) },
		"uninstall": func() {
			a.openAgentDialog("uninstall", []string{"tokyo-web-01"})
			a.agt.dlg.armed = true
		},
		"push":   func() { a.openAgentDialog("push", []string{"tokyo-web-01", "fra-db-01"}) },
		"config": func() { a.openAgentDialog("config", []string{"tokyo-web-01"}) },
		"detail": func() { a.agt.dlg = nil; a.openDetail("fra-db-01") },
	}
	for _, name := range []string{"log", "settings", "install", "upgrade", "uninstall", "push", "config", "detail"} {
		a.agt.dlg = nil
		screens[name]()
		for i := 0; i < 3; i++ {
			settle(tt)
		}
		for _, s := range tt.Texts() {
			if hanzi.MatchString(s) && !strings.Contains(s, "{{") && !hanziOnlyData(s, data) {
				t.Errorf("%s: Chinese in the English interface: %q", name, s)
			}
		}
		if name == "log" {
			shot(t, tt, "agent-log-en")
		}
		if name == "install" {
			shot(t, tt, "agent-install-en")
		}
	}
}

func TestAgentEventTexts(t *testing.T) {
	cases := []struct {
		e    agent.Event
		want string
	}{
		{ev(0, agent.EvTargetDown, "db.example.com", agent.LevelWarn, "", map[string]any{}), "目标 db.example.com 不通"},
		{ev(0, agent.EvRouteChange, "1.1.1.1", agent.LevelWarn, "", map[string]any{"flaps": 4}), "到 1.1.1.1 的路径在两条路径间摆动了 4 次"},
		{ev(0, agent.EvThresholdStart, "mem", agent.LevelWarn, "", map[string]any{"value": 95.4, "threshold": 90}), "内存 超过 90%（达到 95%）"},
		{ev(0, agent.EvThresholdStart, "load", agent.LevelWarn, "", map[string]any{"value": 3.25, "threshold": 2}), "负载 超过 2.00（达到 3.25）"},
		{ev(0, agent.EvNetToolMissing, "-", agent.LevelWarn, "", map[string]any{"missing": "ping nc curl wget"}), "缺少探测工具：ping nc curl wget，联网检查没有运行"},
		{ev(0, agent.EvBoot, "-", agent.LevelInfo, "", map[string]any{"unclean": false}), "主机重启"},
	}
	for _, c := range cases {
		if got := eventTitle(c.e, nil); got != c.want {
			t.Errorf("%s: %q want %q", c.e.Kind, got, c.want)
		}
	}
	for sec, want := range map[int64]string{40: "40 秒", 90: "1 分 30 秒", 600: "10 分钟", 7500: "2 小时 5 分钟", 3 * 86400: "3 天", 3*86400 + 4*3600: "3 天 4 小时"} {
		if got := humanDur(sec); got != want {
			t.Errorf("humanDur(%d) = %q want %q", sec, got, want)
		}
	}
	// A route change whose event carries no list of changes still says which hops differ.
	d := evRoute{Hops: []evHop{{N: 1, IP: "10.0.0.1"}, {N: 2, IP: "9.9.9.9"}}, Old: []evHop{{N: 1, IP: "10.0.0.1"}, {N: 2, IP: "8.8.8.8"}}}
	reached := false
	d.Reached = &reached
	if got := routeExplanation(d); got != "第 2 跳 8.8.8.8 → 9.9.9.9；跳数不变（2 跳）；目标现在无法到达。" {
		t.Errorf("explanation %q", got)
	}
	// "*" is a wildcard: a hop that did not answer before is not a change.
	if hopChanged(&evHop{N: 3, IP: "*"}, &evHop{N: 3, IP: "1.2.3.4"}) {
		t.Error("a silent hop counted as a change")
	}
}
