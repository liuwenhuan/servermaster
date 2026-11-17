package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The host monitoring service (design: spec/design/host-agent.md, contract: spec/design/host-agent-contract.md).
// This file is the surface the UI and the actions use; the machinery (reading, running the templates) is in
// agent_run.go, the cache and the analysis in internal/agent, the figures in internal/traffic.

// ErrAgentNotImplemented is kept for callers that referred to it; nothing returns it any more.
var ErrAgentNotImplemented = errors.New("host monitoring service: not implemented")

func (c *Core) isWindows(serverID string) bool { return c.Family(serverID) == remote.Windows }

// storedAgentConfig reads a configuration setting: ok is false when none is stored.
func (c *Core) storedAgentConfig(ctx context.Context, key string) (agent.Config, bool) {
	raw := strings.TrimSpace(c.Store.Setting(ctx, key, ""))
	if raw == "" {
		return agent.Config{}, false
	}
	var cfg agent.Config
	if json.Unmarshal([]byte(raw), &cfg) != nil {
		return agent.Config{}, false
	}
	return cfg, true
}

// AgentConfig returns the configuration for a server: its own when override is true, else the global one. serverID ""
// is the global configuration. Values that were never set are filled with the defaults of the host's system.
func (c *Core) AgentConfig(ctx context.Context, serverID string) (cfg agent.Config, override bool, err error) {
	if serverID == "" {
		g, _ := c.storedAgentConfig(ctx, agent.KeyConfGlobal)
		return g.WithDefaults(false), false, nil
	}
	if _, ok := c.Server(serverID); !ok {
		return agent.Config{}, false, fmt.Errorf("server %s is not configured", serverID)
	}
	win := c.isWindows(serverID)
	if own, ok := c.storedAgentConfig(ctx, agent.KeyConfPrefix+serverID); ok {
		return own.WithDefaults(win), true, nil
	}
	g, _ := c.storedAgentConfig(ctx, agent.KeyConfGlobal)
	return g.WithDefaults(win), false, nil
}

// SetAgentConfig saves the configuration of a server (cfg nil removes its override) or, with serverID "", the global
// one. It does not touch the hosts: the changed hosts are marked "pending" and AgentPushConfig sends it.
func (c *Core) SetAgentConfig(ctx context.Context, serverID string, cfg *agent.Config) error {
	key := agent.KeyConfGlobal
	if serverID != "" {
		if _, ok := c.Server(serverID); !ok {
			return fmt.Errorf("server %s is not configured", serverID)
		}
		key = agent.KeyConfPrefix + serverID
	}
	if cfg == nil {
		return c.Store.SetSetting(ctx, key, "")
	}
	n := cfg.Normalize()
	if err := n.WithDefaults(serverID != "" && c.isWindows(serverID)).Validate(); err != nil {
		return err
	}
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return c.Store.SetSetting(ctx, key, string(b))
}

// agentRender is the text of the configuration a host should have, and its hash.
func (c *Core) agentRender(ctx context.Context, serverID string) (text, hash string, err error) {
	cfg, _, err := c.AgentConfig(ctx, serverID)
	if err != nil {
		return "", "", err
	}
	text, err = cfg.Render()
	if err != nil {
		return "", "", err
	}
	return text, agent.HashText(text), nil
}

// stateOf turns a stored row into a State, with what depends on the configuration.
func (c *Core) stateOf(ctx context.Context, serverID string, row store.AgentStateRow, known bool) agent.State {
	st := agent.StateFromRow(row, known)
	if st.Installed {
		if _, h, err := c.agentRender(ctx, serverID); err == nil {
			st.ConfPending = h != row.ConfHash
		}
	}
	return st
}

// sysinfoAgent is what the last sysinfo of a host said about the service (installed, version, fmt).
func (c *Core) sysinfoAgent(ctx context.Context, serverID string) (installed bool, version, fmtv int) {
	raw, _, err := c.Store.Sysinfo(ctx, serverID)
	if err != nil {
		return false, 0, 0
	}
	var si remote.Sysinfo
	if json.Unmarshal(raw, &si) != nil {
		return false, 0, 0
	}
	return si.Agent.Installed, si.Agent.Version, si.Agent.Fmt
}

