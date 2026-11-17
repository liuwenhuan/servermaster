package actions

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/portable"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The application proxy (how ServerMaster's own traffic and the SSH connections of chosen servers leave this machine).
// Reading it and testing a proxy are actions; creating, changing or deleting proxies and switching the mode decide
// where traffic goes, so they are the user's work on the settings page and not an action (the assistant cannot be
// handed the path of the user's traffic).

func init() {
	register(proxyActions)

	RegisterNotOpen(netproxy.SettingKey, "the proxy mode and the list of custom proxies decide where the app's traffic goes: only the user changes them, on the settings page; proxy.list and proxy.get read them")

	for m, why := range map[string]string{
		"SetProxyConfig":   "changes where the app's traffic goes; only the user does it, on the settings page (not open to the assistant, MCP or CLI)",
		"SetProxyPassword": "writes a proxy credential into the keychain; only the user does it, on the settings page",
		"TestProxyConfig":  "tests the unsaved proxy form of the settings page with a password typed there; proxy.test covers the stored proxies",
		"DeleteProxy":      "deletes a proxy and sends the servers that used it back to a direct connection; only the user does it, on the settings page",
	} {
		Exempt[m] = why
	}
}

func proxyActions() []Action {
	return []Action{
		{
			Domain: "proxy", Op: "list",
			Summary: "Show the app's proxy settings: the mode (system, direct or custom), what the system proxy detection finds, and the custom proxies with type, address, user name, whether a password is stored (never the password), whether servers may use it for SSH, and which servers use it. Proxies cannot be added, changed or deleted through actions: the user does that on the settings page.",
			Risk:    risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("查看代理设置")
			},
			Covers: []string{"ProxyConfig", "SystemProxy", "ProxyUsers", "ProxyHasPassword"},
			Run:    runProxyList,
		},
		{
			Domain: "proxy", Op: "get",
			Summary: "Show one custom proxy by name or id: type, address, user name, whether a password is stored (never the password), the direct-connection list and the servers using it.",
			Params:  []Param{{Name: "proxy", Type: String, Desc: "Name or id of the proxy (see proxy.list).", Required: true}},
			Risk:    risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("查看代理「%s」"), a.Str("proxy"))
			},
			Run: runProxyGet,
		},
		{
			Domain: "proxy", Op: "test",
			Summary: "Test a custom proxy: connect through it to a target and report whether it worked and how long it took. target is host:port, or the alias of a server (its SSH port is tested); empty tests a public address. Changes nothing.",
			Params: []Param{
				{Name: "proxy", Type: String, Desc: "Name or id of the proxy (see proxy.list).", Required: true},
				{Name: "target", Type: String, Desc: "host:port to reach through the proxy, or a server alias to test its SSH port. Default: a public address."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				if t := a.Str("target"); t != "" {
					return fmt.Sprintf(i18n.Tr("经代理「%s」测试连接 %s"), a.Str("proxy"), t)
				}
				return fmt.Sprintf(i18n.Tr("测试代理「%s」是否可用"), a.Str("proxy"))
			},
			Covers: []string{"TestProxy"},
			Run:    runProxyTest,
		},
	}
}

// proxyView is a proxy as the actions show it: no password.
func proxyView(ctx context.Context, e *Env, p netproxy.Proxy) map[string]any {
	users := []string{}
	if list, err := e.Core.ProxyUsers(ctx, p.ID); err == nil {
		for _, s := range list {
			users = append(users, s.Alias)
		}
		sort.Strings(users)
	}
	return map[string]any{
		"id": p.ID, "name": p.Name, "type": p.Type, "host": p.Host, "port": p.Port, "address": p.Addr(),
		"username": p.Username, "has_password": e.Core.ProxyHasPassword(p.ID), "ssh": p.SSH,
		"no_proxy": p.NoProxy, "used_by": users,
	}
}

// findProxy resolves a proxy by id, then by name (case-insensitive when unambiguous).
func findProxy(cfg netproxy.Config, ref string) (netproxy.Proxy, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return netproxy.Proxy{}, errors.New(i18n.Tr("请填写代理名称"))
	}
	for _, p := range cfg.Proxies {
		if p.ID == ref || p.Name == ref {
			return p, nil
		}
	}
	var hit []netproxy.Proxy
	for _, p := range cfg.Proxies {
		if strings.EqualFold(p.Name, ref) {
			hit = append(hit, p)
		}
	}
	if len(hit) == 1 {
		return hit[0], nil
	}
	return netproxy.Proxy{}, fmt.Errorf(i18n.Tr("没有名为「%s」的代理"), ref)
}

// proxyNames lists the proxies usable for SSH, for error messages and for the assistant's capability text.
func proxyNames(cfg netproxy.Config) string {
	var n []string
	for _, p := range cfg.SSHProxies() {
		n = append(n, p.Name)
	}
	if len(n) == 0 {
		return "-"
	}
	return strings.Join(n, ", ")
}

