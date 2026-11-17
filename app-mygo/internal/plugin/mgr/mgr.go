// Package mgr is the plugin manager: it finds the built-in and installed plugins, keeps their state (enabled,
// profiles, switches for MCP and the command line), registers the actions of the enabled ones in the action registry,
// reads their settings and secrets for the engine, and implements the backup of plugins.
//
// What lives where:
//   - the package of a plugin: <UserConfigDir>/servermaster/plugins/<id>/ (pkg.Store); built-in plugins are embedded;
//   - the state of a plugin: setting "pluginmeta.<id>" (JSON: enabled, MCP and CLI switches, profiles, default);
//   - non-secret settings: "plugin.<id>.<profile>.<key>"; secrets: keychain "plugin:<id>:<profile>:<key>";
//   - the global MCP / CLI switches: "plugins.mcp_open", "plugins.cli_open" (default off).
//
// None of this is reachable by the assistant, MCP or the CLI: the keys are refused by settings.set and there are no
// actions for it (see actions/plugin.go). The interface for the settings page is in spec/design/plugins-contract.md.
package mgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/builtin"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
)

// Status is the base state of a plugin.
type Status string

const (
	StatusUnconfigured Status = "unconfigured" // not enabled and required settings are missing
	StatusDisabled     Status = "disabled"
	StatusEnabled      Status = "enabled"
)

// Sources of a plugin (Summary.Source).
const (
	SourceBuiltin = "builtin"
	SourceZip     = "zip"
	SourceGit     = "git"
	SourceAI      = "ai"
	SourceDir     = "dir"
)

// DefaultProfile is the name of the profile every plugin starts with.
const DefaultProfile = "default"

// Options configure a Manager.
type Options struct {
	Core     *core.Core
	Registry *actions.Registry
	// Store is the package store (tests give their own); nil makes one on Dir.
	Store *pkg.Store
	// Dir is where installed plugins live; empty means <UserConfigDir>/servermaster/plugins.
	Dir string
	// Builtin holds the official plugins (<id>/plugin.yaml …); nil uses the embedded ones.
	Builtin fs.FS
	// Proc runs process plugins; Net is the HTTP engine's network setup (the app's proxy).
	Proc plugin.ProcRunner
	Net  plugin.NetOptions
	// Tr translates plugin texts (nil: i18n.Tr).
	Tr func(string) string
	// OnChange is called after anything changed that the interface or the assistant shows.
	OnChange func()
}

// Manager is the plugin manager.
type Manager struct {
	o   Options
	pk  *pkg.Store
	mu  sync.Mutex
	ent map[string]*entry
	upd map[string]string // plugin id -> version available
}

type entry struct {
	m       *plugin.Manifest
	fsys    fs.FS // the files of the plugin (for the readme, icon)
	dir     string
	builtin bool
	inst    *pkg.Installed
	readme  string
	broken  string
	lim     *plugin.RateLimiter
}

// meta is the stored state of one plugin.
type meta struct {
	Enabled  bool     `json:"enabled,omitempty"`
	MCP      bool     `json:"mcp,omitempty"`
	CLI      bool     `json:"cli,omitempty"`
	RiskAck  bool     `json:"risk_ack,omitempty"`
	Pending  bool     `json:"pending,omitempty"` // installed by the user and not enabled yet (survives restarts)
	Profiles []string `json:"profiles,omitempty"`
	Default  string   `json:"default,omitempty"`
}

const (
	metaPrefix     = "pluginmeta."
	settingPrefix  = "plugin."
	secretPrefix   = "plugin:"
	maxProfileName = 32
)

// New makes a manager. Call Load to find the plugins and register the enabled ones.
func New(o Options) *Manager {
	if o.Tr == nil {
		o.Tr = i18n.Tr
	}
	if o.Builtin == nil {
		o.Builtin = builtin.FS
	}
	m := &Manager{o: o, ent: map[string]*entry{}, upd: map[string]string{}}
	if o.Store != nil {
		m.pk = o.Store
	} else {
		m.pk = &pkg.Store{Root: o.Dir}
	}
	if m.pk.Builtin == nil {
		m.pk.Builtin = m.isBuiltinID
	}
	return m
}

// PackageStore is the package store (the settings page imports through it).
func (m *Manager) PackageStore() *pkg.Store { return m.pk }

