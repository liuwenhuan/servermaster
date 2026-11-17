package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/mgr"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
	"github.com/vpsmaster/app-mygo/internal/plugin/proc"
	"github.com/vpsmaster/app-mygo/internal/portable"
)

// iPlug is the navigation icon of the plug-in page.
var iPlug = icon(`<path d="M6 2.5v3M10 2.5v3M4 5.5h8v2.5a4 4 0 0 1-8 0zM8 12v1.8"/>`, ``)

func sortStrings(l []string) { sort.Strings(l) }

// EnablePlugins turns the plug-in system on: the manager is built together with the action registry (main calls
// this; tests that do not set it have no plug-ins and never touch the user's plug-in folder).
func (a *App) EnablePlugins() {
	a.pg.enabled = true
	e := a.extS()
	e.mu.Lock()
	e.reg = nil // a registry built before is rebuilt with the manager
	e.mu.Unlock()
}

// buildPluginManager makes the manager for the registry being built and loads the plug-ins.
func (a *App) buildPluginManager(env *actions.Env, reg *actions.Registry) {
	if !a.pg.enabled || a.Core == nil {
		return
	}
	runner := &proc.Runner{}
	opt := mgr.Options{Core: a.Core, Registry: reg, Proc: runner, Net: plugin.NetOptions{Proxy: netproxy.Default.ProxyFunc()}, Tr: i18n.Tr,
		OnChange: func() {
			a.pg.stale.Store(true)
			go a.update(func() {})
		}}
	if a.pg.opt != nil { // tests inject the folder, the store, the network
		a.pg.opt(&opt)
	}
	m := mgr.New(opt)
	runner.SandboxFor = m.SandboxFor
	env.Plugins = m
	if err := m.Load(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "plugins:", err)
	}
	a.pg.m = m
}

// realPluginBackend is the adapter of the plug-in manager of the core, nil when plug-ins are not enabled.
func realPluginBackend(a *App) pluginBackend {
	if !a.pg.enabled {
		return nil
	}
	a.actionRegistry() // builds the manager
	if a.pg.m == nil {
		return nil
	}
	return &pguiMgr{a: a, m: a.pg.m}
}

// pguiMgr implements pluginBackend on the manager.
type pguiMgr struct {
	a *App
	m *mgr.Manager
}

// The staged candidates must outlive the adapter value (plugAPI makes a new one per call), so they live in the app.
var pguiStaged sync.Map // token -> *pkg.Candidate
var pguiTokens atomic.Int64

func ctxb() context.Context { return context.Background() }

func (g *pguiMgr) PluginList() []pguiInfo {
	var out []pguiInfo
	for _, s := range g.m.List(ctxb()) {
		out = append(out, g.info(s))
	}
	return out
}

func (g *pguiMgr) info(s mgr.Summary) pguiInfo {
	fresh := s.Pending // kept by the manager, so it survives a restart
	src := s.Source
	if src != pguiSrcBuiltin && src != pguiSrcGit && src != pguiSrcAI {
		src = pguiSrcZip
	}
	return pguiInfo{ID: s.ID, Name: s.Name, Version: s.Version, Description: s.Description, Author: s.Author, Homepage: s.Homepage,
		License: s.License, Source: src, SourceNote: sourceURL(s.SourceDetail), Enabled: s.Enabled, Pending: fresh && !s.Enabled,
		Configured: len(s.Missing) == 0 && s.Broken == "", Dangerous: s.Dangerous, UpdateAvail: s.UpdateVersion != "",
		Profiles: s.Profiles, Default: s.DefaultProfile, MCP: s.MCPOpen, CLI: s.CLIOpen, Multi: true, Hash: s.Hash}
}

// sourceURL is the git URL of a source description ("url @ commit"), for the update button.
func sourceURL(d string) string {
	for _, f := range strings.Fields(d) {
		if strings.HasPrefix(f, "https://") {
			return f
		}
	}
	return ""
}

