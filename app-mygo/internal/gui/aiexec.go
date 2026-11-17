package gui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// guiExec gives the assistant engine its hands: it reads snapshots and runs commands through the
// app's core. Methods run on engine goroutines, so nothing here touches view state.
type guiExec struct{ a *App }

const maxCmdOutput = 64 << 10

func (e guiExec) Servers(ctx context.Context) ([]assistant.ServerInfo, error) {
	list, err := e.a.Core.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]assistant.ServerInfo, 0, len(list))
	for _, s := range list {
		info := assistant.ServerInfo{ID: s.ID, Alias: s.Alias, Group: s.Group, Tags: s.Tags, OS: s.OSFamily, Online: true}
		if info.OS == "" {
			info.OS = "linux"
		}
		if sn, ok := e.a.Core.Monitor.Snapshot(s.ID); ok && (sn.Status == monitor.Offline || sn.Status == monitor.NoCred) {
			info.Online = false
		}
		r := redact.Server{Alias: s.Alias, User: s.Username}
		if net.ParseIP(s.Host) != nil {
			r.IP = s.Host
		} else {
			r.Hostname = s.Host
		}
		// Credentials are read only to be recognised and replaced; they are never part of any message.
		if t, err := e.a.Core.Resolve(ctx, s.ID); err == nil {
			r.Password, r.Passphrase = t.Password, t.KeyPass
		}
		info.Redact = r
		out = append(out, info)
	}
	return out, nil
}

func (e guiExec) Status(ctx context.Context, id string) (any, error) {
	sn, ok := e.a.Core.Monitor.Snapshot(id)
	if !ok {
		return nil, errors.New(tr("还没有这台服务器的采集数据"))
	}
	m := map[string]any{"status": string(sn.Status), "reasons": sn.Reasons, "load": sn.Load, "uptime_seconds": int(sn.Uptime.Seconds()), "cpus": sn.NCPU}
	if sn.HasRates {
		m["cpu_percent"] = sn.CPU
	}
	if sn.MemTotal > 0 {
		m["mem_percent"] = pct(sn.MemUsed, sn.MemTotal)
		m["mem_used"], m["mem_total"] = sn.MemUsed, sn.MemTotal
	}
	if sn.DiskTotal > 0 {
		m["disk_percent"] = pct(sn.DiskUsed, sn.DiskTotal)
	}
	if sn.Err != "" {
		m["last_error"] = sn.Err
	}
	if si := sn.Sysinfo; si != nil {
		m["os"], m["kernel"] = si.OS.Name, si.Kernel
	}
	return m, nil
}

func (e guiExec) Traffic(ctx context.Context, id string) (any, error) {
	if m, ok := e.a.trafficForAssistant(id); ok {
		return m, nil
	}
	since := time.Now().Add(-24 * time.Hour).Unix()
	samples, err := e.a.Core.Store.Samples(ctx, id, since)
	if err != nil {
		return nil, err
	}
	var rx, tx float64
	n := 0
	for _, s := range samples {
		if s.RXBps != nil && s.TXBps != nil {
			rx, tx, n = rx+*s.RXBps, tx+*s.TXBps, n+1
		}
	}
	m := map[string]any{"samples_24h": len(samples)}
	if n > 0 {
		m["avg_rx_mbps"], m["avg_tx_mbps"] = rx/float64(n)*8/1e6, tx/float64(n)*8/1e6
	}
	return m, nil
}

func (e guiExec) Billing(ctx context.Context, id string) (any, error) {
	if m, ok := e.a.billingForAssistant(ctx, id); ok {
		return m, nil
	}
	all, err := e.a.Core.Store.AllBilling(ctx)
	if err != nil {
		return nil, err
	}
	b, ok := all[id]
	if !ok {
		return nil, errors.New(tr("这台服务器没有填写费用信息"))
	}
	return b, nil
}

