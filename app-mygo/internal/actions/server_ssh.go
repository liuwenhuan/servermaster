package actions

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// server.open_external_ssh hands a server to an SSH app of the device (Termux, ConnectBot, Termius, ...) through an
// ssh:// link. It is the phone's second way to a terminal next to the app's own web terminal, and works on desktops too
// (the system's ssh:// handler). The link carries user, host and port, never a password or a key.

// SSHURL is the ssh:// link of a login: ssh://user@host:port (an IPv6 address in brackets, the user escaped).
func SSHURL(user, host string, port int) string {
	if port <= 0 {
		port = 22
	}
	u := url.URL{Scheme: "ssh", Host: net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))}
	if user = strings.TrimSpace(user); user != "" {
		u.User = url.User(user)
	}
	return u.String()
}

func init() { register(sshActions) }

func sshActions() []Action {
	return []Action{{
		Domain: "server", Op: "open_external_ssh",
		Summary: "Open a server in an SSH app of the device (Termux, ConnectBot, Termius, or the system's ssh:// handler) through an ssh:// link with the login user, host and port. The link never carries a password or key; the other app asks for the credential itself. A jump host or proxy of the server is not used by that app.",
		Params:  []Param{{Name: "alias", Type: String, Desc: "Alias of the server.", Required: true}},
		Risk:    risk.Medium,
		Describe: func(a Args) string {
			return fmt.Sprintf(i18n.Tr("用外部 SSH 应用打开服务器「%s」"), a.Str("alias"))
		},
		Covers: []string{},
		Run:    runOpenExternalSSH,
	}}
}

func runOpenExternalSSH(ctx context.Context, e *Env, a Args) (Result, error) {
	s, _, err := findServer(ctx, e, a.Str("alias"))
	if err != nil {
		return Result{}, err
	}
	link := SSHURL(s.Username, s.Host, s.Port)
	data := map[string]any{"link": link, "opened": false}
	if s.JumpID != "" || s.ProxyID != "" {
		data["note"] = i18n.Tr("这台服务器经跳板机或代理连接，外部 SSH 应用不会使用它们")
	}
	if e.OpenExternal == nil {
		return Result{Summary: fmt.Sprintf(i18n.Tr("外部 SSH 链接：%s（此环境不能打开应用）"), link), Data: data}, nil
	}
	if err := e.OpenExternal(link); err != nil {
		return Result{}, fmt.Errorf("%s: %w", i18n.Tr("没有可以处理 ssh:// 链接的应用，请先安装 Termux、ConnectBot、Termius 等 SSH 应用"), err)
	}
	data["opened"] = true
	return Result{Summary: fmt.Sprintf(i18n.Tr("已在外部 SSH 应用里打开「%s」"), s.Alias), Data: data}, nil
}
