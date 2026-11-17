package actions

// The ops domain: read the monitor status of servers, run a command or a template on them, run network and
// performance tests and read their history. It matches what the in-app assistant's built-in tools do (see
// internal/assistant/tools.go and internal/gui/aiexec.go); redaction of what comes back is the assistant layer's job.
//
// Servers are always addressed by alias. Commands given to ops.run_command must not contain passwords or keys: the
// command is shown in the approval text and in the audit trail as it is (only Secret parameters are masked, and this
// action has none). Template arguments are passed to Render as they are.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

const (
	opsOutputLimit = 8 << 10  // bytes of output per server returned for a command
	opsTplLimit    = 64 << 10 // the same for a template (result markers must stay whole)
	opsCanaryAbove = 3        // a changing command on more servers than this starts with one
	opsExecTimeout = 5 * time.Minute
	// opsJobTimeout limits a command run on servers; a template's own `timeout` (default opsTplDefaultTimeout, as in
	// the command spec) replaces it, so the xray install that declares 1200 s is not cut at 10 minutes.
	opsJobTimeout        = 10 * time.Minute
	opsTplDefaultTimeout = 30 * time.Minute
)

// rootKey marks a context whose command is to be run as root.
type rootKey struct{}

// opsRunner is the seam to the outside world: tests replace it so that no SSH connection is needed.
var opsRunner = struct {
	// Exec runs a command line (with its stdin) on the server `id`.
	Exec func(ctx context.Context, e *Env, id, command string, stdin []byte) (sshx.ExecResult, error)
	// Test runs one kind of test on the server `id`.
	Test func(ctx context.Context, e *Env, id, kind string) (any, error)
}{
	Exec: func(ctx context.Context, e *Env, id, command string, stdin []byte) (sshx.ExecResult, error) {
		t, err := e.Core.Resolve(ctx, id)
		if err != nil {
			return sshx.ExecResult{}, err
		}
		if root, _ := ctx.Value(rootKey{}).(bool); root {
			command, stdin = remote.Elevate(command, stdin, t.Password)
		}
		if _, has := ctx.Deadline(); !has { // a job run sets its own (the template's) limit
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, opsExecTimeout)
			defer cancel()
		}
		return e.Core.Pool.Exec(ctx, t, command, stdin, ExecOutputFrom(ctx))
	},
	Test: func(ctx context.Context, e *Env, id, kind string) (any, error) { return e.Core.RunTest(ctx, id, kind) },
}

func init() { register(opsActions) }

