package portable

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// Plugins and custom commands in an export. A plugin travels as its package (the zip of the plugin, without any
// configuration), its profiles with their non-secret settings, and its switches. Secrets go only into the encrypted
// part of an encrypted export (Secrets.Plugins). On import the user chooses, plugin by plugin and command by command,
// what to bring back (Selection); nothing the file says is trusted: the package is checked again like any import.

// PluginProfile is one profile (account) of a plugin with its non-secret settings.
type PluginProfile struct {
	Name     string            `json:"name"`
	Default  bool              `json:"default,omitempty"`
	Settings map[string]string `json:"settings,omitempty"`
}

// PluginBundle is one plugin in an export.
type PluginBundle struct {
	ID            string          `json:"id"`
	Name          string          `json:"name,omitempty"`
	Version       string          `json:"version"`
	Source        string          `json:"source,omitempty"`        // where this machine got it: zip, git, ai
	SourceDetail  string          `json:"source_detail,omitempty"` // file name and hash, git address and commit
	Package       []byte          `json:"package,omitempty"`       // the zip of the plugin (base64 in JSON); empty for a built-in plugin
	Builtin       bool            `json:"builtin,omitempty"`       // an official plugin: only the user's configuration is in the bundle, the package comes with the app
	Profiles      []PluginProfile `json:"profiles,omitempty"`
	Enabled       bool            `json:"enabled,omitempty"` // informational: an import never switches a plugin on
	MCP           bool            `json:"mcp,omitempty"`
	CLI           bool            `json:"cli,omitempty"`
	Dangerous     bool            `json:"dangerous,omitempty"` // what the exporting app thought; an import checks again
	DangerReasons []string        `json:"danger_reasons,omitempty"`
}

// PluginSecret is the secret of one setting of one profile of a plugin.
type PluginSecret struct {
	Plugin  string `json:"plugin"`
	Profile string `json:"profile"`
	Key     string `json:"key"`
	Value   string `json:"value"`
}

// PluginInfo is what the plugin manager finds out about a bundle's package on this machine.
type PluginInfo struct {
	Name          string
	Version       string
	Dangerous     bool
	DangerReasons []string
	Err           error // the package does not pass the import checks (for a built-in: this app has no such plugin)
}

// PluginSource is the plugin manager as an export and a preview see it (mgr.Manager implements it).
type PluginSource interface {
	// ExportPlugins returns every installed plugin that is not built in, with profiles, settings (no secrets) and
	// switches.
	ExportPlugins(ctx context.Context) ([]PluginBundle, error)
	// PluginSecrets returns the secrets of every profile of those plugins; only used for an encrypted export.
	PluginSecrets(ctx context.Context) ([]PluginSecret, error)
	// InspectPlugin checks a bundle's package without installing it.
	InspectPlugin(b PluginBundle) PluginInfo
	// InstalledPlugin says what this machine has of the plugin id.
	InstalledPlugin(id string) (version string, installed, builtin bool)
	// HasPluginSecret says whether this machine already has a secret for that profile and key of the plugin (never
	// its value).
	HasPluginSecret(id, profile, key string) bool
}

// PluginRestore says what to bring back of one plugin.
type PluginRestore struct {
	Config  bool           // profiles, their non-secret settings and the switches
	Secrets []PluginSecret // set only when the user chose to restore secrets and the file is encrypted
	AckRisk bool           // the user confirmed the risk of third-party code for this plugin
	// OverwriteSecrets: a secret the profile already has on this machine is replaced; by default it is kept.
	OverwriteSecrets bool
	// Keychain is the (time-guarded) keychain of the import; the sink reads it to see what is already there.
	Keychain core.Secrets
	// PutSecret writes one secret into the keychain with the import's time limit; one that cannot be written is kept
	// in Report.Pending. The sink must use it instead of writing to the keychain itself. label says what it is for.
	PutSecret func(label, key string, val []byte) bool
}

// PluginSink installs a plugin from a bundle (mgr.Manager implements it). The plugin is installed and not enabled.
type PluginSink interface {
	RestorePlugin(ctx context.Context, b PluginBundle, o PluginRestore) error
}

