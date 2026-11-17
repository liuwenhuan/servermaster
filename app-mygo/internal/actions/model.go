package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/sshconfig"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func init() { register(modelActions) }

var providerKinds = []string{"openai", "anthropic"}

// findProvider looks a provider up by name or id.
func findProvider(ctx context.Context, e *Env, ref string) (store.Provider, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return store.Provider{}, errors.New(i18n.Tr("请填写模型服务商的名称"))
	}
	list, err := e.Core.Store.Providers(ctx)
	if err != nil {
		return store.Provider{}, err
	}
	for _, p := range list {
		if p.Name == ref {
			return p, nil
		}
	}
	for _, p := range list {
		if p.ID == ref {
			return p, nil
		}
	}
	for _, p := range list {
		if strings.EqualFold(p.Name, ref) {
			return p, nil
		}
	}
	return store.Provider{}, fmt.Errorf(i18n.Tr("没有名为「%s」的模型服务商"), ref)
}

// storedProvider is findProvider for RiskIn: ok is false when it cannot be found (or there is no Env).
func storedProvider(e *Env, ref string) (store.Provider, bool) {
	if e == nil || e.Core == nil || strings.TrimSpace(ref) == "" {
		return store.Provider{}, false
	}
	p, err := findProvider(context.Background(), e, ref)
	return p, err == nil
}

// sameURL compares two endpoint addresses the way a person would.
func sameURL(a, b string) bool {
	return strings.TrimRight(strings.TrimSpace(a), "/") == strings.TrimRight(strings.TrimSpace(b), "/")
}

func modelUpdateRisk(e *Env, a Args) risk.Level {
	if a.Has("trusted") && a.Bool("trusted") {
		return risk.High // no redaction of what is sent to the model
	}
	if a.Has("base_url") && !a.Has("api_key") {
		// A new address would receive the stored key unless a new key comes with it.
		p, ok := storedProvider(e, a.Str("provider"))
		if !ok || (p.SecretRef != "" && !sameURL(p.BaseURL, a.Str("base_url"))) {
			return risk.High
		}
	}
	return risk.Medium
}

