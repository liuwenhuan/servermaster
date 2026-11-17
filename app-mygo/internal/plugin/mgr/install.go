package mgr

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
)

// Review is what the confirmation window of an import shows: the package review of the package store plus where it
// came from.
type Review struct {
	pkg.Review
	Origin     pkg.Origin `json:"origin"`
	OriginText string     `json:"origin_text"`
	Hash       string     `json:"hash"`
	Source     string     `json:"source"`
}

// Review describes a candidate (an archive, a git clone, a draft of the assistant) for the user's confirmation.
func (m *Manager) Review(c *pkg.Candidate) Review {
	src := map[pkg.OriginKind]string{pkg.OriginArchive: SourceZip, pkg.OriginGit: SourceGit, pkg.OriginDraft: SourceAI, pkg.OriginDir: SourceDir, pkg.OriginBuiltin: SourceBuiltin}[c.Origin.Kind]
	return Review{Review: c.Review, Origin: c.Origin, OriginText: c.Origin.Describe(), Hash: c.Hash, Source: src}
}

// CandidateFromDraft turns the files of a plugin the assistant wrote into a candidate (source: AI assistant). It
// writes nothing to the plugin folder; the candidate lives in a temporary directory until it is installed or closed.
func (m *Manager) CandidateFromDraft(files map[string]string) (*pkg.Candidate, error) {
	raw := make(map[string][]byte, len(files))
	for p, c := range files {
		raw[p] = []byte(c)
	}
	return m.pk.FromDraft(raw, pkg.Origin{Kind: pkg.OriginDraft})
}

// CandidateFromArchive checks an archive (zip or tar.gz) for import.
func (m *Manager) CandidateFromArchive(name string, data []byte) (*pkg.Candidate, error) {
	return m.pk.FromArchive(name, data)
}

// CandidateFromGit clones an https repository and checks it (the system git is used).
func (m *Manager) CandidateFromGit(ctx context.Context, url, ref string) (*pkg.Candidate, error) {
	return m.pk.FromGit(ctx, url, ref)
}

func (m *Manager) askError(c *pkg.Candidate, err error) error {
	switch {
	case errors.Is(err, pkg.ErrNeedDangerConfirm):
		info := DangerInfo{Dangerous: true, Reasons: c.Review.Reasons, Sources: c.Review.ThirdPartySources}
		return &NeedAckError{ID: c.Manifest.ID, Info: info}
	case errors.Is(err, pkg.ErrNeedReconfirm):
		return &NeedAckError{ID: c.Manifest.ID, Info: DangerInfo{Dangerous: c.Review.Danger, Reasons: c.Review.Reasons, Sources: c.Review.ThirdPartySources}, Reconfirm: true}
	}
	return err
}

// Install puts a checked candidate in the plugin folder: installed, not enabled. A dangerous plugin, and an update
// that asks for more permissions, need ackRisk. An enabled plugin that is updated stays enabled with its new actions
// (its MCP and command-line switches are closed when it asks for more permissions). The candidate is closed.
func (m *Manager) Install(ctx context.Context, c *pkg.Candidate, ackRisk bool) (Summary, error) {
	if c == nil || c.Manifest == nil {
		return Summary{}, errors.New("no plugin to install")
	}
	defer c.Close()
	id := c.Manifest.ID
	if m.isBuiltinID(id) {
		return Summary{}, fmt.Errorf("%w: %s", pkg.ErrBuiltin, id)
	}
	reconfirm := c.Review.Diff.NeedsReconfirm()
	if _, err := m.pk.Install(c, pkg.Confirm{Danger: ackRisk, PermissionIncrease: ackRisk}); err != nil {
		return Summary{}, m.askError(c, err)
	}
	if err := m.rescan(ctx); err != nil {
		return Summary{}, err
	}
	mt := m.loadMeta(ctx, id)
	if ackRisk && c.Review.Danger {
		mt.RiskAck = true
	}
	if !mt.Enabled && !c.Review.Installed {
		mt.Pending = true
	}
	if reconfirm {
		mt.MCP, mt.CLI = false, false
	}
	if err := m.saveMeta(ctx, id, mt); err != nil {
		return Summary{}, err
	}
	m.SetUpdateAvailable(id, "")
	m.refresh(ctx, id)
	m.changed()
	e, err := m.get(id)
	if err != nil {
		return Summary{}, err
	}
	return m.summary(ctx, e), nil
}

// Update installs a new version of an installed plugin.
func (m *Manager) Update(ctx context.Context, c *pkg.Candidate, ackRisk bool) (Summary, error) {
	if c == nil || c.Manifest == nil {
		return Summary{}, errors.New("no plugin to install")
	}
	if e, err := m.get(c.Manifest.ID); err != nil || e.builtin {
		c.Close()
		return Summary{}, fmt.Errorf(i18n.Tr("插件「%s」还没有安装"), c.Manifest.ID)
	}
	return m.Install(ctx, c, ackRisk)
}

// Rollback goes back to the previous version of an installed plugin (and forward again when called twice).
func (m *Manager) Rollback(ctx context.Context, id string) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	if e.builtin {
		return errors.New(i18n.Tr("官方插件随应用更新，不能回滚"))
	}
	if _, err := m.pk.Rollback(id); err != nil {
		return err
	}
	if err := m.rescan(ctx); err != nil {
		return err
	}
	m.refresh(ctx, id)
	m.changed()
	return nil
}

// Delete removes an installed plugin with its settings, secrets and state. An official plugin cannot be deleted
// (turn it off).
func (m *Manager) Delete(ctx context.Context, id string) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	if e.builtin {
		return errors.New(i18n.Tr("官方插件不能删除，只能停用"))
	}
	mt := m.loadMeta(ctx, id)
	if m.o.Registry != nil {
		m.o.Registry.UnregisterPlugin(id)
	}
	for _, p := range mt.Profiles {
		m.moveProfile(ctx, e, p, "")
	}
	if all, err := m.o.Core.Store.Settings(ctx); err == nil { // anything left of a profile that no longer exists
		for k := range all {
			if strings.HasPrefix(k, settingPrefix+id+".") {
				_ = m.o.Core.Store.DeleteSetting(ctx, k)
			}
		}
	}
	_ = m.o.Core.Store.DeleteSetting(ctx, metaPrefix+id)
	if err := m.pk.Uninstall(id, true); err != nil {
		return err
	}
	if err := m.rescan(ctx); err != nil {
		return err
	}
	m.changed()
	return nil
}

// ExportPlugin returns the plugin as a zip: the plugin itself, no settings and no secrets.
func (m *Manager) ExportPlugin(ctx context.Context, id string) ([]byte, error) {
	e, err := m.get(id)
	if err != nil {
		return nil, err
	}
	if e.builtin {
		return nil, errors.New(i18n.Tr("官方插件随应用发布，不需要导出"))
	}
	return m.pk.Export(id)
}
