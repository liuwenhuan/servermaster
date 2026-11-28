package gui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
)

// pxgCore is the proxy service on the real core (spec/design/proxy-contract.md).
type pxgCore struct {
	c       *core.Core
	repaint func() // draws again (the app's thread): a password that was read in the background is known now
}

func errPxgNeedProxy() error { return errors.New(tr("需要先添加一个代理")) }

func (p pxgCore) Mode() string { return string(p.c.ProxyConfig().Mode) }

// SetMode: the custom mode needs a default proxy; the first one is taken when there is none yet. Without any proxy
// it is refused, and the page shows the custom list anyway so that one can be added.
func (p pxgCore) SetMode(m string) error {
	cfg := p.c.ProxyConfig()
	cfg.Mode = netproxy.Mode(m)
	if cfg.Mode == netproxy.ModeCustom {
		if _, ok := cfg.Find(cfg.Default); !ok {
			if len(cfg.Proxies) == 0 {
				return errPxgNeedProxy()
			}
			cfg.Default = cfg.Proxies[0].ID
		}
	}
	return p.c.SetProxyConfig(context.Background(), cfg)
}

func (p pxgCore) System() pxgSystem {
	s := p.c.SystemProxy()
	out := pxgSystem{Found: !s.Empty() || s.PAC != "", Source: s.Source, NoProxy: s.NoProxy}
	if s.Source == "gsettings" {
		out.Source = "gnome"
	}
	for _, it := range []pxgSysItem{{"http", s.HTTP}, {"https", s.HTTPS}, {"all", s.All}} {
		if it.Addr != "" {
			it.Addr = pxgRedact(it.Addr)
			out.Items = append(out.Items, it)
		}
	}
	if s.PAC != "" {
		out.Items = append(out.Items, pxgSysItem{"PAC", pxgRedact(s.PAC) + "（" + tr("暂不支持，将直连") + "）"})
	}
	return out
}

// pxgRedact hides the credentials of a proxy URL.
func pxgRedact(s string) string {
	if u, err := url.Parse(s); err == nil && u.User != nil {
		return u.Redacted()
	}
	return s
}

func (p pxgCore) List() []pxgProxy {
	var out []pxgProxy
	for _, q := range p.c.ProxyConfig().Proxies {
		out = append(out, pxgProxy{ID: q.ID, Name: q.Name, Kind: q.Type, Host: q.Host, Port: q.Port, User: q.Username,
			HasPassword: p.c.ProxyHasPasswordNow(q.ID, p.repaint), SSH: q.SSH, NoProxy: q.NoProxy})
	}
	return out
}

func (p pxgCore) Default() string { return p.c.ProxyConfig().Default }

// SetDefault makes a proxy the app's own: the custom mode with it. "" leaves the custom mode (it needs one).
func (p pxgCore) SetDefault(id string) error {
	cfg := p.c.ProxyConfig()
	cfg.Default = id
	if id == "" {
		if cfg.Mode == netproxy.ModeCustom {
			cfg.Mode = netproxy.ModeSystem
		}
	} else {
		cfg.Mode = netproxy.ModeCustom
	}
	return p.c.SetProxyConfig(context.Background(), cfg)
}

func (p pxgCore) Save(q pxgProxy, password string, clear bool) (string, error) {
	cfg := p.c.ProxyConfig()
	np := netproxy.Proxy{ID: q.ID, Name: q.Name, Type: q.Kind, Host: q.Host, Port: q.Port, Username: q.User, SSH: q.SSH, NoProxy: q.NoProxy}
	if np.ID == "" {
		base := core.NewID(q.Name)
		if base == "" {
			base = "proxy"
		}
		np.ID = base
		for i := 2; ; i++ {
			if _, taken := cfg.Find(np.ID); !taken {
				break
			}
			np.ID = base + "-" + strconv.Itoa(i)
		}
		cfg.Proxies = append(cfg.Proxies, np)
	} else {
		found := false
		for i := range cfg.Proxies {
			if cfg.Proxies[i].ID == np.ID {
				cfg.Proxies[i], found = np, true
			}
		}
		if !found {
			return "", fmt.Errorf(tr("代理 %s 不存在"), np.ID)
		}
	}
	for _, o := range cfg.Proxies {
		if o.ID != np.ID && o.Name == np.Name {
			return "", fmt.Errorf(tr("已有名为「%s」的代理"), np.Name)
		}
	}
	if err := p.c.SetProxyConfig(context.Background(), cfg); err != nil {
		return "", err
	}
	switch {
	case clear || (password == "" && np.Username == ""):
		if p.c.ProxyHasPassword(np.ID) {
			return np.ID, p.c.SetProxyPassword(np.ID, "")
		}
	case password != "":
		return np.ID, p.c.SetProxyPassword(np.ID, password)
	}
	return np.ID, nil
}

func (p pxgCore) Delete(id string) error {
	_, err := p.c.DeleteProxy(context.Background(), id)
	return err
}

func (p pxgCore) ServersUsing(id string) []string {
	users, _ := p.c.ProxyUsers(context.Background(), id)
	var out []string
	for _, s := range users {
		out = append(out, s.Alias)
	}
	return out
}

func pxgResult(r netproxy.TestResult) pxgTestResult {
	return pxgTestResult{OK: r.OK, Elapsed: r.Elapsed, Err: r.Err, Target: r.Target}
}

func (p pxgCore) Test(ctx context.Context, id string) pxgTestResult {
	return pxgResult(p.c.TestProxy(ctx, id, ""))
}

func (p pxgCore) TestSSH(ctx context.Context, id, serverID string) pxgTestResult {
	return pxgResult(p.c.TestProxy(ctx, id, "server:"+serverID))
}
