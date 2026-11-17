package gui

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/cmdspec"
)

// fakeAgent stands in for the Core's host monitoring service: it keeps what the interface writes and answers the
// queries from canned data, with the filters of the real cache (time, kinds, level, text, page).
type fakeAgent struct {
	mu      sync.Mutex
	states  map[string]agent.State
	global  agent.Config
	over    map[string]agent.Config
	events  []agent.Event
	ov      agent.Overview
	samples []agent.SysPoint
	hist    func(from time.Time) agent.History // canned charts; nil: nothing recorded
	hists   []time.Time                        // the starts the charts were asked for

	queries    []agent.Query
	syncs      []string
	syncGate   chan struct{} // when set, AgentSync waits for it to be closed
	installs   [][]string
	pushes     [][]string
	uninstalls []fakeUninstall
	setErr     error
	failOps    bool
}

type fakeUninstall struct {
	ids  []string
	data bool
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{states: map[string]agent.State{}, global: agent.Default(false), over: map[string]agent.Config{},
		ov: agent.Overview{Availability: 1}}
}

func (f *fakeAgent) AgentConfig(_ context.Context, id string) (agent.Config, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.over[id]; ok && id != "" {
		return c, true, nil
	}
	return f.global, false, nil
}

func (f *fakeAgent) SetAgentConfig(_ context.Context, id string, cfg *agent.Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return f.setErr
	}
	switch {
	case id == "" && cfg != nil:
		f.global = *cfg
	case id != "" && cfg != nil:
		f.over[id] = *cfg
	case id != "":
		delete(f.over, id)
	}
	for k, st := range f.states {
		if st.Installed {
			st.ConfPending = true
			f.states[k] = st
		}
	}
	return nil
}

func (f *fakeAgent) AgentState(_ context.Context, id string) agent.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states[id]
}

func (f *fakeAgent) AgentStates(context.Context) map[string]agent.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]agent.State{}
	for k, v := range f.states {
		out[k] = v
	}
	return out
}

func (f *fakeAgent) AgentSync(_ context.Context, id string) (agent.State, error) {
	f.mu.Lock()
	f.syncs = append(f.syncs, id)
	gate := f.syncGate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.states[id]
	st.LastSync = time.Now()
	f.states[id] = st
	return st, nil
}

func (f *fakeAgent) AgentEvents(_ context.Context, id string, q agent.Query) ([]agent.Event, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	var out []agent.Event
	for _, e := range f.events {
		if e.ServerID != id && e.ServerID != "" {
			continue
		}
		if !q.Since.IsZero() && e.TS.Before(q.Since) {
			continue
		}
		if !q.Until.IsZero() && e.TS.After(q.Until) {
			continue
		}
		if len(q.Kinds) > 0 && !slices.Contains(q.Kinds, e.Kind) {
			continue
		}
		if q.MinLevel == agent.LevelWarn && e.Level == agent.LevelInfo {
			continue
		}
		if q.Text != "" && !strings.Contains(strings.ToLower(e.Target+" "+e.Summary+" "+string(e.Detail)), strings.ToLower(q.Text)) {
			continue
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b agent.Event) int { return b.TS.Compare(a.TS) })
	total := len(out)
	if q.Offset > 0 {
		out = out[min(q.Offset, len(out)):]
	}
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, total, nil
}

func (f *fakeAgent) AgentOverview(context.Context, string, time.Time) (agent.Overview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ov, nil
}

func (f *fakeAgent) AgentSamples(_ context.Context, _ string, since time.Time) ([]agent.SysPoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agent.SysPoint
	for _, s := range f.samples {
		if !s.TS.Before(since) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeAgent) AgentHistory(_ context.Context, _ string, from, to time.Time, _ int) (agent.History, error) {
	f.mu.Lock()
	f.hists = append(f.hists, from)
	fn := f.hist
	f.mu.Unlock()
	if fn == nil {
		return agent.History{From: from, To: time.Now()}, nil
	}
	return fn(from), nil
}

var errFakeOp = errors.New("sudo: a password is required")

func (f *fakeAgent) results(ids []string, summary string) []agent.OpResult {
	var out []agent.OpResult
	for _, id := range ids {
		if f.failOps {
			out = append(out, agent.OpResult{ServerID: id, Alias: id, Err: errFakeOp.Error(), Log: "sudo: a password is required\nexit 1"})
			continue
		}
		res, _ := json.Marshal(cmdspec.Result{OK: true, Summary: summary,
			Blocks: []cmdspec.Block{{Kind: cmdspec.KindKV, Pairs: []cmdspec.Pair{{K: "版本", V: "2"}, {K: "调度方式", V: "systemd"}, {K: "自检", V: "第一条记录已写入"}}}}})
		out = append(out, agent.OpResult{ServerID: id, Alias: id, OK: true, Result: res})
	}
	return out
}

func (f *fakeAgent) AgentInstall(_ context.Context, ids []string) ([]agent.OpResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installs = append(f.installs, slices.Clone(ids))
	if !f.failOps {
		for _, id := range ids {
			f.states[id] = agent.State{Known: true, Installed: true, Version: 2, Fmt: 2, Scheduler: "systemd", InstalledAt: time.Now(), LastSample: time.Now()}
		}
	}
	return f.results(ids, "已安装"), nil
}

func (f *fakeAgent) AgentPushConfig(_ context.Context, ids []string) ([]agent.OpResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pushes = append(f.pushes, slices.Clone(ids))
	for _, id := range ids {
		st := f.states[id]
		st.ConfPending = false
		f.states[id] = st
	}
	return f.results(ids, "配置已下发"), nil
}

func (f *fakeAgent) AgentUninstall(_ context.Context, ids []string, del bool) ([]agent.OpResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uninstalls = append(f.uninstalls, fakeUninstall{slices.Clone(ids), del})
	for _, id := range ids {
		delete(f.states, id)
	}
	return f.results(ids, "已卸载"), nil
}

func (f *fakeAgent) lastQuery() agent.Query {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.queries) - 1; i >= 0; i-- {
		if f.queries[i].Limit == logPageSize { // the page's own query, not the one for the ends of outages
			return f.queries[i]
		}
	}
	return agent.Query{}
}

func (f *fakeAgent) globalCfg() agent.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.global
}

// agentApp is the fixture with the three fake traffic backends and the fake service installed.
func agentApp(t *testing.T) (*App, *fakeAgent) {
	t.Helper()
	a, _, _, _ := m34App(t)
	fa := newFakeAgent()
	a.agent = fa
	a.refreshAgentStates()
	return a, fa
}

func (f *fakeAgent) install(id string, st agent.State) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st.Known, st.Installed = true, true
	if st.Version == 0 {
		st.Version, st.Fmt = 2, 2
	}
	if st.InstalledAt.IsZero() {
		st.InstalledAt = time.Now().Add(-10 * 24 * time.Hour)
	}
	if st.LastSync.IsZero() {
		st.LastSync = time.Now()
	}
	f.states[id] = st
}

func ev(ago time.Duration, kind, target, level, summary string, detail any) agent.Event {
	js, _ := json.Marshal(detail)
	return agent.Event{ServerID: "tokyo-web-01", TS: time.Now().Add(-ago).Truncate(time.Second), Kind: kind, Target: target, Level: level, Summary: summary, Detail: js}
}