func modelActions() []Action {
	fields := func(forAdd bool) []Param {
		return []Param{
			{Name: "base_url", Type: String, Desc: "Base address of the OpenAI-compatible API, e.g. https://api.example.com/v1.", Required: forAdd},
			{Name: "model", Type: String, Desc: "Model name sent to the endpoint.", Required: forAdd},
			{Name: "kind", Type: Enum, Enum: providerKinds, Desc: "API type; only openai (OpenAI compatible) can be used for now.", Default: "openai"},
			{Name: "api_key", Type: Secret, Desc: "API key; goes to the system keychain only. Omit to keep the stored one."},
			{Name: "trusted", Type: Bool, Desc: "True for a local model you trust: what is sent to it is NOT redacted. Setting it to true is high risk."},
		}
	}
	return []Action{
		{
			Domain: "model", Op: "list",
			Summary: "List the model providers (LLM endpoints) with name, id, kind, base_url, model, trusted, default and whether an API key is stored. Never returns the key.",
			Risk:    risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("列出模型服务商")
			},
			Covers: []string{"Providers"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				list, err := e.Core.Providers(ctx)
				if err != nil {
					return Result{}, err
				}
				out := make([]map[string]any, 0, len(list))
				for _, p := range list {
					out = append(out, providerView(p.Provider, p.HasKey, p.Default))
				}
				return Result{Summary: fmt.Sprintf(i18n.Tr("%d 个模型服务商"), len(out)), Data: map[string]any{"providers": out}}, nil
			},
		},
		{
			Domain: "model", Op: "add",
			Summary: "Add a model provider. name, base_url and model are required; the API key is stored in the system keychain and never shown again. The first provider becomes the default. trusted=true disables redaction of what is sent to it.",
			Params:  append([]Param{{Name: "name", Type: String, Desc: "Unique display name of the provider.", Required: true}}, fields(true)...),
			RiskOf: func(a Args) risk.Level {
				if a.Bool("trusted") {
					return risk.High
				}
				return risk.Medium
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				s := fmt.Sprintf(i18n.Tr("添加模型服务商「%s」（%s，模型 %s）"), a.Str("name"), a.Str("base_url"), a.Str("model"))
				if a.Has("api_key") {
					s += i18n.Tr("，并把 API Key 存入钥匙串")
				}
				if a.Bool("trusted") {
					s += i18n.Tr("；标为可信，发给它的内容不再脱敏")
				}
				return s
			},
			Covers: []string{"SaveProvider"},
			Run:    runModelAdd,
		},
		{
			Domain: "model", Op: "update",
			Summary: "Change a model provider found by name or id. Only the given fields change; the stored API key stays unless a new one is given. Changing base_url without a new api_key, and setting trusted=true, are high risk.",
			Params: append([]Param{
				{Name: "provider", Type: String, Desc: "Name or id of the provider.", Required: true},
				{Name: "new_name", Type: String, Desc: "Rename the provider."},
			}, fields(false)...),
			Risk:   risk.Medium,
			RiskIn: modelUpdateRisk,
			Describe: func(a Args) string {
				s := fmt.Sprintf(i18n.Tr("修改模型服务商「%s」"), a.Str("provider"))
				if a.Has("base_url") {
					s += fmt.Sprintf(i18n.Tr("，接口地址改为 %s"), a.Str("base_url"))
				}
				if a.Has("api_key") {
					s += i18n.Tr("，更换 API Key")
				}
				if a.Bool("trusted") {
					s += i18n.Tr("；标为可信，发给它的内容不再脱敏")
				}
				return s
			},
			Covers: []string{"SaveProvider"},
			Run:    runModelUpdate,
		},
		{
			Domain: "model", Op: "delete",
			Summary: "Delete a model provider and its stored API key.",
			Params:  []Param{{Name: "provider", Type: String, Desc: "Name or id of the provider.", Required: true}},
			Risk:    risk.High,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("删除模型服务商「%s」及其 API Key"), a.Str("provider"))
			},
			Covers: []string{"DeleteProvider"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				p, err := findProvider(ctx, e, a.Str("provider"))
				if err != nil {
					return Result{}, err
				}
				if err := e.Core.DeleteProvider(ctx, p.ID); err != nil {
					return Result{}, err
				}
				reloadModels(ctx, e)
				return Result{Summary: fmt.Sprintf(i18n.Tr("已删除模型服务商「%s」"), p.Name), Data: map[string]any{"deleted": p.Name}}, nil
			},
		},
		{
			Domain: "model", Op: "set_default",
			Summary: "Choose the provider that new assistant sessions use.",
			Params:  []Param{{Name: "provider", Type: String, Desc: "Name or id of the provider.", Required: true}},
			Risk:    risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把「%s」设为默认模型服务商"), a.Str("provider"))
			},
			Covers: []string{"SetDefaultProvider"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				p, err := findProvider(ctx, e, a.Str("provider"))
				if err != nil {
					return Result{}, err
				}
				if err := e.Core.SetDefaultProvider(ctx, p.ID); err != nil {
					return Result{}, err
				}
				reloadModels(ctx, e)
				return Result{Summary: fmt.Sprintf(i18n.Tr("默认模型服务商：%s"), p.Name), Data: map[string]any{"default": p.Name}}, nil
			},
		},
		{
			Domain: "model", Op: "probe",
			Summary: "Test a model endpoint with one tiny request, changing nothing. Name a stored provider (provider) and/or give base_url and model; an api_key given here is only used for this test. A stored key is never sent to a base_url different from the stored one.",
			Params: []Param{
				{Name: "provider", Type: String, Desc: "Name or id of a stored provider; its stored settings are the defaults."},
				{Name: "base_url", Type: String, Desc: "Endpoint to test instead of the stored one."},
				{Name: "model", Type: String, Desc: "Model name to test instead of the stored one."},
				{Name: "api_key", Type: Secret, Desc: "API key to test with; not stored."},
			},
			Risk: risk.Low,
			RiskIn: func(e *Env, a Args) risk.Level {
				if !a.Has("api_key") || !a.Has("base_url") {
					return risk.Low
				}
				// a key travels to an address given in the call, unless that is the stored address of the provider
				if p, ok := storedProvider(e, a.Str("provider")); ok && sameURL(p.BaseURL, a.Str("base_url")) {
					return risk.Low
				}
				return risk.Medium
			},
			Describe: func(a Args) string {
				switch {
				case a.Has("base_url") && a.Has("api_key"):
					return fmt.Sprintf(i18n.Tr("用你给的 API Key 向 %s 发一次测试请求"), a.Str("base_url"))
				case a.Has("base_url"):
					return fmt.Sprintf(i18n.Tr("测试模型接口 %s"), a.Str("base_url"))
				}
				return fmt.Sprintf(i18n.Tr("测试模型服务商「%s」能否连通"), a.Str("provider"))
			},
			Covers: []string{"ProbeProvider"},
			Run:    runModelProbe,
		},
	}
}

