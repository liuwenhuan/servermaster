package actions

// The agent domain: the host monitoring service (spec/design/host-agent.md). status and events read the app's cache
// (no connection unless `refresh` asks for one), install / configure / uninstall run the built-in templates on the
// hosts as root through the Core. The configuration the hosts get is kept in the settings agent.conf.global and
// agent.conf.<server id>; the AI changes it only through agent.configure, which checks every value.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func init() {
	register(agentActions)
	RegisterNotOpen(agent.KeyConfGlobal, "the host monitoring service's configuration (JSON); edited with agent.configure, which checks every value")
}

const (
	agentDefaultDays   = 7
	agentEventsDefault = 50
	agentEventsMax     = 200
	agentLogLimit      = 2 << 10
)

// agentServers maps aliases to servers; with none given it is every server when allIfEmpty.
func agentServers(ctx context.Context, e *Env, aliases []string, allIfEmpty bool) ([]store.Server, error) {
	if len(aliases) == 0 {
		if !allIfEmpty {
			return nil, fail("bad_args", ErrBadArgs, "servers is required")
		}
		return e.Core.Store.Servers(ctx)
	}
	var out []store.Server
	seen := map[string]bool{}
	for _, a := range aliases {
		sv, err := bsServer(ctx, e, a)
		if err != nil {
			return nil, fail("bad_args", ErrBadArgs, "%v", err)
		}
		if !seen[sv.ID] {
			seen[sv.ID] = true
			out = append(out, sv)
		}
	}
	return out, nil
}

func agentAliases(list []store.Server) string {
	names := make([]string, len(list))
	for i, s := range list {
		names[i] = s.Alias
	}
	return strings.Join(names, ", ")
}

func agentTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.Format(time.RFC3339)
}

func agentStateView(st agent.State) map[string]any {
	m := map[string]any{"known": st.Known, "installed": st.Installed, "conf_pending": st.ConfPending, "outdated": st.Outdated}
	if st.Installed {
		m["version"], m["scheduler"] = st.Version, st.Scheduler
		m["installed_at"], m["last_sample"] = agentTime(st.InstalledAt), agentTime(st.LastSample)
	}
	m["last_sync"] = agentTime(st.LastSync)
	if st.Err != "" {
		m["last_error"] = st.Err
	}
	return m
}

func agentConfigView(c agent.Config) map[string]any {
	return map[string]any{
		"internet_targets": c.InternetTargets, "custom_targets": agentNonNil(c.CustomTargets), "route_targets": c.RouteTargets,
		"net_interval_s": c.NetIntervalS, "sys_interval_s": c.SysIntervalS, "route_interval_min": c.RouteIntervalMin,
		"th_cpu": c.ThCPU, "th_mem": c.ThMem, "th_disk": c.ThDisk, "th_load": c.ThLoad, "th_minutes": c.ThMinutes,
	}
}

func agentNonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// agentOpData is what the install, configure and uninstall actions report per server.
func agentOpData(rs []agent.OpResult) (data []map[string]any, ok int) {
	for _, r := range rs {
		m := map[string]any{"server": r.Alias, "ok": r.OK}
		if r.OK {
			ok++
			var res struct {
				Summary string `json:"summary"`
			}
			if json.Unmarshal(r.Result, &res) == nil && res.Summary != "" {
				m["summary"] = res.Summary
			}
		} else {
			m["error"] = r.Err
			if l := r.Log; l != "" {
				if len(l) > agentLogLimit {
					l = "…" + l[len(l)-agentLogLimit:]
				}
				m["log"] = l
			}
		}
		data = append(data, m)
	}
	return data, ok
}

func agentOpResult(rs []agent.OpResult) Result {
	data, ok := agentOpData(rs)
	sum := fmt.Sprintf(i18n.Tr("%d 台成功"), ok)
	if n := len(rs) - ok; n > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 台失败"), n)
	}
	return Result{Summary: sum, Data: map[string]any{"results": data}}
}

