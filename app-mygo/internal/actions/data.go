package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/portable"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func init() { register(dataActions) }

// maxImportBytes caps what data.import and data.inspect read from disk.
const maxImportBytes = 64 << 20

func dataActions() []Action {
	return []Action{
		{
			Domain: "data", Op: "inspect",
			Summary: "Look at an export file (made by data.export) without changing anything: says whether it is encrypted and, when it is plain or the password is given, how many servers, groups, templates and models it holds.",
			Params: []Param{
				{Name: "path", Type: FileRef, Desc: "The export file.", Required: true},
				{Name: "password", Type: Secret, Desc: "Export password, needed to look inside an encrypted file."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("查看导出文件「%s」的内容概况"), fileShown(a.Str("path")))
			},
			Covers: []string{"portable:Open"},
			Run:    runDataInspect,
		},
		{
			Domain: "data", Op: "export",
			Summary: "Export the app's data (servers, groups, billing, custom commands, models, settings, installed plugins with their profiles) to a file. With a password the file is encrypted (.vpsm) and also carries passwords, key passphrases, private key files, API keys and plugin secrets; without one it is plain JSON with no credentials. Refuses to overwrite a file unless overwrite is true. Returns counts and the path, never content.",
			Params: []Param{
				{Name: "path", Type: FileRef, FileOut: true, Suggest: "servermaster-export.json", Desc: "Where to write the export file.", Required: true},
				{Name: "password", Type: Secret, Desc: "Export password (at least 8 characters). Given: encrypted export including credentials. Omitted: plain export without credentials."},
				{Name: "overwrite", Type: Bool, Desc: "Replace the file when it already exists.", Default: false},
			},
			Risk: risk.Medium,
			RiskOf: func(a Args) risk.Level {
				if a.Str("password") != "" {
					return risk.High // credentials leave the keychain
				}
				return risk.Medium
			},
			Describe: func(a Args) string {
				if a.Str("password") != "" {
					return fmt.Sprintf(i18n.Tr("加密导出全部配置（含密码、私钥和 API Key）到 %s"), fileShown(a.Str("path")))
				}
				return fmt.Sprintf(i18n.Tr("导出配置（不含密码和密钥）到 %s"), fileShown(a.Str("path")))
			},
			Covers: []string{"portable:Export", "portable:ExportSecure"},
			Run:    runDataExport,
		},
		{
			Domain: "data", Op: "import",
			Summary: "Import an export file made by data.export, merging by server alias: servers with the same alias are updated, the others added; templates, models and settings are merged too. An encrypted file needs its password and brings its credentials into the keychain (unless restore_secrets is false). A wrong password changes nothing.",
			Params: []Param{
				{Name: "path", Type: FileRef, Desc: "The file to import (at most 64 MB).", Required: true},
				{Name: "password", Type: Secret, Desc: "Export password; required when the file is encrypted."},
				{Name: "restore_secrets", Type: Bool, Desc: "Put the credentials of an encrypted file into the keychain and key directory.", Default: true},
				{Name: "plugins", Type: Strings, Desc: "Ids of plugins in the file to restore with their profiles, settings and (from an encrypted file, unless restore_secrets is false) their tokens. Restored plugins are installed but never enabled; a plugin that runs third-party code is skipped, the user restores it in the app. Without this nothing of the plugins is restored."},
				{Name: "overwrite_plugin_secrets", Type: Bool, Desc: "For the plugins named in plugins: replace tokens the plugin already has on this machine with the ones in the file. Default false: existing tokens are kept and only missing ones are added.", Default: false},
			},
			Risk: risk.High,
			Describe: func(a Args) string {
				d := fmt.Sprintf(i18n.Tr("从 %s 导入配置：按别名合并服务器，可能覆盖现有设置，加密文件里的密码和私钥会写入系统钥匙串"), fileShown(a.Str("path")))
				if ids := a.Strings("plugins"); len(ids) > 0 {
					d += fmt.Sprintf(i18n.Tr("；并恢复插件 %s（不会启用）"), strings.Join(ids, i18n.Tr("、")))
					if a.Bool("overwrite_plugin_secrets") {
						d += i18n.Tr("，会替换这些插件现有的令牌")
					}
				}
				return d
			},
			Covers: []string{"portable:ImportFile"},
			Run:    runDataImport,
		},
	}
}

