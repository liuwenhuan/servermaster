package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/cmdspec"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// agentRuntime holds what the host monitoring service needs between calls: the reads in progress (one per host) and
// the clock tests replace.
type agentRuntime struct {
	mu      sync.Mutex
	flights map[string]*agentFlight
	now     func() time.Time
}

type agentFlight struct {
	done chan struct{}
	st   agent.State
	err  error
}

// sync runs fn for a host unless a read of that host is already going on, in which case it waits for that one and
// returns its outcome.
func (r *agentRuntime) sync(ctx context.Context, id string, fn func() (agent.State, error)) (agent.State, error) {
	r.mu.Lock()
	if f, ok := r.flights[id]; ok {
		r.mu.Unlock()
		select {
		case <-f.done:
			return f.st, f.err
		case <-ctx.Done():
			return agent.State{}, ctx.Err()
		}
	}
	f := &agentFlight{done: make(chan struct{})}
	if r.flights == nil {
		r.flights = map[string]*agentFlight{}
	}
	r.flights[id] = f
	r.mu.Unlock()
	f.st, f.err = fn()
	r.mu.Lock()
	delete(r.flights, id)
	r.mu.Unlock()
	close(f.done)
	return f.st, f.err
}

func (c *Core) agentService() *agent.Service {
	return &agent.Service{Store: c.Store, Now: c.agent.now}
}

// maxReadRounds bounds the reads of one sync: a host with a very long log is read in pieces of agent.ReadLimit rows.
const maxReadRounds = 40

func (c *Core) agentSyncOnce(ctx context.Context, serverID string) (agent.State, error) {
	svc := c.agentService()
	run := c.Runner(serverID)
	if c.ReadRunner != nil {
		run = c.ReadRunner(serverID)
	}
	fam := c.Family(serverID)
	var syncErr error
	for i := 0; i < maxReadRounds; i++ {
		r, err := agent.ReadHost(ctx, run, fam, svc.Cursors(ctx, serverID))
		if err != nil {
			_ = svc.NoteError(ctx, serverID, err.Error())
			syncErr = err
			break
		}
		out, err := svc.Apply(ctx, serverID, r)
		if err != nil {
			syncErr = err
			break
		}
		if !out.Again {
			break
		}
	}
	row, ok, err := c.Store.AgentState(ctx, serverID)
	if err != nil {
		return agent.State{}, err
	}
	if ok && row.Installed && syncErr == nil {
		if err := c.Traffic.ApplyAgent(ctx, serverID); err != nil {
			syncErr = err
		}
	}
	return c.stateOf(ctx, serverID, row, ok), syncErr
}

// agentPass reads the hosts that have the service, one at a time, once an hour (the scheduler calls it). Hosts that
// cannot be reached are skipped quietly: their last error stays in the state.
func (c *Core) agentPass(ctx context.Context) {
	servers, err := c.Store.Servers(ctx)
	if err != nil {
		return
	}
	for _, sv := range servers {
		if ctx.Err() != nil {
			return
		}
		st := c.AgentState(ctx, sv.ID)
		if !st.Installed {
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		_, _ = c.AgentSync(pctx, sv.ID)
		cancel()
	}
}

// ---- install, configure, remove

// agentOp is one of the three operations of the service on hosts.
type agentOp struct {
	tpl        string
	deleteData bool
}

// AgentTemplates is where the built-in templates come from; tests replace it (also in other packages). The templates are taken from the
// built-in ones only: a user's template of the same id must never run as root in their place.
var AgentTemplates = templates.Builtin

func (c *Core) agentOps(ctx context.Context, ids []string, op agentOp) ([]agent.OpResult, error) {
	if len(ids) == 0 {
		return nil, errors.New("no servers given")
	}
	results := make([]agent.OpResult, len(ids))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = c.agentOne(ctx, id, op)
		}()
	}
	wg.Wait()
	return results, nil
}