func agentActions() []Action {
	serversParam := func(required bool, desc string) Param {
		return Param{Name: "servers", Type: Strings, Required: required, Desc: desc}
	}
	return []Action{
		{
			Domain: "agent", Op: "status", Risk: risk.Low,
			Summary: "Show the host monitoring service (a small recorder installed on the server that keeps traffic, CPU/memory/disk, internet outages, route changes and reboots while the app is closed): per server whether it is installed, its version, the last sample, whether its configuration still has to be sent, and the figures of the last days (availability, outages, route changes, alerts, reboots) from the app's cache. `refresh` reads the servers first.",
			Params: []Param{
				serversParam(false, "Server aliases; omit for all servers."),
				{Name: "refresh", Type: Bool, Default: false, Desc: "Read the servers now (connects to them) instead of using what the app cached."},
				{Name: "days", Type: Int, Default: agentDefaultDays, Desc: "How many days the figures cover (1-400)."},
			},
			Describe: func(a Args) string {
				if a.Bool("refresh") {
					return fmt.Sprintf(i18n.Tr("读取 %s 的主机监控服务记录"), serverText(a.Strings("servers")))
				}
				return fmt.Sprintf(i18n.Tr("查看 %s 的主机监控服务状态"), serverText(a.Strings("servers")))
			},
			Covers: []string{"AgentState", "AgentStates", "AgentSync", "AgentOverview", "AgentConfig"},
			Run:    agentStatus,
		},
		{
			Domain: "agent", Op: "events", Risk: risk.Low,
			Summary: "Search the event log the host monitoring service recorded for a server (from the app's cache; no connection): internet down/up, route changes, CPU/memory/disk/load alerts, reboots. Newest first. Kinds: net_down, net_up, target_down, target_up, route_baseline, route_change, threshold_start, threshold_end, boot, agent_start, net_tool_missing. Use it to answer why a server was unreachable or whether its route changed. `samples` adds the CPU/memory/disk/load statistics of the period.",
			Params: []Param{
				{Name: "server", Type: String, Required: true, Desc: "Server alias (or id)."},
				{Name: "days", Type: Int, Default: agentDefaultDays, Desc: "Look back this many days (1-400)."},
				{Name: "kinds", Type: Strings, Desc: "Only these event kinds."},
				{Name: "min_level", Type: Enum, Enum: []string{"info", "warn", "critical"}, Default: "info", Desc: "Only this level and above."},
				{Name: "text", Type: String, Desc: "Words that must all occur in the event (target, summary or details)."},
				{Name: "limit", Type: Int, Default: agentEventsDefault, Desc: "Most events returned (1-200)."},
				{Name: "offset", Type: Int, Default: 0, Desc: "Events to skip, for the next page."},
				{Name: "samples", Type: Bool, Default: false, Desc: "Also return the statistics of the system samples of the period."},
			},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("查看 %s 的主机运行事件"), a.Str("server"))
			},
			Covers: []string{"AgentEvents", "AgentSamples"},
			Run:    agentEvents,
		},
		{
			Domain: "agent", Op: "history_charts", Risk: risk.Low,
			Summary: "The figures behind the charts of a server's history log, for a period (from the app's cache; no connection): internet availability (share of the recorded time the internet was reachable, outages), CPU / memory / disk (mean, peak, last, alert threshold) and traffic (download/upload totals and peak rates), each with a series of at most 48 points. Use it to answer how a server did over the last days: was it reachable, busy, short of memory or disk, how much traffic it moved. Values in the series are null where nothing was recorded.",
			Params: []Param{
				{Name: "server", Type: String, Required: true, Desc: "Server alias (or id)."},
				{Name: "days", Type: Int, Default: agentDefaultDays, Desc: "Look back this many days (1-400; 400 is as long as the app keeps)."},
			},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("查看 %s 的历史曲线数据"), a.Str("server"))
			},
			Covers: []string{"AgentHistory"},
			Run:    agentHistoryCharts,
		},
		{
			Domain: "agent", Op: "install", Risk: risk.Medium,
			Summary: "Install (or upgrade) the host monitoring service on servers: scripts, a configuration and a timer (systemd or cron; a scheduled task on Windows) that run a few milliseconds a minute and record traffic, system figures, internet outages and route changes. Needs root (sudo) or a Windows administrator. It pings and traceroutes the configured targets (see agent.status for them). An upgrade keeps the recorded data.",
			Params:  []Param{serversParam(true, "Server aliases.")},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("在 %s 上安装主机监控服务（需要 root；会向配置的目标发少量 ping/traceroute）"), serverText(a.Strings("servers")))
			},
			Covers: []string{"AgentInstall"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				return agentRunOp(ctx, e, a, func(ids []string) ([]agent.OpResult, error) { return e.Core.AgentInstall(ctx, ids) })
			},
		},
		{
			Domain: "agent", Op: "configure", Risk: risk.Medium,
			Summary: "Change the configuration of the host monitoring service and send it to the servers that have it. Without `servers` it changes the global default (used by every server that has no setting of its own); with `servers` it gives those servers their own setting (starting from what they use now). Give only the fields to change. `reset` removes the servers' own setting. `push` (default true) sends the changed configuration to the servers that have the service installed; false only saves it.",
			Params: []Param{
				serversParam(false, "Server aliases; omit to change the global default."),
				{Name: "internet_targets", Type: Strings, Desc: "Addresses pinged to tell whether the internet is down (down when all fail twice in a row); empty list switches the check off. At most 10."},
				{Name: "custom_targets", Type: Strings, Desc: "Domains or IPs checked one by one (for example a business server). At most 20."},
				{Name: "route_targets", Type: Strings, Desc: "Targets whose route is traced to notice route changes; empty list switches it off. At most 5."},
				{Name: "net_interval_s", Type: Int, Desc: "Seconds between connectivity checks: 60, 120 or 300."},
				{Name: "sys_interval_s", Type: Int, Desc: "Seconds between system samples (60-3600)."},
				{Name: "route_interval_min", Type: Int, Desc: "Minutes between route checks (10-10080)."},
				{Name: "th_cpu", Type: Number, Desc: "CPU percent above which an alert is recorded (1-100)."},
				{Name: "th_mem", Type: Number, Desc: "Memory percent used above which an alert is recorded (1-100)."},
				{Name: "th_disk", Type: Number, Desc: "Disk percent used (fullest mount) above which an alert is recorded (1-100)."},
				{Name: "th_load", Type: Number, Desc: "Load average per core above which an alert is recorded."},
				{Name: "th_minutes", Type: Int, Desc: "Minutes a value must stay above its threshold before an alert is recorded (1-1440)."},
				{Name: "reset", Type: Bool, Default: false, Desc: "Remove the own setting of the given servers (they use the global default again)."},
				{Name: "push", Type: Bool, Default: true, Desc: "Send the configuration to the servers that have the service (needs root there)."},
			},
			Describe: func(a Args) string {
				scope := i18n.Tr("全局默认")
				if len(a.Strings("servers")) > 0 {
					scope = serverText(a.Strings("servers"))
				}
				what := agentChanged(a)
				if a.Bool("reset") {
					what = i18n.Tr("恢复为全局默认")
				}
				s := fmt.Sprintf(i18n.Tr("修改主机监控服务配置（%s）：%s"), scope, what)
				if a.Has("push") && !a.Bool("push") {
					return s + i18n.Tr("，只保存不下发")
				}
				return s + i18n.Tr("，并下发到已安装的服务器（需要 root）")
			},
			Covers: []string{"SetAgentConfig", "AgentPushConfig"},
			Run:    agentConfigure,
		},
		{
			Domain: "agent", Op: "uninstall", Risk: risk.High,
			Summary: "Remove the host monitoring service from servers: the timer and the scripts. By default the recorded data stays on the server (and in the app's cache); `delete_data` also deletes the data and the configuration on the server. Needs root (sudo) or a Windows administrator.",
			Params: []Param{
				serversParam(true, "Server aliases."),
				{Name: "delete_data", Type: Bool, Default: false, Desc: "Also delete the recorded data and the configuration on the server."},
			},
			Describe: func(a Args) string {
				s := fmt.Sprintf(i18n.Tr("从 %s 卸载主机监控服务"), serverText(a.Strings("servers")))
				if a.Bool("delete_data") {
					s += i18n.Tr("，并删除服务器上的历史数据")
				}
				return s
			},
			Covers: []string{"AgentUninstall"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				return agentRunOp(ctx, e, a, func(ids []string) ([]agent.OpResult, error) {
					return e.Core.AgentUninstall(ctx, ids, a.Bool("delete_data"))
				})
			},
		},
	}
}