func (g *pguiMgr) PluginDetail(id string) (pguiDetail, error) {
	d, err := g.m.Detail(ctxb(), id)
	if err != nil {
		return pguiDetail{}, err
	}
	out := pguiDetail{pguiInfo: g.info(d.Summary), Hosts: d.Network, Secrets: d.Secrets}
	out.Multi = d.MultiProfile
	out.CanRollback = d.CanRollback
	var help []string
	for _, f := range d.Fields {
		out.Fields = append(out.Fields, pguiField{Key: f.Key, Label: f.Label, Type: f.Type, Required: f.Required, Help: f.Help, Choices: f.Choices, Default: f.Default})
		if strings.TrimSpace(f.Help) != "" {
			help = append(help, f.Help)
		}
	}
	out.Help = strings.Join(help, "\n\n")
	if out.Help == "" {
		out.Help = d.Readme
	}
	for _, u := range d.ThirdPartySources {
		out.ThirdParty = append(out.ThirdParty, pguiThird{Name: u, URL: u})
	}
	for _, ac := range d.ActionViews {
		out.Actions = append(out.Actions, pguiAction{Name: ac.Name, Risk: ac.Risk, Summary: firstNonEmpty(ac.Describe, ac.Summary)})
	}
	return out, nil
}

func (g *pguiMgr) PluginManifest(id string) (string, error) { return g.m.Manifest(id) }

func (g *pguiMgr) PluginSetEnabled(id string, on bool, ack pguiAck) error {
	if on {
		return g.m.EnableConfirmed(ctxb(), id, mgr.Confirm{Risk: ack.Risk, Hash: ack.Hash})
	}
	return g.m.Disable(ctxb(), id)
}

func (g *pguiMgr) PluginGlobalExpose() (bool, bool) { return g.m.GlobalOpen(ctxb()) }
func (g *pguiMgr) PluginSetGlobalExpose(ch string, on bool) error {
	return g.m.SetGlobalOpen(ctxb(), ch, on)
}
func (g *pguiMgr) PluginSetExpose(id, ch string, on bool, ack pguiAck) error {
	return g.m.SetOpenConfirmed(ctxb(), id, ch, on, mgr.Confirm{Risk: ack.Risk, Hash: ack.Hash})
}

func (g *pguiMgr) PluginAddProfile(id, name string) error { return g.m.AddProfile(ctxb(), id, name) }
func (g *pguiMgr) PluginRenameProfile(id, from, to string) error {
	return g.m.RenameProfile(ctxb(), id, from, to)
}
func (g *pguiMgr) PluginDeleteProfile(id, name string) error {
	return g.m.DeleteProfile(ctxb(), id, name)
}
func (g *pguiMgr) PluginSetDefaultProfile(id, name string) error {
	return g.m.SetDefaultProfile(ctxb(), id, name)
}

func (g *pguiMgr) PluginSettings(id, profile string) (pguiValues, error) {
	d, err := g.m.Detail(ctxb(), id)
	if err != nil {
		return pguiValues{}, err
	}
	for _, p := range d.ProfileViews {
		if p.Name == profile {
			return pguiValues{Values: p.Values, SecretSet: p.SecretSaved}, nil
		}
	}
	return pguiValues{}, nil
}

func (g *pguiMgr) PluginSaveSettings(id, profile string, values, secrets map[string]string, clear []string) error {
	for k, v := range values {
		if err := g.m.SetSetting(ctxb(), id, profile, k, v); err != nil {
			return err
		}
	}
	for k, v := range secrets {
		if err := g.m.SetSecret(ctxb(), id, profile, k, v); err != nil {
			return err
		}
	}
	for _, k := range clear {
		if err := g.m.SetSecret(ctxb(), id, profile, k, ""); err != nil {
			return err
		}
	}
	return nil
}

func (g *pguiMgr) PluginTest(id, profile string) pguiTest {
	r, err := g.m.TestConnection(ctxb(), id, profile)
	if err != nil {
		return pguiTest{Message: err.Error()}
	}
	return pguiTest{OK: r.OK, Message: r.Message, Took: msDur(r.DurationMS)}
}

