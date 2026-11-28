package gui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// What the interface asks of the proxy service (internal/netproxy through core). Until the real one is wired in,
// the window runs on this interface: tests put a stand-in in App.px (the way agent_api.go does), and without any
// service the page says so and the form keeps working without proxies.

// Proxy kinds, as the service writes them.
const (
	pxgSocks5 = "socks5"
	pxgHTTP   = "http"
	pxgHTTPS  = "https"
)

// Proxy modes of the application.
const (
	pxgModeSystem = "system"
	pxgModeDirect = "direct"
	pxgModeCustom = "custom"
)

var pxgModes = []string{pxgModeSystem, pxgModeDirect, pxgModeCustom}
var pxgKinds = []string{pxgSocks5, pxgHTTP, pxgHTTPS}

// pxgProxy is one proxy of the list. The password never comes back: only whether there is one.
type pxgProxy struct {
	ID          string
	Name        string
	Kind        string // pxgSocks5 | pxgHTTP | pxgHTTPS
	Host        string
	Port        int
	User        string
	HasPassword bool
	SSH         bool   // may be chosen as the way to reach a server
	NoProxy     string // addresses that go direct, comma separated
}

// pxgSysItem is one proxy of the system settings (a scheme and its address).
type pxgSysItem struct{ Scheme, Addr string }

// pxgSystem is what was found in the system's proxy settings.
type pxgSystem struct {
	Found   bool
	Source  string // env | gnome | kde | windows | macos
	Items   []pxgSysItem
	NoProxy string
}

// pxgTestResult is the answer of a connectivity test.
type pxgTestResult struct {
	OK      bool
	Elapsed time.Duration
	Err     string
	Target  string // what was reached
}

// proxyBackend is the proxy service as the window needs it.
type proxyBackend interface {
	Mode() string
	SetMode(mode string) error
	System() pxgSystem
	List() []pxgProxy
	Default() string // id of the application's default proxy, "" = none
	SetDefault(id string) error
	// Save adds (ID "") or changes a proxy and returns its id. password "" keeps the saved one unless clearPassword.
	Save(p pxgProxy, password string, clearPassword bool) (string, error)
	Delete(id string) error
	ServersUsing(id string) []string // aliases of the servers that connect through the proxy
	Test(ctx context.Context, id string) pxgTestResult
	TestSSH(ctx context.Context, id, serverID string) pxgTestResult
}

func errPxgNotReady() error {
	return errors.New(tr("代理服务尚未就绪，暂时不能设置。"))
}

// pxgNone is the stand-in while there is no proxy service: nothing is listed and changes are refused.
type pxgNone struct{ a *App }

func (pxgNone) Mode() string                 { return pxgModeSystem }
func (pxgNone) SetMode(string) error         { return errPxgNotReady() }
func (pxgNone) System() pxgSystem            { return pxgSystem{} }
func (pxgNone) List() []pxgProxy             { return nil }
func (pxgNone) Default() string              { return "" }
func (pxgNone) SetDefault(string) error      { return errPxgNotReady() }
func (pxgNone) Delete(string) error          { return errPxgNotReady() }
func (pxgNone) ServersUsing(string) []string { return nil }
func (pxgNone) Save(pxgProxy, string, bool) (string, error) {
	return "", errPxgNotReady()
}
func (pxgNone) Test(context.Context, string) pxgTestResult {
	return pxgTestResult{Err: errPxgNotReady().Error()}
}
func (pxgNone) TestSSH(context.Context, string, string) pxgTestResult {
	return pxgTestResult{Err: errPxgNotReady().Error()}
}

// proxyAPI is the proxy service, or the stand-in.
func (a *App) proxyAPI() proxyBackend {
	if a.px != nil {
		return a.px
	}
	if a.Core != nil {
		return pxgCore{a.Core, func() { a.update(func() {}) }}
	}
	return pxgNone{a}
}

// pxgReady is whether there is a real service behind the window.
func (a *App) pxgReady() bool { _, none := a.proxyAPI().(pxgNone); return !none }

// pxgKindName is how a kind is shown.
func pxgKindName(k string) string {
	switch k {
	case pxgHTTP:
		return "HTTP"
	case pxgHTTPS:
		return "HTTPS"
	}
	return "SOCKS5"
}

// pxgAddr is host:port, with brackets around an IPv6 address.
func pxgAddr(p pxgProxy) string {
	h := p.Host
	if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
		h = "[" + h + "]"
	}
	return fmt.Sprintf("%s:%d", h, p.Port)
}

// pxgJumpLabel is the proxy's entry in the form's jump host list.
func pxgJumpLabel(p pxgProxy) string {
	return fmt.Sprintf(tr("代理 · %s（%s %s）"), p.Name, pxgKindName(p.Kind), pxgAddr(p))
}

// pxgSSHProxies are the proxies that may carry an SSH connection.
func (a *App) pxgSSHProxies() []pxgProxy {
	var out []pxgProxy
	for _, p := range a.proxyAPI().List() {
		if p.SSH {
			out = append(out, p)
		}
	}
	return out
}

func pxgSourceName(s string) string {
	switch s {
	case "env":
		return tr("环境变量")
	case "gnome", "gsettings":
		return "GNOME"
	case "kde":
		return "KDE"
	case "windows":
		return tr("Windows 系统设置")
	case "macos":
		return tr("macOS 系统设置")
	}
	return s
}