// ExportOptions carry the plugins into an export.
type ExportOptions struct {
	Plugins PluginSource
	// SkipCommands leaves the user's custom commands out of the file (the zero value keeps them in).
	SkipCommands bool
}

// PluginChoice is what the user chose for one plugin of the file.
type PluginChoice struct {
	Restore bool // bring the plugin back
	Config  bool // and its profiles, settings and switches
	Secrets bool // and its secrets (encrypted file only)
	AckRisk bool // the user confirmed the risk of a dangerous plugin
	// OverwriteSecrets replaces secrets the plugin already has here (same profile and key); default: they are kept.
	OverwriteSecrets bool
}

// CommandChoice is what the user chose for one custom command of the file.
type CommandChoice struct {
	Import     bool
	OnConflict string // "overwrite" | "skip" | "rename" (the id is taken); "" means skip
}

// Selection is the user's choice for an import. A plugin or command that is not in the maps is not brought.
type Selection struct {
	Plugins  map[string]PluginChoice
	Commands map[string]CommandChoice
}

// PluginItem is one plugin of a file, for the choice dialog.
type PluginItem struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Version          string   `json:"version"`
	Source           string   `json:"source,omitempty"`
	Dangerous        bool     `json:"dangerous"`
	DangerReasons    []string `json:"danger_reasons,omitempty"`
	Profiles         []string `json:"profiles,omitempty"`
	HasConfig        bool     `json:"has_config"`
	HasSecrets       bool     `json:"has_secrets"`   // the (decrypted) file carries secrets of this plugin
	LocalSecrets     bool     `json:"local_secrets"` // this machine already has a secret at one of the places the file's secrets go
	Installed        bool     `json:"installed"`
	InstalledVersion string   `json:"installed_version,omitempty"`
	Builtin          bool     `json:"builtin"`           // an official plugin has this id: it cannot be replaced by a package
	ConfigOnly       bool     `json:"config_only"`       // the bundle holds only the configuration of an official plugin
	Invalid          string   `json:"invalid,omitempty"` // the package does not pass the checks: it cannot be restored
}

// CommandItem is one custom command of a file, for the choice dialog.
type CommandItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Group     string `json:"group,omitempty"`
	Risk      string `json:"risk"`
	Exists    bool   `json:"exists"`     // a command of the user has this id
	BuiltinID bool   `json:"builtin_id"` // a built-in command has this id: it is never overwritten
}

// Preview says what is in a file, so the user can choose what to bring back.
type Preview struct {
	Encrypted  bool          `json:"encrypted"`
	ExportedAt string        `json:"exported_at"`
	Servers    int           `json:"servers"`
	Groups     int           `json:"groups"`
	Billing    int           `json:"billing"`
	Models     int           `json:"models"`
	Settings   int           `json:"settings"`
	HasSecrets bool          `json:"has_secrets"` // credentials of servers, models or plugins are in the file
	Plugins    []PluginItem  `json:"plugins"`
	Commands   []CommandItem `json:"commands"`
}

// PreviewOptions give the preview what it needs to compare with this machine.
type PreviewOptions struct {
	Plugins PluginSource // nil: the plugin items carry only what the file says
}

