package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// outputLimit is how much output per server goes back to the model.
const outputLimit = 8 << 10

// canaryThreshold: a changing command on more than this many servers starts with one.
const canaryThreshold = 3

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (s *Session) runTool(ctx context.Context, tc llm.ToolCall, emit func(Event)) {
	name, raw := tc.Function.Name, strings.TrimSpace(tc.Function.Arguments)
	if raw == "" {
		raw = "{}"
	}
	emit(Event{Kind: EvToolStart, Call: tc.ID, Name: name, Args: s.display(raw)})
	live := newLiveReporter(tc.ID, name, emit)
	result, summary, err := s.dispatch(live.with(ctx), name, json.RawMessage(raw), emit)
	live.close()
	ev := Event{Kind: EvToolResult, Call: tc.ID, Name: name}
	if err != nil {
		var te *toolError
		if errors.As(err, &te) {
			ev.ErrCode = te.code
		} else if errors.Is(err, ErrDenied) {
			ev.ErrCode = CodeDenied
		} else {
			ev.ErrCode = CodeExecFailed
		}
		ev.IsError = true
		b, _ := json.Marshal(map[string]string{"error": err.Error(), "code": ev.ErrCode})
		result, summary = string(b), i18n.Tr("错误：")+oneLine(err.Error(), 100)
	}
	red, n := s.redactResult(result) // string by string after decoding: see redact_result.go
	ev.Summary, ev.Redacted = summary, n
	emit(ev)
	s.appendMsg(llm.Message{Role: "tool", ToolCallID: tc.ID, Content: red}, n)
	tj, _ := json.Marshal(map[string]any{"name": name, "tool_call_id": tc.ID, "error_code": ev.ErrCode})
	if s.takeContentFlag() {
		// what the model read from a file stays out of the audit trail (the user saw the summary line)
		s.audit("tool", "["+i18n.Tr("文件内容不记录")+"] "+summary, string(tj))
		return
	}
	s.audit("tool", red, string(tj))
}

