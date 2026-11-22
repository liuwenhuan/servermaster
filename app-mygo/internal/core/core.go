// Package core wires the UI-independent services together: store, SSH pool, monitor and the keychain.
// The GUI talks only to Core; tests can build a Core with an in-memory keychain.
package core

import (
	"context"
	"errors"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/vpsmaster/app-mygo/internal/billing"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

// Secrets is the OS keychain. Credentials live only here, never in SQLite.
type Secrets interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// ErrNoSecret is returned by Secrets implementations for a missing key.
var ErrNoSecret = errors.New("secret not found")

// SecretKey names a credential of a server in the keychain.
func SecretKey(serverID, what string) string { return "server:" + serverID + ":" + what }

// Options configures a Core.
type Options struct {
	Store      *store.Store
	Secrets    Secrets
	Background time.Duration // poll interval for servers not in focus
	Focus      time.Duration // poll interval for the server whose detail is open
	OnUpdate   func(monitor.Snapshot)
}

// Core owns the long-lived services.
type Core struct {
	Store   *store.Store
	Pool    *sshx.Pool
	Monitor *monitor.Monitor
	// Billing, Traffic and Tests are the M3/M4 services; see services.go for the Core methods that wrap them.
	Billing *billing.Manager
	Traffic *traffic.Tracker
	Tests   *nettest.Tester
	// OnBillingChanged, when set, is called (from any goroutine) after the background fetched new exchange rates.
	OnBillingChanged func()
	// Proxy is the app's proxy setting (netproxy.Default); proxy.go has the Core methods around it.
	Proxy   *netproxy.Manager
	secrets Secrets
	// RepEnvHook, set by tests, adjusts the environment of the IP reputation test (fake HTTP and DNS).
	RepEnvHook func(*nettest.RepEnv)

	// Exec and ReadRunner are test seams of the host monitoring service (agent_run.go): when set they replace running
	// a template script on a server, and the runner that reads a server. Nil uses the SSH pool.
	Exec       func(ctx context.Context, serverID, command string, stdin []byte, root bool) (sshx.ExecResult, error)
	ReadRunner func(serverID string) remote.Runner
	agent      agentRuntime

	// TestRunner, set by tests, replaces the SSH runner of the carrier tests (carrier.go).
	TestRunner func(serverID string) remote.Runner
	// LatencySampler, set by tests, replaces the TCP connects of a latency sample (nettest.SampleLatency).
	LatencySampler func(ctx context.Context, host string, port int) nettest.Latency
	carrier        carrierState

	mu          sync.RWMutex
	servers     map[string]store.Server
	secretCache map[string]cachedSecret

	keychainBlockedUntil time.Time
	schedStop            func()
}

// New builds a Core. Call Reload to start monitoring.
func New(o Options) *Core {
	c := &Core{Store: o.Store, secrets: o.Secrets, servers: map[string]store.Server{}, Proxy: netproxy.Default}
	var kv netproxy.KV
	if o.Store != nil {
		kv = o.Store
	}
	var sec netproxy.Secrets
	if o.Secrets != nil {
		sec = o.Secrets
	}
	c.Proxy.Attach(kv, sec)
	c.Pool = sshx.NewPool(hostKeys{c})
	c.Billing, c.Traffic, c.Tests = billing.NewManager(o.Store), traffic.NewTracker(o.Store), nettest.NewTester(o.Store)
	c.Billing.HTTP = func() *http.Client { return c.Proxy.HTTPClient(20 * time.Second) }
	c.Tests.ASNLookup = nettest.CymruASN
	c.Tests.ASNLookup = nettest.CymruASN
	ctx := context.Background()
	c.Monitor = monitor.New(monitor.Config{
		Pool:    c.Pool,
		Resolve: c.Resolve,
		OnUpdate: func(sn monitor.Snapshot) {
			c.carrierSample(sn.ID) // a latency sample on the same beat as the CPU and the memory
			if o.OnUpdate != nil {
				o.OnUpdate(sn)
			}
		},
		Background: o.Background,
		Focus:      o.Focus,
		OnSysinfo: func(id string, raw []byte) {
			if err := c.Store.SaveSysinfo(ctx, id, raw); err != nil {
				log.Printf("save sysinfo %s: %v", id, err)
			}
		},
		OnCollect: func(id string, col remote.Collect) {
			if err := c.Traffic.Record(ctx, id, col); err != nil {
				log.Printf("record traffic %s: %v", id, err)
			}
		},
		OnSample: func(id string, ts int64, r remote.Rates, load1 float64) {
			p := store.Sample{TS: ts, MemUsed: r.MemUsed, MemTotal: r.MemTotal, DiskUsed: r.DiskUsed, DiskTotal: r.DiskTotal,
				CPU: r.CPU, RXBps: r.RXBps, TXBps: r.TXBps}
			if err := c.Store.AddSample(ctx, id, p); err != nil {
				log.Printf("save sample %s: %v", id, err)
			}
		},
		Thresholds: monitor.Thresholds{CPU: 70, Mem: 80, Disk: 90},
	})
	return c
}

// Reload reads the server list and points the monitor at it. It returns the servers in display order.
func (c *Core) Reload(ctx context.Context) ([]store.Server, error) {
	list, err := c.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[string]store.Server, len(list))
	watch := make([]monitor.Server, 0, len(list))
	for _, s := range list {
		m[s.ID] = s
		watch = append(watch, monitor.Server{ID: s.ID, Family: family(s)})
	}
	c.mu.Lock()
	c.servers = m
	c.mu.Unlock()
	c.Monitor.Set(watch)
	return list, nil
}