// run executes a script on a server; an error means it could not run at all.
func (e guiExec) run(ctx context.Context, id, script string, root bool) (assistant.CmdResult, error) {
	sv, ok := e.a.Core.Server(id)
	if !ok {
		return assistant.CmdResult{}, fmt.Errorf(tr("服务器 %s 不存在"), id)
	}
	t, err := e.a.Core.Resolve(ctx, id)
	if err != nil {
		return assistant.CmdResult{}, err
	}
	cmd, stdin := "sh -s", []byte(script+"\n")
	if sv.OSFamily == "windows" {
		cmd, stdin = remote.PowerShellAuto(script)
	} else if root {
		cmd, stdin = remote.Elevate(cmd, stdin, t.Password)
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	// a command the assistant runs shows its output in the conversation as it arrives (actions.WithExecOutput)
	res, err := e.a.Core.Pool.Exec(cctx, t, cmd, stdin, actions.ExecOutputFrom(ctx))
	if err != nil {
		return assistant.CmdResult{}, err
	}
	return assistant.CmdResult{ExitCode: res.ExitCode, Output: clip(string(res.Stdout)+string(res.Stderr), maxCmdOutput)}, nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n/2] + tr("\n…（已截断）…\n") + s[len(s)-n/2:]
}

func (e guiExec) Command(ctx context.Context, id, command string) (assistant.CmdResult, error) {
	return e.run(ctx, id, command, false)
}

func (e guiExec) PlanTemplate(ctx context.Context, templateID string, params map[string]any) (assistant.TemplatePlan, error) {
	tpl, err := e.a.findTemplate(templateID)
	if err != nil {
		return assistant.TemplatePlan{}, err
	}
	lvl, _ := risk.ParseLevel(tpl.Risk)
	plan := assistant.TemplatePlan{Name: tpl.Name, Risk: lvl, Secret: tpl.SecretNames()}
	// what the approval card and the job history show: the secret parameters masked
	masked := make(map[string]any, len(params))
	for k, v := range params {
		masked[k] = v
	}
	for _, n := range plan.Secret {
		if _, ok := masked[n]; ok {
			masked[n] = "***"
		}
	}
	for _, s := range tpl.Scripts {
		r, err := tpl.Render(s, params, false)
		if err != nil {
			return plan, err
		}
		plan.Scripts = append(plan.Scripts, r)
		if m, err := tpl.Render(s, masked, false); err == nil {
			plan.Shown = append(plan.Shown, m)
		}
	}
	return plan, nil
}

func (e guiExec) Template(ctx context.Context, id, templateID string, params map[string]any) (assistant.CmdResult, error) {
	tpl, err := e.a.findTemplate(templateID)
	if err != nil {
		return assistant.CmdResult{}, err
	}
	sv, ok := e.a.Core.Server(id)
	if !ok {
		return assistant.CmdResult{}, fmt.Errorf(tr("服务器 %s 不存在"), id)
	}
	windows := sv.OSFamily == "windows"
	fam := ""
	if windows {
		fam = "windows"
	} else if sn, ok := e.a.Core.Monitor.Snapshot(id); ok && sn.Sysinfo != nil {
		fam = sn.Sysinfo.PkgFamily()
	}
	_, script, ok := tpl.ScriptFor(fam)
	if !ok {
		return assistant.CmdResult{}, errors.New(tr("这个指令不适用于这台服务器的系统"))
	}
	script, err = tpl.Render(script, params, windows)
	if err != nil {
		return assistant.CmdResult{}, err
	}
	return e.run(ctx, id, script, tpl.Root)
}

func (e guiExec) Test(ctx context.Context, id, kind string) (any, error) {
	return e.a.runAssistantTest(ctx, id, kind)
}

var _ assistant.Executor = guiExec{}

// findTemplate looks a template up among built-in and user templates.
func (a *App) findTemplate(id string) (templates.Template, error) {
	all, err := templates.All(context.Background(), a.Core.Store)
	if err != nil {
		return templates.Template{}, err
	}
	for _, t := range all {
		if t.ID == id {
			return t, nil
		}
	}
	return templates.Template{}, fmt.Errorf(tr("没有 ID 为 %s 的指令"), id)
}