func runProxyList(ctx context.Context, e *Env, a Args) (Result, error) {
	cfg := e.Core.ProxyConfig().Normalize()
	sys := e.Core.SystemProxy()
	list := []map[string]any{}
	for _, p := range cfg.Proxies {
		list = append(list, proxyView(ctx, e, p))
	}
	def := ""
	if p, ok := cfg.Find(cfg.Default); ok {
		def = p.Name
	}
	data := map[string]any{
		"mode": string(cfg.Mode), "default": def, "proxies": list,
		// Describe masks credentials in the detected URLs.
		"system": map[string]any{"detected": !sys.Empty(), "description": sys.Describe(), "source": sys.Source, "pac": sys.PAC != ""},
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("代理模式：%s，%d 个自定义代理"), proxyModeText(cfg.Mode), len(list)), Data: data}, nil
}

func proxyModeText(m netproxy.Mode) string {
	switch m {
	case "direct":
		return i18n.Tr("直连")
	case "custom":
		return i18n.Tr("自定义")
	}
	return i18n.Tr("跟随系统")
}

func runProxyGet(ctx context.Context, e *Env, a Args) (Result, error) {
	p, err := findProxy(e.Core.ProxyConfig(), a.Str("proxy"))
	if err != nil {
		return Result{}, err
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("代理「%s」"), p.Name), Data: proxyView(ctx, e, p)}, nil
}

func runProxyTest(ctx context.Context, e *Env, a Args) (Result, error) {
	p, err := findProxy(e.Core.ProxyConfig(), a.Str("proxy"))
	if err != nil {
		return Result{}, err
	}
	target := strings.TrimSpace(a.Str("target"))
	if target != "" {
		if sv, _, err := findServer(ctx, e, target); err == nil {
			target = "server:" + sv.ID
		} else if _, _, serr := net.SplitHostPort(target); serr != nil {
			return Result{}, fail("bad_args", ErrBadArgs, "target must be host:port or the alias of a server")
		} else if h, port, _ := net.SplitHostPort(target); h == "" {
			return Result{}, fail("bad_args", ErrBadArgs, "target must be host:port or the alias of a server")
		} else if n, perr := strconv.Atoi(port); perr != nil || n < 1 || n > 65535 {
			return Result{}, fail("bad_args", ErrBadArgs, "target port must be 1-65535")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res := e.Core.TestProxy(ctx, p.ID, target)
	msg := res.Err
	if pw := e.Core.Proxy.Password(p.ID); pw != "" {
		msg = strings.ReplaceAll(msg, pw, "***")
	}
	out := map[string]any{"proxy": p.Name, "ok": res.OK, "target": res.Target, "elapsed_ms": res.Elapsed.Milliseconds()}
	sum := fmt.Sprintf(i18n.Tr("经代理「%s」连接 %s 成功，用时 %d ms"), p.Name, res.Target, res.Elapsed.Milliseconds())
	if !res.OK {
		out["error"] = msg
		sum = fmt.Sprintf(i18n.Tr("经代理「%s」连接 %s 失败：%s"), p.Name, res.Target, msg)
	}
	return Result{Summary: sum, Data: out}, nil
}

func proxyCount(cfg portable.Config) int {
	if cfg.Proxy == nil {
		return 0
	}
	return len(cfg.Proxy.Proxies)
}

// ---- servers ----

// serverProxyName is the name of the proxy a server uses ("" when none); missing says the id points at nothing.
func serverProxyName(cfg netproxy.Config, id string) (name string, missing bool) {
	if id == "" {
		return "", false
	}
	if p, ok := cfg.Find(id); ok {
		return p.Name, false
	}
	return "", true
}

// applyServerProxy applies the proxy parameter of server.add / server.update on sv, after applyServerFields. A proxy
// and a jump host exclude each other; only proxies marked for SSH may be chosen; an empty value means a direct
// connection.
func applyServerProxy(e *Env, sv *store.Server, a Args) error {
	cfg := e.Core.ProxyConfig()
	if a.Has("proxy") {
		ref := strings.TrimSpace(a.Str("proxy"))
		if ref == "" {
			sv.ProxyID = ""
			return nil
		}
		p, err := findProxy(cfg, ref)
		if err != nil {
			return fmt.Errorf(i18n.Tr("%v（可用的 SSH 代理：%s）"), err, proxyNames(cfg))
		}
		if !p.SSH {
			return fmt.Errorf(i18n.Tr("代理「%s」没有开放给 SSH 连接使用（可用的 SSH 代理：%s）"), p.Name, proxyNames(cfg))
		}
		if sv.JumpID != "" {
			return errors.New(i18n.Tr("代理和跳板机不能同时使用：请把 jump 设为空字符串，或不要设置 proxy"))
		}
		sv.ProxyID = p.ID
		return nil
	}
	if sv.ProxyID != "" && sv.JumpID != "" {
		return errors.New(i18n.Tr("代理和跳板机不能同时使用：请把 proxy 设为空字符串，再设置 jump"))
	}
	return nil
}
