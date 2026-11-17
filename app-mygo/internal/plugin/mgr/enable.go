package mgr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
)

// DangerInfo says whether a plugin runs third-party code on this computer and why. It is what the confirmation windows
// show before a dangerous plugin is imported, enabled or opened to MCP and the command line.
type DangerInfo struct {
	Dangerous bool     `json:"dangerous"`
	Reasons   []string `json:"reasons,omitempty"` // pkg.ReasonProcess | ReasonExecutable | ReasonThirdPartyCode
	Sources   []string `json:"sources,omitempty"` // where third-party code is downloaded from (declared by the plugin)
}

// NeedAckError is returned when an operation needs the user's confirmation of a risk first: show Info (or the
// permission increase of an update), then repeat the call with ackRisk true.
type NeedAckError struct {
	ID        string
	Info      DangerInfo
	Reconfirm bool // an update that asks for more permissions (not only the third-party-code risk)
}

func (e *NeedAckError) Error() string {
	if e.Reconfirm {
		return fmt.Sprintf(i18n.Tr("插件「%s」的更新需要更多权限，请确认后再继续"), e.ID)
	}
	return fmt.Sprintf(i18n.Tr("插件「%s」会运行第三方代码，需要先确认风险"), e.ID)
}

func (m *Manager) dangerOf(e *entry) DangerInfo {
	if e.m == nil {
		return DangerInfo{}
	}
	var reasons []string
	if e.inst != nil {
		if plugin.HasProcess(e.m) || e.m.Runtime == "process" {
			reasons = append(reasons, pkg.ReasonProcess)
		}
		for _, f := range e.inst.Files {
			if f.Exec != "" {
				reasons = append(reasons, pkg.ReasonExecutable)
				break
			}
		}
		if e.m.ThirdPartyCode {
			reasons = append(reasons, pkg.ReasonThirdPartyCode)
		}
		if e.inst.Danger && len(reasons) == 0 {
			reasons = append(reasons, pkg.ReasonExecutable)
		}
	} else if plugin.IsDangerous(e.m) {
		if plugin.HasProcess(e.m) || e.m.Runtime == "process" {
			reasons = append(reasons, pkg.ReasonProcess)
		}
		if e.m.ThirdPartyCode {
			reasons = append(reasons, pkg.ReasonThirdPartyCode)
		}
	}
	return DangerInfo{Dangerous: len(reasons) > 0, Reasons: reasons, Sources: e.m.ThirdPartySources}
}

// DangerousFor says whether the plugin is dangerous (process, executable files or run-time downloaded code).
func (m *Manager) DangerousFor(id string) DangerInfo {
	e, err := m.get(id)
	if err != nil {
		return DangerInfo{}
	}
	return m.dangerOf(e)
}

// RiskAcked says whether the user has confirmed the risk of this plugin.
func (m *Manager) RiskAcked(id string) bool { return m.loadMeta(context.Background(), id).RiskAck }

// DefaultProfile implements actions.PluginService.
func (m *Manager) DefaultProfile(id string) string {
	if _, err := m.get(id); err != nil {
		return ""
	}
	return m.loadMeta(context.Background(), id).Default
}

// --- registering the actions ---

func (m *Manager) compileEnv(e *entry, mt meta) plugin.CompileEnv {
	src, _ := m.sourceOf(e)
	label := map[string]string{SourceBuiltin: i18n.Tr("官方"), SourceZip: i18n.Tr("压缩包"), SourceGit: "git", SourceAI: i18n.Tr("AI 助手"), SourceDir: i18n.Tr("本机目录")}[src]
	if e.lim == nil {
		e.lim = plugin.NewRateLimiter(120)
	}
	s := engineSources{m}
	id := e.m.ID
	return plugin.CompileEnv{
		Dir: e.dir,
		Profiles: func() ([]string, string) {
			cur := m.loadMeta(context.Background(), id)
			return cur.Profiles, cur.Default
		},
		Settings: s, Secrets: s, Proc: m.o.Proc, Tr: m.o.Tr, Net: m.o.Net, Limiter: e.lim, Source: label,
	}
}