func agentRunOp(ctx context.Context, e *Env, a Args, do func(ids []string) ([]agent.OpResult, error)) (Result, error) {
	list, err := agentServers(ctx, e, a.Strings("servers"), false)
	if err != nil {
		return Result{}, err
	}
	ids := make([]string, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	rs, err := do(ids)
	if err != nil {
		return Result{}, err
	}
	if e.Host != nil {
		_ = e.Host.Reload(ctx)
	}
	return agentOpResult(rs), nil
}

func agentDays(a Args) (time.Time, error) {
	days := agentDefaultDays
	if a.Has("days") {
		days = a.Int("days")
	}
	if days < 1 || days > 400 {
		return time.Time{}, fail("bad_args", ErrBadArgs, "days must be between 1 and 400")
	}
	return time.Now().AddDate(0, 0, -days), nil
}

func agentStatus(ctx context.Context, e *Env, a Args) (Result, error) {
	list, err := agentServers(ctx, e, a.Strings("servers"), true)
	if err != nil {
		return Result{}, err
	}
	since, err := agentDays(a)
	if err != nil {
		return Result{}, err
	}
	out := map[string]any{}
	installed := 0
	for _, sv := range list {
		var syncErr error
		var st agent.State
		if a.Bool("refresh") {
			st, syncErr = e.Core.AgentSync(ctx, sv.ID)
		} else {
			st = e.Core.AgentState(ctx, sv.ID)
		}
		m := agentStateView(st)
		if syncErr != nil {
			m["last_error"] = syncErr.Error()
		}
		if st.Installed {
			installed++
		}
		if st.Known {
			ov, err := e.Core.AgentOverview(ctx, sv.ID, since)
			if err == nil {
				m["period"] = map[string]any{
					"recorded_hours": float64(int(ov.Recorded.Hours()*10+0.5)) / 10, "availability_percent": float64(int(ov.Availability*10000+0.5)) / 100,
					"outages": ov.Outages, "outage_seconds": ov.OutageSec, "route_changes": ov.RouteChanges, "alerts": ov.Alerts, "reboots": ov.Boots,
					"note": "whole UTC days from the day that contains the start",
				}
			}
		}
		if cfg, own, err := e.Core.AgentConfig(ctx, sv.ID); err == nil {
			m["config"], m["own_config"] = agentConfigView(cfg), own
		}
		out[sv.Alias] = m
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("%d 台服务器，%d 台已安装主机监控服务"), len(list), installed), Data: out}, nil
}