func providerView(p store.Provider, hasKey, def bool) map[string]any {
	return map[string]any{"name": p.Name, "id": p.ID, "kind": p.Kind, "base_url": p.BaseURL, "model": p.Model,
		"trusted": p.Trusted, "default": def, "has_key": hasKey}
}

// reloadModels refreshes what the settings page shows after the providers changed.
func reloadModels(ctx context.Context, e *Env) {
	if e.Host != nil {
		_ = e.Host.ReloadSettings(ctx)
	}
}

func runModelAdd(ctx context.Context, e *Env, a Args) (Result, error) {
	name := strings.TrimSpace(a.Str("name"))
	if list, err := e.Core.Store.Providers(ctx); err == nil {
		for _, p := range list {
			if strings.EqualFold(p.Name, name) {
				return Result{}, fmt.Errorf(i18n.Tr("已经有名为「%s」的模型服务商"), p.Name)
			}
		}
	}
	p, err := e.Core.SaveProvider(ctx, store.Provider{Name: name, BaseURL: a.Str("base_url"), Model: a.Str("model"),
		Kind: a.Str("kind"), Trusted: a.Bool("trusted")}, a.Str("api_key"))
	if err != nil {
		return Result{}, err
	}
	reloadModels(ctx, e)
	return Result{Summary: fmt.Sprintf(i18n.Tr("已添加模型服务商「%s」"), p.Name), Data: providerView(p, p.SecretRef != "", e.Core.Store.DefaultProviderID(ctx) == p.ID)}, nil
}

func runModelUpdate(ctx context.Context, e *Env, a Args) (Result, error) {
	p, err := findProvider(ctx, e, a.Str("provider"))
	if err != nil {
		return Result{}, err
	}
	if a.Has("new_name") {
		n := strings.TrimSpace(a.Str("new_name"))
		list, _ := e.Core.Store.Providers(ctx)
		for _, o := range list {
			if o.ID != p.ID && strings.EqualFold(o.Name, n) {
				return Result{}, fmt.Errorf(i18n.Tr("已经有名为「%s」的模型服务商"), o.Name)
			}
		}
		p.Name = n
	}
	if a.Has("base_url") {
		p.BaseURL = a.Str("base_url") // a changed address with a stored key was rated High by RiskIn
	}
	if a.Has("model") {
		p.Model = a.Str("model")
	}
	if a.Has("kind") {
		p.Kind = a.Str("kind")
	}
	if a.Has("trusted") {
		p.Trusted = a.Bool("trusted")
	}
	got, err := e.Core.SaveProvider(ctx, p, a.Str("api_key"))
	if err != nil {
		return Result{}, err
	}
	reloadModels(ctx, e)
	return Result{Summary: fmt.Sprintf(i18n.Tr("已更新模型服务商「%s」"), got.Name), Data: providerView(got, got.SecretRef != "", e.Core.Store.DefaultProviderID(ctx) == got.ID)}, nil
}

func runModelProbe(ctx context.Context, e *Env, a Args) (Result, error) {
	var p store.Provider
	if a.Has("provider") {
		var err error
		if p, err = findProvider(ctx, e, a.Str("provider")); err != nil {
			return Result{}, err
		}
	}
	key := a.Str("api_key")
	if a.Has("base_url") && !sameURL(p.BaseURL, a.Str("base_url")) {
		// the stored key must not follow the test to another address: drop the id so the Core does not look it up
		p.ID = ""
		p.BaseURL = a.Str("base_url")
	}
	if a.Has("model") {
		p.Model = a.Str("model")
	}
	if strings.TrimSpace(p.BaseURL) == "" || strings.TrimSpace(p.Model) == "" {
		return Result{}, errors.New(i18n.Tr("请指定模型服务商，或同时给出接口地址和模型名"))
	}
	r := e.Core.ProbeProvider(ctx, p, key)
	data := map[string]any{"ok": r.OK, "latency_ms": r.Latency.Milliseconds()}
	if r.Error != "" {
		data["error"] = r.Error
	}
	sum := i18n.Tr("连通正常")
	if !r.OK {
		sum = i18n.Tr("连不通：") + r.Error
	}
	return Result{Summary: sum, Data: data}, nil
}

// --- ~/.ssh/config import ---

func init() { register(importSSHActions) }