func family(s store.Server) remote.Family {
	if s.OSFamily == "windows" {
		return remote.Windows
	}
	return remote.Linux
}

// Server returns a cached server.
func (c *Core) Server(id string) (store.Server, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s, ok := c.servers[id]
	return s, ok
}

// Resolve builds the SSH target of a server, reading credentials from the keychain.
func (c *Core) Resolve(ctx context.Context, id string) (sshx.Target, error) {
	return c.resolve(ctx, id, 0)
}

func (c *Core) resolve(ctx context.Context, id string, depth int) (sshx.Target, error) {
	if depth > 3 {
		return sshx.Target{}, errors.New("jump host chain is too long")
	}
	s, ok := c.Server(id)
	if !ok {
		return sshx.Target{}, fmt.Errorf("server %s is not configured", id)
	}
	t := sshx.Target{ID: s.ID, Host: s.Host, Port: s.Port, User: s.Username, Auth: sshx.AuthType(s.AuthType), Windows: s.OSFamily == "windows"}
	switch t.Auth {
	case sshx.AuthPassword:
		pw, err := c.secret(s.ID, "password")
		if err != nil {
			if errors.Is(err, ErrNoSecret) {
				return t, &sshx.ErrNoCredential{Kind: "password"}
			}
			return t, err
		}
		t.Password = pw
	case sshx.AuthKey:
		if strings.TrimSpace(s.KeyPath) == "" {
			return t, &sshx.ErrNoCredential{Kind: "key"}
		}
		key, err := c.keyBytes(s.ID, s.KeyPath)
		if err != nil {
			if errors.Is(err, ErrNoSecret) || errors.Is(err, os.ErrNotExist) {
				return t, &sshx.ErrNoCredential{Kind: "key"}
			}
			return t, fmt.Errorf("private key: %w", err)
		}
		t.Key = key
		// Only ask the keychain when the key is encrypted: a locked keyring prompts on every read.
		if _, perr := gossh.ParsePrivateKey(key); errors.As(perr, new(*gossh.PassphraseMissingError)) {
			if pp, err := c.secret(s.ID, "passphrase"); err == nil {
				t.KeyPass = pp
			}
		}
	}
	if s.ProxyID != "" && s.JumpID != "" {
		return t, errProxyAndJump
	}
	if s.ProxyID != "" {
		c.applyProxy(&t, s.ID, s.ProxyID)
	}
	if s.JumpID != "" {
		j, err := c.resolve(ctx, s.JumpID, depth+1)
		if err != nil {
			return t, fmt.Errorf("jump host: %w", err)
		}
		t.Jump = &j
	}
	return t, nil
}

