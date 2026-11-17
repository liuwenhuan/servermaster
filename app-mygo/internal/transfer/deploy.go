package transfer

import (
	"context"
	"fmt"
	"time"
)

// DeployOptions control Deploy.
type DeployOptions struct {
	Type       string // a ConfigTypes name; "" or "none" uploads without validating
	Root       bool
	Restart    bool // Windows only: restart the service after installing (sshd: Restart-Service, iis: iisreset); off by default
	WantSHA256 string
	Progress   func(Progress)
	Uploader   Uploader
	Now        func() time.Time
}

// DeployResult says what happened to the configuration.
type DeployResult struct {
	Path, BackupPath, Type string
	Validated              bool // false: the type is unknown, nothing was checked
	ValidateOutput         string
	Replaced               bool
	Reloaded               bool
	RolledBack             bool
	// Status is "ok", "unvalidated" (installed without a check), "validate_failed" or "reload_failed". The last two
	// are not errors: the old configuration is back (RolledBack) and ValidateOutput says why.
	Status string
	Method string
}

// Deploy installs a configuration safely: upload under a temporary name, back up the old file, validate with the
// type's checker, replace atomically, reload the service, and put the old file back (and reload again) if the
// validation or the reload fails. The install sequence runs as one script on the server.
func Deploy(ctx context.Context, rem Remote, src Source, dst string, o DeployOptions) (DeployResult, error) {
	ct, known := lookupConfigType(o.Type)
	if rem.Windows() {
		wt, ok := wfiLookupType(o.Type)
		ct, known = ConfigType{Name: wt.Name, Validate: wt.Validate}, ok
		if o.Restart {
			ct.Reload = wt.Restart
		}
	}
	if o.Type != "" && o.Type != "none" && !known {
		return DeployResult{}, fmt.Errorf("unknown configuration type %q", o.Type)
	}
	st, err := stage(ctx, rem, src, dst, stageOptions{overwrite: true, root: o.Root, want: o.WantSHA256, progress: o.Progress, uploader: o.Uploader})
	if err != nil {
		return DeployResult{}, err
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	f := finalizeSpec{Tmp: st.Tmp, Dst: dst, Want: st.SHA, Overwrite: true, Backup: true, Stamp: now().Format("20060102-150405")}
	if known && rem.Windows() {
		f.Admin = true // both Windows types live in system directories
	}
	if known {
		f.Mode, f.Reload = ct.Mode, ct.Reload
		if ct.InPlace {
			f.PostCheck = ct.Validate
		} else {
			f.PreCheck = ct.Validate
		}
	}
	out, err := finalize(ctx, rem, f, o.Root)
	if err != nil {
		st.cleanup(rem, o.Root)
		return DeployResult{}, err
	}
	res := DeployResult{Path: dst, BackupPath: out.Backup, Type: o.Type, Validated: known && out.Validated, ValidateOutput: out.Output,
		Replaced: out.Replaced && !out.RolledBack, Reloaded: out.Reloaded, RolledBack: out.RolledBack, Method: st.Method}
	switch {
	case out.ValidateFailed:
		res.Status = "validate_failed"
	case out.ReloadFailed:
		res.Status = "reload_failed"
	case !known:
		res.Status = "unvalidated"
	default:
		res.Status = "ok"
	}
	if (out.ValidateFailed || out.ReloadFailed) && out.Replaced && !out.RolledBack {
		return res, fmt.Errorf("the new configuration was rejected and could not be rolled back; the old file is at %s", out.Backup)
	}
	return res, nil
}
