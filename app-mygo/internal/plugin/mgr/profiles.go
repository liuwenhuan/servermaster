package mgr

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/plugin"
)

// Profiles (accounts) and the settings and secrets of each. All of this is the user's own work on the plugins page;
// nothing here is an action. Secrets are written to and read from the keychain only, and only by their exact key.

var profileRe = regexp.MustCompile(`^[A-Za-z0-9_\-\p{Han}]{1,32}$`)

func settingKey(id, profile, key string) string {
	return settingPrefix + id + "." + profile + "." + key
}
func secretKey(id, profile, key string) string { return secretPrefix + id + ":" + profile + ":" + key }

func (m *Manager) kc() core.Secrets {
	if m.o.Core == nil {
		return nil
	}
	return m.o.Core.Keychain()
}

func (m *Manager) hasSecret(id, profile, key string) bool {
	kc := m.kc()
	if kc == nil {
		return false
	}
	b, err := kc.Get(secretKey(id, profile, key))
	return err == nil && len(b) > 0
}

func settingDef(e *entry, key string) (plugin.Setting, bool) {
	for _, s := range e.m.Settings {
		if s.Key == key {
			return s, true
		}
	}
	return plugin.Setting{}, false
}

// settingString is the value of a non-secret setting in a profile (the manifest default when unset).
func (m *Manager) settingString(ctx context.Context, e *entry, profile string, s plugin.Setting) string {
	def := ""
	if s.Default != nil {
		def = fmt.Sprint(s.Default)
	}
	return m.o.Core.Store.Setting(ctx, settingKey(e.m.ID, profile, s.Key), def)
}

// missing lists the required settings of a profile that have no value.
func (m *Manager) missing(ctx context.Context, e *entry, profile string) []string {
	var out []string
	for _, s := range e.m.Settings {
		if !s.Required {
			continue
		}
		if s.Type == "secret" {
			if !m.hasSecret(e.m.ID, profile, s.Key) {
				out = append(out, s.Key)
			}
		} else if strings.TrimSpace(m.settingString(ctx, e, profile, s)) == "" {
			out = append(out, s.Key)
		}
	}
	return out
}

// typed turns a stored string into the type the engine expects.
func typed(s plugin.Setting, v string) any {
	switch s.Type {
	case "bool":
		return v == "true"
	case "int":
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	}
	return v
}

// engineSources adapts the manager to what the engine asks for. They read the store and the keychain at every call,
// so a changed setting is used by the next call without turning the plugin off and on.
type engineSources struct {
	m *Manager
}

// Setting implements plugin.SettingsSource.
func (s engineSources) Setting(pluginID, profile string) map[string]any {
	e, err := s.m.get(pluginID)
	if err != nil {
		return nil
	}
	ctx := context.Background()
	if profile == "" {
		profile = s.m.loadMeta(ctx, pluginID).Default
	}
	out := map[string]any{}
	for _, st := range e.m.Settings {
		if st.Type == "secret" {
			continue
		}
		out[st.Key] = typed(st, s.m.settingString(ctx, e, profile, st))
	}
	return out
}

// Secret implements plugin.SecretSource. Only keys the manifest declares as secrets are served.
func (s engineSources) Secret(pluginID, profile, key string) (string, bool, error) {
	e, err := s.m.get(pluginID)
	if err != nil {
		return "", false, err
	}
	def, ok := settingDef(e, key)
	if !ok || def.Type != "secret" {
		return "", false, nil
	}
	if profile == "" {
		profile = s.m.loadMeta(context.Background(), pluginID).Default
	}
	kc := s.m.kc()
	if kc == nil {
		return "", false, nil
	}
	b, err := kc.Get(secretKey(pluginID, profile, key))
	if err != nil {
		if errors.Is(err, core.ErrNoSecret) {
			return "", false, nil
		}
		return "", false, errors.New("keychain: could not read the secret")
	}
	return string(b), len(b) > 0, nil
}

// ValidProfileName says whether a profile name is acceptable.
func ValidProfileName(name string) bool { return profileRe.MatchString(name) }