func (g *pguiMgr) PluginExport(id, path string) error {
	b, err := g.m.ExportPlugin(ctxb(), id)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func (g *pguiMgr) PluginDelete(id string) error   { return g.m.Delete(ctxb(), id) }
func (g *pguiMgr) PluginRollback(id string) error { return g.m.Rollback(ctxb(), id) }

// ---- import ----

func (g *pguiMgr) PluginInspect(src pguiSource) (pguiPreview, error) {
	var c *pkg.Candidate
	var err error
	switch src.Kind {
	case "git":
		c, err = g.m.CandidateFromGit(ctxb(), src.URL, src.Ref)
	default:
		var data []byte
		if data, err = os.ReadFile(src.Path); err != nil {
			return pguiPreview{}, err
		}
		c, err = g.m.CandidateFromArchive(filepath.Base(src.Path), data)
	}
	if err != nil {
		return pguiPreview{}, err
	}
	pv := g.preview(c)
	pv.Token = fmt.Sprintf("pg%d", pguiTokens.Add(1))
	pguiStaged.Store(pv.Token, c)
	return pv, nil
}

func dangerReason(r string) string {
	switch r {
	case pkg.ReasonProcess:
		return tr("声明为进程插件（runtime: process）")
	case pkg.ReasonExecutable:
		return tr("带有可执行文件或脚本")
	case pkg.ReasonThirdPartyCode:
		return tr("运行时会下载第三方代码")
	}
	return r
}

func (g *pguiMgr) preview(c *pkg.Candidate) pguiPreview {
	r := g.m.Review(c)
	pv := pguiPreview{ID: r.ID, Name: r.Name, Version: r.Version, Desc: r.Description, Author: r.Author, Homepage: r.Homepage,
		Dangerous: r.Danger, Hash: r.Hash, Hosts: r.Hosts, Secrets: r.Secrets, Warnings: r.Warnings}
	for _, x := range r.Reasons {
		pv.DangerReasons = append(pv.DangerReasons, dangerReason(x))
	}
	for _, ac := range r.Actions {
		pv.Actions = append(pv.Actions, pguiAction{Name: ac.Name, Risk: ac.Risk})
	}
	for _, e := range r.Executables {
		pv.Execs = append(pv.Execs, pguiExec{Path: e.Path, SHA256: e.SHA256})
	}
	for _, u := range r.ThirdPartySources {
		pv.ThirdParty = append(pv.ThirdParty, pguiThird{Name: u, URL: u})
	}
	o := r.Origin
	switch o.Kind {
	case pkg.OriginGit:
		pv.Source = pguiSourceInfo{Kind: pguiSrcGit, URL: o.URL, Ref: o.Ref, Commit: o.Commit}
	case pkg.OriginDraft:
		pv.Source = pguiSourceInfo{Kind: pguiSrcAI}
	default:
		pv.Source = pguiSourceInfo{Kind: pguiSrcZip, Name: o.FileName, SHA256: firstNonEmpty(o.ArchiveSHA256, r.Hash)}
	}
	if r.Installed {
		d := r.Diff
		pv.Update = &pguiDiff{From: r.OldVersion, Hosts: d.NewHosts, Secrets: d.NewSecrets, Actions: d.NewHighRiskActions,
			NewExec: len(d.NewExecutables) > 0, NewDanger: d.BecameProcess}
	}
	return pv
}

func (g *pguiMgr) PluginInstall(token string, ack pguiAck) (pguiInfo, error) {
	v, ok := pguiStaged.LoadAndDelete(token)
	if !ok {
		return pguiInfo{}, errors.New(tr("这个导入已经过期，请重新读取"))
	}
	c := v.(*pkg.Candidate)
	var s mgr.Summary
	var err error
	if c.Review.Installed {
		s, err = g.m.UpdateConfirmed(ctxb(), c, mgr.Confirm{Risk: ack.Risk, Hash: ack.Hash})
	} else {
		s, err = g.m.InstallConfirmed(ctxb(), c, mgr.Confirm{Risk: ack.Risk, Hash: ack.Hash})
	}
	if err != nil {
		var need *mgr.NeedAckError
		if errors.As(err, &need) {
			pguiStaged.Store(token, c) // not confirmed: the staged package waits for the tick
		} else {
			c.Close()
		}
		return pguiInfo{}, err
	}
	return g.info(s), nil
}

func (g *pguiMgr) PluginDiscard(token string) {
	if v, ok := pguiStaged.LoadAndDelete(token); ok {
		v.(*pkg.Candidate).Close()
	}
}

func (g *pguiMgr) PluginReviewDraft(files map[string]string) (pguiPreview, error) {
	c, err := g.m.CandidateFromDraft(files)
	if err != nil {
		return pguiPreview{}, err
	}
	defer c.Close()
	return g.preview(c), nil
}

func (g *pguiMgr) PluginInstallDraft(files map[string]string, ack pguiAck) (pguiInfo, error) {
	c, err := g.m.CandidateFromDraft(files)
	if err != nil {
		return pguiInfo{}, err
	}
	s, err := g.m.InstallConfirmed(ctxb(), c, mgr.Confirm{Risk: ack.Risk, Hash: ack.Hash}) // closes the candidate
	if err != nil {
		c.Close()
		return pguiInfo{}, err
	}
	return g.info(s), nil
}

// ---- backup ----

// noSecrets is the manager as a plugin source that leaves the plug-ins' secrets out of an encrypted export.
type noSecrets struct{ *mgr.Manager }

func (noSecrets) PluginSecrets(context.Context) ([]portable.PluginSecret, error) { return nil, nil }

func (g *pguiMgr) PluginBackupExport(o pguiBackupOpts, pw string) ([]byte, error) {
	opt := portable.ExportOptions{SkipCommands: !o.Commands}
	switch {
	case o.Plugins && o.Secrets:
		opt.Plugins = g.m
	case o.Plugins:
		opt.Plugins = noSecrets{g.m}
	}
	data, _, err := portable.ExportSecureWith(ctxb(), g.a.Core.Store, g.a.coreSecrets(), pw, opt)
	return data, err
}

func (g *pguiMgr) PluginBackupPreview(data []byte, pw string) (pguiBackupPreview, error) {
	pv, err := portable.PreviewFile(ctxb(), g.a.Core.Store, data, pw, portable.PreviewOptions{Plugins: g.m})
	if err != nil {
		return pguiBackupPreview{}, err
	}
	var out pguiBackupPreview
	for _, p := range pv.Plugins {
		if p.Invalid != "" || (p.Builtin && !p.ConfigOnly) { // cannot be restored
			continue
		}
		inst := ""
		if p.Installed {
			inst = p.InstalledVersion
		}
		out.Plugins = append(out.Plugins, pguiBackupPlugin{ID: p.ID, Name: p.Name, Version: p.Version, Dangerous: p.Dangerous,
			HasConfig: p.HasConfig || p.ConfigOnly, HasSecrets: p.HasSecrets, Installed: inst, ConfigOnly: p.ConfigOnly, LocalSecrets: p.LocalSecrets})
	}
	for _, c := range pv.Commands {
		out.Commands = append(out.Commands, pguiBackupCmd{ID: c.ID, Name: c.Name, Group: c.Group, Conflict: c.Exists || c.BuiltinID, Builtin: c.BuiltinID})
	}
	return out, nil
}

func (g *pguiMgr) PluginBackupApply(data []byte, pw string, sel pguiBackupSel) (pguiBackupResult, error) {
	s := &portable.Selection{Plugins: map[string]portable.PluginChoice{}, Commands: map[string]portable.CommandChoice{}}
	for id, p := range sel.Plugins {
		s.Plugins[id] = portable.PluginChoice{Restore: p.Restore, Config: p.Config, Secrets: p.Config, OverwriteSecrets: p.OverwriteSecrets && p.Config, AckRisk: sel.Trusted[id]}
	}
	builtin := map[string]bool{}
	if pv, err := portable.PreviewFile(ctxb(), g.a.Core.Store, data, pw, portable.PreviewOptions{Plugins: g.m}); err == nil {
		for _, c := range pv.Commands {
			builtin[c.ID] = c.BuiltinID
		}
	}
	for id, ans := range sel.Commands {
		if ans == "" {
			continue
		}
		cc := portable.CommandChoice{Import: true}
		if ans != "import" {
			cc.OnConflict = ans
			if ans == pguiCmdOverwrite && builtin[id] {
				cc.OnConflict = pguiCmdSkip // a built-in command is never overwritten
			}
		}
		s.Commands[id] = cc
	}
	rep, err := portable.ImportSelected(ctxb(), g.a.Core.Store, data, pw, portable.ImportOptions{Secrets: g.a.coreSecrets(), KeyDir: keyDir(), Plugins: g.m, KeychainTimeout: importKeychainTimeout}, s)
	if err != nil {
		return pguiBackupResult{}, err
	}
	msg := fmt.Sprintf(tr("新增 %d 台、更新 %d 台服务器，%d 个自定义指令，%d 个模型。"), len(rep.ServersAdded), len(rep.ServersUpdated), len(rep.TemplatesSaved),
		len(rep.ProvidersAdded)+len(rep.ProvidersUpdated))
	if len(rep.PluginsRestored) > 0 {
		msg += fmt.Sprintf(tr("已恢复 %d 个插件（待启用）。"), len(rep.PluginsRestored))
	}
	if rep.SecretsRestored > 0 {
		msg += fmt.Sprintf(tr("已恢复 %d 项密码/密钥。"), rep.SecretsRestored)
	}
	return pguiBackupResult{Message: msg, Warnings: rep.Warnings, Pending: rep.Pending}, nil
}