func opsActions() []Action {
	serversParam := func(required bool, desc string) Param {
		return Param{Name: "servers", Type: Strings, Required: required, Desc: desc}
	}
	return []Action{
		{
			Domain: "ops", Op: "status",
			Summary: "Read the latest monitor snapshot (CPU, memory, disk, load, uptime, OS, online state) of servers. Servers are given by alias; without `servers` all servers are read.",
			Params:  []Param{serversParam(false, "Server aliases; omit for all servers.")},
			Risk:    risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("读取服务器状态：%s"), serverText(a.Strings("servers")))
			},
			Run: opsStatus,
		},
		{
			Domain: "ops", Op: "run_command",
			Summary: "Run a shell command (PowerShell on Windows servers) on one or more servers in parallel and return exit code and output (about 8 KB) per server. Commands that only read are low risk and run without approval; others need the user's approval. A changing command on more than 3 servers runs on the first one first and goes on only if that succeeded. The command is shown and audited as written: never put passwords or keys in it.",
			Params: []Param{
				serversParam(true, "Server aliases."),
				{Name: "command", Type: String, Required: true, Desc: "The command line or script to run."},
				{Name: "reason", Type: String, Desc: "Why it is run, shown to the user in the approval."},
			},
			Risk: risk.Medium,
			RiskOf: func(a Args) risk.Level {
				return classifyCommand(a.Str("command"))
			},
			Describe: func(a Args) string {
				s := fmt.Sprintf(i18n.Tr("在 %s 上执行命令：%s"), serverText(a.Strings("servers")), oneLine(a.Str("command"), 200))
				if r := strings.TrimSpace(a.Str("reason")); r != "" {
					s += i18n.Tr("（原因：") + oneLine(r, 100) + "）"
				}
				return s
			},
			Run: opsRunCommand,
		},
		{
			Domain: "ops", Op: "run_template",
			Summary: "Run a command template (see template.list) on one or more servers: the script for each server's OS is rendered with `params` and run in parallel; per-server exit code and output are returned, including any __VPSM_RESULT__ / __VPSM_XRAY__ result line untouched. Risk is the higher of the template's declared risk and what its script does.",
			Params: []Param{
				{Name: "template", Type: String, Required: true, Desc: "Template id."},
				serversParam(true, "Server aliases."),
				{Name: "params", Type: Object, Desc: "Values of the template's parameters by name."},
				{Name: "reason", Type: String, Desc: "Why it is run, shown to the user in the approval."},
			},
			Risk:     risk.Medium,
			RiskIn:   opsTemplateRisk,
			Describe: opsTemplateDescribe,
			MaskIn:   opsTemplateMask,
			Run:      opsRunTemplate,
		},
		{
			Domain: "ops", Op: "test",
			Summary: "Run a network or performance test on servers: latency (connect latency to the SSH port) and route (return route to the carriers) are low risk; speed (downloads a test file on the server, up to 100 MB of traffic) and bench (CPU, disk and memory benchmark, 1-2 minutes of load) need the user's approval. Results are stored in the test history.",
			Params: []Param{
				{Name: "kind", Type: Enum, Required: true, Enum: []string{"latency", "route", "speed", "bench"}, Desc: "Which test."},
				serversParam(true, "Server aliases."),
				{Name: "reason", Type: String, Desc: "Why it is run, shown to the user in the approval."},
			},
			Risk: risk.Medium,
			RiskOf: func(a Args) risk.Level {
				if k := a.Str("kind"); k == nettest.KindLatency || k == nettest.KindRoute {
					return risk.Low
				}
				return risk.Medium
			},
			Describe: func(a Args) string {
				what := map[string]string{
					"latency": i18n.Tr("延迟测试"),
					"route":   i18n.Tr("回程路由测试"),
					"speed":   i18n.Tr("带宽测速：在服务器上下载测速文件（默认最多 100 MB 流量，约 10 秒）"),
					"bench":   i18n.Tr("性能基准：CPU、磁盘、内存测试（约 1–2 分钟，期间服务器负载升高）"),
				}[a.Str("kind")]
				return fmt.Sprintf(i18n.Tr("在 %s 上做%s"), serverText(a.Strings("servers")), what)
			},
			Covers: []string{"RunTest", "TestLatency", "TestRoute", "TestSpeed", "TestBench"},
			Run:    opsTest,
		},
		{
			Domain: "ops", Op: "test_history",
			Summary: "Read the stored test results of one server: `history` (newest first), `compare` (the two newest results of a kind, what changed) or `report` (the summary report built from the newest results).",
			Params: []Param{
				{Name: "server", Type: String, Required: true, Desc: "Server alias."},
				{Name: "what", Type: Enum, Enum: []string{"history", "compare", "report"}, Default: "history", Desc: "What to read."},
				{Name: "kind", Type: Enum, Enum: []string{"latency", "route", "speed", "bench", "media", "reputation"}, Desc: "Test kind: required for compare, optional filter for history."},
				{Name: "limit", Type: Int, Default: 10, Desc: "Most results for history (1-100)."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("读取 %s 的测试记录"), a.Str("server"))
			},
			Covers: []string{"TestHistory", "TestCompare", "TestReport"},
			Run:    opsTestHistory,
		},
	}
}

// ---- helpers