// AddProfile adds a profile (account) to a plugin.
func (m *Manager) AddProfile(ctx context.Context, id, name string) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if !ValidProfileName(name) {
		return errors.New(i18n.Tr("配置档名称只能用字母、数字、下划线、连字符和汉字，最长 32 个字符"))
	}
	mt := m.loadMeta(ctx, id)
	if e.m.Profiles == "single" && len(mt.Profiles) >= 1 {
		return errors.New(i18n.Tr("这个插件只支持一套配置"))
	}
	if contains(mt.Profiles, name) {
		return fmt.Errorf(i18n.Tr("配置档「%s」已存在"), name)
	}
	mt.Profiles = append(mt.Profiles, name)
	if err := m.saveMeta(ctx, id, mt); err != nil {
		return err
	}
	m.afterProfiles(ctx, id)
	return nil
}

// moveProfile copies the settings and secrets of a profile to another name and removes the old ones.
func (m *Manager) moveProfile(ctx context.Context, e *entry, from, to string) {
	id := e.m.ID
	for _, s := range e.m.Settings {
		if s.Type == "secret" {
			if kc := m.kc(); kc != nil {
				if b, err := kc.Get(secretKey(id, from, s.Key)); err == nil {
					if to != "" {
						_ = kc.Set(secretKey(id, to, s.Key), b)
					}
					_ = kc.Delete(secretKey(id, from, s.Key))
				}
			}
			continue
		}
		st := m.o.Core.Store
		if v := st.Setting(ctx, settingKey(id, from, s.Key), "\x00"); v != "\x00" {
			if to != "" {
				_ = st.SetSetting(ctx, settingKey(id, to, s.Key), v)
			}
			_ = st.DeleteSetting(ctx, settingKey(id, from, s.Key))
		}
	}
}

// RenameProfile renames a profile, moving its settings and secrets.
func (m *Manager) RenameProfile(ctx context.Context, id, old, name string) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	mt := m.loadMeta(ctx, id)
	if !contains(mt.Profiles, old) {
		return fmt.Errorf(i18n.Tr("没有配置档「%s」"), old)
	}
	if !ValidProfileName(name) {
		return errors.New(i18n.Tr("配置档名称只能用字母、数字、下划线、连字符和汉字，最长 32 个字符"))
	}
	if name == old {
		return nil
	}
	if contains(mt.Profiles, name) {
		return fmt.Errorf(i18n.Tr("配置档「%s」已存在"), name)
	}
	m.moveProfile(ctx, e, old, name)
	for i, p := range mt.Profiles {
		if p == old {
			mt.Profiles[i] = name
		}
	}
	if mt.Default == old {
		mt.Default = name
	}
	if err := m.saveMeta(ctx, id, mt); err != nil {
		return err
	}
	m.afterProfiles(ctx, id)
	return nil
}

// DeleteProfile deletes a profile with its settings and secrets; the last one cannot be deleted.
func (m *Manager) DeleteProfile(ctx context.Context, id, name string) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	mt := m.loadMeta(ctx, id)
	if !contains(mt.Profiles, name) {
		return fmt.Errorf(i18n.Tr("没有配置档「%s」"), name)
	}
	if len(mt.Profiles) == 1 {
		return errors.New(i18n.Tr("至少要保留一个配置档"))
	}
	m.moveProfile(ctx, e, name, "")
	var keep []string
	for _, p := range mt.Profiles {
		if p != name {
			keep = append(keep, p)
		}
	}
	mt.Profiles = keep
	if mt.Default == name {
		mt.Default = keep[0]
	}
	if err := m.saveMeta(ctx, id, mt); err != nil {
		return err
	}
	m.afterProfiles(ctx, id)
	return nil
}

