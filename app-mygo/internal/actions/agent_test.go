package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// agentCall runs an action as a caller that approves everything and returns the result as generic JSON.
func agentCall(t *testing.T, env *Env, name string, args string) (map[string]any, string, int, error) {
	t.Helper()
	asked := 0
	res, err := Default(env).Call(context.Background(), approveAll(&asked), name, json.RawMessage(args))
	var data map[string]any
	if err == nil {
		b, _ := json.Marshal(res.Data)
		_ = json.Unmarshal(b, &data)
	}
	return data, res.Summary, asked, err
}

func seedAgent(t *testing.T, env *Env, id string) int64 {
	t.Helper()
	base := time.Now().Unix()/86400*86400 - 2*86400
	rd := agent.Read{Installed: true, Fmt: 2, Version: 2, InstallID: "aaaa", InstalledAt: base, Scheduler: "systemd", LastSample: base + 86400,
		Sys: []store.AgentSysRow{{TS: base + 100, CPU: 10, Load: 0.5, Mem: 40, Disk: 60}, {TS: base + 400, CPU: 30, Load: 1.5, Mem: 50, Disk: 61}}}
	ev := func(ts int64, kind, target, level, summary, detail string) {
		rd.Events = append(rd.Events, store.AgentEventRow{TS: ts, Kind: kind, Target: target, Level: level, Summary: summary, Detail: detail})
	}
	ev(base+1000, "net_down", "internet", "critical", "internet unreachable", `{"started":`+fmt.Sprint(base+1000)+`,"targets":{"1.1.1.1":"timeout"}}`)
	ev(base+1600, "net_up", "internet", "info", "internet back", `{"started":`+fmt.Sprint(base+1000)+`,"duration_s":600}`)
	ev(base+5000, "route_change", "1.1.1.1", "warn", "route changed", `{"changes":[{"hop":5,"from":"203.0.113.1","to":"198.51.100.9"}]}`)
	ev(base+9000, "boot", "-", "info", "boot", `{"gap_s":120}`)
	if _, err := agent.NewService(env.Core.Store).Apply(context.Background(), id, rd); err != nil {
		t.Fatal(err)
	}
	return base
}

func TestAgentRiskLevels(t *testing.T) {
	env, _, _ := testEnv(t)
	reg := Default(env)
	for name, want := range map[string]risk.Level{"agent.status": risk.Low, "agent.events": risk.Low, "agent.install": risk.Medium, "agent.configure": risk.Medium, "agent.uninstall": risk.High} {
		a, ok := reg.Get(name)
		if !ok {
			t.Fatalf("no action %s", name)
		}
		if got := a.Level(Args{}); got != want {
			t.Errorf("%s risk %v want %v", name, got, want)
		}
		if a.Describe == nil || a.Summary == "" || len(a.Covers) == 0 {
			t.Errorf("%s: describe, summary and covers are required", name)
		}
	}
	a, _ := reg.Get("agent.uninstall")
	d := a.Describe(Args{"servers": []any{"web-1"}, "delete_data": true})
	if !strings.Contains(d, "web-1") || !strings.Contains(d, "删除") {
		t.Errorf("describe: %q", d)
	}
	// every secret-free: nothing to mask, nothing that looks like a credential in the parameters
	for _, a := range reg.List() {
		if a.Domain != "agent" {
			continue
		}
		for _, p := range a.Params {
			if p.Type == Secret {
				t.Errorf("%s has a secret parameter %s", a.Name(), p.Name)
			}
		}
	}
}