// AgentState is the cached state of the service on a host (no connection is made). A host that was never read but
// whose last sysinfo says the service is installed is Installed with Known false.
func (c *Core) AgentState(ctx context.Context, serverID string) agent.State {
	row, ok, err := c.Store.AgentState(ctx, serverID)
	if err != nil {
		return agent.State{Err: err.Error()}
	}
	if !ok {
		if inst, v, f := c.sysinfoAgent(ctx, serverID); inst {
			return agent.State{Installed: true, Version: v, Fmt: f, Outdated: v > 0 && v < agent.ScriptVersion}
		}
		return agent.State{}
	}
	return c.stateOf(ctx, serverID, row, true)
}

// AgentStates is AgentState for every host that has one.
func (c *Core) AgentStates(ctx context.Context) map[string]agent.State {
	out := map[string]agent.State{}
	rows, err := c.Store.AgentStates(ctx)
	if err != nil {
		return out
	}
	for id, row := range rows {
		out[id] = c.stateOf(ctx, id, row, true)
	}
	c.mu.RLock()
	ids := make([]string, 0, len(c.servers))
	for id := range c.servers {
		ids = append(ids, id)
	}
	c.mu.RUnlock()
	for _, id := range ids {
		if _, ok := out[id]; ok {
			continue
		}
		if st := c.AgentState(ctx, id); st.Installed {
			out[id] = st
		}
	}
	return out
}

// AgentSync reads what is new on the host (traffic, samples, events), updates the cache and returns the state. Calls
// for the same host that overlap share one read.
func (c *Core) AgentSync(ctx context.Context, serverID string) (agent.State, error) {
	if _, ok := c.Server(serverID); !ok {
		return agent.State{}, fmt.Errorf("server %s is not configured", serverID)
	}
	return c.agent.sync(ctx, serverID, func() (agent.State, error) { return c.agentSyncOnce(ctx, serverID) })
}

// AgentEvents lists events from the local cache, newest first, and how many match in all.
func (c *Core) AgentEvents(ctx context.Context, serverID string, q agent.Query) ([]agent.Event, int, error) {
	return c.agentService().Events(ctx, serverID, q)
}

// AgentOverview sums a period up from the cached daily roll-ups (whole UTC days, from the one containing since).
func (c *Core) AgentOverview(ctx context.Context, serverID string, since time.Time) (agent.Overview, error) {
	return c.agentService().Overview(ctx, serverID, since)
}

// AgentSamples lists the cached system samples since a time, oldest first.
func (c *Core) AgentSamples(ctx context.Context, serverID string, since time.Time) ([]agent.SysPoint, error) {
	return c.agentService().Samples(ctx, serverID, since)
}

// AgentHistory reads the figures of a period from the local cache, cut into buckets for charts: connectivity, CPU,
// memory, disk and traffic, and the alert thresholds of the host's configuration. A zero from is the install time, a
// zero to is now. maxBuckets bounds the system series (0: the default; the connectivity and traffic series are coarser).
func (c *Core) AgentHistory(ctx context.Context, serverID string, from, to time.Time, maxBuckets int) (agent.History, error) {
	h, err := c.agentService().History(ctx, serverID, from, to, maxBuckets, maxBuckets)
	if err != nil {
		return h, err
	}
	if cfg, _, err := c.AgentConfig(ctx, serverID); err == nil {
		h.ThCPU, h.ThMem, h.ThDisk = cfg.ThCPU, cfg.ThMem, cfg.ThDisk
	}
	return h, nil
}

// AgentInstall installs or upgrades the service on hosts, with their effective configuration.
func (c *Core) AgentInstall(ctx context.Context, ids []string) ([]agent.OpResult, error) {
	return c.agentOps(ctx, ids, agentOp{tpl: agent.TemplateInstall})
}

// AgentPushConfig sends the effective configuration to hosts that have the service.
func (c *Core) AgentPushConfig(ctx context.Context, ids []string) ([]agent.OpResult, error) {
	return c.agentOps(ctx, ids, agentOp{tpl: agent.TemplateConfigure})
}

// AgentUninstall removes the service from hosts, and with deleteData their recorded data too.
func (c *Core) AgentUninstall(ctx context.Context, ids []string, deleteData bool) ([]agent.OpResult, error) {
	return c.agentOps(ctx, ids, agentOp{tpl: agent.TemplateUninstall, deleteData: deleteData})
}
