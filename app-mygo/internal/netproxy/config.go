// Package netproxy is the app's proxy setting: which proxy the app's own HTTP traffic (geo lookup, model
// endpoints, plugins) leaves through, and which proxies a server's SSH connection may be routed through.
// It depends on neither core, store nor sshx, so all of them can use it.
package netproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Mode is where the app's own HTTP traffic goes.
type Mode string

const (
	ModeSystem Mode = "system" // the proxy the operating system (or the environment) is configured with
	ModeDirect Mode = "direct" // no proxy
	ModeCustom Mode = "custom" // Config.Default
)

// Proxy types.
const (
	TypeSOCKS5 = "socks5"
	TypeHTTP   = "http"
	TypeHTTPS  = "https"
)

// SettingKey is the settings-table key of the JSON-encoded Config. It decides where traffic goes, so the
// assistant must not write it.
const SettingKey = "net.proxy"

// Proxy is one proxy server. Its password is not part of it: it lives in the keychain under SecretKey.
type Proxy struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username,omitempty"`
	SSH      bool   `json:"ssh"`                // may a server's SSH connection use it
	NoProxy  string `json:"no_proxy,omitempty"` // comma separated hosts / domains / CIDRs that bypass it (HTTP traffic)
}

// Config is the whole proxy setting.
type Config struct {
	Mode    Mode    `json:"mode"`
	Default string  `json:"default"` // id of the custom proxy the app's HTTP traffic uses (Mode custom)
	Proxies []Proxy `json:"proxies"`
}

// SecretKey is the keychain entry of a proxy's password.
func SecretKey(id string) string { return "proxy:" + id + ":password" }

// Validate checks a proxy is usable.
func (p Proxy) Validate() error {
	switch {
	case strings.TrimSpace(p.ID) == "":
		return errors.New(i18n.Tr("代理缺少 id"))
	case p.Type != TypeSOCKS5 && p.Type != TypeHTTP && p.Type != TypeHTTPS:
		return fmt.Errorf(i18n.Tr("代理类型必须是 socks5、http 或 https，收到 %q"), p.Type)
	case strings.TrimSpace(p.Host) == "" || strings.ContainsAny(p.Host, " /@\t"):
		return errors.New(i18n.Tr("代理主机地址无效"))
	case p.Port < 1 || p.Port > 65535:
		return fmt.Errorf(i18n.Tr("代理端口无效：%d"), p.Port)
	}
	return nil
}

// Addr is host:port.
func (p Proxy) Addr() string {
	return net.JoinHostPort(strings.Trim(p.Host, "[]"), strconv.Itoa(p.Port))
}

// Label is what a picker shows: the name and where it points, never the password.
func (p Proxy) Label() string {
	name := p.Name
	if name == "" {
		name = p.Host
	}
	return fmt.Sprintf("%s (%s://%s)", name, p.Type, p.Addr())
}

// Find returns the proxy with an id.
func (c Config) Find(id string) (Proxy, bool) {
	for _, p := range c.Proxies {
		if p.ID == id && id != "" {
			return p, true
		}
	}
	return Proxy{}, false
}

// SSHProxies are the proxies a server may be routed through (the jump host picker lists them).
func (c Config) SSHProxies() []Proxy {
	var out []Proxy
	for _, p := range c.Proxies {
		if p.SSH {
			out = append(out, p)
		}
	}
	return out
}

// Normalize fills the defaults: an empty mode is system, and custom without a valid default proxy is system.
func (c Config) Normalize() Config {
	switch c.Mode {
	case ModeSystem, ModeDirect, ModeCustom:
	default:
		c.Mode = ModeSystem
	}
	if _, ok := c.Find(c.Default); !ok {
		c.Default = ""
		if c.Mode == ModeCustom {
			c.Mode = ModeSystem
		}
	}
	return c
}

// Check validates the whole config (ids unique, every proxy valid).
func (c Config) Check() error {
	seen := map[string]bool{}
	for _, p := range c.Proxies {
		if err := p.Validate(); err != nil {
			return err
		}
		if seen[p.ID] {
			return fmt.Errorf(i18n.Tr("代理 id 重复：%s"), p.ID)
		}
		seen[p.ID] = true
	}
	if c.Mode == ModeCustom {
		if _, ok := c.Find(c.Default); !ok {
			return errors.New(i18n.Tr("自定义代理模式需要选择一个默认代理"))
		}
	}
	return nil
}

// KV is the settings table (*store.Store satisfies it).
type KV interface {
	Setting(ctx context.Context, key, def string) string
	SetSetting(ctx context.Context, key, value string) error
}

// Secrets is the OS keychain (core.Secrets satisfies it).
type Secrets interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// Load reads the config; a missing or damaged setting is the default (system proxy).
func Load(ctx context.Context, kv KV) Config {
	var c Config
	if kv != nil {
		if raw := kv.Setting(ctx, SettingKey, ""); raw != "" {
			if json.Unmarshal([]byte(raw), &c) != nil {
				c = Config{}
			}
		}
	}
	return c.Normalize()
}

// Save validates and stores the config.
func Save(ctx context.Context, kv KV, c Config) error {
	if err := c.Check(); err != nil {
		return err
	}
	c = c.Normalize()
	if c.Proxies == nil {
		c.Proxies = []Proxy{}
	}
	b, _ := json.Marshal(c)
	return kv.SetSetting(ctx, SettingKey, string(b))
}