func serverText(aliases []string) string {
	if len(aliases) == 0 {
		return i18n.Tr("所有服务器")
	}
	return strings.Join(aliases, ", ")
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func classifyCommand(cmd string) risk.Level {
	rules, err := risk.Default()
	if err != nil || strings.TrimSpace(cmd) == "" {
		return risk.Medium
	}
	return rules.ClassifyReading(cmd)
}

// opsTarget is one server named by the caller.
type opsTarget struct {
	ID, Alias string
	Server    store.Server
}

// opsServers maps aliases to servers. An empty list means all servers when allIfEmpty, else it is an error. An
// unknown alias is a bad_args error that lists the valid ones.
func opsServers(ctx context.Context, e *Env, aliases []string, allIfEmpty bool) ([]opsTarget, error) {
	all, err := e.Core.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	byAlias := map[string]store.Server{}
	var names []string
	for _, s := range all {
		byAlias[s.Alias] = s
		names = append(names, s.Alias)
	}
	var out []opsTarget
	if len(aliases) == 0 {
		if !allIfEmpty {
			return nil, fail("bad_args", ErrBadArgs, "servers is required (valid aliases: %s)", strings.Join(names, ", "))
		}
		for _, s := range all {
			out = append(out, opsTarget{s.ID, s.Alias, s})
		}
		return out, nil
	}
	seen := map[string]bool{}
	for _, al := range aliases {
		s, ok := byAlias[al]
		if !ok {
			return nil, fail("bad_args", ErrBadArgs, "unknown server %q (valid aliases: %s)", al, strings.Join(names, ", "))
		}
		if !seen[al] {
			seen[al] = true
			out = append(out, opsTarget{s.ID, s.Alias, s})
		}
	}
	return out, nil
}

func opsPct(used, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(int(float64(used)/float64(total)*1000+0.5)) / 10
}

// ---- ops.status

func opsStatus(ctx context.Context, e *Env, a Args) (Result, error) {
	targets, err := opsServers(ctx, e, a.Strings("servers"), true)
	if err != nil {
		return Result{}, err
	}
	out := map[string]any{}
	online := 0
	for _, t := range targets {
		sn, ok := e.Core.Monitor.Snapshot(t.ID)
		if !ok {
			out[t.Alias] = map[string]any{"error": "no monitor data for this server yet"}
			continue
		}
		m := map[string]any{"status": string(sn.Status), "online": sn.Status != monitor.Offline && sn.Status != monitor.NoCred, "reasons": sn.Reasons,
			"load": sn.Load, "uptime_seconds": int(sn.Uptime.Seconds()), "cpus": sn.NCPU}
		if sn.Status == monitor.NoCred {
			m["credential_missing"] = sn.Cred
		}
		if sn.Status != monitor.Offline && sn.Status != monitor.NoCred {
			online++
		}
		if sn.HasRates {
			m["cpu_percent"] = sn.CPU
			m["net_rx_bps"], m["net_tx_bps"] = sn.RXBps, sn.TXBps
		}
		if sn.MemTotal > 0 {
			m["mem_percent"] = opsPct(sn.MemUsed, sn.MemTotal)
			m["mem_used"], m["mem_total"] = sn.MemUsed, sn.MemTotal
		}
		if sn.DiskTotal > 0 {
			m["disk_percent"] = opsPct(sn.DiskUsed, sn.DiskTotal)
			m["disk_used"], m["disk_total"] = sn.DiskUsed, sn.DiskTotal
		}
		if sn.Err != "" {
			m["last_error"] = sn.Err
		}
		if si := sn.Sysinfo; si != nil {
			m["os"], m["kernel"] = si.OS.Name, si.Kernel
		}
		out[t.Alias] = m
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("%d 台服务器，%d 台在线"), len(targets), online), Data: out}, nil
}

// ---- running scripts

// opsJob is one server's share of a run, already rendered for its OS.
type opsJob struct {
	t       opsTarget
	command string
	stdin   []byte
	root    bool // run as root (sudo, with the login password when there is one)
	skip    string
	timeout time.Duration // the command's own limit (a template's `timeout`); 0 = opsJobTimeout
}

