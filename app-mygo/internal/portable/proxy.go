package portable

import (
	"context"
	"fmt"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The proxy settings travel as a section of their own (Config.Proxy), not as the raw "net.proxy" setting: that one
// holds ids of this machine. Proxies are matched by name on import, like models; servers name their proxy. A plain
// export holds no proxy password; an encrypted one has them in Secrets.Proxies.

// ProxyEntry is a custom proxy without id or password.
type ProxyEntry struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username,omitempty"`
	SSH      bool   `json:"ssh"`
	NoProxy  string `json:"no_proxy,omitempty"`
}

// ProxySection is the proxy mode and the custom proxies; Default names the proxy of the custom mode.
type ProxySection struct {
	Mode    string       `json:"mode"`
	Default string       `json:"default,omitempty"`
	Proxies []ProxyEntry `json:"proxies,omitempty"`
}

// ProxySecret is a proxy's password (encrypted exports only).
type ProxySecret struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// exportProxy builds the section; nil when the user has no proxy setting at all (keeps old and new files alike).
func exportProxy(ctx context.Context, st *store.Store) *ProxySection {
	cfg := netproxy.Load(ctx, st)
	if cfg.Mode == netproxy.ModeSystem && len(cfg.Proxies) == 0 {
		return nil
	}
	sec := &ProxySection{Mode: string(cfg.Mode)}
	for _, p := range cfg.Proxies {
		sec.Proxies = append(sec.Proxies, ProxyEntry{Name: p.Name, Type: p.Type, Host: p.Host, Port: p.Port, Username: p.Username, SSH: p.SSH, NoProxy: p.NoProxy})
		if p.ID == cfg.Default {
			sec.Default = p.Name
		}
	}
	return sec
}

// proxySecrets reads the passwords of the proxies from the keychain.
func proxySecrets(ctx context.Context, st *store.Store, secrets core.Secrets) []ProxySecret {
	if secrets == nil {
		return nil
	}
	var out []ProxySecret
	for _, p := range netproxy.Load(ctx, st).Proxies {
		if b, err := secrets.Get(netproxy.SecretKey(p.ID)); err == nil && len(b) > 0 {
			out = append(out, ProxySecret{Name: p.Name, Password: string(b)})
		}
	}
	return out
}

// importProxy merges the proxy section into the store: proxies by name (an existing one keeps its id and password),
// the mode and the default as the file says. It returns name -> id of every proxy of the merged list. A file without
// the section (an older export) changes nothing.
func importProxy(ctx context.Context, st *store.Store, sec *ProxySection, rep *Report) (map[string]string, error) {
	cur := netproxy.Load(ctx, st)
	byName := map[string]string{}
	for _, p := range cur.Proxies {
		byName[p.Name] = p.ID
	}
	if sec == nil {
		return byName, nil
	}
	used := map[string]bool{}
	for _, p := range cur.Proxies {
		used[p.ID] = true
	}
	next := cur
	next.Proxies = append([]netproxy.Proxy(nil), cur.Proxies...)
	for _, e := range sec.Proxies {
		if strings.TrimSpace(e.Name) == "" {
			rep.Warnings = append(rep.Warnings, i18n.Tr("跳过没有名称的代理"))
			continue
		}
		np := netproxy.Proxy{Name: e.Name, Type: e.Type, Host: e.Host, Port: e.Port, Username: e.Username, SSH: e.SSH, NoProxy: e.NoProxy}
		if id, ok := byName[e.Name]; ok {
			np.ID = id
			for i := range next.Proxies {
				if next.Proxies[i].ID == id {
					if err := np.Validate(); err != nil {
						rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("代理「%s」无效，已跳过：%v"), e.Name, err))
						break
					}
					next.Proxies[i] = np
					rep.ProxiesUpdated = append(rep.ProxiesUpdated, e.Name)
					break
				}
			}
			continue
		}
		np.ID = core.NewID(e.Name)
		for base, n := np.ID, 2; used[np.ID]; n++ {
			np.ID = fmt.Sprintf("%s-%d", base, n)
		}
		if err := np.Validate(); err != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("代理「%s」无效，已跳过：%v"), e.Name, err))
			continue
		}
		used[np.ID], byName[e.Name] = true, np.ID
		next.Proxies = append(next.Proxies, np)
		rep.ProxiesAdded = append(rep.ProxiesAdded, e.Name)
	}
	next.Mode = netproxy.Mode(sec.Mode)
	next.Default = byName[sec.Default]
	if next.Mode == netproxy.ModeCustom && next.Default == "" {
		rep.Warnings = append(rep.Warnings, i18n.Tr("文件里的默认代理不存在，代理模式改为跟随系统"))
	}
	next = next.Normalize()
	if err := netproxy.Save(ctx, st, next); err != nil {
		return byName, err
	}
	return byName, nil
}

// restoreProxySecrets puts the proxy passwords of an encrypted file into the keychain.
func restoreProxySecrets(sec *Secrets, ids map[string]string, opt ImportOptions, rep *Report) {
	if sec == nil {
		return
	}
	for _, p := range sec.Proxies {
		id, ok := ids[p.Name]
		if !ok || p.Password == "" {
			continue
		}
		putSecret(opt, rep, fmt.Sprintf(i18n.Tr("代理「%s」的密码"), p.Name), netproxy.SecretKey(id), []byte(p.Password), nil)
	}
}