// protectedDirs are the folders of the app itself: the database, the control socket, the token store and the keys.
func protectedDirs(e *Env) []string {
	var dirs []string
	if d, err := os.UserConfigDir(); err == nil {
		dirs = append(dirs, filepath.Join(d, "servermaster"), filepath.Join(d, "vpsmaster"))
	}
	dirs = append(dirs, filepath.Dir(store.DefaultPath()))
	if e != nil && e.Core != nil && e.Core.Store != nil {
		if p := e.Core.Store.Path(); p != "" && p != ":memory:" {
			dirs = append(dirs, filepath.Dir(p))
		}
	}
	for _, d := range append([]string(nil), dirs...) {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			dirs = append(dirs, r)
		}
	}
	return dirs
}

func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// dataPath checks a path an outside caller gave and returns the one to use. It must be absolute, outside the app's
// own folders, and the file itself must not be a symlink or anything but a regular file. exists says what is there.
func dataPath(e *Env, raw string) (path string, exists bool, err error) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", false, fail("bad_args", ErrBadArgs, "path is required")
	}
	if !filepath.IsAbs(raw) {
		return "", false, fail("bad_args", ErrBadArgs, "path must be absolute")
	}
	p := filepath.Clean(raw)
	if fi, lerr := os.Lstat(p); lerr == nil {
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			return "", false, fail("bad_args", ErrBadArgs, "path is a symbolic link; give the real file")
		case !fi.Mode().IsRegular():
			return "", false, fail("bad_args", ErrBadArgs, "path is not a regular file")
		}
		exists = true
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return "", false, fail("bad_args", ErrBadArgs, "path: %v", lerr)
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return "", false, fail("bad_args", ErrBadArgs, "the folder %s does not exist", filepath.Dir(p))
	}
	p = filepath.Join(dir, filepath.Base(p))
	for _, d := range protectedDirs(e) {
		if within(p, d) {
			return "", false, fail("bad_args", ErrBadArgs, "path is inside the app's own data folder, which these actions do not touch")
		}
	}
	return p, exists, nil
}

func readCapped(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxImportBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxImportBytes {
		return nil, fail("bad_args", ErrBadArgs, "the file is larger than %d MB", maxImportBytes>>20)
	}
	return b, nil
}

func countsOf(cfg portable.Config) map[string]any {
	official := 0
	for _, p := range cfg.Plugins {
		if p.Builtin {
			official++
		}
	}
	return map[string]any{"official_plugin_configs": official,
		"servers": len(cfg.Servers), "groups": len(cfg.Groups), "templates": len(cfg.Templates),
		"models": len(cfg.Providers), "billing": len(cfg.Billing), "settings": len(cfg.Settings), "plugins": len(cfg.Plugins),
		"proxies": proxyCount(cfg),
	}
}

func runDataInspect(_ context.Context, e *Env, a Args) (Result, error) {
	p, exists, err := dataPath(e, a.Str("path"))
	if err != nil {
		return Result{}, err
	}
	if !exists {
		return Result{}, fail("bad_args", ErrBadArgs, "no such file: %s", p)
	}
	data, err := readCapped(p)
	if err != nil {
		return Result{}, err
	}
	out := map[string]any{"path": p, "bytes": len(data)}
	if portable.IsSealed(data) {
		out["encrypted"] = true
		if a.Str("password") == "" {
			out["note"] = "the file is encrypted: give the export password to see what is inside"
			return Result{Summary: i18n.Tr("文件已加密，需要导出密码才能查看内容"), Data: out}, nil
		}
		plain, err := portable.Open(data, a.Str("password"))
		if err != nil {
			return Result{}, fail("bad_password", ErrBadArgs, "%v", err)
		}
		data = plain
	} else {
		out["encrypted"] = false
	}
	var cfg portable.Config
	if err := json.Unmarshal(data, &cfg); err != nil || cfg.Version < 1 || cfg.Version > portable.Version {
		return Result{}, fail("bad_args", ErrBadArgs, "not a ServerMaster export file")
	}
	for k, v := range countsOf(cfg) {
		out[k] = v
	}
	out["exported_at"] = cfg.ExportedAt
	out["credentials"] = cfg.Secrets.Count()
	return Result{Summary: fmt.Sprintf(i18n.Tr("%d 台服务器，%d 个分组，%d 个自定义指令"), len(cfg.Servers), len(cfg.Groups), len(cfg.Templates)), Data: out}, nil
}