func (m *Manager) isBuiltinID(id string) bool {
	for _, r := range plugin.ReservedIDs {
		if r == id {
			return true
		}
	}
	if _, err := fs.Stat(m.o.Builtin, id+"/plugin.yaml"); err == nil {
		return true
	}
	return false
}

func (m *Manager) changed() {
	if m.o.OnChange != nil {
		m.o.OnChange()
	}
}

// --- finding the plugins ---

// Load finds the built-in and the installed plugins and registers the actions of the enabled, configured ones. It
// also puts the gate for external callers on the registry.
func (m *Manager) Load(ctx context.Context) error {
	if m.o.Registry != nil {
		m.o.Registry.SetExternalGate(m.ExternalGate)
	}
	if err := m.rescan(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	ids := make([]string, 0, len(m.ent))
	for id := range m.ent {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	sort.Strings(ids)
	for _, id := range ids {
		m.refresh(ctx, id)
	}
	m.changed()
	return nil
}

func (m *Manager) rescan(ctx context.Context) error {
	found := map[string]*entry{}
	ents, _ := fs.ReadDir(m.o.Builtin, ".")
	for _, d := range ents {
		if !d.IsDir() {
			continue
		}
		sub, err := fs.Sub(m.o.Builtin, d.Name())
		if err != nil {
			continue
		}
		data, err := fs.ReadFile(sub, "plugin.yaml")
		if err != nil {
			continue
		}
		e := &entry{fsys: sub, builtin: true}
		e.load(data)
		if e.m == nil {
			e.m = &plugin.Manifest{ID: d.Name(), Name: d.Name()}
		}
		found[e.m.ID] = e
	}
	list, _ := m.pk.List()
	for _, in := range list {
		if _, dup := found[in.ID]; dup {
			continue // a package cannot replace an official plugin
		}
		dir := m.pk.Dir(in.ID)
		data, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
		e := &entry{fsys: os.DirFS(dir), dir: dir, inst: in}
		if err != nil {
			e.broken = err.Error()
			e.m = &plugin.Manifest{ID: in.ID, Name: in.ID, Version: in.Version}
		} else {
			e.load(data)
		}
		found[in.ID] = e
	}
	m.mu.Lock()
	for id, old := range m.ent {
		if n, ok := found[id]; ok && old.lim != nil {
			n.lim = old.lim
		}
	}
	m.ent = found
	m.mu.Unlock()
	return nil
}

func (e *entry) load(data []byte) {
	mf, err := plugin.Parse(data)
	if err != nil {
		e.broken = err.Error()
		return
	}
	if fs := plugin.Validate(mf); plugin.HasErrors(fs) {
		e.broken = findingsText(fs)
	}
	e.m = mf
	if b, err := fs.ReadFile(e.fsys, "README.md"); err == nil {
		e.readme = string(b)
	}
}

func findingsText(fs []plugin.Finding) string {
	var parts []string
	for _, f := range fs {
		if f.Severity == plugin.SevError {
			parts = append(parts, f.String())
			if len(parts) >= 3 {
				break
			}
		}
	}
	return strings.Join(parts, "; ")
}

func (m *Manager) get(id string) (*entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.ent[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoPlugin, id)
	}
	return e, nil
}

// ErrNoPlugin is returned for an unknown plugin id.
var ErrNoPlugin = errors.New("no such plugin")

// --- state ---

func (m *Manager) loadMeta(ctx context.Context, id string) meta {
	var mt meta
	if m.o.Core != nil {
		_ = json.Unmarshal([]byte(m.o.Core.Store.Setting(ctx, metaPrefix+id, "")), &mt)
	}
	if len(mt.Profiles) == 0 {
		mt.Profiles = []string{DefaultProfile}
	}
	if mt.Default == "" || !contains(mt.Profiles, mt.Default) {
		mt.Default = mt.Profiles[0]
	}
	return mt
}

func (m *Manager) saveMeta(ctx context.Context, id string, mt meta) error {
	b, _ := json.Marshal(mt)
	return m.o.Core.Store.SetSetting(ctx, metaPrefix+id, string(b))
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// --- listing ---

// Summary is one plugin in the list of the plugins page.
type Summary struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Version        string   `json:"version"`
	Description    string   `json:"description"`
	Author         string   `json:"author,omitempty"`
	Homepage       string   `json:"homepage,omitempty"`
	License        string   `json:"license,omitempty"`
	Source         string   `json:"source"`
	SourceDetail   string   `json:"source_detail,omitempty"`
	Official       bool     `json:"official"`
	Status         Status   `json:"status"`
	Enabled        bool     `json:"enabled"`
	Dangerous      bool     `json:"dangerous"`
	DangerReasons  []string `json:"danger_reasons,omitempty"`
	Profiles       []string `json:"profiles"`
	DefaultProfile string   `json:"default_profile"`
	MCPOpen        bool     `json:"mcp_open"`
	CLIOpen        bool     `json:"cli_open"`
	RiskAcked      bool     `json:"risk_acked"`
	Hash           string   `json:"hash,omitempty"`    // SHA-256 of the installed package (what a risk confirmation is bound to)
	Pending        bool     `json:"pending,omitempty"` // freshly installed, not enabled yet
	UpdateVersion  string   `json:"update_version,omitempty"`
	Missing        []string `json:"missing,omitempty"` // required settings of the default profile that are not set
	Actions        int      `json:"actions"`
	Broken         string   `json:"broken,omitempty"` // the manifest does not pass the checks: it cannot be enabled
}

func (m *Manager) sourceOf(e *entry) (src, detail string) {
	switch {
	case e.builtin:
		return SourceBuiltin, ""
	case e.inst == nil:
		return SourceDir, ""
	}
	o := e.inst.Origin
	switch o.Kind {
	case pkg.OriginGit:
		return SourceGit, o.Describe()
	case pkg.OriginDraft:
		return SourceAI, o.Describe()
	case pkg.OriginArchive:
		return SourceZip, o.Describe()
	}
	return SourceDir, o.Describe()
}

func (m *Manager) summary(ctx context.Context, e *entry) Summary {
	mt := m.loadMeta(ctx, e.m.ID)
	src, detail := m.sourceOf(e)
	di := m.dangerOf(e)
	s := Summary{ID: e.m.ID, Name: e.m.Name, Version: e.m.Version, Description: e.m.Description, Author: e.m.Author,
		Homepage: e.m.Homepage, License: e.m.License, Source: src, SourceDetail: detail, Official: e.builtin,
		Enabled: mt.Enabled, Dangerous: di.Dangerous, DangerReasons: di.Reasons, Profiles: mt.Profiles, DefaultProfile: mt.Default,
		MCPOpen: mt.MCP, CLIOpen: mt.CLI, RiskAcked: mt.RiskAck, Hash: e.hash(), Pending: mt.Pending && !mt.Enabled, Actions: len(e.m.Actions), Broken: e.broken}
	if e.m.Name == "" {
		s.Name = e.m.ID
	}
	m.mu.Lock()
	s.UpdateVersion = m.upd[e.m.ID]
	m.mu.Unlock()
	if e.broken == "" {
		s.Missing = m.missing(ctx, e, mt.Default)
	}
	switch {
	case mt.Enabled:
		s.Status = StatusEnabled
	case len(s.Missing) > 0 || e.broken != "":
		s.Status = StatusUnconfigured
	default:
		s.Status = StatusDisabled
	}
	return s
}

// List returns every plugin, official ones first, then by name.
func (m *Manager) List(ctx context.Context) []Summary {
	m.mu.Lock()
	es := make([]*entry, 0, len(m.ent))
	for _, e := range m.ent {
		es = append(es, e)
	}
	m.mu.Unlock()
	out := make([]Summary, 0, len(es))
	for _, e := range es {
		out = append(out, m.summary(ctx, e))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Official != out[j].Official {
			return out[i].Official
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Field is one setting of a plugin as the settings form shows it.
type Field struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Type     string   `json:"type"` // string | secret | bool | int | choice
	Required bool     `json:"required"`
	Default  string   `json:"default,omitempty"`
	Choices  []string `json:"choices,omitempty"`
	Help     string   `json:"help,omitempty"` // Markdown: the deployment instructions
}

// ProfileView is one profile with its current values; secrets are never returned, only whether they are saved.
type ProfileView struct {
	Name        string            `json:"name"`
	Default     bool              `json:"default"`
	Values      map[string]string `json:"values"`
	SecretSaved map[string]bool   `json:"secret_saved"`
	Missing     []string          `json:"missing,omitempty"`
}

// ActionView is one action of a plugin.
type ActionView struct {
	Name     string   `json:"name"` // id.name
	Summary  string   `json:"summary"`
	Describe string   `json:"describe,omitempty"`
	Risk     string   `json:"risk"`
	Process  bool     `json:"process,omitempty"`
	Params   []string `json:"params,omitempty"`
}

// Detail is the page of one plugin.
type Detail struct {
	Summary
	Fields            []Field          `json:"fields"`
	ProfileViews      []ProfileView    `json:"profile_views"`
	Network           []string         `json:"network,omitempty"`
	Secrets           []string         `json:"secrets,omitempty"`
	Process           bool             `json:"process,omitempty"`
	ThirdPartySources []string         `json:"third_party_sources,omitempty"`
	MultiProfile      bool             `json:"multi_profile"`
	ActionViews       []ActionView     `json:"action_views"`
	Findings          []plugin.Finding `json:"findings,omitempty"`
	Readme            string           `json:"readme,omitempty"`
	CanRollback       bool             `json:"can_rollback"`
	Healthcheck       bool             `json:"healthcheck"` // the plugin has a connection test
}

// Detail returns everything the page of one plugin shows.
func (m *Manager) Detail(ctx context.Context, id string) (*Detail, error) {
	e, err := m.get(id)
	if err != nil {
		return nil, err
	}
	mt := m.loadMeta(ctx, id)
	d := &Detail{Summary: m.summary(ctx, e), Readme: e.readme, MultiProfile: e.m.Profiles != "single",
		Network: e.m.Permissions.Network, Secrets: e.m.Permissions.Secrets, Process: plugin.HasProcess(e.m),
		ThirdPartySources: e.m.ThirdPartySources, Healthcheck: e.m.Healthcheck != nil}
	if e.inst != nil {
		d.CanRollback = e.inst.HasPrev
	}
	if e.broken == "" {
		d.Findings = plugin.Validate(e.m)
	}
	for _, s := range e.m.Settings {
		f := Field{Key: s.Key, Label: m.o.Tr(s.Label), Type: s.Type, Required: s.Required, Choices: s.Choices, Help: m.o.Tr(s.Help)}
		if s.Default != nil {
			f.Default = fmt.Sprint(s.Default)
		}
		d.Fields = append(d.Fields, f)
	}
	for _, p := range mt.Profiles {
		pv := ProfileView{Name: p, Default: p == mt.Default, Values: map[string]string{}, SecretSaved: map[string]bool{}, Missing: m.missing(ctx, e, p)}
		for _, s := range e.m.Settings {
			if s.Type == "secret" {
				pv.SecretSaved[s.Key] = m.hasSecret(id, p, s.Key)
				continue
			}
			pv.Values[s.Key] = m.settingString(ctx, e, p, s)
		}
		d.ProfileViews = append(d.ProfileViews, pv)
	}
	for i := range e.m.Actions {
		a := &e.m.Actions[i]
		av := ActionView{Name: e.m.ID + "." + a.Name, Summary: a.Summary, Describe: m.o.Tr(a.Describe), Risk: plugin.EffectiveRisk(a).String(), Process: a.Run == "process"}
		for _, p := range a.Params {
			av.Params = append(av.Params, p.Name)
		}
		d.ActionViews = append(d.ActionViews, av)
	}
	return d, nil
}

// SetUpdateAvailable records that a newer version of a plugin is known (the settings page shows "update").
func (m *Manager) SetUpdateAvailable(id, version string) {
	m.mu.Lock()
	if version == "" {
		delete(m.upd, id)
	} else {
		m.upd[id] = version
	}
	m.mu.Unlock()
	m.changed()
}

// Icon returns the icon file of a plugin (icon.svg or icon.png) with its type, or nil.
func (m *Manager) Icon(id string) (data []byte, mime string) {
	e, err := m.get(id)
	if err != nil || e.fsys == nil {
		return nil, ""
	}
	for name, mt := range map[string]string{"icon.svg": "image/svg+xml", "icon.png": "image/png"} {
		if b, err := fs.ReadFile(e.fsys, name); err == nil && len(b) <= 64<<10 {
			return b, mt
		}
	}
	return nil, ""
}

// Manifest returns the manifest text of a plugin ("view manifest").
func (m *Manager) Manifest(id string) (string, error) {
	e, err := m.get(id)
	if err != nil {
		return "", err
	}
	b, err := fs.ReadFile(e.fsys, "plugin.yaml")
	return string(b), err
}

func (e *entry) hash() string {
	if e.inst == nil {
		return ""
	}
	return e.inst.Hash
}