func TestAgentStatusAndEvents(t *testing.T) {
	env, _, _ := testEnv(t)
	ctx := context.Background()

	data, sum, asked, err := agentCall(t, env, "agent.status", `{}`)
	if err != nil || asked != 0 || !strings.Contains(sum, "2") {
		t.Fatalf("status of nothing: %v %q %d", err, sum, asked)
	}
	web := data["web-1"].(map[string]any)
	if web["installed"] != false || web["known"] != false || web["config"] == nil {
		t.Errorf("web-1: %v", web)
	}

	base := seedAgent(t, env, "web-1")
	data, _, asked, err = agentCall(t, env, "agent.status", `{"servers":["web-1"],"days":30}`)
	if err != nil || asked != 0 {
		t.Fatal(err, asked)
	}
	web = data["web-1"].(map[string]any)
	period := web["period"].(map[string]any)
	if web["installed"] != true || web["version"] != float64(2) || web["scheduler"] != "systemd" || web["conf_pending"] != true || len(data) != 1 {
		t.Errorf("status: %v", web)
	}
	if period["outages"] != float64(1) || period["outage_seconds"] != float64(600) || period["route_changes"] != float64(1) || period["reboots"] != float64(1) {
		t.Errorf("period: %v", period)
	}
	if _, _, _, err := agentCall(t, env, "agent.status", `{"servers":["nope"]}`); err == nil {
		t.Error("unknown server")
	}
	if _, _, _, err := agentCall(t, env, "agent.status", `{"days":0}`); err == nil {
		t.Error("days 0")
	}

	// events: newest first, filters, pages, samples
	data, _, asked, err = agentCall(t, env, "agent.events", `{"server":"web-1","days":7,"samples":true}`)
	if err != nil || asked != 0 {
		t.Fatal(err, asked)
	}
	evs := data["events"].([]any)
	if data["total"] != float64(4) || len(evs) != 4 || evs[0].(map[string]any)["kind"] != "boot" {
		t.Fatalf("events: %v", data)
	}
	if got := evs[3].(map[string]any); got["kind"] != "net_down" || got["detail"].(map[string]any)["targets"] == nil || got["time"] == "" {
		t.Errorf("oldest event: %v", got)
	}
	smp := data["samples"].(map[string]any)
	if smp["count"] != float64(2) || smp["cpu_max"] != float64(30) || smp["cpu_avg"] != float64(20) {
		t.Errorf("samples: %v", smp)
	}
	data, _, _, _ = agentCall(t, env, "agent.events", `{"server":"web-1","min_level":"warn"}`)
	if data["total"] != float64(2) {
		t.Errorf("warn and up: %v", data["total"])
	}
	data, _, _, _ = agentCall(t, env, "agent.events", `{"server":"web-1","kinds":["net_down","net_up"],"text":"TIMEOUT"}`)
	if data["total"] != float64(1) {
		t.Errorf("text search: %v", data["total"])
	}
	data, _, _, _ = agentCall(t, env, "agent.events", `{"server":"web-1","limit":3}`)
	if len(data["events"].([]any)) != 3 || data["more"] != true {
		t.Errorf("page 1: %v", data)
	}
	data, _, _, _ = agentCall(t, env, "agent.events", `{"server":"web-1","limit":3,"offset":3}`)
	if len(data["events"].([]any)) != 1 || data["more"] != nil {
		t.Errorf("page 2: %v", data)
	}
	data, _, _, _ = agentCall(t, env, "agent.events", `{"server":"web-1","days":1}`)
	if data["total"] != float64(0) {
		t.Errorf("window: %v", data["total"])
	}
	for _, bad := range []string{`{"server":"nope"}`, `{"server":"web-1","limit":0}`, `{"server":"web-1","limit":500}`, `{"server":"web-1","offset":-1}`, `{"server":"web-1","days":999}`, `{"server":"web-1","min_level":"loud"}`, `{}`} {
		if _, _, _, err := agentCall(t, env, "agent.events", bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	// a host never read says so
	data, _, _, _ = agentCall(t, env, "agent.events", `{"server":"db-1"}`)
	if data["note"] == nil || data["total"] != float64(0) {
		t.Errorf("db-1: %v", data)
	}
	_ = base
	_ = ctx
}

func TestAgentStatusRefreshReadsHosts(t *testing.T) {
	env, _, _ := testEnv(t)
	old := agent.BuildRead
	defer func() { agent.BuildRead = old }()
	agent.BuildRead = func(remote.Family, ...remote.Arg) (remote.Script, error) { return remote.Script{Command: "x"}, nil }
	var mu sync.Mutex
	var asked []string
	env.Core.ReadRunner = func(id string) remote.Runner {
		return func(context.Context, remote.Script, func([]byte)) ([]byte, int, error) {
			mu.Lock()
			asked = append(asked, id)
			mu.Unlock()
			if id == "db-1" {
				return []byte(`__VPSM__{"v":1,"kind":"agent","installed":false}` + "\n"), 0, nil
			}
			return []byte(`__VPSM__{"v":1,"kind":"agent","installed":true,"fmt":2,"version":1,"install_id":"zz","installed_at":1763000000,"scheduler":"cron","last_sample":1763000600}` + "\n"), 0, nil
		}
	}
	data, _, asks, err := agentCall(t, env, "agent.status", `{"refresh":true}`)
	if err != nil || asks != 0 {
		t.Fatal(err, asks)
	}
	if len(asked) != 2 {
		t.Errorf("asked %v", asked)
	}
	web, db := data["web-1"].(map[string]any), data["db-1"].(map[string]any)
	if web["installed"] != true || web["outdated"] != true || web["scheduler"] != "cron" || db["installed"] != false || db["known"] != true {
		t.Errorf("web %v db %v", web, db)
	}
	// a host that cannot be read is reported, the others still are
	env.Core.ReadRunner = func(id string) remote.Runner {
		return func(context.Context, remote.Script, func([]byte)) ([]byte, int, error) {
			return nil, 0, fmt.Errorf("connection refused")
		}
	}
	data, _, _, err = agentCall(t, env, "agent.status", `{"refresh":true,"servers":["web-1"]}`)
	if err != nil || !strings.Contains(data["web-1"].(map[string]any)["last_error"].(string), "refused") {
		t.Errorf("unreachable: %v %v", data, err)
	}
}

func TestAgentConfigureSavesValidatesAndPushes(t *testing.T) {
	env, host, _ := testEnv(t)
	ctx := context.Background()
	fake := fakeAgentTemplates(t)
	var mu sync.Mutex
	var execs []string
	env.Core.Exec = func(_ context.Context, id, command string, stdin []byte, root bool) (sshx.ExecResult, error) {
		mu.Lock()
		execs = append(execs, id+" root="+fmt.Sprint(root)+" "+string(stdin))
		mu.Unlock()
		return sshx.ExecResult{Stdout: []byte(`__VPSM_RESULT__{"ok":true,"summary":"sent"}` + "\n")}, nil
	}
	seedAgent(t, env, "web-1") // web-1 has the service, db-1 does not
	_ = fake

	// invalid values: refused as a whole, nothing saved
	for _, bad := range []string{`{"th_cpu":150}`, `{"net_interval_s":45}`, `{"custom_targets":["a;b"]}`, `{"route_targets":["1.1.1.1","1.1.1.2","1.1.1.3","1.1.1.4","1.1.1.5","1.1.1.6"]}`,
		`{"servers":["web-1","db-1"],"th_mem":0.5}`, `{"reset":true,"th_cpu":80}`, `{"reset":true}`, `{"th_cpu":"high"}`} {
		if _, _, _, err := agentCall(t, env, "agent.configure", bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if g, _, _ := env.Core.AgentConfig(ctx, ""); g.ThCPU != 85 {
		t.Errorf("a refused call changed something: %+v", g)
	}

	// global, saved but not sent
	data, sum, asked, err := agentCall(t, env, "agent.configure", `{"th_cpu":90,"th_minutes":10,"custom_targets":["db.example.com"],"push":false}`)
	if err != nil || asked != 1 || len(execs) != 0 || !strings.Contains(sum, "未下发") {
		t.Fatalf("global save: %v %q %d %v", err, sum, asked, execs)
	}
	if g, _, _ := env.Core.AgentConfig(ctx, ""); g.ThCPU != 90 || g.ThMinutes != 10 || g.ThMem != 90 || len(g.CustomTargets) != 1 || len(g.InternetTargets) != 3 {
		t.Errorf("global: %+v (fields that were not given must stay)", g)
	}
	if data["global"].(map[string]any)["th_cpu"] != float64(90) || host.Settings == 0 {
		t.Errorf("result %v settings reloads %d", data, host.Settings)
	}

	// pushing: only hosts that have the service and whose configuration changed
	data, sum, _, err = agentCall(t, env, "agent.configure", `{"th_cpu":88}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(execs) != 1 || !strings.HasPrefix(execs[0], "web-1 root=true") || !strings.Contains(execs[0], "th_cpu=88") || !strings.Contains(sum, "1/1") {
		t.Fatalf("push: %v %q %v", err, sum, execs)
	}
	if st := env.Core.AgentState(ctx, "web-1"); st.ConfPending {
		t.Error("still pending after the push")
	}
	// nothing pending: nothing sent
	execs = nil
	if _, sum, _, err = agentCall(t, env, "agent.configure", `{}`); err != nil || len(execs) != 0 || !strings.Contains(sum, "没有") {
		t.Errorf("idle: %q %v %v", sum, err, execs)
	}

	// one server gets its own setting, starting from what it uses now; reset takes it away again
	if _, _, _, err := agentCall(t, env, "agent.configure", `{"servers":["db-1"],"route_targets":[],"push":false}`); err != nil {
		t.Fatal(err)
	}
	got, own, _ := env.Core.AgentConfig(ctx, "db-1")
	if !own || len(got.RouteTargets) != 0 || got.ThCPU != 88 || got.ThMinutes != 10 {
		t.Errorf("db-1: %+v %v", got, own)
	}
	if g, _, _ := env.Core.AgentConfig(ctx, ""); len(g.RouteTargets) != 2 {
		t.Errorf("global was changed by a per-server call: %+v", g)
	}
	if _, _, _, err := agentCall(t, env, "agent.configure", `{"servers":["db-1"],"reset":true,"push":false}`); err != nil {
		t.Fatal(err)
	}
	if _, own, _ := env.Core.AgentConfig(ctx, "db-1"); own {
		t.Error("reset left the own setting")
	}
	// the stored setting cannot be written through settings.set (it has no type the checks could apply)
	if _, _, _, err := agentCall(t, env, "settings.set", `{"key":"agent.conf.global","value":"{}"}`); err == nil {
		t.Error("the configuration was written through settings.set")
	}
}

func fakeAgentTemplates(t *testing.T) []templates.Template {
	t.Helper()
	old := core.AgentTemplates
	t.Cleanup(func() { core.AgentTemplates = old })
	list := []templates.Template{
		{ID: agent.TemplateInstall, Root: true, Result: true, Params: []templates.Param{{Name: agent.ParamConfig, Type: templates.TString}}, Scripts: map[string]string{"linux": "install {{配置}}"}},
		{ID: agent.TemplateConfigure, Root: true, Result: true, Params: []templates.Param{{Name: agent.ParamConfig, Type: templates.TString}}, Scripts: map[string]string{"linux": "configure {{配置}}"}},
		{ID: agent.TemplateUninstall, Root: true, Result: true, Params: []templates.Param{{Name: agent.ParamDeleteData, Type: templates.TBool}}, Scripts: map[string]string{"linux": "uninstall {{#if 删除历史数据}}purge{{/if}}"}},
	}
	core.AgentTemplates = func() ([]templates.Template, error) { return list, nil }
	return list
}

func TestAgentInstallAndUninstallRunAsRoot(t *testing.T) {
	env, host, _ := testEnv(t)
	fakeAgentTemplates(t)
	old := agent.BuildRead
	defer func() { agent.BuildRead = old }()
	agent.BuildRead = func(remote.Family, ...remote.Arg) (remote.Script, error) { return remote.Script{Command: "x"}, nil }
	env.Core.ReadRunner = func(string) remote.Runner {
		return func(context.Context, remote.Script, func([]byte)) ([]byte, int, error) {
			return []byte(`__VPSM__{"v":1,"kind":"agent","installed":true,"fmt":2,"version":2,"install_id":"new1","installed_at":1763000000,"scheduler":"systemd"}` + "\n"), 0, nil
		}
	}
	var mu sync.Mutex
	type call struct {
		id, stdin string
		root      bool
	}
	var calls []call
	failDB := true
	env.Core.Exec = func(_ context.Context, id, command string, stdin []byte, root bool) (sshx.ExecResult, error) {
		mu.Lock()
		calls = append(calls, call{id, string(stdin), root})
		mu.Unlock()
		if id == "db-1" && failDB {
			return sshx.ExecResult{Stdout: []byte(`__VPSM_RESULT__{"ok":false,"error":"no systemd and no cron"}` + "\n"), ExitCode: 1}, nil
		}
		return sshx.ExecResult{Stdout: []byte(`__VPSM_RESULT__{"ok":true,"summary":"installed v2"}` + "\n")}, nil
	}
	data, sum, asked, err := agentCall(t, env, "agent.install", `{"servers":["web-1","db-1"]}`)
	if err != nil || asked != 1 || host.Reloads == 0 {
		t.Fatalf("%v %d %d", err, asked, host.Reloads)
	}
	if !strings.Contains(sum, "1 台成功") || !strings.Contains(sum, "1 台失败") {
		t.Errorf("summary %q", sum)
	}
	res := map[string]map[string]any{}
	for _, r := range data["results"].([]any) {
		m := r.(map[string]any)
		res[m["server"].(string)] = m
	}
	if res["web-1"]["ok"] != true || res["web-1"]["summary"] != "installed v2" || res["db-1"]["ok"] != false || res["db-1"]["error"] != "no systemd and no cron" {
		t.Errorf("results %v", res)
	}
	for _, c := range calls {
		if !c.root || !strings.Contains(c.stdin, "internet_targets=") {
			t.Errorf("call %+v: root and the rendered configuration are expected", c)
		}
	}
	if !env.Core.AgentState(context.Background(), "web-1").Installed || env.Core.AgentState(context.Background(), "db-1").Installed {
		t.Error("states do not follow the results")
	}

	// uninstall: high risk, asks; data deletion reaches the script
	calls = nil
	failDB = false
	_, _, asked, err = agentCall(t, env, "agent.uninstall", `{"servers":["web-1"],"delete_data":true}`)
	if err != nil || asked != 1 || len(calls) != 1 || !strings.Contains(calls[0].stdin, "purge") {
		t.Fatalf("uninstall: %v %d %+v", err, asked, calls)
	}
	if env.Core.AgentState(context.Background(), "web-1").Installed {
		t.Error("still installed")
	}
	// without approval nothing runs
	calls = nil
	_, err = Default(env).Call(context.Background(), Caller{Source: "test"}, "agent.uninstall", json.RawMessage(`{"servers":["web-1"]}`))
	if err == nil || len(calls) != 0 {
		t.Errorf("an unapproved uninstall ran: %v %v", err, calls)
	}
	if _, _, _, err := agentCall(t, env, "agent.install", `{}`); err == nil {
		t.Error("install without servers")
	}
	if _, _, _, err := agentCall(t, env, "agent.install", `{"servers":["ghost"]}`); err == nil {
		t.Error("install on an unknown server")
	}
}

func TestAgentHistoryCharts(t *testing.T) {
	env, _, _ := testEnv(t)
	data, _, asked, err := agentCall(t, env, "agent.history_charts", `{"server":"web-1","days":7}`)
	if err != nil || asked != 0 {
		t.Fatal(err, asked)
	}
	if n := data["connectivity"].(map[string]any); n["recorded"] != false {
		t.Errorf("nothing recorded yet: %v", n)
	}
	if data["note"] == nil {
		t.Error("a host that was never read gets a note")
	}

	seedAgent(t, env, "web-1")
	data, _, asked, err = agentCall(t, env, "agent.history_charts", `{"server":"web-1","days":30}`)
	if err != nil || asked != 0 {
		t.Fatal(err, asked)
	}
	net := data["connectivity"].(map[string]any)
	if net["recorded"] != true || net["outages"] != float64(1) || net["outage_seconds"] != float64(600) {
		t.Errorf("connectivity: %v", net)
	}
	if a := net["availability_percent"].(float64); a <= 99 || a >= 100 {
		t.Errorf("availability %v", a)
	}
	if n := len(net["series"].([]any)); n == 0 || n > 48 {
		t.Errorf("connectivity series of %d points", n)
	}
	cpu := data["cpu"].(map[string]any)
	if cpu["recorded"] != true || cpu["peak_percent"] != float64(30) || cpu["alert_threshold_percent"] == nil {
		t.Errorf("cpu: %v", cpu)
	}
	if n := len(cpu["series"].([]any)); n == 0 || n > 48 {
		t.Errorf("cpu series of %d points", n)
	}
	if data["traffic"].(map[string]any)["recorded"] != false {
		t.Errorf("no traffic was seeded: %v", data["traffic"])
	}
	for _, bad := range []string{`{"server":"nope"}`, `{"server":"web-1","days":0}`, `{"server":"web-1","days":401}`, `{}`} {
		if _, _, _, err := agentCall(t, env, "agent.history_charts", bad); err == nil {
			t.Errorf("%s should fail", bad)
		}
	}
}