// exportOptions bring the installed plugins into an export when the app has a plugin manager.
func exportOptions(e *Env) portable.ExportOptions {
	var o portable.ExportOptions
	if src, ok := e.Plugins.(portable.PluginSource); ok {
		o.Plugins = src
	}
	return o
}

func runDataExport(ctx context.Context, e *Env, a Args) (Result, error) {
	p, exists, err := dataPath(e, a.Str("path"))
	if err != nil {
		return Result{}, err
	}
	if exists && !a.Bool("overwrite") {
		return Result{}, fail("bad_args", ErrBadArgs, "%s already exists; set overwrite to true to replace it", p)
	}
	pw := a.Str("password")
	if pw != "" && len([]rune(pw)) < portable.MinPasswordLen {
		return Result{}, fail("bad_args", ErrBadArgs, "the export password must have at least %d characters", portable.MinPasswordLen)
	}
	var data []byte
	var cfg portable.Config
	if pw != "" {
		data, cfg, err = portable.ExportSecureWith(ctx, e.Core.Store, e.Core.Keychain(), pw, exportOptions(e))
	} else {
		if cfg, err = portable.ExportWith(ctx, e.Core.Store, exportOptions(e)); err == nil {
			data, err = portable.Marshal(cfg)
		}
	}
	if err != nil {
		return Result{}, err
	}
	if err := writeFile0600(p, data, exists); err != nil {
		return Result{}, err
	}
	out := countsOf(cfg)
	out["path"], out["encrypted"], out["bytes"] = p, pw != "", len(data)
	out["credentials"] = cfg.Secrets.Count()
	sum := fmt.Sprintf(i18n.Tr("已导出 %d 台服务器到 %s（不含密码和密钥）"), len(cfg.Servers), p)
	if pw != "" {
		sum = fmt.Sprintf(i18n.Tr("已导出 %d 台服务器和 %d 项密码/密钥到 %s（已加密）"), len(cfg.Servers), cfg.Secrets.Count(), p)
	}
	return Result{Summary: sum, Data: out}, nil
}

// writeFile0600 writes data to a new file (never following a link that appeared meanwhile) or, for an existing
// regular file, through a temporary file renamed over it, so a failure leaves the old one whole.
func writeFile0600(p string, data []byte, replace bool) error {
	if !replace {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if _, err = f.Write(data); err == nil {
			err = f.Close()
		} else {
			f.Close()
		}
		if err != nil {
			os.Remove(p)
		}
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".vpsm-export-*")
	if err != nil {
		return err
	}
	name := f.Name()
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(0o600)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, p)
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}

// keyDir is where private keys that came with an import are written when this machine does not have them.
func keyDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "servermaster", "keys")
}