func agentEvents(ctx context.Context, e *Env, a Args) (Result, error) {
	sv, err := bsServer(ctx, e, a.Str("server"))
	if err != nil {
		return Result{}, fail("bad_args", ErrBadArgs, "%v", err)
	}
	since, err := agentDays(a)
	if err != nil {
		return Result{}, err
	}
	limit := agentEventsDefault
	if a.Has("limit") {
		limit = a.Int("limit")
	}
	if limit < 1 || limit > agentEventsMax {
		return Result{}, fail("bad_args", ErrBadArgs, "limit must be between 1 and %d", agentEventsMax)
	}
	if a.Int("offset") < 0 {
		return Result{}, fail("bad_args", ErrBadArgs, "offset must not be negative")
	}
	q := agent.Query{Since: since, Kinds: a.Strings("kinds"), MinLevel: a.Str("min_level"), Text: a.Str("text"), Limit: limit, Offset: a.Int("offset")}
	if q.MinLevel == "info" {
		q.MinLevel = ""
	}
	evs, total, err := e.Core.AgentEvents(ctx, sv.ID, q)
	if err != nil {
		return Result{}, err
	}
	type row struct {
		Time    string          `json:"time"`
		Kind    string          `json:"kind"`
		Level   string          `json:"level"`
		Target  string          `json:"target"`
		Summary string          `json:"summary"`
		Detail  json.RawMessage `json:"detail"`
	}
	rows := make([]row, len(evs))
	for i, ev := range evs {
		rows[i] = row{ev.TS.Format(time.RFC3339), ev.Kind, ev.Level, ev.Target, ev.Summary, ev.Detail}
	}
	data := map[string]any{"server": sv.Alias, "total": total, "events": rows}
	if total > q.Offset+len(rows) {
		data["more"] = true
	}
	if a.Bool("samples") {
		pts, err := e.Core.AgentSamples(ctx, sv.ID, since)
		if err != nil {
			return Result{}, err
		}
		data["samples"] = agentSampleStats(pts)
	}
	if st := e.Core.AgentState(ctx, sv.ID); !st.Known && !st.Installed {
		data["note"] = "the host monitoring service has never been read on this server: install it (agent.install) or read it (agent.status with refresh)"
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("%s：%d 条事件"), sv.Alias, total), Data: data}, nil
}