// PreviewFile reads a file (the password opens an encrypted one) and says what is in it. Nothing is changed.
func PreviewFile(ctx context.Context, st *store.Store, data []byte, password string, opt PreviewOptions) (Preview, error) {
	var pv Preview
	if IsSealed(data) {
		pv.Encrypted = true
		plain, err := Open(data, password)
		if err != nil {
			return pv, err
		}
		data = plain
	}
	cfg, err := parseConfig(data)
	if err != nil {
		return pv, err
	}
	pv.ExportedAt = cfg.ExportedAt
	pv.Servers, pv.Groups, pv.Billing, pv.Models, pv.Settings = len(cfg.Servers), len(cfg.Groups), len(cfg.Billing), len(cfg.Providers), len(cfg.Settings)
	pv.HasSecrets = cfg.Secrets.Count() > 0
	pv.Plugins = []PluginItem{}
	secretsOf := map[string]bool{}
	if cfg.Secrets != nil {
		for _, s := range cfg.Secrets.Plugins {
			if s.Value != "" {
				secretsOf[s.Plugin] = true
			}
		}
	}
	for _, b := range cfg.Plugins {
		it := PluginItem{ID: b.ID, Name: b.Name, Version: b.Version, Source: b.Source, Dangerous: b.Dangerous, DangerReasons: b.DangerReasons, HasSecrets: secretsOf[b.ID], ConfigOnly: b.Builtin}
		for _, p := range b.Profiles {
			it.Profiles = append(it.Profiles, p.Name)
			if len(p.Settings) > 0 {
				it.HasConfig = true
			}
		}
		if opt.Plugins != nil {
			info := opt.Plugins.InspectPlugin(b)
			if info.Err != nil {
				it.Invalid = info.Err.Error()
			} else {
				// trust what this machine finds in the package, not what the file claims
				if !b.Builtin {
					it.Name, it.Version = info.Name, info.Version
				} else if it.Name == "" {
					it.Name = info.Name
				}
				it.Dangerous, it.DangerReasons = info.Dangerous, info.DangerReasons
			}
			it.InstalledVersion, it.Installed, it.Builtin = opt.Plugins.InstalledPlugin(b.ID)
			if cfg.Secrets != nil && it.Installed {
				for _, sc := range cfg.Secrets.Plugins {
					if sc.Plugin == b.ID && sc.Value != "" && opt.Plugins.HasPluginSecret(b.ID, sc.Profile, sc.Key) {
						it.LocalSecrets = true
						break
					}
				}
			}
		}
		pv.Plugins = append(pv.Plugins, it)
	}
	pv.Commands = []CommandItem{}
	have, builtin, err := commandIDs(ctx, st)
	if err != nil {
		return pv, err
	}
	for _, t := range cfg.Templates {
		pv.Commands = append(pv.Commands, CommandItem{ID: t.ID, Name: t.Name, Group: t.Group, Risk: t.Risk, Exists: have[t.ID], BuiltinID: builtin[t.ID]})
	}
	return pv, nil
}

// commandIDs are the ids of the user's custom commands and of the built-in ones.
func commandIDs(ctx context.Context, st *store.Store) (user, builtin map[string]bool, err error) {
	user, builtin = map[string]bool{}, map[string]bool{}
	us, err := templates.User(ctx, st)
	if err != nil {
		return nil, nil, err
	}
	bs, err := templates.Builtin()
	if err != nil {
		return nil, nil, err
	}
	for _, t := range bs {
		builtin[t.ID] = true
	}
	for _, t := range us {
		if !builtin[t.ID] { // an edited built-in is not a command of the user's own
			user[t.ID] = true
		}
	}
	return user, builtin, nil
}

// importCommands saves the custom commands of a file. Without a selection every command is saved over what is there
// (the old behaviour); with one only the chosen ones, by the conflict rule, and never over a built-in command.
func importCommands(ctx context.Context, st *store.Store, list []templates.Template, sel *Selection, rep *Report) error {
	if sel == nil {
		for _, t := range list {
			if err := templates.Save(ctx, st, t); err != nil {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("自定义指令「%s」未导入：%v"), t.Name, err))
				continue
			}
			rep.TemplatesSaved = append(rep.TemplatesSaved, t.ID)
		}
		return nil
	}
	user, builtin, err := commandIDs(ctx, st)
	if err != nil {
		return err
	}
	taken := func(id string) bool { return user[id] || builtin[id] }
	for _, t := range list {
		ch, ok := sel.Commands[t.ID]
		if !ok || !ch.Import {
			rep.CommandsSkipped = append(rep.CommandsSkipped, t.ID)
			continue
		}
		t.Builtin, t.Modified = false, false
		oldID := t.ID
		switch {
		case builtin[t.ID]:
			// a built-in command is never overwritten: it can only come back under another id
			if ch.OnConflict != "rename" {
				rep.CommandsSkipped = append(rep.CommandsSkipped, oldID)
				rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("自定义指令「%s」与内置指令同名，未导入（可选择改名导入）"), t.Name))
				continue
			}
			t.ID, t.Name = freeID(t.ID, t.Name, taken, list)
		case user[t.ID]:
			switch ch.OnConflict {
			case "overwrite":
			case "rename":
				t.ID, t.Name = freeID(t.ID, t.Name, taken, list)
			default:
				rep.CommandsSkipped = append(rep.CommandsSkipped, oldID)
				continue
			}
		}
		if err := templates.Save(ctx, st, t); err != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("自定义指令「%s」未导入：%v"), t.Name, err))
			continue
		}
		user[t.ID] = true
		rep.TemplatesSaved = append(rep.TemplatesSaved, t.ID)
		if t.ID != oldID {
			if rep.CommandsRenamed == nil {
				rep.CommandsRenamed = map[string]string{}
			}
			rep.CommandsRenamed[oldID] = t.ID
		}
	}
	return nil
}

