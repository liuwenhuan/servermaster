package gui

// The host monitoring service through the interface with the real core and the alpine container of dev/fleet (opt in
// with VPSM_FLEET_E2E=1; screenshots go to VPSM_SHOTS).

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

func qagGUISSH(t *testing.T, cmd string) string {
	t.Helper()
	key, _ := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	out, _ := exec.Command("ssh", "-i", key, "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
		"-p", "2204", "root@127.0.0.1", cmd).CombinedOutput()
	return strings.TrimSpace(string(out))
}

func TestQagGUIFleet(t *testing.T) {
	if os.Getenv("VPSM_FLEET_E2E") == "" {
		t.Skip("set VPSM_FLEET_E2E=1 to run against dev/fleet")
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:2204", time.Second); err != nil {
		t.Skip("dev fleet not running")
	} else {
		c.Close()
	}
	key, _ := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	qagGUISSH(t, `pidof crond >/dev/null || crond -b`)
	t.Cleanup(func() {
		qagGUISSH(t, `rm -rf /usr/local/lib/vpsmaster /etc/vpsmaster /var/lib/vpsmaster /run/vpsmaster; sed -i '/ServerMaster agent/,/END ServerMaster agent/d' /etc/crontabs/root`)
	})
	qagGUISSH(t, `rm -rf /usr/local/lib/vpsmaster /etc/vpsmaster /var/lib/vpsmaster /run/vpsmaster; sed -i '/ServerMaster agent/,/END ServerMaster agent/d' /etc/crontabs/root`)

	a := fixture(t) // a real core; the demo servers are replaced by the container
	ctx := context.Background()
	for _, id := range []string{"tokyo-web-01", "fra-db-01", "hk-cn2-gia", "la-backup", "win-build"} {
		if err := a.Core.Store.DeleteServer(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Core.Store.SaveServer(ctx, store.Server{ID: "alpine", Alias: "alpine", Group: "测试", Host: "127.0.0.1", Port: 2204, Username: "root", AuthType: "key", KeyPath: key}); err != nil {
		t.Fatal(err)
	}
	if err := a.Load(ctx); err != nil {
		t.Fatal(err)
	}
	a.apply(map[string]monitor.Snapshot{"alpine": {ID: "alpine", Status: monitor.OK, HasRates: true, CPU: 12, MemUsed: 300 << 20, MemTotal: 1 << 30, DiskUsed: 2 << 30, DiskTotal: 10 << 30, LastSeen: time.Now()}})
	// what the app's own counting has found so far this period
	if err := a.Core.Store.SetTrafficMonth(ctx, store.TrafficMonth{ServerID: "alpine", PeriodStart: traffic.PeriodStart(time.Now(), 1).Format("2006-01-02"), RX: 3 << 30, TX: 1 << 30, Source: "counters"}); err != nil {
		t.Fatal(err)
	}
	a.refreshTraffic()
	a.refreshAgentStates()
	tt := ui.NewTester(a.View, 1200, 1100)
	settle(tt)

	// ---- not installed: the hint in the detail, the menu offers the install
	a.openDetail("alpine")
	settle(tt)
	hint := "未安装主机监控服务：流量由网卡计数估算"
	if !hasPrefixText(tt, hint) {
		t.Errorf("no hint on the detail: %q", tt.Texts())
	}
	shot(t, tt, "qag-1-detail-hint")
	a.closeDetail()
	settle(tt)
	if m := openCardMenu(t, tt); !containsItem(m, "安装主机监控服务…") {
		t.Fatalf("menu %q", m)
	}
	// ---- install through the menu and the confirmation
	if err := tt.ChooseMenuItem("安装主机监控服务…"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	shot(t, tt, "qag-2-install-confirm")
	if err := tt.Click("安装"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "result window", func() bool { return a.result != nil })
	settle(tt)
	shot(t, tt, "qag-3-install-result")
	if !tt.HasText("cron") && !hasPrefixText(tt, "cron") {
		t.Errorf("result window lacks the scheduler: %q", tt.Texts())
	}
	st := a.agentState("alpine")
	if !st.Installed || st.Scheduler != "cron" || st.ConfPending {
		t.Errorf("state after the install: %+v", st)
	}
	a.result = nil
	settle(tt)

	// ---- the hint is gone, the traffic comes from the service
	a.refreshTraffic()
	a.openDetail("alpine")
	settle(tt)
	if hasPrefixText(tt, hint) {
		t.Errorf("hint still shown after the install")
	}
	if !tt.HasText("来源 主机监控服务") {
		t.Errorf("traffic source: %q", tt.Texts())
	}
	shot(t, tt, "qag-4-detail-installed")
	a.closeDetail()
	settle(tt)

	// ---- the menu of an installed host and the status line
	m := openCardMenu(t, tt)
	if !containsItem(m, "历史运行日志") || !containsItem(m, "主机监控服务") || containsItem(m, "安装主机监控服务…") {
		t.Errorf("installed menu %q", m)
	}
	// ---- the host's own configuration window, saved and pushed
	if err := tt.ChooseMenuItem("主机监控服务", "配置…"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	shot(t, tt, "qag-5-host-config")
	a.closeAgentDialog()
	settle(tt)

	// ---- the settings page
	a.openSettings("主机监控")
	tt2 := ui.NewTester(a.View, 1100, 2200)
	settle(tt2)
	for _, s := range []string{"联网检查", "路由检查", "系统采样", "阈值告警"} {
		if !tt2.HasText(s) {
			t.Errorf("settings page lacks %q", s)
		}
	}
	shot(t, tt2, "qag-6-settings")

	// ---- events on the host (a dead custom target at a later simulated time) and the log panel
	if err := a.Core.SetAgentConfig(ctx, "alpine", func() *agent.Config {
		c, _, _ := a.Core.AgentConfig(ctx, "alpine")
		c.CustomTargets = []string{"192.0.2.1"}
		c.SysIntervalS = 60
		return &c
	}()); err != nil {
		t.Fatal(err)
	}
	if res, err := a.Core.AgentPushConfig(ctx, []string{"alpine"}); err != nil || !res[0].OK {
		t.Fatalf("push: %v %+v", err, res)
	}
	now := time.Now().Unix()
	qagGUISSH(t, fmt.Sprintf(`for d in 120 180 240 300; do VPSM_NOW=$(( %d + d )) /usr/local/lib/vpsmaster/agent.sh; done`, now))
	a.openAgentLog("alpine")
	tt3 := ui.NewTester(a.View, 1400, 1100)
	pumpUntil(t, a, tt3, "log synced", func() bool { return a.agt.log != nil && !a.agt.log.syncing })
	settle(tt3)
	shot(t, tt3, "qag-7-log")
	if !tt3.HasText("历史运行日志") {
		t.Errorf("no log panel: %q", tt3.Texts())
	}
	a.agt.log = nil

	// ---- uninstall (armed twice for the data)
	tt4 := ui.NewTester(a.View, 1200, 900)
	settle(tt4)
	openCardMenu(t, tt4)
	if err := tt4.ChooseMenuItem("主机监控服务", "卸载…"); err != nil {
		t.Fatal(err)
	}
	settle(tt4)
	a.agt.dlg.deleteData = true
	settle(tt4)
	if err := tt4.Click("卸载"); err != nil {
		t.Fatal(err)
	}
	settle(tt4)
	if err := tt4.Click("确认卸载"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt4, "uninstalled", func() bool { return a.result != nil })
	settle(tt4)
	shot(t, tt4, "qag-8-uninstalled")
	if a.agentState("alpine").Installed {
		t.Errorf("state still installed")
	}
	if out := qagGUISSH(t, `ls -d /var/lib/vpsmaster /usr/local/lib/vpsmaster 2>&1 | grep -vc "No such"`); out != "0" {
		t.Errorf("leftovers: %s", out)
	}
}
