package core

import (
	"context"
	"errors"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/sshconfig"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// ProviderKey names a provider's API key in the keychain.
func ProviderKey(id string) string { return "llm:" + id }

// ProviderInfo is a provider as the settings page shows it: no key, only whether one is stored.
type ProviderInfo struct {
	store.Provider
	HasKey  bool `json:"has_key"`
	Default bool `json:"default"`
}

// Providers lists the configured model providers. It does not read the keychain: HasKey reflects
// SecretRef, so a locked keyring is never prompted by opening the settings page.
func (c *Core) Providers(ctx context.Context) ([]ProviderInfo, error) {
	list, err := c.Store.Providers(ctx)
	if err != nil {
		return nil, err
	}
	def := c.Store.DefaultProviderID(ctx)
	out := make([]ProviderInfo, len(list))
	for i, p := range list {
		out[i] = ProviderInfo{Provider: p, HasKey: p.SecretRef != "", Default: p.ID == def}
	}
	return out, nil
}

// SaveProvider stores a provider. A non-empty apiKey goes to the keychain only; empty keeps the stored key.
// A new provider gets an id from its name; the first provider becomes the default.
func (c *Core) SaveProvider(ctx context.Context, p store.Provider, apiKey string) (store.Provider, error) {
	p.Name, p.BaseURL, p.Model = strings.TrimSpace(p.Name), strings.TrimSpace(p.BaseURL), strings.TrimSpace(p.Model)
	if p.Name == "" || p.BaseURL == "" {
		return p, errors.New(i18n.Tr("名称和接口地址不能为空"))
	}
	if p.Kind == "" {
		p.Kind = "openai"
	}
	if p.Kind != "openai" && p.Kind != "anthropic" {
		return p, fmt.Errorf(i18n.Tr("不支持的接口类型 %q"), p.Kind)
	}
	first := false
	if p.ID == "" {
		p.ID = NewID(p.Name)
		l, _ := c.Store.Providers(ctx)
		first = len(l) == 0
		p.Sort = len(l)
	} else if old, err := c.Store.Provider(ctx, p.ID); err == nil {
		p.SecretRef = old.SecretRef
	}
	if apiKey != "" {
		if c.secrets == nil {
			return p, errors.New(i18n.Tr("系统钥匙串不可用，无法保存 API Key"))
		}
		if err := c.secrets.Set(ProviderKey(p.ID), []byte(apiKey)); err != nil {
			return p, fmt.Errorf(i18n.Tr("保存到钥匙串: %w"), err)
		}
		p.SecretRef = ProviderKey(p.ID)
	}
	if err := c.Store.SaveProvider(ctx, p); err != nil {
		return p, err
	}
	if first {
		_ = c.Store.SetDefaultProvider(ctx, p.ID)
	}
	return p, nil
}

// DeleteProvider removes a provider and its keychain entry.
func (c *Core) DeleteProvider(ctx context.Context, id string) error {
	if err := c.Store.DeleteProvider(ctx, id); err != nil {
		return err
	}
	if c.secrets != nil {
		_ = c.secrets.Delete(ProviderKey(id))
	}
	return nil
}

// SetDefaultProvider chooses the provider new assistant sessions use.
func (c *Core) SetDefaultProvider(ctx context.Context, id string) error {
	return c.Store.SetDefaultProvider(ctx, id)
}

func (c *Core) providerKey(p store.Provider) string {
	if p.SecretRef == "" || c.secrets == nil {
		return ""
	}
	b, err := c.secrets.Get(p.SecretRef)
	if err != nil {
		return ""
	}
	return string(b)
}

// LLMClient builds a client for a provider id ("" = the default provider) and returns the provider
// too (its Trusted flag decides redaction). Anthropic-kind providers are stored but not yet callable.
func (c *Core) LLMClient(ctx context.Context, id string) (*llm.Client, store.Provider, error) {
	if id == "" {
		id = c.Store.DefaultProviderID(ctx)
	}
	if id == "" {
		return nil, store.Provider{}, errors.New(i18n.Tr("还没有配置模型，请先到设置里添加"))
	}
	p, err := c.Store.Provider(ctx, id)
	if err != nil {
		return nil, p, err
	}
	if p.Kind != "openai" {
		return nil, p, fmt.Errorf(i18n.Tr("暂不支持 %s 接口，请使用 OpenAI 兼容地址"), p.Kind)
	}
	return &llm.Client{BaseURL: p.BaseURL, APIKey: c.providerKey(p), Model: p.Model}, p, nil
}

// ProbeProvider tests a provider with unsaved settings. An empty apiKey falls back to the stored key of p.ID.
func (c *Core) ProbeProvider(ctx context.Context, p store.Provider, apiKey string) llm.ProbeResult {
	if apiKey == "" && p.ID != "" {
		if old, err := c.Store.Provider(ctx, p.ID); err == nil {
			apiKey = c.providerKey(old)
		}
	}
	return (&llm.Client{BaseURL: strings.TrimSpace(p.BaseURL), APIKey: apiKey, Model: strings.TrimSpace(p.Model)}).Probe(ctx)
}

// ImportReport counts what ImportSSHHosts did.
type ImportReport struct {
	Added   []string // aliases created
	Skipped []string // aliases that already exist
}

// ImportSSHHosts creates servers from parsed ~/.ssh/config hosts. Existing aliases are skipped (never
// overwritten). A host with a key file uses key auth, others use the agent; ProxyJump is linked when
// the first jump names another alias in the store or in the same import. Group names the target group.
func (c *Core) ImportSSHHosts(ctx context.Context, hosts []sshconfig.Host, group string) (ImportReport, error) {
	var rep ImportReport
	existing, err := c.Store.Servers(ctx)
	if err != nil {
		return rep, err
	}
	ids := map[string]string{}
	for _, s := range existing {
		ids[s.Alias] = s.ID
	}
	var fresh []sshconfig.Host
	for _, h := range hosts {
		if _, ok := ids[h.Alias]; ok {
			rep.Skipped = append(rep.Skipped, h.Alias)
			continue
		}
		ids[h.Alias] = NewID(h.Alias)
		fresh = append(fresh, h)
	}
	now := time.Now().Unix()
	for i, h := range fresh {
		sv := store.Server{ID: ids[h.Alias], Alias: h.Alias, Group: group, OSFamily: "linux", Host: h.HostName, Port: h.Port,
			Username: h.User, AuthType: "agent", KeyPath: h.IdentityFile, Sort: len(existing) + i, CreatedAt: now}
		if sv.Username == "" {
			sv.Username = "root"
		}
		if h.IdentityFile != "" {
			sv.AuthType = "key"
		}
		if len(h.Jumps) > 0 {
			sv.JumpID = ids[h.Jumps[0]]
		}
		if err := c.Store.SaveServer(ctx, sv); err != nil {
			return rep, err
		}
		rep.Added = append(rep.Added, h.Alias)
	}
	if len(rep.Added) > 0 {
		_, err = c.Reload(ctx)
	}
	return rep, err
}