func runDataImport(ctx context.Context, e *Env, a Args) (Result, error) {
	p, exists, err := dataPath(e, a.Str("path"))
	if err != nil {
		return Result{}, err
	}
	if !exists {
		return Result{}, fail("bad_args", ErrBadArgs, "no such file: %s", p)
	}
	data, err := readCapped(p)
	if err != nil {
		return Result{}, err
	}
	pw := a.Str("password")
	if portable.IsSealed(data) && pw == "" {
		return Result{}, fail("bad_args", ErrBadArgs, "the file is encrypted: give the export password")
	}
	opt := portable.ImportOptions{}
	if !a.Has("restore_secrets") || a.Bool("restore_secrets") {
		opt = portable.ImportOptions{Secrets: e.Core.Keychain(), KeyDir: keyDir()}
	}
	var sel *portable.Selection
	if ids := a.Strings("plugins"); len(ids) > 0 {
		sink, ok := e.Plugins.(portable.PluginSink)
		if !ok {
			return Result{}, fail("exec_failed", ErrNotAllowed, "plugins are not available in this app")
		}
		opt.Plugins = sink
		if sel, err = pluginSelection(ctx, e, data, pw, ids, a.Bool("overwrite_plugin_secrets"), !a.Has("restore_secrets") || a.Bool("restore_secrets")); err != nil {
			return Result{}, &Error{Code: "bad_password", Err: err}
		}
	}
	rep, err := portable.ImportSelected(ctx, e.Core.Store, data, pw, opt, sel)
	if err != nil {
		code := "exec_failed"
		if errors.Is(err, portable.ErrBadPassword) || errors.Is(err, portable.ErrPasswordRequired) {
			code = "bad_password"
		}
		if changed(rep) { // a failure half way: show what is there now
			reloadAfterImport(ctx, e)
		}
		return Result{}, &Error{Code: code, Err: fmt.Errorf("import failed: %w", err)}
	}
	if err := reloadAfterImport(ctx, e); err != nil {
		return Result{}, err
	}
	out := map[string]any{
		"proxies_added": len(rep.ProxiesAdded), "proxies_updated": len(rep.ProxiesUpdated),
		"servers_added": len(rep.ServersAdded), "servers_updated": len(rep.ServersUpdated),
		"models_added": len(rep.ProvidersAdded), "models_updated": len(rep.ProvidersUpdated),
		"templates": len(rep.TemplatesSaved), "settings": rep.Settings,
		"secrets_restored": rep.SecretsRestored, "warnings": rep.Warnings,
		"plugins_restored": rep.PluginsRestored, "secrets_pending": len(rep.Pending), "credentials_not_restored": pendingLabels(rep.Pending),
	}
	sum := fmt.Sprintf(i18n.Tr("新增 %d 台、更新 %d 台服务器，%d 个自定义指令，%d 个模型。"), len(rep.ServersAdded), len(rep.ServersUpdated), len(rep.TemplatesSaved),
		len(rep.ProvidersAdded)+len(rep.ProvidersUpdated))
	if rep.SecretsRestored > 0 {
		sum += fmt.Sprintf(i18n.Tr("已恢复 %d 项密码/密钥。"), rep.SecretsRestored)
	}
	if n := len(rep.Pending); n > 0 {
		sum += fmt.Sprintf(i18n.Tr("%d 项密码/密钥没有写入钥匙串，这些服务器连接时会因缺少凭据失败。"), n)
	}
	return Result{Summary: sum, Data: out}, nil
}

// pendingLabels names the credentials an import could not put into the keychain.
func pendingLabels(p []portable.PendingSecret) []string {
	out := make([]string, 0, len(p))
	for _, x := range p {
		out = append(out, x.Label+": "+x.Reason)
	}
	return out
}

// pluginSelection is the choice behind data.import with plugins: the named plugins (configuration, and tokens when
// secrets), and every custom command of the file as before (never over a built-in command).
func pluginSelection(ctx context.Context, e *Env, data []byte, pw string, ids []string, overwrite, secrets bool) (*portable.Selection, error) {
	var src portable.PluginSource
	if s, ok := e.Plugins.(portable.PluginSource); ok {
		src = s
	}
	pv, err := portable.PreviewFile(ctx, e.Core.Store, data, pw, portable.PreviewOptions{Plugins: src})
	if err != nil {
		return nil, err
	}
	sel := &portable.Selection{Plugins: map[string]portable.PluginChoice{}, Commands: map[string]portable.CommandChoice{}}
	for _, id := range ids {
		sel.Plugins[id] = portable.PluginChoice{Restore: true, Config: true, Secrets: secrets, OverwriteSecrets: overwrite}
	}
	for _, c := range pv.Commands {
		sel.Commands[c.ID] = portable.CommandChoice{Import: true, OnConflict: "overwrite"}
	}
	return sel, nil
}

func changed(r portable.Report) bool {
	return len(r.ServersAdded)+len(r.ServersUpdated)+len(r.ProxiesAdded)+len(r.ProxiesUpdated)+len(r.ProvidersAdded)+len(r.ProvidersUpdated)+len(r.TemplatesSaved)+r.Settings > 0
}

func reloadAfterImport(ctx context.Context, e *Env) error {
	if e.Core != nil && e.Core.Proxy != nil {
		e.Core.Proxy.Reload(ctx) // the import may have brought proxies and a proxy mode
	}
	if e.Host == nil {
		e.Core.CredentialsChanged() // credentials were just written: poll again with them
		return nil
	}
	if err := e.Host.Reload(ctx); err != nil {
		return err
	}
	e.Core.CredentialsChanged()
	return e.Host.ReloadSettings(ctx)
}