func (s *Session) dispatch(ctx context.Context, name string, raw json.RawMessage, emit func(Event)) (string, string, error) {
	if s.cfg.Scope.Kind.Authoring() && !s.authorAllowsTool(name) {
		return "", "", coded(CodeUnknownTool, "unknown tool %q: this assistant only writes and tests the user's own %s", name,
			map[bool]string{true: "commands", false: "plugins"}[s.cfg.Scope.Kind == ScopeAuthorTemplate])
	}
	if res, sum, handled, err := s.actionTool(ctx, name, raw, emit); handled {
		return res, sum, err
	}
	var a struct {
		Filter   string         `json:"filter"`
		Servers  []string       `json:"servers"`
		Command  string         `json:"command"`
		Reason   string         `json:"reason"`
		Template string         `json:"template"`
		Params   map[string]any `json:"params"`
		Kind     string         `json:"kind"`
		Text     string         `json:"text"`
		Lines    int            `json:"lines"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", "", coded(CodeBadArgs, "invalid arguments: %v", err)
	}
	switch name {
	case "list_servers":
		return s.listServers(ctx, a.Filter)
	case "get_status", "get_traffic", "get_billing":
		targets, err := s.resolve(ctx, a.Servers, name == "get_billing")
		if err != nil {
			return "", "", err
		}
		return s.perServer(ctx, targets, func(id string) (any, error) {
			switch name {
			case "get_status":
				return s.cfg.Executor.Status(ctx, id)
			case "get_traffic":
				return s.cfg.Executor.Traffic(ctx, id)
			}
			return s.cfg.Executor.Billing(ctx, id)
		})
	case "run_test":
		switch a.Kind {
		case "latency", "route", "speed", "bench":
		default:
			return "", "", coded(CodeBadArgs, "kind must be latency, route, speed or bench")
		}
		targets, err := s.resolve(ctx, a.Servers, false)
		if err != nil {
			return "", "", err
		}
		if what := heavyTestText(a.Kind); what != "" {
			// speed and bench generate traffic or load on the server: MEDIUM, the user confirms first
			aliases := make([]string, len(targets))
			for i, t := range targets {
				aliases[i] = t.Alias
			}
			if err := s.confirmAction(ctx, emit, aliases, what, risk.Medium, a.Reason); err != nil {
				return "", "", err
			}
		} else if s.askAll() {
			// latency and route only read, but the user wants to approve everything in this conversation
			aliases := make([]string, len(targets))
			for i, t := range targets {
				aliases[i] = t.Alias
			}
			if err := s.confirmAction(ctx, emit, aliases, testText(a.Kind), risk.Low, a.Reason); err != nil {
				return "", "", err
			}
		}
		return s.perServer(ctx, targets, func(id string) (any, error) { return s.cfg.Executor.Test(ctx, id, a.Kind) })
	case "run_command":
		return s.runCommand(ctx, emit, a.Servers, a.Command, a.Reason)
	case "run_template":
		return s.runTemplate(ctx, emit, a.Servers, a.Template, a.Params, a.Reason)
	case "terminal_type", "terminal_read":
		if s.cfg.Terminal == nil || s.cfg.Scope.Kind != ScopeServer {
			return "", "", coded(CodeUnknownTool, "unknown tool %q", name)
		}
		if name == "terminal_type" {
			text, err := s.restoreForHost(a.Text)
			if err != nil {
				return "", "", err
			}
			// Typed text is one Enter away from running: it is rated and approved like run_command. The card shows it
			// as the model wrote it, with the secrets still as placeholders.
			targets, err := s.resolve(ctx, nil, false)
			if err != nil {
				return "", "", err
			}
			aliases := []string{targets[0].Alias}
			reason := i18n.Tr("输入到终端（不会按回车）")
			if r := strings.TrimSpace(a.Reason); r != "" {
				reason = s.display(r) + " · " + reason
			}
			if err := s.approveCommand(ctx, emit, aliases, s.rules.ClassifyReading(text), s.display(a.Text), "", reason); err != nil {
				return "", "", err
			}
			if err := s.cfg.Terminal.Type(text); err != nil {
				return "", "", coded(CodeExecFailed, "terminal: %v", err)
			}
			return `{"typed":true}`, i18n.Tr("已输入到终端"), nil
		}
		n := a.Lines
		if n <= 0 {
			n = 120
		}
		n = min(n, 400)
		out, err := s.cfg.Terminal.Read(n)
		if err != nil {
			return "", "", coded(CodeExecFailed, "terminal: %v", err)
		}
		return out, fmt.Sprintf(i18n.Tr("读取了终端最近 %d 行"), n), nil
	}
	return "", "", coded(CodeUnknownTool, "unknown tool %q", name)
}

// scoped returns the servers inside the session's scope, plus all servers (to tell "unknown" from "outside").
func (s *Session) scoped(ctx context.Context) (in, all []ServerInfo, err error) {
	all, err = s.cfg.Executor.Servers(ctx)
	if err != nil {
		return nil, nil, err
	}
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	for _, sv := range all {
		if (s.cfg.Scope.Kind == ScopeAll || s.cfg.Scope.Kind == ScopeAuthorTemplate) && !s.inScope[sv.ID] {
			// A server added while the conversation runs (the assistant can add servers): it belongs to "all",
			// and from now on its address and credentials are hidden from the model like the others.
			s.inScope[sv.ID] = true
			k := sv.Redact
			k.Alias = sv.Alias
			s.red.AddServer(k)
			s.servers = append(s.servers, sv)
		}
		if s.inScope[sv.ID] {
			in = append(in, sv)
		}
	}
	return in, all, nil
}

// resolve maps aliases from the model to servers and enforces the scope. With a single-server scope an
// omitted list means that server; naming any other server is an error. emptyMeansAll lets a tool
// without servers act on the whole scope (get_billing).
func (s *Session) resolve(ctx context.Context, aliases []string, emptyMeansAll bool) ([]ServerInfo, error) {
	in, all, err := s.scoped(ctx)
	if err != nil {
		return nil, err
	}
	if len(aliases) == 0 {
		if s.cfg.Scope.Kind == ScopeServer || emptyMeansAll {
			if len(in) == 0 {
				return nil, coded(CodeUnknownServer, "the server of this session no longer exists")
			}
			return in, nil
		}
		return nil, coded(CodeBadArgs, "servers is required")
	}
	byAlias := map[string]ServerInfo{}
	for _, sv := range in {
		byAlias[sv.Alias] = sv
	}
	exists := map[string]bool{}
	for _, sv := range all {
		exists[sv.Alias] = true
	}
	var out []ServerInfo
	seen := map[string]bool{}
	for _, al := range aliases {
		sv, ok := byAlias[al]
		switch {
		case ok:
		case exists[al]:
			return nil, &toolError{CodeOutOfScope, fmt.Errorf("%w: %s", ErrOutOfScope, al)}
		default:
			return nil, coded(CodeUnknownServer, "unknown server %q", al)
		}
		if !seen[al] {
			seen[al] = true
			out = append(out, sv)
		}
	}
	return out, nil
}

func (s *Session) listServers(ctx context.Context, filter string) (string, string, error) {
	in, _, err := s.scoped(ctx)
	if err != nil {
		return "", "", err
	}
	type row struct {
		Alias  string   `json:"alias"`
		Group  string   `json:"group,omitempty"`
		Tags   []string `json:"tags,omitempty"`
		OS     string   `json:"os"`
		Online bool     `json:"online"`
	}
	rows := []row{}
	f := strings.ToLower(strings.TrimSpace(filter))
	for _, sv := range in {
		if f != "" && !strings.Contains(strings.ToLower(sv.Alias+" "+sv.Group+" "+strings.Join(sv.Tags, " ")), f) {
			continue
		}
		rows = append(rows, row{sv.Alias, sv.Group, sv.Tags, sv.OS, sv.Online})
	}
	b, _ := json.Marshal(rows)
	return string(b), fmt.Sprintf(i18n.Tr("%d 台服务器"), len(rows)), nil
}

func (s *Session) perServer(ctx context.Context, targets []ServerInfo, f func(id string) (any, error)) (string, string, error) {
	out := map[string]any{}
	fails := 0
	hp := actions.HostProgressFrom(ctx)
	report := func(alias, state, err string) {
		if hp != nil {
			hp(actions.HostProgress{Server: alias, State: state, Err: err, Final: state != "queued" && state != "running"})
		}
	}
	if len(targets) > 1 {
		for _, t := range targets {
			report(t.Alias, "queued", "")
		}
	}
	for _, t := range targets {
		report(t.Alias, "running", "")
		v, err := f(t.ID)
		if err != nil {
			out[t.Alias] = map[string]string{"error": err.Error()}
			fails++
			report(t.Alias, "failed", err.Error())
			continue
		}
		out[t.Alias] = v
		report(t.Alias, "ok", "")
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", "", err
	}
	sum := fmt.Sprintf(i18n.Tr("%d 台"), len(targets))
	if fails > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 台失败"), fails)
	}
	return string(b), sum, nil
}

func (s *Session) runCommand(ctx context.Context, emit func(Event), servers []string, command, reason string) (string, string, error) {
	targets, err := s.resolve(ctx, servers, false)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(command) == "" {
		return "", "", coded(CodeBadArgs, "command is empty")
	}
	real, err := s.restoreForHost(command)
	if err != nil {
		return "", "", err
	}
	// Reading information from the host (processes, ports, state, configuration, text) never asks. What it
	// returns is redacted before the model sees it (runTool).
	lvl := s.rules.ClassifyReading(real)
	run := func(ctx context.Context, id string) (CmdResult, error) { return s.cfg.Executor.Command(ctx, id, real) }
	// The card shows the command with every value restored (this computer only); the job history keeps it with the
	// secrets as placeholders; the audit trail keeps what the model could see (auditLine).
	shown := s.display(command)
	kept := s.red.HideSecrets(shown)
	return s.execute(ctx, emit, targets, lvl, shown, s.display(reason), store.Job{Kind: "command", Title: oneLine(kept, 60), Command: kept}, run)
}

func (s *Session) runTemplate(ctx context.Context, emit func(Event), servers []string, tplID string, params map[string]any, reason string) (string, string, error) {
	targets, err := s.resolve(ctx, servers, false)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(tplID) == "" {
		return "", "", coded(CodeBadArgs, "template is required")
	}
	real := map[string]any{}
	for k, v := range params {
		if str, ok := v.(string); ok {
			if v, err = s.restore(str); err != nil {
				return "", "", err
			}
		}
		real[k] = v
	}
	plan, err := s.cfg.Executor.PlanTemplate(ctx, tplID, real)
	if err != nil {
		return "", "", coded(CodeBadArgs, "template %q: %v", tplID, err)
	}
	lvl := plan.Risk
	for _, sc := range plan.Scripts {
		lvl = max(lvl, s.rules.ClassifyReading(sc))
	}
	// The card shows the scripts as they run (real values, this computer only). The job history gets them with the
	// secret parameters masked (Shown) and the known secrets as placeholders; the audit trail what the model could see.
	masked := plan.Scripts
	if len(plan.Shown) == len(plan.Scripts) {
		masked = plan.Shown
	}
	cmd := strings.Join(plan.Scripts, "\n--\n")
	keptCmd := s.red.HideSecrets(strings.Join(masked, "\n--\n"))
	kept := make(map[string]any, len(real))
	for k, v := range real {
		if str, ok := v.(string); ok {
			v = s.red.HideSecrets(str)
		}
		kept[k] = v
	}
	for _, n := range plan.Secret {
		if _, ok := kept[n]; ok {
			kept[n] = "***"
		}
	}
	run := func(ctx context.Context, id string) (CmdResult, error) {
		return s.cfg.Executor.Template(ctx, id, tplID, real)
	}
	return s.execute(ctx, emit, targets, lvl, cmd, s.display(reason),
		store.Job{Kind: "template", Title: plan.Name, TemplateID: tplID, Command: keptCmd, Params: kept}, run)
}

// execute asks for confirmation when the risk calls for it, then runs on every target through the jobs
// package (concurrency 3). Changing commands on more than three servers start with one (canary) and go
// on only if it succeeded. It returns the result JSON for the model and a one-line summary.
func (s *Session) execute(ctx context.Context, emit func(Event), targets []ServerInfo, lvl risk.Level, command, reason string,
	job store.Job, run func(ctx context.Context, id string) (CmdResult, error)) (string, string, error) {
	aliases := make([]string, len(targets))
	byID := map[string]string{}
	ids := make([]string, len(targets))
	for i, t := range targets {
		aliases[i], ids[i], byID[t.ID] = t.Alias, t.ID, t.Alias
	}
	if err := s.approveCommand(ctx, emit, aliases, lvl, command, job.Command, reason); err != nil {
		return "", "", err
	}
	canary := lvl >= risk.Medium && len(targets) > canaryThreshold
	items := make([]jobs.Item, len(targets))
	for i, t := range targets {
		items[i] = jobs.Item{ServerID: t.ID, Target: sshx.Target{ID: t.ID}, Command: command}
	}
	// the interface sees each server's state and its output as it arrives (raw, on this computer only)
	hp := actions.HostProgressFrom(ctx)
	exec := func(ctx context.Context, t sshx.Target, _ string, _ []byte, onOutput func([]byte)) (sshx.ExecResult, error) {
		if hp != nil {
			ctx = actions.JobOutputSink(ctx, onOutput)
		}
		r, err := run(ctx, t.ID)
		return sshx.ExecResult{ExitCode: r.ExitCode, Stdout: []byte(r.Output)}, err
	}
	var rec *jobs.Recorder
	if s.cfg.Store != nil {
		s.mu.Lock()
		s.jobN++
		job.ID = fmt.Sprintf("a-%s-%d", s.id, s.jobN)
		s.mu.Unlock()
		job.Source = "assistant"
		var err error
		if rec, err = jobs.NewRecorder(ctx, s.cfg.Store, job, ids); err != nil {
			rec = nil
		}
	}
	jr := jobs.Start(exec, items, jobs.Options{Concurrency: 3, Canary: canary, OutputLimit: outputLimit, Timeout: 10 * time.Minute})
	// the user stopping the turn stops the commands on the servers
	stopRun := context.AfterFunc(ctx, jr.Cancel)
	defer stopRun()
	for _, t := range targets {
		actions.ReportJob(hp, t.Alias, jobs.Event{Kind: jobs.EvStatus, ServerID: t.ID, Status: jobs.Queued})
	}
	type res struct {
		status jobs.Status
		code   int
		out    string
		err    string
	}
	results := map[string]res{}
	canaryFailed := false
	for ev := range jr.Events() {
		if rec != nil {
			rec.Observe(ev)
		}
		actions.ReportJob(hp, byID[ev.ServerID], ev)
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
	if rec != nil {
		rec.Finish()
	}
	type entry struct {
		Server   string `json:"server"`
		Status   string `json:"status"`
		ExitCode *int   `json:"exit_code,omitempty"`
		Output   string `json:"output,omitempty"`
		Error    string `json:"error,omitempty"`
	}
	var entries []entry
	counts := map[jobs.Status]int{}
	for _, t := range targets {
		r, ok := results[t.ID]
		if !ok {
			r = res{status: jobs.Cancelled}
		}
		counts[r.status]++
		e := entry{Server: t.Alias, Status: string(r.status), Output: r.out, Error: r.err}
		if r.status == jobs.OK || r.status == jobs.Failed {
			c := r.code
			e.ExitCode = &c
		}
		entries = append(entries, e)
	}
	body := map[string]any{"results": entries}
	if canary {
		body["canary"] = aliases[0]
		if canaryFailed {
			body["note"] = "the first server failed, so the others were not run"
		}
	}
	b, _ := json.Marshal(body)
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
		sum += i18n.Tr("（先灰度 ") + aliases[0] + i18n.Tr("）")
	}
	return string(b), sum, nil
}

// approveCommand asks the user to approve a command (run_command, run_template, terminal_type) when its level or the
// conversation's level calls for it, and records the answer. command is the form the user may see (display: secrets
// restored, this computer only); audit, when not "", is the form for the audit trail (the job history's: template
// secrets masked), which auditLine then reduces to what the model could see.
func (s *Session) approveCommand(ctx context.Context, emit func(Event), aliases []string, lvl risk.Level, command, audit, reason string) error {
	if audit == "" {
		audit = command
	}
	if s.sessionAuto(lvl, false) && !s.askAll() {
		s.noteAuto(ctx, emit, aliases, command, audit, lvl)
		return nil
	}
	if lvl <= risk.Low && !s.askAll() {
		return nil
	}
	id, ch := s.newConfirm()
	defer s.dropConfirm(id)
	emit(Event{Kind: EvConfirm, Call: callFrom(ctx), ConfirmID: id, Targets: aliases, Command: command, Risk: lvl, Reason: reason, Double: lvl == risk.High})
	var ok bool
	select {
	case ok = <-ch:
	case <-ctx.Done():
		return ctx.Err()
	}
	verdict := map[bool]string{true: "approved", false: "denied"}[ok]
	tj, _ := json.Marshal(map[string]any{"confirm": id, "verdict": verdict, "risk": lvl.String(), "targets": aliases})
	// chat_message holds only what the model could see, so the command goes in redacted.
	s.audit("tool", "user "+verdict+" "+id+": "+s.auditLine(oneLine(audit, 200)), string(tj))
	if !ok {
		return &toolError{CodeDenied, ErrDenied}
	}
	return nil
}

// heavyTest names the tests that load the server or its network; they need a confirmation like a MEDIUM command.
func heavyTestText(kind string) string {
	switch kind {
	case "speed":
		return i18n.Tr("带宽测速：在服务器上下载测速文件（默认最多 100 MB 流量，约 10 秒）")
	case "bench":
		return i18n.Tr("性能基准：CPU、磁盘、内存测试（约 1–2 分钟，期间服务器负载升高）")
	}
	return ""
}

// testText names a read-only test for a confirmation (a conversation in which the user approves everything).
func testText(kind string) string {
	switch kind {
	case "latency":
		return i18n.Tr("延迟测试")
	case "route":
		return i18n.Tr("路由追踪")
	}
	return kind
}

// confirmAction asks the user to approve an action that is not a shell command (a test) and records the answer; the
// level of the conversation may approve it by itself (Approval).
func (s *Session) confirmAction(ctx context.Context, emit func(Event), aliases []string, what string, lvl risk.Level, reason string) error {
	if s.sessionAuto(lvl, false) && !s.askAll() {
		s.noteAuto(ctx, emit, aliases, what, "", lvl)
		return nil
	}
	return s.confirmActionWith(ctx, emit, aliases, what, lvl, reason, nil)
}

// noteAuto tells the interface and the audit trail that the level of the conversation approved a call by itself.
func (s *Session) noteAuto(ctx context.Context, emit func(Event), aliases []string, what, audit string, lvl risk.Level) {
	lv := s.Approval().Effective
	emit(Event{Kind: EvAutoApproved, Call: callFrom(ctx), Targets: aliases, Command: what, Risk: lvl, Text: string(lv)})
	s.mu.Lock()
	s.confirmN++
	id := fmt.Sprintf("a%d", s.confirmN)
	s.mu.Unlock()
	tj, _ := json.Marshal(map[string]any{"confirm": id, "verdict": "auto", "by": actions.AutoSession, "policy": string(lv), "risk": lvl.String(), "targets": aliases})
	if audit == "" {
		audit = what
	}
	s.audit("tool", "auto(session:"+string(lv)+") "+id+": "+s.auditLine(oneLine(audit, 200)), string(tj))
}

// confirmActionWith is confirmAction with the preview of the real content (files) for the card.
func (s *Session) confirmActionWith(ctx context.Context, emit func(Event), aliases []string, what string, lvl risk.Level, reason string, pv *actions.Preview) error {
	id, ch := s.newConfirm()
	defer s.dropConfirm(id)
	emit(Event{Kind: EvConfirm, Call: callFrom(ctx), ConfirmID: id, Targets: aliases, Command: what, Risk: lvl, Reason: reason, Double: lvl == risk.High, Preview: pv})
	var ok bool
	select {
	case ok = <-ch:
	case <-ctx.Done():
		return ctx.Err()
	}
	verdict := map[bool]string{true: "approved", false: "denied"}[ok]
	tj, _ := json.Marshal(map[string]any{"confirm": id, "verdict": verdict, "risk": lvl.String(), "targets": aliases})
	s.audit("tool", "user "+verdict+" "+id+": "+s.auditLine(oneLine(what, 200)), string(tj))
	if !ok {
		return &toolError{CodeDenied, ErrDenied}
	}
	return nil
}

func (s *Session) newConfirm() (string, chan bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.confirmN++
	id := fmt.Sprintf("c%d", s.confirmN)
	ch := make(chan bool, 1)
	s.pending[id] = ch
	return id, ch
}

func (s *Session) dropConfirm(id string) {
	s.mu.Lock()
	delete(s.pending, id)
	s.mu.Unlock()
}