// refresh makes the registry match the state: the actions of a plugin are there when it is enabled and configured.
func (m *Manager) refresh(ctx context.Context, id string) {
	if m.o.Registry == nil {
		return
	}
	e, err := m.get(id)
	if err != nil {
		m.o.Registry.UnregisterPlugin(id)
		return
	}
	mt := m.loadMeta(ctx, id)
	m.o.Registry.UnregisterPlugin(id)
	if !mt.Enabled || e.broken != "" || len(m.missing(ctx, e, mt.Default)) > 0 {
		return
	}
	list, err := plugin.Compile(e.m, m.compileEnv(e, mt))
	if err != nil {
		return
	}
	for i := range list {
		list[i].Plugin, list[i].PluginVersion = e.m.ID, e.m.Version
	}
	func() {
		defer func() { _ = recover() }() // a duplicate name is a plugin bug: leave the plugin without actions
		m.o.Registry.Register(list...)
	}()
}

// Enable turns a plugin on: its actions appear for the assistant. A dangerous plugin needs ackRisk (every time);
// a plugin with missing required settings cannot be enabled.
func (m *Manager) Enable(ctx context.Context, id string, ackRisk bool) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	if e.broken != "" {
		return fmt.Errorf(i18n.Tr("插件「%s」的清单有错误，不能启用：%s"), id, e.broken)
	}
	mt := m.loadMeta(ctx, id)
	if miss := m.missing(ctx, e, mt.Default); len(miss) > 0 {
		return fmt.Errorf("%w: %s (%s)", plugin.ErrNotConfigured, id, strings.Join(miss, ", "))
	}
	if di := m.dangerOf(e); di.Dangerous {
		if !ackRisk {
			return &NeedAckError{ID: id, Info: di}
		}
		mt.RiskAck = true
	}
	mt.Enabled, mt.Pending = true, false
	if err := m.saveMeta(ctx, id, mt); err != nil {
		return err
	}
	m.refresh(ctx, id)
	m.changed()
	return nil
}

// Disable turns a plugin off and removes its actions; its settings and secrets stay.
func (m *Manager) Disable(ctx context.Context, id string) error {
	if _, err := m.get(id); err != nil {
		return err
	}
	mt := m.loadMeta(ctx, id)
	mt.Enabled = false
	if err := m.saveMeta(ctx, id, mt); err != nil {
		return err
	}
	m.refresh(ctx, id)
	m.changed()
	return nil
}

// Enabled lists the ids of the plugins whose actions are registered.
func (m *Manager) Enabled(ctx context.Context) []string {
	var out []string
	for _, s := range m.List(ctx) {
		if s.Enabled {
			out = append(out, s.ID)
		}
	}
	return out
}

// --- switches for MCP and the command line ---

const (
	ChannelMCP = "mcp"
	ChannelCLI = "cli"
)

func globalKey(channel string) (string, error) {
	switch channel {
	case ChannelMCP:
		return actions.SettingPluginsMCP, nil
	case ChannelCLI:
		return actions.SettingPluginsCLI, nil
	}
	return "", fmt.Errorf("unknown channel %q", channel)
}

// GlobalOpen returns the global switches (default off).
func (m *Manager) GlobalOpen(ctx context.Context) (mcp, cli bool) {
	return m.globalOn(ctx, ChannelMCP), m.globalOn(ctx, ChannelCLI)
}

func (m *Manager) globalOn(ctx context.Context, channel string) bool {
	k, err := globalKey(channel)
	if err != nil || m.o.Core == nil {
		return false
	}
	return m.o.Core.Store.Setting(ctx, k, "false") == "true"
}

// SetGlobalOpen switches all plugins on or off for one channel (the plugin switches and the tokens still apply).
func (m *Manager) SetGlobalOpen(ctx context.Context, channel string, on bool) error {
	k, err := globalKey(channel)
	if err != nil {
		return err
	}
	if err := m.o.Core.Store.SetSetting(ctx, k, fmt.Sprint(on)); err != nil {
		return err
	}
	m.changed()
	return nil
}

