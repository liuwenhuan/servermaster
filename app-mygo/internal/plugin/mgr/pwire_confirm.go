package mgr

import (
	"context"
	"errors"
	"fmt"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
)

// Confirm is what the user confirmed in the interface: the tick of the risk box and the hash of the package they were
// shown (the SHA-256 of the whole package, which covers the hash of every executable in it). The manager checks both:
// a risky plugin needs Risk, and the content that is installed, enabled or opened must be the content that was shown.
type Confirm struct {
	Risk bool
	Hash string
}

// ErrConfirmMismatch is returned when the package is not the one the user confirmed (it changed in between).
var ErrConfirmMismatch = errors.New(i18n.Tr("插件内容与你确认时看到的不一致，已拒绝；请重新导入并确认"))

// PackageHash is the hash of the installed package of a plugin ("" for built-in plugins and unknown ids).
func (m *Manager) PackageHash(id string) string {
	e, err := m.get(id)
	if err != nil || e.inst == nil {
		return ""
	}
	return e.inst.Hash
}

// checkHash compares the confirmed hash with the real one. A risky plugin must come with the hash; for others it is
// checked when given.
func checkHash(real, shown string, danger bool) error {
	if shown == "" && !danger {
		return nil
	}
	if shown == "" || shown != real {
		return ErrConfirmMismatch
	}
	return nil
}

// InstallConfirmed is Install with the user's confirmation: the risk tick and the hash they saw. Without the tick a
// risky plugin gives *NeedAckError (the candidate stays open so that the user can tick and try again); a hash that is not the candidate's gives ErrConfirmMismatch. On any other outcome the candidate is closed.
func (m *Manager) InstallConfirmed(ctx context.Context, c *pkg.Candidate, cf Confirm) (Summary, error) {
	if c == nil || c.Manifest == nil {
		return Summary{}, errors.New("no plugin to install")
	}
	if c.Review.Danger && !cf.Risk {
		return Summary{}, &NeedAckError{ID: c.Manifest.ID, Info: DangerInfo{Dangerous: true, Reasons: c.Review.Reasons, Sources: c.Review.ThirdPartySources}}
	}
	if err := checkHash(c.Hash, cf.Hash, c.Review.Danger); err != nil {
		c.Close()
		return Summary{}, err
	}
	return m.Install(ctx, c, cf.Risk)
}

// UpdateConfirmed is Update with the user's confirmation (see InstallConfirmed).
func (m *Manager) UpdateConfirmed(ctx context.Context, c *pkg.Candidate, cf Confirm) (Summary, error) {
	if c == nil || c.Manifest == nil {
		return Summary{}, errors.New("no plugin to install")
	}
	if c.Review.Danger && !cf.Risk {
		return Summary{}, &NeedAckError{ID: c.Manifest.ID, Info: DangerInfo{Dangerous: true, Reasons: c.Review.Reasons, Sources: c.Review.ThirdPartySources}}
	}
	if err := checkHash(c.Hash, cf.Hash, c.Review.Danger); err != nil {
		c.Close()
		return Summary{}, err
	}
	return m.Update(ctx, c, cf.Risk)
}

func (m *Manager) checkInstalled(id string, cf Confirm) error {
	e, err := m.get(id)
	if err != nil {
		return err
	}
	di := m.dangerOf(e)
	if !di.Dangerous {
		return nil
	}
	if !cf.Risk {
		return &NeedAckError{ID: id, Info: di}
	}
	if cf.Hash == "" || cf.Hash != m.PackageHash(id) {
		return fmt.Errorf("%w: %s", ErrConfirmMismatch, id)
	}
	return nil
}

// EnableConfirmed is Enable with the user's confirmation: for a risky plugin the tick and the hash of the installed package.
func (m *Manager) EnableConfirmed(ctx context.Context, id string, cf Confirm) error {
	if err := m.checkInstalled(id, cf); err != nil {
		return err
	}
	return m.Enable(ctx, id, cf.Risk)
}

// SetOpenConfirmed is SetOpen with the user's confirmation (only opening a risky plugin needs it).
func (m *Manager) SetOpenConfirmed(ctx context.Context, id, channel string, on bool, cf Confirm) error {
	if on {
		if err := m.checkInstalled(id, cf); err != nil {
			return err
		}
	}
	return m.SetOpen(ctx, id, channel, on, cf.Risk)
}