// sshConfigPath is the file to read: path (with ~ expanded) or ~/.ssh/config.
func sshConfigPath(a Args) string {
	p := strings.TrimSpace(a.Str("path"))
	if p == "" {
		return sshconfig.DefaultPath()
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(h, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func importSSHActions() []Action {
	pathParam := Param{Name: "path", Type: FileRef, Desc: "SSH config file to read; default ~/.ssh/config."}
	return []Action{
		{
			Domain: "server", Op: "list_ssh_config",
			Summary: "List the host aliases found in an SSH config file (default ~/.ssh/config; wildcard entries are ignored) and whether each already exists as a server, without importing anything.",
			Params:  []Param{pathParam},
			Risk:    risk.Low,
			// a file other than the user's own config is read only with approval
			RiskOf: func(a Args) risk.Level {
				if a.Has("path") {
					return risk.Medium
				}
				return risk.Low
			},
			Describe: func(a Args) string {
				if a.Has("path") {
					return fmt.Sprintf(i18n.Tr("读取 SSH 配置文件 %s 里的主机"), fileShown(a.Str("path")))
				}
				return i18n.Tr("读取 ~/.ssh/config 里的主机")
			},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				path := sshConfigPath(a)
				if err := files.CheckNotBackup(path); err != nil {
					return Result{}, err
				}
				hosts, err := sshconfig.ParseFile(path)
				if err != nil {
					return Result{}, fmt.Errorf(i18n.Tr("读取失败：%w"), err)
				}
				have := map[string]bool{}
				if all, err := e.Core.Store.Servers(ctx); err == nil {
					for _, s := range all {
						have[s.Alias] = true
					}
				}
				out := make([]map[string]any, 0, len(hosts))
				for _, h := range hosts {
					out = append(out, map[string]any{"alias": h.Alias, "hostname": h.HostName, "user": h.User, "port": h.Port,
						"identity_file": h.IdentityFile, "proxy_jump": h.ProxyJump, "exists": have[h.Alias]})
				}
				return Result{Summary: fmt.Sprintf(i18n.Tr("%d 台主机"), len(out)), Data: map[string]any{"path": path, "hosts": out}}, nil
			},
		},
		{
			Domain: "server", Op: "import_ssh_config",
			Summary: "Create servers from the hosts of an SSH config file (default ~/.ssh/config). Aliases that already exist are skipped, never overwritten. Hosts with an IdentityFile use key login, the others the ssh-agent; no secrets are read. Use hosts to import only some aliases and group to put them in a group.",
			Params: []Param{
				pathParam,
				{Name: "group", Type: String, Desc: "Group the new servers go into (created when new)."},
				{Name: "hosts", Type: Strings, Desc: "Only import these aliases; default all of them."},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				s := i18n.Tr("从 SSH 配置文件导入服务器")
				if a.Has("path") {
					s += "（" + fileShown(a.Str("path")) + "）"
				}
				if h := a.Strings("hosts"); len(h) > 0 {
					s += fmt.Sprintf(i18n.Tr("：%s"), strings.Join(h, "、"))
				}
				if a.Str("group") != "" {
					s += fmt.Sprintf(i18n.Tr("，放进分组「%s」"), a.Str("group"))
				}
				return s
			},
			Covers: []string{"ImportSSHHosts"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				if err := files.CheckNotBackup(sshConfigPath(a)); err != nil {
					return Result{}, err
				}
				hosts, err := sshconfig.ParseFile(sshConfigPath(a))
				if err != nil {
					return Result{}, fmt.Errorf(i18n.Tr("读取失败：%w"), err)
				}
				if want := a.Strings("hosts"); len(want) > 0 {
					by := map[string]sshconfig.Host{}
					for _, h := range hosts {
						by[h.Alias] = h
					}
					hosts = nil
					for _, w := range want {
						h, ok := by[strings.TrimSpace(w)]
						if !ok {
							return Result{}, fmt.Errorf(i18n.Tr("SSH 配置里没有主机「%s」"), w)
						}
						hosts = append(hosts, h)
					}
				}
				rep, err := e.Core.ImportSSHHosts(ctx, hosts, strings.TrimSpace(a.Str("group")))
				if err != nil {
					return Result{}, err
				}
				if len(rep.Added) > 0 && e.Host != nil {
					_ = e.Host.Reload(ctx)
				}
				return Result{
					Summary: fmt.Sprintf(i18n.Tr("导入 %d 台，跳过 %d 台（已存在）"), len(rep.Added), len(rep.Skipped)),
					Data:    map[string]any{"created": len(rep.Added), "skipped": len(rep.Skipped), "created_aliases": rep.Added, "skipped_aliases": rep.Skipped},
				}, nil
			},
		},
	}
}