// secret reads a credential once per session (polls resolve targets often; a locked keyring would prompt each time).
func (c *Core) secret(id, what string) (string, error) {
	if c.secrets == nil {
		return "", ErrNoSecret
	}
	k := SecretKey(id, what)
	c.mu.RLock()
	v, ok := c.secretCache[k]
	c.mu.RUnlock()
	if ok {
		return v.val, v.err
	}
	c.mu.RLock()
	blocked := time.Now().Before(c.keychainBlockedUntil)
	c.mu.RUnlock()
	if blocked {
		return "", fmt.Errorf("keychain %s: %w", what, ErrKeychainTimeout)
	}
	// A locked keyring waits for an unlock dialog and never answers: the caller (a monitor loop) must not hang with
	// it. After a timeout the keychain is left alone for a minute; if the call finishes later (the user unlocked),
	// its answer goes into the cache for the next poll.
	type res struct {
		b   []byte
		err error
	}
	ch := make(chan res, 1)
	store := func(r res) (string, error) {
		err := r.err
		if err != nil {
			err = fmt.Errorf("keychain %s: %w", what, err)
		}
		c.mu.Lock()
		if c.secretCache == nil {
			c.secretCache = map[string]cachedSecret{}
		}
		c.secretCache[k] = cachedSecret{string(r.b), err}
		c.mu.Unlock()
		return string(r.b), err
	}
	go func() {
		b, err := c.secrets.Get(k)
		r := res{b, err}
		select {
		case ch <- r:
		default:
		}
		c.mu.RLock()
		late := time.Now().Before(c.keychainBlockedUntil)
		c.mu.RUnlock()
		if late && err == nil {
			store(r)
		}
	}()
	t := time.NewTimer(SecretTimeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return store(r)
	case <-t.C:
		c.mu.Lock()
		c.keychainBlockedUntil = time.Now().Add(time.Minute)
		c.mu.Unlock()
		return "", fmt.Errorf("keychain %s: %w", what, ErrKeychainTimeout)
	}
}

// SecretTimeout bounds one keychain read made for a connection.
var SecretTimeout = 8 * time.Second

type cachedSecret struct {
	val string
	err error
}

func (c *Core) forgetSecrets(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.secretCache {
		if strings.HasPrefix(k, "server:"+id+":") {
			delete(c.secretCache, k)
		}
	}
}

func expand(p string) string { return ExpandPath(p) }

