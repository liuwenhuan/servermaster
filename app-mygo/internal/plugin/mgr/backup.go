package mgr

import (
	"context"
	"time"

	"errors"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/core"
	"sort"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
	"github.com/vpsmaster/app-mygo/internal/portable"
)

// The manager as a source and a sink of backups (portable.PluginSource and portable.PluginSink). Built-in plugins are
// not exported: they come with the app. Everything read from a file is checked again like any import.

var (
	_ portable.PluginSource = (*Manager)(nil)
	_ portable.PluginSink   = (*Manager)(nil)
)

// installedEntries are the plugins that came from a package.
func (m *Manager) installedEntries() []*entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*entry
	for _, e := range m.ent {
		if !e.builtin && e.inst != nil && e.broken == "" {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].m.ID < out[j].m.ID })
	return out
}

// hasUserData says whether the user has done anything with a plugin: a setting or secret of a profile, an extra
// profile, a switch. A plugin nobody touched has nothing worth a backup.
func (m *Manager) hasUserData(ctx context.Context, e *entry) bool {
	id := e.m.ID
	mt := m.loadMeta(ctx, id)
	if mt.Enabled || mt.MCP || mt.CLI || len(mt.Profiles) > 1 || mt.Default != DefaultProfile {
		return true
	}
	for _, p := range mt.Profiles {
		for _, s := range e.m.Settings {
			if s.Type == "secret" {
				if m.hasSecret(id, p, s.Key) {
					return true
				}
			} else if m.o.Core.Store.Setting(ctx, settingKey(id, p, s.Key), "\x00") != "\x00" {
				return true
			}
		}
	}
	return false
}

// exportEntries are the plugins that go into a backup: every installed package, and the official plugins the user
// has configured (their package comes with the app, their configuration and secrets are the user's own).
func (m *Manager) exportEntries(ctx context.Context) []*entry {
	out := m.installedEntries()
	m.mu.Lock()
	var bi []*entry
	for _, e := range m.ent {
		if e.builtin && e.broken == "" {
			bi = append(bi, e)
		}
	}
	m.mu.Unlock()
	for _, e := range bi {
		if m.hasUserData(ctx, e) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].m.ID < out[j].m.ID })
	return out
}

// ExportPlugins implements portable.PluginSource. An official plugin is exported without its package.
func (m *Manager) ExportPlugins(ctx context.Context) ([]portable.PluginBundle, error) {
	var out []portable.PluginBundle
	for _, e := range m.exportEntries(ctx) {
		id := e.m.ID
		var zip []byte
		if !e.builtin {
			var err error
			if zip, err = m.pk.Export(id); err != nil {
				return nil, fmt.Errorf(i18n.Tr("插件「%s」导出失败：%v"), id, err)
			}
		}
		mt := m.loadMeta(ctx, id)
		src, detail := m.sourceOf(e)
		di := m.dangerOf(e)
		b := portable.PluginBundle{ID: id, Name: e.m.Name, Version: e.m.Version, Source: src, SourceDetail: detail, Package: zip, Builtin: e.builtin,
			Enabled: mt.Enabled, MCP: mt.MCP, CLI: mt.CLI, Dangerous: di.Dangerous, DangerReasons: di.Reasons}
		for _, p := range mt.Profiles {
			pp := portable.PluginProfile{Name: p, Default: p == mt.Default, Settings: map[string]string{}}
			for _, s := range e.m.Settings {
				if s.Type == "secret" {
					continue
				}
				if v := m.o.Core.Store.Setting(ctx, settingKey(id, p, s.Key), "\x00"); v != "\x00" {
					pp.Settings[s.Key] = v
				}
			}
			b.Profiles = append(b.Profiles, pp)
		}
		out = append(out, b)
	}
	return out, nil
}

// PluginSecrets implements portable.PluginSource: the secrets of every profile of the installed plugins.
func (m *Manager) PluginSecrets(ctx context.Context) ([]portable.PluginSecret, error) {
	kc := m.kc()
	if kc == nil {
		return nil, nil
	}
	var out []portable.PluginSecret
	for _, e := range m.exportEntries(ctx) {
		id := e.m.ID
		for _, p := range m.loadMeta(ctx, id).Profiles {
			for _, s := range e.m.Settings {
				if s.Type != "secret" {
					continue
				}
				if b, err := kc.Get(secretKey(id, p, s.Key)); err == nil && len(b) > 0 {
					out = append(out, portable.PluginSecret{Plugin: id, Profile: p, Key: s.Key, Value: string(b)})
				}
			}
		}
	}
	return out, nil
}

// InspectPlugin implements portable.PluginSource: it checks the package of a bundle without installing it.
func (m *Manager) InspectPlugin(b portable.PluginBundle) portable.PluginInfo {
	if b.Builtin {
		e, err := m.get(b.ID)
		if err != nil || !e.builtin {
			return portable.PluginInfo{Err: fmt.Errorf(i18n.Tr("这个版本的应用没有官方插件「%s」，配置无法恢复"), b.ID)}
		}
		return portable.PluginInfo{Name: e.m.Name, Version: e.m.Version}
	}
	c, err := m.bundleCandidate(b)
	if err != nil {
		return portable.PluginInfo{Err: err}
	}
	defer c.Close()
	return portable.PluginInfo{Name: c.Manifest.Name, Version: c.Manifest.Version, Dangerous: c.Review.Danger, DangerReasons: c.Review.Reasons}
}

// InstalledPlugin implements portable.PluginSource.
func (m *Manager) InstalledPlugin(id string) (version string, installed, builtin bool) {
	e, err := m.get(id)
	if err != nil {
		return "", false, m.isBuiltinID(id)
	}
	return e.m.Version, true, e.builtin
}