func agentHistoryCharts(ctx context.Context, e *Env, a Args) (Result, error) {
	sv, err := bsServer(ctx, e, a.Str("server"))
	if err != nil {
		return Result{}, fail("bad_args", ErrBadArgs, "%v", err)
	}
	since, err := agentDays(a)
	if err != nil {
		return Result{}, err
	}
	h, err := e.Core.AgentHistory(ctx, sv.ID, since, time.Time{}, agentSeriesMax)
	if err != nil {
		return Result{}, err
	}
	data := agentHistoryView(h)
	data["server"] = sv.Alias
	if st := e.Core.AgentState(ctx, sv.ID); !st.Known && !st.Installed {
		data["note"] = "the host monitoring service has never been read on this server: install it (agent.install) or read it (agent.status with refresh)"
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("%s：历史曲线数据"), sv.Alias), Data: data}, nil
}

// agentSeriesMax is the most points a series of agent.history_charts has.
const agentSeriesMax = 48

// agentHistoryView is the summary of a History the assistant gets: figures and short series, never raw samples.
func agentHistoryView(h agent.History) map[string]any {
	r1 := func(f float64) any {
		if math.IsNaN(f) {
			return nil
		}
		return math.Round(f*10) / 10
	}
	at := func(i int, step time.Duration) string {
		s := int64(step / time.Second)
		t := time.Unix(h.From.Unix()/s*s+int64(i)*s, 0)
		if t.Before(h.From) {
			t = h.From
		}
		return t.Format(time.RFC3339)
	}
	out := map[string]any{"from": h.From.Format(time.RFC3339), "to": h.To.Format(time.RFC3339)}

	net := map[string]any{"recorded": h.HasNet}
	if h.HasNet {
		net["availability_percent"] = math.Round(h.Availability*10000) / 100
		net["recorded_hours"] = math.Round(h.Recorded.Hours()*10) / 10
		net["outages"], net["outage_seconds"] = h.Outages, h.OutageSec
		net["bucket_seconds"] = int(h.CoarseStep / time.Second)
		var ser []map[string]any
		for i, v := range h.Net {
			p := map[string]any{"time": at(i, h.CoarseStep), "availability_percent": nil, "down_seconds": h.NetDownSec[i]}
			if v >= 0 {
				p["availability_percent"] = math.Round(v*10000) / 100
			}
			ser = append(ser, p)
		}
		net["series"] = ser
	}
	out["connectivity"] = net

	sys := func(has bool, mean, peak []float64, thr float64) map[string]any {
		m := map[string]any{"recorded": false}
		avg, pk, last, _, ok := agent.SeriesStats(mean, peak)
		if !has || !ok {
			return m
		}
		m["recorded"], m["avg_percent"], m["peak_percent"], m["last_percent"] = true, r1(avg), r1(pk), r1(last)
		if thr > 0 {
			m["alert_threshold_percent"] = thr
		}
		m["bucket_seconds"] = int(h.Step / time.Second)
		var ser []map[string]any
		for i := range mean {
			ser = append(ser, map[string]any{"time": at(i, h.Step), "avg": r1(mean[i]), "peak": r1(peak[i])})
		}
		m["series"] = ser
		return m
	}
	out["cpu"] = sys(h.HasSys, h.CPU, h.CPUMax, h.ThCPU)
	out["memory"] = sys(h.HasSys, h.Mem, h.MemMax, h.ThMem)
	out["disk"] = sys(h.HasSys, h.Disk, h.DiskMax, h.ThDisk)

	tr := map[string]any{"recorded": h.HasTraffic}
	if h.HasTraffic {
		mbps := func(f float64) any {
			if math.IsNaN(f) {
				return nil
			}
			return math.Round(f*8/1e6*100) / 100
		}
		peak := func(v []float64) float64 {
			m := 0.0
			for _, x := range v {
				if !math.IsNaN(x) {
					m = math.Max(m, x)
				}
			}
			return m
		}
		tr["rx_total_bytes"], tr["tx_total_bytes"] = h.RXTotal, h.TXTotal
		tr["rx_peak_mbps"], tr["tx_peak_mbps"] = mbps(peak(h.RX)), mbps(peak(h.TX))
		tr["bucket_seconds"] = int(h.CoarseStep / time.Second)
		var ser []map[string]any
		for i := range h.RX {
			ser = append(ser, map[string]any{"time": at(i, h.CoarseStep), "rx_mbps": mbps(h.RX[i]), "tx_mbps": mbps(h.TX[i])})
		}
		tr["series"] = ser
	}
	out["traffic"] = tr
	return out
}