func (c *Core) agentOne(ctx context.Context, id string, op agentOp) (res agent.OpResult) {
	res.ServerID = id
	sv, ok := c.Server(id)
	if !ok {
		res.Err = fmt.Sprintf("server %s is not configured", id)
		return res
	}
	res.Alias = sv.Alias
	svc := c.agentService()
	params := map[string]any{}
	hash := ""
	switch op.tpl {
	case agent.TemplateInstall, agent.TemplateConfigure:
		text, h, err := c.agentRender(ctx, id)
		if err != nil {
			res.Err = err.Error()
			return res
		}
		params[agent.ParamConfig], hash = text, h
	case agent.TemplateUninstall:
		params[agent.ParamDeleteData] = op.deleteData
	}
	if op.tpl == agent.TemplateConfigure && !c.AgentState(ctx, id).Installed {
		if st, _ := c.AgentSync(ctx, id); !st.Installed { // maybe it was installed behind the app's back
			res.Err = i18n.Tr("这台服务器上没有安装主机监控服务")
			return res
		}
	}
	res = c.runAgentTemplate(ctx, sv.ID, op.tpl, params)
	res.Alias = sv.Alias
	if !res.OK {
		return res
	}
	switch op.tpl {
	case agent.TemplateInstall:
		_, _ = c.AgentSync(ctx, id) // learn the install id and what the host has recorded; a new install resets the cache
		_ = svc.SetConfHash(ctx, id, hash)
	case agent.TemplateConfigure:
		_ = svc.SetConfHash(ctx, id, hash)
	case agent.TemplateUninstall:
		_ = svc.MarkRemoved(ctx, id)
	}
	return res
}

// runAgentTemplate runs a built-in template on a server the way ops.run_template does: the script for the server's
// system, rendered with the parameters, as root when the template says so (sudo with the login password when there
// is one), and reports what the script reported.
func (c *Core) runAgentTemplate(ctx context.Context, id, tplID string, params map[string]any) (res agent.OpResult) {
	res.ServerID = id
	sv, _ := c.Server(id)
	res.Alias = sv.Alias
	all, err := AgentTemplates()
	if err != nil {
		res.Err = err.Error()
		return res
	}
	var tpl templates.Template
	found := false
	for _, t := range all {
		if t.ID == tplID {
			tpl, found = t, true
			break
		}
	}
	if !found {
		res.Err = fmt.Sprintf(i18n.Tr("找不到内置指令 %s"), tplID)
		return res
	}
	windows := sv.OSFamily == "windows"
	pkg := "windows"
	if !windows {
		pkg = ""
		if raw, _, err := c.Store.Sysinfo(ctx, id); err == nil {
			var si remote.Sysinfo
			if json.Unmarshal(raw, &si) == nil {
				pkg = si.PkgFamily()
			}
		}
	}
	_, script, ok := tpl.ScriptFor(pkg)
	if !ok {
		res.Err = i18n.Tr("这台服务器的系统不支持这个操作")
		return res
	}
	script, err = tpl.Render(script, params, windows)
	if err != nil {
		res.Err = err.Error()
		return res
	}
	command, stdin, root := "sh -s", []byte(script+"\n"), tpl.Root
	if windows {
		command, stdin = remote.PowerShellAuto(script)
		root = false
	}
	timeout := 10 * time.Minute
	if tpl.Timeout > 0 {
		timeout = time.Duration(tpl.Timeout) * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ex, err := c.execOn(cctx, id, command, stdin, root)
	if err != nil {
		res.Err = err.Error()
		return res
	}
	res.Log = cmdspec.LogTail(ex.Stdout)
	if ex.ExitCode != 0 {
		if e := strings.TrimSpace(string(ex.Stderr)); e != "" {
			res.Log = strings.TrimSpace(res.Log + "\n" + e)
		}
	}
	r, has := cmdspec.Parse(ex.Stdout, sv.Host, sv.Alias)
	if has {
		res.Result, _ = json.Marshal(r)
	}
	switch {
	case has:
		res.OK = ex.ExitCode == 0 && r.OK
		res.Err = r.Error
	case tpl.Result && ex.ExitCode == 0:
		res.Err = i18n.Tr("脚本没有返回结果")
	default:
		res.OK = ex.ExitCode == 0
	}
	if !res.OK && res.Err == "" {
		res.Err = fmt.Sprintf(i18n.Tr("命令退出码 %d"), ex.ExitCode)
		if last := lastLine(res.Log); last != "" {
			res.Err += ": " + last
		}
	}
	return res
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

// execOn runs a command line on a server, as root when asked: through sudo, with the login password when the server
// has one (the same as the ops actions do).
func (c *Core) execOn(ctx context.Context, id, command string, stdin []byte, root bool) (sshx.ExecResult, error) {
	if c.Exec != nil {
		return c.Exec(ctx, id, command, stdin, root)
	}
	t, err := c.Resolve(ctx, id)
	if err != nil {
		return sshx.ExecResult{}, err
	}
	if root {
		command, stdin = remote.Elevate(command, stdin, t.Password)
	}
	return c.Pool.Exec(ctx, t, command, stdin, nil)
}
