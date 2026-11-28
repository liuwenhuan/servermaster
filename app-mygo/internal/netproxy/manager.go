package netproxy

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"golang.org/x/net/http/httpproxy"
)

// Provider is what a package that makes HTTP requests asks for its client and proxy function. Because the
// answer is read on every request, a change of the proxy setting takes effect without a restart.
type Provider interface {
	HTTPClient(timeout time.Duration) *http.Client
	ProxyFunc() func(*http.Request) (*url.URL, error)
}

// Default is the app-wide manager; core.New attaches the database and keychain to it.
var Default = NewManager()

// systemTTL is how long a detected system proxy is reused (detection may run gsettings).
const systemTTL = 30 * time.Second

// Manager holds the current Config and makes the HTTP clients that follow it.
type Manager struct {
	mu     sync.RWMutex
	cfg    Config
	kv     KV
	sec    Secrets
	pw     map[string]string // password cache, so a request does not ask the keychain
	pwMiss map[string]bool
	pwLoad map[string]bool // proxies whose password is being read in the background (HasPasswordNow)
	sys    SystemProxy
	sysAt  time.Time
	tr     *http.Transport
}

// NewManager returns a manager with the default setting (system proxy).
func NewManager() *Manager {
	m := &Manager{cfg: Config{Mode: ModeSystem}.Normalize(), pw: map[string]string{}, pwMiss: map[string]bool{}}
	m.tr = &http.Transport{
		Proxy:                 m.ProxyFunc(),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          20,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: time.Second,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return m
}

// Attach tells the manager where the setting and the passwords are kept, and loads the setting.
func (m *Manager) Attach(kv KV, sec Secrets) {
	m.mu.Lock()
	m.kv, m.sec = kv, sec
	m.pw, m.pwMiss = map[string]string{}, map[string]bool{}
	m.mu.Unlock()
	m.Reload(context.Background())
}

// Reload reads the setting again from the database.
func (m *Manager) Reload(ctx context.Context) {
	m.mu.RLock()
	kv := m.kv
	m.mu.RUnlock()
	if kv == nil {
		return
	}
	m.apply(Load(ctx, kv))
}

func (m *Manager) apply(c Config) {
	m.mu.Lock()
	m.cfg = c.Normalize()
	m.pw, m.pwMiss = map[string]string{}, map[string]bool{}
	m.mu.Unlock()
	m.tr.CloseIdleConnections() // connections made through the old proxy must not be reused
}

// Config is the current setting.
func (m *Manager) Config() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.cfg
	c.Proxies = append([]Proxy(nil), c.Proxies...)
	return c
}

// Set validates, stores and applies a new setting. Without a database attached it only applies it.
func (m *Manager) Set(ctx context.Context, c Config) error {
	if err := c.Check(); err != nil {
		return err
	}
	c = c.Normalize()
	m.mu.RLock()
	kv := m.kv
	m.mu.RUnlock()
	if kv != nil {
		if err := Save(ctx, kv, c); err != nil {
			return err
		}
	}
	m.apply(c)
	return nil
}

// SetPassword stores (or, when empty, deletes) a proxy's password in the keychain.
func (m *Manager) SetPassword(id, pw string) error {
	m.mu.Lock()
	sec := m.sec
	delete(m.pw, id)
	delete(m.pwMiss, id)
	m.mu.Unlock()
	m.tr.CloseIdleConnections()
	if sec == nil {
		if pw == "" {
			return nil
		}
		return errors.New(i18n.Tr("没有可用的系统钥匙串，无法保存代理密码"))
	}
	if pw == "" {
		err := sec.Delete(SecretKey(id))
		if err != nil && err.Error() == "secret not found" {
			err = nil
		}
		return err
	}
	return sec.Set(SecretKey(id), []byte(pw))
}

// Password reads a proxy's password (cached). It is for making connections only: never put it in a result or a log.
func (m *Manager) Password(id string) string {
	m.mu.RLock()
	v, ok, miss, sec := m.pw[id], false, m.pwMiss[id], m.sec
	_, ok = m.pw[id]
	m.mu.RUnlock()
	if ok {
		return v
	}
	if miss || sec == nil {
		return ""
	}
	b, err := sec.Get(SecretKey(id))
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.pwMiss[id] = true
		return ""
	}
	m.pw[id] = string(b)
	return string(b)
}

// HasPassword reports whether a password is stored for a proxy. It may wait for the keychain (a locked keyring waits
// for its unlock dialog without end): not for the interface's thread, which has HasPasswordNow.
func (m *Manager) HasPassword(id string) bool { return m.Password(id) != "" }