// SetDefaultProfile makes a profile the one calls use when they name none.
func (m *Manager) SetDefaultProfile(ctx context.Context, id, name string) error {
	if _, err := m.get(id); err != nil {
		return err
	}
	mt := m.loadMeta(ctx, id)
	if !contains(mt.Profiles, name) {
		return fmt.Errorf(i18n.Tr("没有配置档「%s」"), name)
	}
	mt.Default = name
	if err := m.saveMeta(ctx, id, mt); err != nil {
		return err
	}
	m.afterProfiles(ctx, id)
	return nil
}

// afterProfiles re-registers the actions (their account parameter lists the profiles) and tells the interface.
func (m *Manager) afterProfiles(ctx context.Context, id string) {
	m.refresh(ctx, id)
	m.changed()
}

// checkValue checks a value against the type of a setting and returns the string to store.
func checkValue(s plugin.Setting, v string) (string, error) {
	v = strings.TrimSpace(v)
	switch s.Type {
	case "bool":
		switch strings.ToLower(v) {
		case "true", "1", "yes", "on":
			return "true", nil
		case "false", "0", "no", "off", "":
			return "false", nil
		}
		return "", fmt.Errorf(i18n.Tr("「%s」必须是 true 或 false"), s.Key)
	case "int":
		if v == "" {
			return "", nil
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return "", fmt.Errorf(i18n.Tr("「%s」必须是整数"), s.Key)
		}
		return strconv.Itoa(n), nil
	case "choice":
		if v == "" {
			return "", nil
		}
		for _, c := range s.Choices {
			if c == v {
				return v, nil
			}
		}
		return "", fmt.Errorf(i18n.Tr("「%s」必须是 %s 之一"), s.Key, strings.Join(s.Choices, "、"))
	}
	return v, nil
}

// SetSetting stores a non-secret setting of a profile ("" removes it, so the manifest default applies again).
func (m *Manager) SetSetting(ctx context.Context, id, profile, key, value string) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	s, ok := settingDef(e, key)
	if !ok {
		return fmt.Errorf(i18n.Tr("插件「%s」没有设置项「%s」"), id, key)
	}
	if s.Type == "secret" {
		return errors.New(i18n.Tr("密钥要用保存密钥的方式写入钥匙串"))
	}
	if !contains(m.loadMeta(ctx, id).Profiles, profile) {
		return fmt.Errorf(i18n.Tr("没有配置档「%s」"), profile)
	}
	v, err := checkValue(s, value)
	if err != nil {
		return err
	}
	if v == "" {
		err = m.o.Core.Store.DeleteSetting(ctx, settingKey(id, profile, key))
	} else {
		err = m.o.Core.Store.SetSetting(ctx, settingKey(id, profile, key), v)
	}
	if err != nil {
		return err
	}
	m.afterProfiles(ctx, id)
	return nil
}

// SetSecret stores a secret of a profile in the keychain ("" clears it).
func (m *Manager) SetSecret(ctx context.Context, id, profile, key, value string) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	s, ok := settingDef(e, key)
	if !ok || s.Type != "secret" {
		return fmt.Errorf(i18n.Tr("插件「%s」没有密钥项「%s」"), id, key)
	}
	if !contains(m.loadMeta(ctx, id).Profiles, profile) {
		return fmt.Errorf(i18n.Tr("没有配置档「%s」"), profile)
	}
	kc := m.kc()
	if kc == nil {
		return errors.New(i18n.Tr("系统钥匙串不可用，不能保存密钥"))
	}
	// A key copied from a web page often ends with a line break or a space; sent in a header it makes the request
	// invalid. API keys never begin or end with white space.
	remove := value == ""
	if value = strings.TrimSpace(value); value == "" && !remove {
		return errors.New(i18n.Tr("密钥不能只有空白"))
	}
	if remove {
		if err := kc.Delete(secretKey(id, profile, key)); err != nil && !errors.Is(err, core.ErrNoSecret) {
			return errors.New(i18n.Tr("钥匙串里的密钥未能删除"))
		}
	} else if err := kc.Set(secretKey(id, profile, key), []byte(value)); err != nil {
		return errors.New(i18n.Tr("密钥未能存入系统钥匙串"))
	}
	m.afterProfiles(ctx, id)
	return nil
}