// HasPluginSecret implements portable.PluginSource (a keychain that does not answer counts as "no").
func (m *Manager) HasPluginSecret(id, profile, key string) bool {
	kc := core.GuardSecrets(m.kc(), 5*time.Second)
	if kc == nil {
		return false
	}
	b, err := kc.Get(secretKey(id, profile, key))
	return err == nil && len(b) > 0
}

func (m *Manager) bundleCandidate(b portable.PluginBundle) (*pkg.Candidate, error) {
	if len(b.Package) == 0 {
		return nil, errors.New(i18n.Tr("备份里没有这个插件的安装包"))
	}
	c, err := m.pk.FromArchive("backup-"+b.ID+".zip", b.Package)
	if err != nil {
		return nil, err
	}
	if c.Manifest.ID != b.ID {
		c.Close()
		return nil, fmt.Errorf(i18n.Tr("插件包的 id「%s」与备份记录「%s」不一致"), c.Manifest.ID, b.ID)
	}
	return c, nil
}

// RestorePlugin implements portable.PluginSink: installs the plugin of a bundle (not enabled) and, when asked, its
// profiles, settings, switches and secrets. Third-party code needs o.AckRisk. Only keys the manifest declares are
// taken. A bundle of an official plugin (b.Builtin) installs nothing: its configuration is put onto the plugin this
// app already has, and an app that does not have it says so.
//
// Merging into a plugin that is already configured here:
//   - profiles are joined by name; a profile of the same name gets the settings of the backup (they are the user's
//     choice to restore), keys the backup does not have stay as they are;
//   - a secret the profile already has is kept, unless o.OverwriteSecrets;
//   - the default profile and the MCP/CLI switches of the backup are taken only when the plugin was untouched here
//     (nothing configured yet); otherwise this machine's stay;
//   - the plugin is never enabled by a restore.
func (m *Manager) RestorePlugin(ctx context.Context, b portable.PluginBundle, o portable.PluginRestore) error {
	dangerous := false
	if b.Builtin {
		e, err := m.get(b.ID)
		if err != nil || !e.builtin {
			return fmt.Errorf(i18n.Tr("这个版本的应用没有官方插件「%s」，配置无法恢复"), b.ID)
		}
		o.Config = true
	} else {
		c, err := m.bundleCandidate(b)
		if err != nil {
			return err
		}
		sum, err := m.Install(ctx, c, o.AckRisk) // closes c
		if err != nil {
			return err
		}
		dangerous = sum.Dangerous
		if !o.Config {
			return nil
		}
	}
	e, err := m.get(b.ID)
	if err != nil {
		return err
	}
	fresh := !m.hasUserData(ctx, e)
	mt := m.loadMeta(ctx, b.ID)
	if fresh && len(b.Profiles) > 0 {
		mt.Profiles, mt.Default = nil, "" // nothing is configured here: the profiles of the backup replace the empty one
	}
	for _, p := range b.Profiles {
		if !ValidProfileName(p.Name) {
			continue
		}
		if e.m.Profiles == "single" && len(mt.Profiles) >= 1 && !contains(mt.Profiles, p.Name) {
			continue
		}
		if !contains(mt.Profiles, p.Name) {
			mt.Profiles = append(mt.Profiles, p.Name)
		}
		if p.Default && fresh {
			mt.Default = p.Name
		}
		for k, v := range p.Settings {
			s, ok := settingDef(e, k)
			if !ok || s.Type == "secret" {
				continue
			}
			v, err := checkValue(s, v)
			if err != nil {
				continue
			}
			if v == "" {
				_ = m.o.Core.Store.DeleteSetting(ctx, settingKey(b.ID, p.Name, k))
			} else if err := m.o.Core.Store.SetSetting(ctx, settingKey(b.ID, p.Name, k), v); err != nil {
				return err
			}
		}
	}
	if len(mt.Profiles) == 0 {
		mt.Profiles = []string{DefaultProfile}
	}
	if mt.Default == "" || !contains(mt.Profiles, mt.Default) {
		mt.Default = mt.Profiles[0]
	}
	if fresh && (!dangerous || o.AckRisk) { // an opened switch on third-party code needs the user's confirmation
		if !m.DangerousFor(b.ID).Dangerous || o.AckRisk {
			mt.MCP, mt.CLI = b.MCP, b.CLI
		}
	}
	if err := m.saveMeta(ctx, b.ID, mt); err != nil {
		return err
	}
	m.restoreSecrets(ctx, e, mt, b, o)
	m.afterProfiles(ctx, b.ID)
	return nil
}

// restoreSecrets writes the secrets of a bundle through the import's guarded keychain (o.PutSecret), so a keychain
// that does not answer leaves them pending instead of blocking.
func (m *Manager) restoreSecrets(ctx context.Context, e *entry, mt meta, b portable.PluginBundle, o portable.PluginRestore) {
	if len(o.Secrets) == 0 {
		return
	}
	kc := o.Keychain
	if kc == nil {
		kc = m.kc()
	}
	for _, s := range o.Secrets {
		def, ok := settingDef(e, s.Key)
		if s.Plugin != b.ID || !ok || def.Type != "secret" || !contains(mt.Profiles, s.Profile) || s.Value == "" {
			continue
		}
		key := secretKey(b.ID, s.Profile, s.Key)
		if kc != nil && !o.OverwriteSecrets {
			if v, err := kc.Get(key); err == nil && len(v) > 0 {
				continue // already has one: kept
			}
		}
		label := fmt.Sprintf(i18n.Tr("插件「%s」配置档「%s」的密钥"), b.ID, s.Profile)
		if o.PutSecret != nil {
			o.PutSecret(label, key, []byte(s.Value))
		} else if kc != nil {
			_ = kc.Set(key, []byte(s.Value))
		}
	}
}