func agentSampleStats(pts []agent.SysPoint) map[string]any {
	if len(pts) == 0 {
		return map[string]any{"count": 0}
	}
	var cpu, mem, load, cpuMax, memMax, diskMax, loadMax float64
	for _, p := range pts {
		cpu, mem, load = cpu+p.CPU, mem+p.Mem, load+p.Load
		cpuMax, memMax, diskMax, loadMax = max(cpuMax, p.CPU), max(memMax, p.Mem), max(diskMax, p.Disk), max(loadMax, p.Load)
	}
	n := float64(len(pts))
	r1 := func(f float64) float64 { return float64(int(f*10+0.5)) / 10 }
	return map[string]any{"count": len(pts), "from": pts[0].TS.Format(time.RFC3339), "to": pts[len(pts)-1].TS.Format(time.RFC3339),
		"cpu_avg": r1(cpu / n), "cpu_max": r1(cpuMax), "mem_avg": r1(mem / n), "mem_max": r1(memMax), "disk_max": r1(diskMax),
		"load_avg": r1(load / n), "load_max": r1(loadMax)}
}

// agentFields are the configuration fields agent.configure takes, in the order they are shown.
var agentFields = []string{"internet_targets", "custom_targets", "route_targets", "net_interval_s", "sys_interval_s",
	"route_interval_min", "th_cpu", "th_mem", "th_disk", "th_load", "th_minutes"}

func agentChanged(a Args) string {
	var got []string
	for _, f := range agentFields {
		if a.Has(f) {
			v := a[f]
			if l := a.Strings(f); l != nil || strings.HasSuffix(f, "_targets") {
				v = strings.Join(l, " ")
			}
			got = append(got, fmt.Sprintf("%s=%v", f, v))
		}
	}
	if len(got) == 0 {
		return i18n.Tr("不改动配置")
	}
	return strings.Join(got, "，")
}

