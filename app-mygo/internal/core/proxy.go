package core

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The app proxy setting (see internal/netproxy and spec/design/proxy-contract.md): where the app's own HTTP traffic
// goes, and which proxies a server's SSH connection may be routed through (store.Server.ProxyID).

// ProxyConfig is the current proxy setting.
func (c *Core) ProxyConfig() netproxy.Config { return c.Proxy.Config() }

// SystemProxy is the proxy the operating system / environment is configured with.
func (c *Core) SystemProxy() netproxy.SystemProxy {
	c.Proxy.RefreshSystem()
	return netproxy.System()
}

// SetProxyConfig stores and applies a new setting. Servers that used a proxy that is gone, or that may no longer be
// used for SSH, connect directly again.
func (c *Core) SetProxyConfig(ctx context.Context, cfg netproxy.Config) error {
	old := c.Proxy.Config()
	if err := c.Proxy.Set(ctx, cfg); err != nil {
		return err
	}
	now := c.Proxy.Config()
	for _, p := range old.Proxies {
		if q, ok := now.Find(p.ID); ok && (q.SSH || !p.SSH) {
			continue
		}
		if _, err := c.releaseProxy(ctx, p.ID, !ok(now, p.ID)); err != nil {
			return err
		}
	}
	return nil
}

func ok(c netproxy.Config, id string) bool { _, f := c.Find(id); return f }

// SetProxyPassword stores a proxy's password in the keychain ("" removes it).
func (c *Core) SetProxyPassword(id, pw string) error {
	if !ok(c.Proxy.Config(), id) {
		return fmt.Errorf(i18n.Tr("代理 %s 不存在"), id)
	}
	return c.Proxy.SetPassword(id, pw)
}

// ProxyHasPassword reports whether a proxy has a stored password. It may wait for the keychain.
func (c *Core) ProxyHasPassword(id string) bool { return c.Proxy.HasPassword(id) }

// ProxyHasPasswordNow is ProxyHasPassword for the interface's thread: it does not wait for the keychain (see
// netproxy.Manager.HasPasswordNow), and repaint is called when an answer that was not known arrives.
func (c *Core) ProxyHasPasswordNow(id string, repaint func()) bool {
	has, _ := c.Proxy.HasPasswordNow(id, repaint)
	return has
}

// ProxyUsers lists the servers whose SSH connection goes through the proxy.
func (c *Core) ProxyUsers(ctx context.Context, id string) ([]store.Server, error) {
	return c.Store.ServersUsingProxy(ctx, id)
}

// DeleteProxy removes a proxy. The servers that used it connect directly again (they are returned so the caller can
// tell the user); when it was the proxy of the app's own traffic that falls back to the system proxy.
func (c *Core) DeleteProxy(ctx context.Context, id string) ([]store.Server, error) {
	cfg := c.Proxy.Config()
	if !ok(cfg, id) {
		return nil, fmt.Errorf(i18n.Tr("代理 %s 不存在"), id)
	}
	affected, err := c.Store.ServersUsingProxy(ctx, id)
	if err != nil {
		return nil, err
	}
	keep := make([]netproxy.Proxy, 0, len(cfg.Proxies))
	for _, p := range cfg.Proxies {
		if p.ID != id {
			keep = append(keep, p)
		}
	}
	cfg.Proxies = keep
	if cfg.Default == id {
		cfg.Default = ""
		if cfg.Mode == netproxy.ModeCustom {
			cfg.Mode = netproxy.ModeSystem
		}
	}
	if err := c.Proxy.Set(ctx, cfg); err != nil {
		return nil, err
	}
	if _, err := c.releaseProxy(ctx, id, true); err != nil {
		return affected, err
	}
	return affected, nil
}

// releaseProxy sends the servers that use a proxy back to a direct connection; gone also deletes its password.
func (c *Core) releaseProxy(ctx context.Context, id string, gone bool) ([]store.Server, error) {
	users, err := c.Store.ServersUsingProxy(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(users) > 0 {
		if _, err := c.Store.ClearProxyRef(ctx, id); err != nil {
			return nil, err
		}
		for _, u := range users {
			c.Pool.Drop(u.ID)
		}
		if _, err := c.Reload(ctx); err != nil {
			return users, err
		}
	}
	if gone {
		if err := c.Proxy.SetPassword(id, ""); err != nil {
			log.Printf("remove password of proxy %s: %v", id, err)
		}
	}
	return users, nil
}

// TestProxy connects through a stored proxy to target (host:port; "" is a public address; "server:<id>" is the SSH
// port of that server) and reports how long it took.
func (c *Core) TestProxy(ctx context.Context, id, target string) netproxy.TestResult {
	p, found := c.Proxy.Config().Find(id)
	if !found {
		return netproxy.TestResult{Target: target, Err: fmt.Sprintf(i18n.Tr("代理 %s 不存在"), id)}
	}
	if len(target) > 7 && target[:7] == "server:" {
		s, ok := c.Server(target[7:])
		if !ok {
			return netproxy.TestResult{Target: target, Err: fmt.Sprintf(i18n.Tr("服务器 %s 不存在"), target[7:])}
		}
		target = net.JoinHostPort(s.Host, strconv.Itoa(max(s.Port, 1)))
	}
	return netproxy.Test(ctx, p, c.Proxy.Password(p.ID), target)
}

// TestProxyConfig tests a proxy that is not stored yet (the form's "test" button); a blank password falls back to the
// stored one of the same id.
func (c *Core) TestProxyConfig(ctx context.Context, p netproxy.Proxy, password, target string) netproxy.TestResult {
	if err := p.Validate(); err != nil {
		return netproxy.TestResult{Target: target, Err: err.Error()}
	}
	if password == "" && p.Username != "" {
		password = c.Proxy.Password(p.ID)
	}
	return netproxy.Test(ctx, p, password, target)
}

var warnedProxy sync.Map

// applyProxy fills the proxy hop of a target. A missing or non-SSH proxy means a direct connection.
func (c *Core) applyProxy(t *sshx.Target, serverID, proxyID string) {
	p, found := c.Proxy.Config().Find(proxyID)
	if !found || !p.SSH {
		if _, seen := warnedProxy.LoadOrStore(serverID+"|"+proxyID, true); !seen {
			log.Printf("server %s: proxy %s is not available for SSH, connecting directly", serverID, proxyID)
		}
		return
	}
	t.Proxy = &p
	t.ProxyPassword = c.Proxy.Password(p.ID)
}

// errProxyAndJump is returned for a server that has both.
var errProxyAndJump = errors.New("a server goes through a proxy or a jump host, not both")