// ExpandPath replaces a leading ~ (alone, or followed by / or, on Windows, \) with the home directory
// (%USERPROFILE% on Windows) and turns the separators into the platform's. Other paths are returned unchanged.
func ExpandPath(p string) string {
	rest, ok := "", false
	switch {
	case p == "~":
		ok = true
	case strings.HasPrefix(p, "~/"):
		rest, ok = p[2:], true
	case runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`):
		rest, ok = p[2:], true
	}
	if ok {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, filepath.FromSlash(rest))
		}
	}
	return p
}

// OpenShell opens an interactive shell on a server through the pool's connection.
func (c *Core) OpenShell(ctx context.Context, id string, cols, rows int) (*sshx.Shell, error) {
	return c.openShell(ctx, id, cols, rows, "", false)
}

// OpenKeptShell is OpenShell in the tmux session keep on the server (created the first time, attached again after
// the connection dropped), so what runs in the terminal survives a change of network. A Windows server, or one
// without tmux, gets the plain login shell; with install, one without tmux installs it first, in the terminal.
func (c *Core) OpenKeptShell(ctx context.Context, id string, cols, rows int, keep string, install bool) (*sshx.Shell, error) {
	if c.Family(id) == remote.Windows {
		keep = ""
	}
	return c.openShell(ctx, id, cols, rows, keep, install)
}

// EndKeptShell ends the tmux session keep that OpenKeptShell started, once its terminal is closed for good.
func (c *Core) EndKeptShell(ctx context.Context, id, keep string) error {
	if c.Family(id) == remote.Windows {
		return nil
	}
	cmd, err := sshx.KillKeepCommand(keep)
	if err != nil {
		return err
	}
	t, err := c.Resolve(ctx, id)
	if err != nil {
		return err
	}
	_, err = c.Pool.Exec(ctx, t, cmd, nil, nil)
	return err
}

func (c *Core) openShell(ctx context.Context, id string, cols, rows int, keep string, install bool) (*sshx.Shell, error) {
	cmd := ""
	if keep != "" {
		o := sshx.KeepOptions{NoTmux: i18n.Tr("[ServerMaster] 服务器上没有 tmux：断线后无法接回这个会话")}
		if install {
			o.Install = i18n.Tr("[ServerMaster] 服务器上没有 tmux，正在自动安装（可能要输入 sudo 密码，Ctrl+C 跳过）…")
		}
		var err error
		if cmd, err = sshx.KeepCommand(keep, o); err != nil {
			return nil, err
		}
	}
	t, err := c.Resolve(ctx, id)
	if err != nil {
		return nil, err
	}
	cl, err := c.Pool.Client(ctx, t)
	if err != nil {
		return nil, err
	}
	// An open terminal keeps its connection: the pool does not close it as idle while the tab is open.
	release := c.Pool.Hold(id)
	sh, err := sshx.OpenShellCmd(cl, cols, rows, "xterm-256color", cmd)
	if err != nil {
		release()
		return nil, err
	}
	sh.OnClose = release
	go func() { sh.Wait(); release() }() // the remote shell ended (exit, or the connection dropped)
	return sh, nil
}

// Close stops monitoring and closes connections.
func (c *Core) Close() {
	c.StopScheduler()
	c.Monitor.Stop()
	c.Pool.Close()
}

// hostKeys stores fingerprints on the server row (trust on first use).
type hostKeys struct{ c *Core }

func (h hostKeys) Known(id string) string {
	s, _ := h.c.Server(id)
	return s.HostKeyFP
}

func (h hostKeys) Trust(id, host, fp string) bool {
	if err := h.c.Store.SetHostKey(context.Background(), id, fp); err != nil {
		log.Printf("store host key %s: %v", id, err)
		return false
	}
	h.c.mu.Lock()
	if s, ok := h.c.servers[id]; ok {
		s.HostKeyFP = fp
		h.c.servers[id] = s
	}
	h.c.mu.Unlock()
	log.Printf("trusted host key of %s (%s): %s", id, host, fp)
	return true
}

// MemSecrets is an in-memory keychain for tests and for systems without one.
type MemSecrets struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (m *MemSecrets) Get(k string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[k]
	if !ok {
		return nil, ErrNoSecret
	}
	return v, nil
}

func (m *MemSecrets) Set(k string, v []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string][]byte{}
	}
	m.m[k] = append([]byte(nil), v...)
	return nil
}

func (m *MemSecrets) Delete(k string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.m, k)
	return nil
}

// Credentials are written to the keychain only; empty fields leave the stored value alone.
type Credentials struct {
	Password   string
	Passphrase string
	// PrivateKey is the content of a private key kept in the keychain instead of a file (the server's KeyPath is then
	// KeyInKeychain). It never leaves the keychain except to connect.
	PrivateKey string
}

// KeyInKeychain is the KeyPath of a server whose private key is stored in the keychain.
const KeyInKeychain = "keychain:"

// keyBytes returns the private key of a server: from the keychain when KeyPath is KeyInKeychain, else from the file.
func (c *Core) keyBytes(id, keyPath string) ([]byte, error) {
	if keyPath == KeyInKeychain {
		k, err := c.secret(id, "key")
		if err != nil {
			return nil, err
		}
		return []byte(k), nil
	}
	return os.ReadFile(expand(keyPath))
}

// SaveServer stores a server (and its credentials in the keychain), then reloads monitoring.
func (c *Core) SaveServer(ctx context.Context, sv store.Server, cred Credentials) ([]store.Server, error) {
	if strings.TrimSpace(sv.Alias) == "" || strings.TrimSpace(sv.Host) == "" {
		return nil, errors.New(i18n.Tr("名称和主机不能为空"))
	}
	if sv.ID == "" {
		sv.ID = NewID(sv.Alias)
	}
	if old, ok := c.Server(sv.ID); ok {
		// A changed address invalidates the trusted host key.
		if old.Host != sv.Host || old.Port != sv.Port {
			sv.HostKeyFP = ""
		} else {
			sv.HostKeyFP = old.HostKeyFP
		}
	}
	for what, v := range map[string]string{"password": cred.Password, "passphrase": cred.Passphrase, "key": cred.PrivateKey} {
		if v == "" {
			continue
		}
		if c.secrets == nil {
			return nil, errors.New(i18n.Tr("系统钥匙串不可用，无法保存凭据"))
		}
		if err := c.secrets.Set(SecretKey(sv.ID, what), []byte(v)); err != nil {
			return nil, fmt.Errorf(i18n.Tr("保存到钥匙串: %w"), err)
		}
	}
	c.forgetSecrets(sv.ID)
	if err := c.Store.SaveServer(ctx, sv); err != nil {
		return nil, err
	}
	c.Pool.Drop(sv.ID)
	list, err := c.Reload(ctx)
	if err == nil && c.Monitor != nil {
		c.Monitor.Refresh(sv.ID) // a server that waited for its credential connects now
	}
	return list, err
}

// DeleteServer removes a server, its data and its keychain entries.
func (c *Core) DeleteServer(ctx context.Context, id string) ([]store.Server, error) {
	if err := c.Store.DeleteServer(ctx, id); err != nil {
		return nil, err
	}
	if c.secrets != nil {
		_ = c.secrets.Delete(SecretKey(id, "password"))
		_ = c.secrets.Delete(SecretKey(id, "passphrase"))
		_ = c.secrets.Delete(SecretKey(id, "key"))
	}
	c.forgetSecrets(id)
	c.Pool.Drop(id)
	return c.Reload(ctx)
}

// NewID makes a stable, readable id from an alias.
func NewID(alias string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(alias) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 24 {
		s = s[:24]
	}
	if s == "" {
		s = "srv"
	}
	return fmt.Sprintf("%s-%04x", s, time.Now().UnixNano()&0xffff)
}

// ProbeResult is what a connection test found.
type ProbeResult struct {
	Fingerprint string
	OS          string
	Elapsed     time.Duration
}

// Probe connects with unsaved settings, records the host key it sees and reads sysinfo.
// Credentials left empty fall back to the keychain entries of sv.ID.
func (c *Core) Probe(ctx context.Context, sv store.Server, cred Credentials) (ProbeResult, error) {
	start := time.Now()
	t := sshx.Target{ID: "probe", Host: sv.Host, Port: sv.Port, User: sv.Username, Auth: sshx.AuthType(sv.AuthType), Windows: sv.OSFamily == "windows"}
	switch t.Auth {
	case sshx.AuthPassword:
		t.Password = cred.Password
		if t.Password == "" && sv.ID != "" { // editing a saved server without retyping it
			t.Password, _ = c.secret(sv.ID, "password")
		}
	case sshx.AuthKey:
		key, err := c.keyBytes(sv.ID, sv.KeyPath)
		if err != nil {
			return ProbeResult{}, fmt.Errorf(i18n.Tr("读取私钥: %w"), err)
		}
		t.Key, t.KeyPass = key, cred.Passphrase
		_, perr := gossh.ParsePrivateKey(key)
		if t.KeyPass == "" && sv.ID != "" && errors.As(perr, new(*gossh.PassphraseMissingError)) {
			t.KeyPass, _ = c.secret(sv.ID, "passphrase")
		}
	}
	if sv.ProxyID != "" && sv.JumpID != "" {
		return ProbeResult{}, errProxyAndJump
	}
	if sv.ProxyID != "" {
		c.applyProxy(&t, sv.ID, sv.ProxyID)
	}
	if sv.JumpID != "" {
		j, err := c.Resolve(ctx, sv.JumpID)
		if err != nil {
			return ProbeResult{}, err
		}
		t.Jump = &j
	}
	rec := &recordKeys{parent: hostKeys{c}, want: sv.HostKeyFP}
	cl, err := sshx.Dial(ctx, t, rec)
	if err != nil {
		return ProbeResult{Fingerprint: rec.seen}, err
	}
	defer cl.Close()
	res := ProbeResult{Fingerprint: rec.seen}
	sc, err := remote.Shared("sysinfo", family(sv))
	if err == nil {
		var out sshx.ExecResult
		out, err = sshx.Exec(ctx, cl, sc.Command, sc.Stdin, nil, !t.Windows)
		if err == nil {
			var si remote.Sysinfo
			if si, err = remote.ParseSysinfo(out.Stdout); err == nil {
				res.OS = si.OS.Name
			}
		}
	}
	res.Elapsed = time.Since(start)
	return res, err
}

// recordKeys accepts the key of the probed host and remembers its fingerprint; jump hosts use the stored keys.
type recordKeys struct {
	parent hostKeys
	want   string
	seen   string
}

func (r *recordKeys) Known(id string) string {
	if id == "probe" {
		return r.want
	}
	return r.parent.Known(id)
}

func (r *recordKeys) Trust(id, host, fp string) bool {
	if id == "probe" {
		r.seen = fp
		return true
	}
	return r.parent.Trust(id, host, fp)
}

// ReorderServers stores the display order of the servers in ids (the servers of one group, in the new order) and
// returns the reloaded list.
func (c *Core) ReorderServers(ctx context.Context, ids []string) ([]store.Server, error) {
	if err := c.Store.SetServerOrder(ctx, ids); err != nil {
		return nil, err
	}
	return c.Reload(ctx)
}