// SetOpen opens or closes one plugin for MCP or the command line. Opening a dangerous plugin needs ackRisk.
func (m *Manager) SetOpen(ctx context.Context, id, channel string, on, ackRisk bool) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	if _, err := globalKey(channel); err != nil {
		return err
	}
	mt := m.loadMeta(ctx, id)
	if on {
		if di := m.dangerOf(e); di.Dangerous {
			if !ackRisk {
				return &NeedAckError{ID: id, Info: di}
			}
			mt.RiskAck = true
		}
	}
	if channel == ChannelMCP {
		mt.MCP = on
	} else {
		mt.CLI = on
	}
	if err := m.saveMeta(ctx, id, mt); err != nil {
		return err
	}
	m.changed()
	return nil
}

// ExternalGate decides whether an external caller (source "mcp" or "cli") may see and call an action of a plugin:
// the global switch for the channel, the switch of the plugin and the plugin being enabled all have to be on (the
// token's own scope is checked by the caller's Allow). It is the registry's external gate.
func (m *Manager) ExternalGate(source string, a actions.Action) error {
	if a.Plugin == "" {
		return nil
	}
	ctx := context.Background()
	channel, name := ChannelMCP, "MCP"
	if source == "cli" {
		channel, name = ChannelCLI, "the command line"
	}
	if !m.globalOn(ctx, channel) {
		return fmt.Errorf("plugins are not open to %s: the global switch for %s is off (the user turns it on in Settings > Plugins)", name, name)
	}
	mt := m.loadMeta(ctx, a.Plugin)
	if !mt.Enabled {
		return fmt.Errorf("the plugin %s is not enabled", a.Plugin)
	}
	if (channel == ChannelMCP && !mt.MCP) || (channel == ChannelCLI && !mt.CLI) {
		return fmt.Errorf("the plugin %s is not open to %s (the user opens it in its plugin settings)", a.Plugin, name)
	}
	if e, err := m.get(a.Plugin); err == nil && m.dangerOf(e).Dangerous && !mt.RiskAck {
		return fmt.Errorf("the plugin %s runs third-party code and the user has not confirmed that risk", a.Plugin)
	}
	return nil
}

// --- connection test ---

// TestResult is the answer of "test connection".
type TestResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	DurationMS int64  `json:"duration_ms"`
}

// TestConnection runs the plugin's healthcheck (a read-only request) with a profile's settings.
func (m *Manager) TestConnection(ctx context.Context, id, profile string) (TestResult, error) {
	e, err := m.get(id)
	if err != nil {
		return TestResult{}, err
	}
	if e.m.Healthcheck == nil {
		return TestResult{}, errors.New(i18n.Tr("这个插件没有提供连接测试"))
	}
	mt := m.loadMeta(ctx, id)
	if profile == "" {
		profile = mt.Default
	}
	if !contains(mt.Profiles, profile) {
		return TestResult{}, fmt.Errorf(i18n.Tr("没有配置档「%s」"), profile)
	}
	if miss := m.missing(ctx, e, profile); len(miss) > 0 {
		return TestResult{OK: false, Message: fmt.Sprintf(i18n.Tr("还没填写：%s"), strings.Join(miss, "、"))}, nil
	}
	start := time.Now()
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	hr, err := plugin.Healthcheck(cctx, e.m, m.compileEnv(e, mt), profile)
	msg := hr.Message
	if err != nil && msg == "" {
		msg = err.Error()
	}
	if err == nil && msg == "" && hr.OK {
		msg = i18n.Tr("连接正常")
	}
	return TestResult{OK: err == nil && hr.OK, Message: m.scrub(e, profile, msg), DurationMS: time.Since(start).Milliseconds()}, nil
}

// scrub hides the secrets of a profile in a text (a second line of defence after the engine's own).
func (m *Manager) scrub(e *entry, profile, text string) string {
	for _, s := range e.m.Settings {
		if s.Type != "secret" {
			continue
		}
		if v, ok, _ := (engineSources{m}).Secret(e.m.ID, profile, s.Key); ok && len(v) >= 4 {
			text = strings.ReplaceAll(text, v, "***")
		}
	}
	return text
}