// opsEntry is one server's result.
type opsEntry struct {
	Server   string `json:"server"`
	Status   string `json:"status"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Output   string `json:"output,omitempty"`
	Error    string `json:"error,omitempty"`
}

// shellJob builds the command line of a script for a server: sh -s with the script on stdin, PowerShell on Windows.
func shellJob(t opsTarget, script string, asRoot bool) opsJob {
	if t.Server.OSFamily == "windows" {
		cmd, in := remote.PowerShellAuto(script)
		return opsJob{t: t, command: cmd, stdin: in}
	}
	return opsJob{t: t, command: "sh -s", stdin: []byte(script + "\n"), root: asRoot}
}

// runJobs executes the jobs through the jobs package (3 at a time). With canary the first runs alone and the others
// only start when it succeeded.
func runJobs(ctx context.Context, e *Env, list []opsJob, canary bool, limit int) (entries []opsEntry, canaryFailed bool, counts map[jobs.Status]int) {
	byID := map[string]opsJob{}
	items := make([]jobs.Item, len(list))
	for i, j := range list {
		byID[j.t.ID] = j
		items[i] = jobs.Item{ServerID: j.t.ID, Target: sshx.Target{ID: j.t.ID}, Command: j.command, Stdin: j.stdin, Skip: j.skip}
	}
	// whoever listens (the assistant's conversation) sees each server's state and its output as it arrives
	hp := HostProgressFrom(ctx)
	exec := func(ctx context.Context, t sshx.Target, command string, stdin []byte, onOutput func([]byte)) (sshx.ExecResult, error) {
		if byID[t.ID].root {
			ctx = context.WithValue(ctx, rootKey{}, true)
		}
		if hp != nil {
			ctx = JobOutputSink(ctx, onOutput)
		}
		return opsRunner.Exec(ctx, e, t.ID, command, stdin)
	}
	var timeout time.Duration
	for _, j := range list {
		timeout = max(timeout, j.timeout)
	}
	if timeout <= 0 {
		timeout = opsJobTimeout
	}
	jr := jobs.Start(exec, items, jobs.Options{Concurrency: 3, Canary: canary, OutputLimit: limit, Timeout: timeout})
	// the caller giving up (the user stops the assistant, the MCP client goes away) stops the commands on the servers
	stop := context.AfterFunc(ctx, jr.Cancel)
	defer stop()
	type res struct {
		status jobs.Status
		code   int
		out    string
		err    string
	}
	results := map[string]res{}
	for _, j := range list {
		ReportJob(hp, j.t.Alias, jobs.Event{Kind: jobs.EvStatus, ServerID: j.t.ID, Status: jobs.Queued})
	}
	for ev := range jr.Events() {
		ReportJob(hp, byID[ev.ServerID].t.Alias, ev)
		switch ev.Kind {
		case jobs.EvStatus:
			if ev.Status != jobs.Queued && ev.Status != jobs.Running {
				results[ev.ServerID] = res{ev.Status, ev.ExitCode, string(ev.Output), ev.Err}
			}
		case jobs.EvCanaryDone, jobs.EvPaused:
			ok := ev.Status == jobs.OK
			canaryFailed = !ok
			jr.Continue(ok)
		}
	}
	counts = map[jobs.Status]int{}
	for _, j := range list {
		r, ok := results[j.t.ID]
		if !ok {
			r = res{status: jobs.Cancelled}
		}
		counts[r.status]++
		en := opsEntry{Server: j.t.Alias, Status: string(r.status), Output: clipOutput(r.out, limit), Error: r.err}
		if r.status == jobs.Skipped && en.Error == "" {
			en.Error = j.skip
		}
		if r.status == jobs.OK || r.status == jobs.Failed {
			c := r.code
			en.ExitCode = &c
		}
		entries = append(entries, en)
	}
	return entries, canaryFailed, counts
}

var resultMarkers = []string{"__VPSM_RESULT__", "__VPSM_XRAY__"}

// clipOutput keeps the head and the tail of a long output. Result marker lines are never cut: they are taken out
// first and put back after the clipped text.
func clipOutput(s string, n int) string {
	if len(s) <= n {
		return s
	}
	var keep, rest []string
	for _, l := range strings.Split(s, "\n") {
		marked := false
		for _, m := range resultMarkers {
			if strings.HasPrefix(l, m) {
				marked = true
			}
		}
		if marked {
			keep = append(keep, l)
		} else {
			rest = append(rest, l)
		}
	}
	body := strings.Join(rest, "\n")
	if len(body) > n {
		body = body[:n/2] + i18n.Tr("\n…（已截断）…\n") + body[len(body)-n/2:]
	}
	if len(keep) == 0 {
		return body
	}
	return strings.TrimRight(body, "\n") + "\n" + strings.Join(keep, "\n")
}

func runSummary(counts map[jobs.Status]int, canary bool, first string) string {
	sum := fmt.Sprintf(i18n.Tr("%d 台成功"), counts[jobs.OK])
	if n := counts[jobs.Failed]; n > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 台失败"), n)
	}
	if n := counts[jobs.Cancelled]; n > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 台未执行"), n)
	}
	if n := counts[jobs.Skipped]; n > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 台跳过"), n)
	}
	if canary {
		sum += i18n.Tr("（先灰度 ") + first + i18n.Tr("）")
	}
	return sum
}

func runResult(ctx context.Context, e *Env, list []opsJob, lvl risk.Level, limit int) Result {
	canary := lvl >= risk.Medium && len(list) > opsCanaryAbove
	entries, failed, counts := runJobs(ctx, e, list, canary, limit)
	body := map[string]any{"results": entries}
	if canary {
		body["canary"] = list[0].t.Alias
		if failed {
			body["note"] = "the first server failed, so the others were not run"
		}
	}
	first := ""
	if len(list) > 0 {
		first = list[0].t.Alias
	}
	return Result{Summary: runSummary(counts, canary, first), Data: body}
}

func opsRunCommand(ctx context.Context, e *Env, a Args) (Result, error) {
	cmd := a.Str("command")
	if strings.TrimSpace(cmd) == "" {
		return Result{}, fail("bad_args", ErrBadArgs, "command is empty")
	}
	targets, err := opsServers(ctx, e, a.Strings("servers"), false)
	if err != nil {
		return Result{}, err
	}
	list := make([]opsJob, len(targets))
	for i, t := range targets {
		list[i] = shellJob(t, cmd, false)
	}
	return runResult(ctx, e, list, classifyCommand(cmd), opsOutputLimit), nil
}

// ---- templates

func findTemplate(ctx context.Context, e *Env, id string) (templates.Template, error) {
	all, err := templates.All(ctx, e.Core.Store)
	if err != nil {
		return templates.Template{}, err
	}
	var ids []string
	for _, t := range all {
		if t.ID == id {
			return t, nil
		}
		ids = append(ids, t.ID)
	}
	return templates.Template{}, fail("bad_args", ErrBadArgs, "no template %q (valid ids: %s)", id, strings.Join(ids, ", "))
}

// opsTemplateRisk is the higher of the declared risk and the rating of every script once rendered; a template that
// cannot be rendered is Medium at least. An unknown id is rated High, the safe answer
// (Run reports it after the approval).
func opsTemplateRisk(e *Env, a Args) risk.Level {
	lvl := risk.Medium
	tpl, ok := templateFor(e, a.Str("template"))
	if !ok {
		return risk.High
	}
	if d, err := risk.ParseLevel(tpl.Risk); err == nil {
		lvl = d
	}
	rules, err := risk.Default()
	if err != nil {
		return max(lvl, risk.Medium)
	}
	for _, s := range tpl.Scripts {
		r, err := tpl.Render(s, a.Obj("params"), false)
		if err != nil {
			return max(lvl, risk.Medium)
		}
		lvl = max(lvl, rules.ClassifyReading(r))
	}
	return lvl
}

// opsTemplateMask hides the values of the template's secret parameters in the audit copy of the arguments: the
// parameters are one Object argument, so the registry cannot tell which of them are secret by itself.
func opsTemplateMask(e *Env, a Args, m map[string]any) {
	params, ok := m["params"].(map[string]any)
	if !ok {
		return
	}
	tpl, ok := templateFor(e, a.Str("template"))
	if !ok {
		return
	}
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	for _, n := range tpl.SecretNames() {
		if _, ok := cp[n]; ok {
			cp[n] = "***"
		}
	}
	m["params"] = cp
}

// templateFor finds a template among built-in and user templates (only the built-in ones when there is no Env).
func templateFor(e *Env, id string) (templates.Template, bool) {
	if e != nil && e.Core != nil && e.Core.Store != nil {
		if all, err := templates.All(context.Background(), e.Core.Store); err == nil {
			for _, t := range all {
				if t.ID == id {
					return t, true
				}
			}
			return templates.Template{}, false
		}
	}
	return opsLookup(id)
}

// opsLookup is where RiskOf (which has no Env) finds the templates: the built-in ones.
var opsLookup = func(id string) (templates.Template, bool) {
	all, err := templates.Builtin()
	if err != nil {
		return templates.Template{}, false
	}
	for _, t := range all {
		if t.ID == id {
			return t, true
		}
	}
	return templates.Template{}, false
}

func opsTemplateDescribe(a Args) string {
	name := a.Str("template")
	if tpl, ok := opsLookup(name); ok && tpl.Name != "" {
		name = tpl.Name + " (" + tpl.ID + ")"
	}
	s := fmt.Sprintf(i18n.Tr("在 %s 上运行指令：%s"), serverText(a.Strings("servers")), name)
	if r := strings.TrimSpace(a.Str("reason")); r != "" {
		s += i18n.Tr("（原因：") + oneLine(r, 100) + "）"
	}
	return s
}

func opsRunTemplate(ctx context.Context, e *Env, a Args) (Result, error) {
	tpl, err := findTemplate(ctx, e, a.Str("template"))
	if err != nil {
		return Result{}, err
	}
	targets, err := opsServers(ctx, e, a.Strings("servers"), false)
	if err != nil {
		return Result{}, err
	}
	params := map[string]any(a.Obj("params"))
	lvl := risk.Medium
	if d, err := risk.ParseLevel(tpl.Risk); err == nil {
		lvl = d
	}
	rules, _ := risk.Default()
	list := make([]opsJob, 0, len(targets))
	for _, t := range targets {
		windows := t.Server.OSFamily == "windows"
		fam := ""
		if windows {
			fam = "windows"
		} else if sn, ok := e.Core.Monitor.Snapshot(t.ID); ok && sn.Sysinfo != nil {
			fam = sn.Sysinfo.PkgFamily()
		}
		_, script, ok := tpl.ScriptFor(fam)
		if !ok {
			list = append(list, opsJob{t: t, skip: i18n.Tr("这个指令不适用于这台服务器的系统")})
			continue
		}
		script, err := tpl.Render(script, params, windows)
		if err != nil {
			return Result{}, fail("bad_args", ErrBadArgs, "template %q: %v", tpl.ID, err)
		}
		if rules != nil {
			lvl = max(lvl, rules.ClassifyReading(script))
		}
		j := shellJob(t, script, tpl.Root)
		j.timeout = time.Duration(tpl.Timeout) * time.Second
		if j.timeout <= 0 {
			j.timeout = opsTplDefaultTimeout
		}
		list = append(list, j)
	}
	return runResult(ctx, e, list, lvl, opsTplLimit), nil
}

// ---- tests

func opsTest(ctx context.Context, e *Env, a Args) (Result, error) {
	kind := a.Str("kind")
	targets, err := opsServers(ctx, e, a.Strings("servers"), false)
	if err != nil {
		return Result{}, err
	}
	out := make([]any, len(targets))
	errs := make([]error, len(targets))
	done := make(chan int, len(targets))
	sem := make(chan struct{}, 3)
	for i, t := range targets {
		go func() {
			sem <- struct{}{}
			defer func() { <-sem; done <- i }()
			out[i], errs[i] = opsRunner.Test(ctx, e, t.ID, kind)
		}()
	}
	for range targets {
		<-done
	}
	data := map[string]any{}
	fails := 0
	for i, t := range targets {
		if errs[i] != nil {
			data[t.Alias] = map[string]any{"error": errs[i].Error()}
			fails++
			continue
		}
		data[t.Alias] = out[i]
	}
	sum := fmt.Sprintf(i18n.Tr("%d 台"), len(targets))
	if fails > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 台失败"), fails)
	}
	return Result{Summary: sum, Data: data}, nil
}

func opsTestHistory(ctx context.Context, e *Env, a Args) (Result, error) {
	targets, err := opsServers(ctx, e, []string{a.Str("server")}, false)
	if err != nil {
		return Result{}, err
	}
	id := targets[0].ID
	kind := a.Str("kind")
	what := a.Str("what")
	if what == "" {
		what = "history"
	}
	switch what {
	case "history":
		limit := a.Int("limit")
		if limit <= 0 {
			limit = 10
		}
		limit = min(limit, 100)
		rows, err := e.Core.TestHistory(ctx, id, kind, limit)
		if err != nil {
			return Result{}, err
		}
		type row struct {
			Kind   string          `json:"kind"`
			Time   string          `json:"time"`
			Result json.RawMessage `json:"result"`
		}
		out := make([]row, 0, len(rows))
		for _, r := range rows {
			js := json.RawMessage(r.JSON)
			if !json.Valid(js) {
				js, _ = json.Marshal(r.JSON)
			}
			if r.Kind == nettest.KindRoute { // the trailing "* * *" hops say nothing and cost tokens
				var rr nettest.RouteResult
				if json.Unmarshal(js, &rr) == nil {
					if rr = rr.Trimmed(); rr.HopsOmitted > 0 {
						if b, err := json.Marshal(rr); err == nil {
							js = b
						}
					}
				}
			}
			out = append(out, row{r.Kind, time.Unix(r.TS, 0).Format(time.RFC3339), js})
		}
		return Result{Summary: fmt.Sprintf(i18n.Tr("%d 条记录"), len(out)), Data: out}, nil
	case "compare":
		if kind == "" {
			return Result{}, fail("bad_args", ErrBadArgs, "kind is required for compare")
		}
		changes, ok, err := e.Core.TestCompare(ctx, id, kind)
		if err != nil {
			return Result{}, err
		}
		if !ok {
			return Result{Summary: i18n.Tr("记录不足两条，无法对比"), Data: map[string]any{"comparable": false}}, nil
		}
		return Result{Summary: fmt.Sprintf(i18n.Tr("%d 项变化"), len(changes)), Data: map[string]any{"comparable": true, "changes": changes}}, nil
	case "report":
		rep, err := e.Core.TestReport(ctx, id)
		if err != nil {
			return Result{}, err
		}
		return Result{Summary: i18n.Tr("测试报告"), Data: rep}, nil
	}
	return Result{}, errors.New("unreachable")
}
