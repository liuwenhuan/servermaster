// Package portable exports the user's configuration to JSON and imports it again. The file never
// holds credentials: no passwords, passphrases, API keys, keychain references or trusted host keys.
// Import merges by alias (servers) and by name (providers): existing entries are updated in place and
// keep their id, keychain entries and host key; new ones are created.
package portable

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"slices"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/attention"
	"github.com/vpsmaster/app-mygo/internal/billing"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// Version is the file format version.
const Version = 1

// Server is a server without ids or credentials; Jump names another server by alias.
type Server struct {
	Alias      string   `json:"alias"`
	Group      string   `json:"group,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	OSFamily   string   `json:"os_family"`
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	Username   string   `json:"username"`
	AuthType   string   `json:"auth_type"`
	KeyPath    string   `json:"key_path,omitempty"`
	Jump       string   `json:"jump,omitempty"`
	Proxy      string   `json:"proxy,omitempty"` // name of the proxy its SSH connection goes through (excludes Jump)
	Country    string   `json:"country,omitempty"`
	City       string   `json:"city,omitempty"`
	Provider   string   `json:"provider,omitempty"`
	ConsoleURL string   `json:"console_url,omitempty"`
	RenewURL   string   `json:"renew_url,omitempty"`
	Note       string   `json:"note,omitempty"`
	Sort       int      `json:"sort"`
}

// Billing is a server's billing row keyed by alias.
type Billing struct {
	Alias string `json:"alias"`
	store.Billing
}

// Provider is a model endpoint without its API key.
type Provider struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	Trusted bool   `json:"trusted"`
}

// HostSetting is one per-server setting: Prefix is the key without the server's id (such as "agent.conf.").
type HostSetting struct {
	Alias  string `json:"alias"`
	Prefix string `json:"prefix"`
	Value  string `json:"value"`
}

// hostSettingPrefixes are the settings whose key ends with a server id and which are worth carrying along.
var hostSettingPrefixes = []string{agent.KeyConfPrefix}

// stateSettings hold what depends on server ids and on moments of this machine (reminders already shown, events the
// user marked 已处理 or 忽略): they are not worth carrying, and with other ids they would mean nothing.
var stateSettings = map[string]bool{billing.KeyNotified: true, attention.SettingKey: true}

// Config is the whole file.
type Config struct {
	Version    int                  `json:"version"`
	ExportedAt string               `json:"exported_at"`
	Groups     []string             `json:"groups"`
	Servers    []Server             `json:"servers"`
	Billing    []Billing            `json:"billing,omitempty"`
	Templates  []templates.Template `json:"templates,omitempty"` // user templates only
	Providers  []Provider           `json:"providers,omitempty"`
	// DefaultProvider names the model the assistant uses by default (ids differ between machines, names do not).
	DefaultProvider string `json:"default_provider,omitempty"`
	// HostSettings are the settings that belong to one server, which the server's id names on this machine: they
	// travel by alias and are put under the id of the server on the machine that imports them.
	HostSettings []HostSetting     `json:"host_settings,omitempty"`
	Settings     map[string]string `json:"settings,omitempty"`
	Proxy        *ProxySection     `json:"proxy,omitempty"`   // proxy mode and custom proxies (no passwords)
	Plugins      []PluginBundle    `json:"plugins,omitempty"` // installed plugins with their profiles (no secrets here)
	Secrets      *Secrets          `json:"secrets,omitempty"` // only in an encrypted export
}

// skipSettings are settings that refer to local ids and make no sense elsewhere.
var skipSettings = map[string]bool{"llm.default_provider": true, netproxy.SettingKey: true} // net.proxy travels as Config.Proxy

// skipSettingKey says whether a settings key never travels as a plain setting: the ids of this machine, and everything
// that belongs to plugins (their profiles, switches and state go in Config.Plugins, where an import checks them).
func skipSettingKey(k string) bool {
	return skipSettings[k] || stateSettings[k] || isHostSetting(k) || strings.HasPrefix(k, "plugin.") || strings.HasPrefix(k, "pluginmeta.") || strings.HasPrefix(k, "plugins.")
}

// isHostSetting says whether k is "<prefix><server id>" of a per-server setting (the global one is an ordinary setting).
func isHostSetting(k string) bool {
	for _, p := range hostSettingPrefixes {
		if strings.HasPrefix(k, p) && k != agent.KeyConfGlobal {
			return true
		}
	}
	return false
}

// Export builds the config from the store.
func Export(ctx context.Context, st *store.Store) (Config, error) {
	return ExportWith(ctx, st, ExportOptions{})
}

// ExportWith is Export with the plugins of the app (ExportOptions.Plugins) in it.
func ExportWith(ctx context.Context, st *store.Store, opt ExportOptions) (Config, error) {
	cfg := Config{Version: Version, ExportedAt: time.Now().UTC().Format(time.RFC3339)}
	var err error
	if cfg.Groups, err = st.Groups(ctx); err != nil {
		return cfg, err
	}
	servers, err := st.Servers(ctx)
	if err != nil {
		return cfg, err
	}
	alias := map[string]string{}
	for _, s := range servers {
		alias[s.ID] = s.Alias
	}
	proxyCfg := netproxy.Load(ctx, st)
	cfg.Proxy = exportProxy(ctx, st)
	for _, s := range servers {
		pname := ""
		if p, ok := proxyCfg.Find(s.ProxyID); ok {
			pname = p.Name
		}
		cfg.Servers = append(cfg.Servers, Server{Proxy: pname, Alias: s.Alias, Group: s.Group, Tags: s.Tags, OSFamily: s.OSFamily, Host: s.Host, Port: s.Port,
			Username: s.Username, AuthType: s.AuthType, KeyPath: s.KeyPath, Jump: alias[s.JumpID], Country: s.Country, City: s.City,
			Provider: s.Provider, ConsoleURL: s.ConsoleURL, RenewURL: s.RenewURL, Note: s.Note, Sort: s.Sort})
	}
	bills, err := st.AllBilling(ctx)
	if err != nil {
		return cfg, err
	}
	for _, s := range servers {
		if b, ok := bills[s.ID]; ok {
			b.ServerID = ""
			cfg.Billing = append(cfg.Billing, Billing{Alias: s.Alias, Billing: b})
		}
	}
	if !opt.SkipCommands {
		if cfg.Templates, err = templates.User(ctx, st); err != nil {
			return cfg, err
		}
	}
	ps, err := st.Providers(ctx)
	if err != nil {
		return cfg, err
	}
	for _, p := range ps {
		cfg.Providers = append(cfg.Providers, Provider{Kind: p.Kind, Name: p.Name, BaseURL: p.BaseURL, Model: p.Model, Trusted: p.Trusted})
	}
	if id := st.Setting(ctx, "llm.default_provider", ""); id != "" {
		for _, p := range ps {
			if p.ID == id {
				cfg.DefaultProvider = p.Name
			}
		}
	}
	all, err := st.Settings(ctx)
	if err != nil {
		return cfg, err
	}
	for _, s := range servers {
		for _, pre := range hostSettingPrefixes {
			if val, ok := all[pre+s.ID]; ok {
				cfg.HostSettings = append(cfg.HostSettings, HostSetting{Alias: s.Alias, Prefix: pre, Value: val})
			}
		}
	}
	for k, v := range all {
		if !skipSettingKey(k) {
			if cfg.Settings == nil {
				cfg.Settings = map[string]string{}
			}
			cfg.Settings[k] = v
		}
	}
	if opt.Plugins != nil {
		if cfg.Plugins, err = opt.Plugins.ExportPlugins(ctx); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// Marshal renders a config as indented JSON.
func Marshal(cfg Config) ([]byte, error) { return json.MarshalIndent(cfg, "", "  ") }

// Report says what an import changed.
type Report struct {
	ServersAdded, ServersUpdated     []string
	ProvidersAdded, ProvidersUpdated []string
	ProxiesAdded, ProxiesUpdated     []string
	TemplatesSaved                   []string
	PluginsRestored                  []string          // plugins installed from the file (not enabled)
	CommandsRenamed                  map[string]string // custom commands saved under another id: old -> new
	CommandsSkipped                  []string          // custom commands left out (not chosen, or kept as they were)
	Settings                         int
	SecretsRestored                  int             // credentials put back into the keychain and key directory
	Warnings                         []string        // things skipped, e.g. a template that failed risk validation
	Pending                          []PendingSecret // credentials not written (keychain locked, timed out ...); in memory only
}

// Import merges data (JSON from Export) into the store. It does not touch the keychain, so imported
// password servers need their password entered again.
func Import(ctx context.Context, st *store.Store, data []byte) (Report, error) {
	return importJSON(ctx, st, data, ImportOptions{})
}

func importJSON(ctx context.Context, st *store.Store, data []byte, opt ImportOptions) (Report, error) {
	return importSelected(ctx, st, data, opt, nil)
}

func parseConfig(data []byte) (Config, error) {
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf(i18n.Tr("不是有效的配置文件: %w"), err)
	}
	if cfg.Version < 1 || cfg.Version > Version {
		return cfg, fmt.Errorf(i18n.Tr("不支持的配置文件版本 %d"), cfg.Version)
	}
	return cfg, nil
}

// importSelected merges a config; sel (nil = the old behaviour: every custom command, no plugins) says which
// plugins and custom commands to bring.
func importSelected(ctx context.Context, st *store.Store, data []byte, opt ImportOptions, sel *Selection) (Report, error) {
	var rep Report
	cfg, err := parseConfig(data)
	if err != nil {
		return rep, err
	}
	// A keychain that waits for an unlock dialog never answers: every call gets a time limit, and after the first
	// timeout the rest is not even tried (they become Pending).
	opt.Secrets = core.GuardSecrets(opt.Secrets, opt.KeychainTimeout)
	existing, err := st.Servers(ctx)
	if err != nil {
		return rep, err
	}
	ids := map[string]store.Server{}
	for _, s := range existing {
		ids[s.Alias] = s
	}
	// Groups come into being with the servers that use them; empty groups are not recreated.
	// First pass: create or update every server, so jumps can point at servers of the same file.
	idOf := map[string]string{}
	proxyIDs, err := importProxy(ctx, st, cfg.Proxy, &rep) // name -> id; servers below refer to proxies by name
	if err != nil {
		return rep, err
	}
	for i, s := range cfg.Servers {
		opt.progress(i18n.Tr("写入主机"), i+1, len(cfg.Servers))
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		if s.Alias == "" || s.Host == "" {
			rep.Warnings = append(rep.Warnings, i18n.Tr("跳过缺少名称或主机的服务器"))
			continue
		}
		sv := store.Server{Alias: s.Alias, Group: s.Group, Tags: s.Tags, OSFamily: s.OSFamily, Host: s.Host, Port: s.Port, Username: s.Username,
			AuthType: s.AuthType, KeyPath: s.KeyPath, Country: s.Country, City: s.City, Provider: s.Provider, ConsoleURL: s.ConsoleURL,
			RenewURL: s.RenewURL, Note: s.Note, Sort: s.Sort}
		if old, ok := ids[s.Alias]; ok {
			sv.ID, sv.SecretRef, sv.CreatedAt, sv.JumpID, sv.ProxyID = old.ID, old.SecretRef, old.CreatedAt, old.JumpID, old.ProxyID
			if old.Host == sv.Host && old.Port == sv.Port {
				sv.HostKeyFP = old.HostKeyFP
			}
			rep.ServersUpdated = append(rep.ServersUpdated, s.Alias)
		} else {
			sv.ID = core.NewID(s.Alias)
			rep.ServersAdded = append(rep.ServersAdded, s.Alias)
		}
		if sv.Port == 0 {
			sv.Port = 22
		}
		switch {
		case s.Proxy != "":
			if id, ok := proxyIDs[s.Proxy]; ok {
				sv.ProxyID = id
			} else {
				sv.ProxyID = "" // the proxy is not in the file nor here: connect directly
				rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("「%s」使用的代理「%s」不存在，已改为直连"), s.Alias, s.Proxy))
			}
		case cfg.Proxy != nil:
			sv.ProxyID = "" // the file knows about proxies and this server uses none
		}
		if sv.KeyPath == core.KeyInKeychain {
			// "keychain:" only means something with the key behind it: this machine's own entry, or the one an
			// encrypted file brings. Otherwise (a plain export) the server would point at nothing.
			old, had := ids[s.Alias]
			if !(had && old.KeyPath == core.KeyInKeychain) && !(opt.Secrets != nil && cfg.Secrets.hasKey(s.Alias)) {
				sv.KeyPath = ""
				rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("「%s」的私钥保存在原机器的钥匙串里，没有随文件带出，请在服务器设置里重新选择私钥"), s.Alias))
			}
		}
		if err := st.SaveServer(ctx, sv); err != nil {
			return rep, err
		}
		idOf[s.Alias], ids[s.Alias] = sv.ID, sv
	}
	// Second pass: jumps.
	for _, s := range cfg.Servers {
		sv, ok := ids[s.Alias]
		if !ok || idOf[s.Alias] == "" {
			continue
		}
		jump := ""
		if s.Jump != "" {
			if j, ok := ids[s.Jump]; ok {
				jump = j.ID
			} else {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("「%s」的跳板机「%s」不存在"), s.Alias, s.Jump))
			}
		}
		dirty := jump != sv.JumpID
		sv.JumpID = jump
		if jump != "" && sv.ProxyID != "" { // a jump host and a proxy exclude each other: the jump host wins
			sv.ProxyID, dirty = "", true
			rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("「%s」同时有跳板机和代理，已保留跳板机、去掉代理"), s.Alias))
		}
		if dirty {
			if err := st.SaveServer(ctx, sv); err != nil {
				return rep, err
			}
		}
		ids[s.Alias] = sv // later steps (a key put into the keychain saves the server again) must see the jump host
	}
	for _, b := range cfg.Billing {
		sv, ok := ids[b.Alias]
		if !ok {
			continue
		}
		b.Billing.ServerID = sv.ID
		if err := st.SaveBilling(ctx, b.Billing); err != nil {
			return rep, err
		}
	}
	if err := importCommands(ctx, st, cfg.Templates, sel, &rep); err != nil {
		return rep, err
	}
	have, err := st.Providers(ctx)
	if err != nil {
		return rep, err
	}
	byName := map[string]store.Provider{}
	for _, p := range have {
		byName[p.Name] = p
	}
	saved := map[string]store.Provider{}
	for _, p := range cfg.Providers {
		sp := store.Provider{Kind: p.Kind, Name: p.Name, BaseURL: p.BaseURL, Model: p.Model, Trusted: p.Trusted}
		if old, ok := byName[p.Name]; ok {
			sp.ID, sp.SecretRef, sp.Sort = old.ID, old.SecretRef, old.Sort
			rep.ProvidersUpdated = append(rep.ProvidersUpdated, p.Name)
		} else {
			sp.ID, sp.Sort = core.NewID(p.Name), len(have)+len(rep.ProvidersAdded)
			rep.ProvidersAdded = append(rep.ProvidersAdded, p.Name)
		}
		if err := st.SaveProvider(ctx, sp); err != nil {
			return rep, err
		}
		saved[p.Name] = sp
	}
	if p, ok := saved[cfg.DefaultProvider]; ok && cfg.DefaultProvider != "" && st.Setting(ctx, "llm.default_provider", "") == "" {
		// the machine has no default of its own yet: the file's one is the default here too
		if err := st.SetDefaultProvider(ctx, p.ID); err != nil {
			return rep, err
		}
	}
	for _, h := range cfg.HostSettings {
		if sv, ok := ids[h.Alias]; ok && slices.Contains(hostSettingPrefixes, h.Prefix) {
			if err := st.SetSetting(ctx, h.Prefix+sv.ID, h.Value); err != nil {
				return rep, err
			}
			rep.Settings++
		}
	}
	restoreSecrets(ctx, st, cfg.Secrets, ids, saved, opt, &rep)
	restoreProxySecrets(cfg.Secrets, proxyIDs, opt, &rep)
	if n := countTimeouts(rep.Pending); n > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("%s：%d 项密码/密钥没有写入，可以稍后重试"), core.KeychainTimeoutText(), n))
	}
	for k, v := range cfg.Settings {
		if skipSettingKey(k) {
			continue
		}
		if err := st.SetSetting(ctx, k, v); err != nil {
			return rep, err
		}
		rep.Settings++
	}
	if sel != nil {
		opt.progress(i18n.Tr("还原插件"), 0, len(cfg.Plugins))
		restorePlugins(ctx, cfg, opt, sel, &rep)
	}
	return rep, nil
}
