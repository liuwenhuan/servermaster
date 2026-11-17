package core

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// ---- IP reputation test (spec/design/ip-quality.md, section 信誉)
//
// The queries go from this machine to third parties and follow the app's proxy setting (Core.Proxy), not the proxy
// of the server. Every source works without an account or API key.

func (c *Core) repSettingMap(ctx context.Context, key string, v any) {
	if raw := c.Store.Setting(ctx, key, ""); raw != "" {
		_ = json.Unmarshal([]byte(raw), v)
	}
}

// RepSources lists the reputation sources with whether each is enabled.
func (c *Core) RepSources(ctx context.Context) []nettest.RepSourceInfo {
	over := map[string]bool{}
	c.repSettingMap(ctx, nettest.KeyRepSources, &over)
	out := nettest.RepSourceList()
	for i := range out {
		if on, ok := over[out[i].ID]; ok {
			out[i].Enabled = on
		}
	}
	return out
}

// SetRepSourceEnabled switches a source on or off (setting net.rep.sources keeps only the differences from the default).
func (c *Core) SetRepSourceEnabled(ctx context.Context, id string, on bool) error {
	var info *nettest.RepSourceInfo
	for _, s := range nettest.RepSourceList() {
		if s.ID == id {
			info = &s
		}
	}
	if info == nil {
		return fmt.Errorf("unknown reputation source %q", id)
	}
	over := map[string]bool{}
	c.repSettingMap(ctx, nettest.KeyRepSources, &over)
	if on == info.DefaultOn {
		delete(over, id)
	} else {
		over[id] = on
	}
	js, _ := json.Marshal(over)
	return c.Store.SetSetting(ctx, nettest.KeyRepSources, string(js))
}

// repEnv builds the environment of one run.
func (c *Core) repEnv(ctx context.Context, opt []nettest.RepOptions) *nettest.RepEnv {
	infos := map[string]nettest.RepSourceInfo{}
	for _, s := range c.RepSources(ctx) {
		infos[s.ID] = s
	}
	env := &nettest.RepEnv{
		HTTP: c.Proxy.HTTPClient(0),
		Enabled: func(id string) bool {
			s, ok := infos[id]
			return ok && s.Enabled
		},
	}
	if len(opt) > 0 {
		env.Force, env.OnStart, env.OnSource = opt[0].Force, opt[0].OnStart, opt[0].OnSource
	}
	if c.RepEnvHook != nil {
		c.RepEnvHook(env)
	}
	return env
}

// TestReputation tests the public address(es) the server connects out from (found over SSH: IPv4, and IPv6 when the
// server has one) and stores one history row (kind "reputation") per address.
func (c *Core) TestReputation(ctx context.Context, serverID string, opt ...nettest.RepOptions) ([]nettest.RepResult, error) {
	if _, ok := c.Server(serverID); !ok {
		return nil, fmt.Errorf("server %s is not configured", serverID)
	}
	return c.Tests.Reputation(ctx, serverID, c.Runner(serverID), c.Family(serverID), c.repEnv(ctx, opt))
}

// CheckIPReputation tests any public IP address. Nothing is stored.
func (c *Core) CheckIPReputation(ctx context.Context, ip string, opt ...nettest.RepOptions) (nettest.RepResult, error) {
	a, err := nettest.ParsePublicIP(ip)
	if err != nil {
		return nettest.RepResult{}, err
	}
	r := c.repEnv(ctx, opt).Check(ctx, a)
	if ctx.Err() != nil {
		return r, nettest.ErrCancelled
	}
	return r, nil
}