// agentApply puts the given fields onto a configuration.
func agentApply(c agent.Config, a Args) agent.Config {
	if a.Has("internet_targets") {
		c.InternetTargets = agentNonNil(a.Strings("internet_targets"))
	}
	if a.Has("custom_targets") {
		c.CustomTargets = agentNonNil(a.Strings("custom_targets"))
	}
	if a.Has("route_targets") {
		c.RouteTargets = agentNonNil(a.Strings("route_targets"))
	}
	if a.Has("net_interval_s") {
		c.NetIntervalS = a.Int("net_interval_s")
	}
	if a.Has("sys_interval_s") {
		c.SysIntervalS = a.Int("sys_interval_s")
	}
	if a.Has("route_interval_min") {
		c.RouteIntervalMin = a.Int("route_interval_min")
	}
	if a.Has("th_cpu") {
		c.ThCPU = a.Num("th_cpu")
	}
	if a.Has("th_mem") {
		c.ThMem = a.Num("th_mem")
	}
	if a.Has("th_disk") {
		c.ThDisk = a.Num("th_disk")
	}
	if a.Has("th_load") {
		c.ThLoad = a.Num("th_load")
	}
	if a.Has("th_minutes") {
		c.ThMinutes = a.Int("th_minutes")
	}
	return c
}

func agentConfigure(ctx context.Context, e *Env, a Args) (Result, error) {
	changed := false
	for _, f := range agentFields {
		changed = changed || a.Has(f)
	}
	if a.Bool("reset") && changed {
		return Result{}, fail("bad_args", ErrBadArgs, "reset removes the own setting: give either reset or fields to change")
	}
	scope, err := agentServers(ctx, e, a.Strings("servers"), true)
	if err != nil {
		return Result{}, err
	}
	global := len(a.Strings("servers")) == 0
	if a.Bool("reset") && global {
		return Result{}, fail("bad_args", ErrBadArgs, "reset needs servers: the global default cannot be removed")
	}
	// Work out and check every new configuration before anything is saved.
	type plan struct {
		id  string
		cfg *agent.Config
	}
	var plans []plan
	if global {
		cur, _, err := e.Core.AgentConfig(ctx, "")
		if err != nil {
			return Result{}, err
		}
		n := agentApply(cur, a)
		if err := n.Normalize().Validate(); err != nil {
			return Result{}, fail("bad_args", ErrBadArgs, "%v", err)
		}
		plans = append(plans, plan{"", &n})
	} else {
		for _, sv := range scope {
			if a.Bool("reset") {
				plans = append(plans, plan{sv.ID, nil})
				continue
			}
			cur, _, err := e.Core.AgentConfig(ctx, sv.ID)
			if err != nil {
				return Result{}, err
			}
			n := agentApply(cur, a)
			if err := n.Normalize().Validate(); err != nil {
				return Result{}, fail("bad_args", ErrBadArgs, "%s: %v", sv.Alias, err)
			}
			plans = append(plans, plan{sv.ID, &n})
		}
	}
	if changed || a.Bool("reset") {
		for _, p := range plans {
			if err := e.Core.SetAgentConfig(ctx, p.id, p.cfg); err != nil {
				return Result{}, err
			}
		}
	}
	data := map[string]any{}
	if global {
		cfg, _, _ := e.Core.AgentConfig(ctx, "")
		data["global"] = agentConfigView(cfg)
	}
	sum := i18n.Tr("已保存主机监控服务配置")
	if !changed && !a.Bool("reset") {
		sum = i18n.Tr("没有要改的配置")
	}
	// Which servers have to be sent it: the ones in scope that have the service and differ from what it was given.
	pushOn := !a.Has("push") || a.Bool("push")
	if pushOn {
		states := e.Core.AgentStates(ctx)
		var ids []string
		for _, sv := range scope {
			if st := states[sv.ID]; st.Installed && st.ConfPending {
				ids = append(ids, sv.ID)
			}
		}
		sort.Strings(ids)
		if len(ids) > 0 {
			rs, err := e.Core.AgentPushConfig(ctx, ids)
			if err != nil {
				return Result{}, err
			}
			pushed, ok := agentOpData(rs)
			data["pushed"] = pushed
			sum += fmt.Sprintf(i18n.Tr("；已下发 %d/%d 台"), ok, len(rs))
		} else {
			sum += i18n.Tr("；没有需要下发的服务器")
		}
	} else {
		sum += i18n.Tr("；未下发")
	}
	if e.Host != nil {
		_ = e.Host.ReloadSettings(ctx)
	}
	if len(data) == 0 {
		data["servers"] = agentAliases(scope)
	}
	return Result{Summary: sum, Data: data}, nil
}