// HasPasswordNow is HasPassword that never waits for the keychain. While the password has not been read it says
// known false and starts reading it in the background (once for a proxy, however often it is asked), and calls loaded
// when the answer is in, so that the caller draws again; after that it answers from the cache.
func (m *Manager) HasPasswordNow(id string, loaded func()) (has, known bool) {
	m.mu.Lock()
	v, cached := m.pw[id]
	switch {
	case cached:
		m.mu.Unlock()
		return v != "", true
	case m.pwMiss[id] || m.sec == nil:
		m.mu.Unlock()
		return false, true
	case m.pwLoad[id]:
		m.mu.Unlock()
		return false, false
	}
	if m.pwLoad == nil {
		m.pwLoad = map[string]bool{}
	}
	m.pwLoad[id] = true
	m.mu.Unlock()
	go func() {
		m.Password(id)
		m.mu.Lock()
		delete(m.pwLoad, id)
		m.mu.Unlock()
		if loaded != nil {
			loaded()
		}
	}()
	return false, false
}

// RefreshSystem drops the cached system proxy so the next request detects it again.
func (m *Manager) RefreshSystem() {
	m.mu.Lock()
	m.sysAt = time.Time{}
	m.mu.Unlock()
	m.tr.CloseIdleConnections()
}

func (m *Manager) system() SystemProxy {
	m.mu.RLock()
	s, at := m.sys, m.sysAt
	m.mu.RUnlock()
	if !at.IsZero() && time.Since(at) < systemTTL {
		return s
	}
	s = System()
	m.mu.Lock()
	m.sys, m.sysAt = s, time.Now()
	m.mu.Unlock()
	return s
}

// ProxyFunc is the proxy of a request, by the current setting.
func (m *Manager) ProxyFunc() func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		c := m.Config()
		return proxyFor(c, m.Password, m.system, req.URL)
	}
}

// Transport is the shared transport that follows the setting.
func (m *Manager) Transport() *http.Transport { return m.tr }

// HTTPClient is a client on the shared transport. timeout 0 means no limit (streams; the request context bounds them).
func (m *Manager) HTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Transport: m.tr, Timeout: timeout}
}

// Effective describes where the app's own HTTP traffic goes now.
func (m *Manager) Effective() string {
	c := m.Config()
	switch c.Mode {
	case ModeDirect:
		return i18n.Tr("直接连接（不使用代理）")
	case ModeCustom:
		if p, ok := c.Find(c.Default); ok {
			return i18n.Tr("自定义代理") + " " + p.Label()
		}
	}
	return i18n.Tr("系统代理：") + m.system().Describe()
}

// URL is the proxy as a URL, with the user name and password.
func (p Proxy) url(password string) *url.URL {
	u := &url.URL{Scheme: p.Type, Host: p.Addr()}
	if p.Username != "" {
		u.User = url.UserPassword(p.Username, password)
	}
	return u
}

func proxyFor(c Config, pw func(string) string, sys func() SystemProxy, target *url.URL) (*url.URL, error) {
	switch c.Mode {
	case ModeDirect:
		return nil, nil
	case ModeCustom:
		p, ok := c.Find(c.Default)
		if !ok {
			return nil, nil
		}
		u := p.url(pw(p.ID))
		cfg := &httpproxy.Config{HTTPProxy: u.String(), HTTPSProxy: u.String(), NoProxy: p.NoProxy}
		return cfg.ProxyFunc()(target)
	default:
		return sys().ProxyFor(target)
	}
}

// ProxyFunc is the proxy function of a config, with passwords from pw. Unlike Manager.ProxyFunc it does not follow later changes.
func ProxyFunc(c Config, pw func(id string) string) func(*http.Request) (*url.URL, error) {
	c = c.Normalize()
	if pw == nil {
		pw = func(string) string { return "" }
	}
	return func(req *http.Request) (*url.URL, error) { return proxyFor(c, pw, System, req.URL) }
}

// HTTPClient is a client for a fixed config (see ProxyFunc).
func HTTPClient(c Config, pw func(id string) string, timeout time.Duration) *http.Client {
	tr := NewManager().tr.Clone()
	tr.Proxy = ProxyFunc(c, pw)
	return &http.Client{Transport: tr, Timeout: timeout}
}

// UsesProxy reports whether a request to target would leave through a proxy. The plugin network guard uses it:
// a direct request can be checked after its own DNS resolution (guarded dialer), but a proxied one is resolved by
// the proxy, so only the literal host / IP of the URL can be checked and the dial of the guard does not run.
func (m *Manager) UsesProxy(target *url.URL) bool {
	u, err := m.ProxyFunc()(&http.Request{URL: target})
	return err == nil && u != nil
}