// freeID finds an id (and a name) that nothing in the app or in the file uses.
func freeID(id, name string, taken func(string) bool, list []templates.Template) (string, string) {
	inFile := func(x string) bool {
		return slices.ContainsFunc(list, func(t templates.Template) bool { return t.ID == x })
	}
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s-%d", id, n)
		if !taken(cand) && !inFile(cand) {
			return cand, fmt.Sprintf("%s (%d)", name, n)
		}
	}
}

// restorePlugins installs the plugins the user chose. A plugin that does not pass the checks, or is dangerous without
// the user's confirmation, is left out with a warning.
func restorePlugins(ctx context.Context, cfg Config, opt ImportOptions, sel *Selection, rep *Report) {
	warn := func(format string, a ...any) { rep.Warnings = append(rep.Warnings, fmt.Sprintf(format, a...)) }
	ids := make([]string, 0, len(cfg.Plugins))
	byID := map[string]PluginBundle{}
	for _, b := range cfg.Plugins {
		byID[b.ID] = b
		ids = append(ids, b.ID)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ch, ok := sel.Plugins[id]
		if !ok || !ch.Restore {
			continue
		}
		if opt.Plugins == nil {
			warn(i18n.Tr("插件「%s」未恢复：插件管理器不可用"), id)
			continue
		}
		cfgOn := ch.Config || byID[id].Builtin // for an official plugin the configuration is all there is to restore
		o := PluginRestore{Config: cfgOn, AckRisk: ch.AckRisk, OverwriteSecrets: ch.OverwriteSecrets, Keychain: opt.Secrets}
		if ch.Secrets && cfgOn && cfg.Secrets != nil {
			for _, s := range cfg.Secrets.Plugins {
				if s.Plugin == id && s.Value != "" {
					o.Secrets = append(o.Secrets, s)
				}
			}
		}
		var mu sync.Mutex
		abandoned := false
		o.PutSecret = func(label, key string, val []byte) bool {
			mu.Lock()
			defer mu.Unlock()
			if abandoned {
				return false
			}
			return putSecret(opt, rep, label, key, val, nil)
		}
		err := restoreOnePlugin(ctx, opt.Plugins, byID[id], o)
		mu.Lock()
		if err != nil {
			abandoned = true
		}
		mu.Unlock()
		if err != nil {
			warn(i18n.Tr("插件「%s」未恢复：%v"), id, err)
			continue
		}
		rep.PluginsRestored = append(rep.PluginsRestored, id)
	}
}

// restoreOnePlugin runs RestorePlugin with a time limit: writing a plugin's secrets goes to the keychain, which may
// wait for an unlock that never comes. The restore keeps running in the background when it is given up on.
func restoreOnePlugin(ctx context.Context, sink PluginSink, b PluginBundle, o PluginRestore) error {
	ch := make(chan error, 1)
	go func() { ch <- sink.RestorePlugin(ctx, b, o) }()
	select {
	case err := <-ch:
		return err
	case <-time.After(60 * time.Second):
		return errors.New(i18n.Tr("等待超过 60 秒（可能卡在钥匙串解锁），请稍后在插件页检查"))
	}
}
