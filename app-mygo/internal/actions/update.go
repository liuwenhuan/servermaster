package actions

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/updates"
)

// Updates of ServerMaster itself (internal/updates, spec/design/auto-update.md). Checking is read-only. Installing
// replaces the app's own code, so it is high risk and asked every time, whatever the auto-approval settings say;
// update.auto_install, which installs without asking, is the user's choice on the settings page only.

// UpdateService is the updater the actions use; tests replace it.
var UpdateService = func() *updates.Service { return updates.Default }

// relaunchDelay lets the result of app.update_install reach its caller before the app restarts.
var relaunchDelay = 3 * time.Second

func init() {
	register(updateActions)
	RegisterSetting(Setting{Key: updates.KeyAutoCheck, Label: i18n.Tr("自动检查更新"), Type: Bool, Default: "true", AIWritable: true,
		Desc: "Check for a new version of ServerMaster once a day in the background (reads a small manifest from the release server through the app's proxy setting; installs nothing by itself)."})
	// Installing without asking runs new code: the user turns it on, never the assistant.
	RegisterSetting(Setting{Key: updates.KeyAutoInstall, Label: i18n.Tr("自动下载并安装更新"), Type: Bool, Default: "false", AIWritable: false,
		Desc: "Download and install new versions found by the background check without asking; they run at the next start. Not changeable by the assistant: it installs code."})
	RegisterNotOpen(updates.KeySkipped, "internal state: the version the user chose to skip in the update window")
	RegisterNotOpen(updates.KeyLastCheck, "internal state: when the updater last checked")
}

func updateActions() []Action {
	return []Action{
		{
			Domain: "app", Op: "update_check",
			Summary: "Check whether a newer version of ServerMaster is published: returns the running and the latest version, the release notes (shortened), whether this installation can update itself and, if not, why and where to download the package. Installs nothing.",
			Risk:    risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("检查 ServerMaster 是否有新版本")
			},
			Covers: []string{"updates:check"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				st, err := UpdateService().Check(ctx)
				if err != nil && st.Current == "" {
					return Result{}, err
				}
				return Result{Summary: updateSummary(st), Data: updateView(st)}, nil
			},
		},
		{
			Domain: "app", Op: "update_install",
			Summary: "Download and install the newer version of ServerMaster that app.update_check found (its signature is verified), then restart the app into it unless restart is false. Only installations that can update themselves; the user is asked every time.",
			Params: []Param{
				{Name: "version", Type: String, Desc: "The version app.update_check reported as latest; the call fails if another version is available.", Required: true},
				{Name: "restart", Type: Bool, Desc: "Restart the app a few seconds after installing (default true); false runs the new version at the next start.", Default: true},
			},
			Risk: risk.High,
			Describe: func(a Args) string {
				if b, ok := a["restart"].(bool); ok && !b {
					return fmt.Sprintf(i18n.Tr("下载并安装 ServerMaster %s，下次启动时生效"), a.Str("version"))
				}
				return fmt.Sprintf(i18n.Tr("下载并安装 ServerMaster %s，安装后重启"), a.Str("version"))
			},
			// Never covered by an auto-approval setting or a conversation's approval level.
			Prepare: func(_ context.Context, _ *Env, a Args) (*Prepared, error) {
				return &Prepared{Level: risk.High, Preview: &Preview{Kind: "update", AlwaysAsk: true}}, nil
			},
			Covers: []string{"updates:install"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				svc := UpdateService()
				st, err := svc.Install(ctx, a.Str("version"))
				if err != nil {
					return Result{}, err
				}
				restart := true
				if b, ok := a["restart"].(bool); ok {
					restart = b
				}
				if restart {
					time.AfterFunc(relaunchDelay, svc.Relaunch)
					return Result{Summary: fmt.Sprintf(i18n.Tr("已安装 %s，ServerMaster 将在几秒后重启"), st.Ready), Data: updateView(st)}, nil
				}
				return Result{Summary: fmt.Sprintf(i18n.Tr("已安装 %s，下次启动时生效"), st.Ready), Data: updateView(st)}, nil
			},
		},
	}
}

// notesMax is how much of the release notes a result carries.
const notesMax = 1500

func updateView(st updates.Status) map[string]any {
	d := map[string]any{
		"current":         st.Current,
		"update":          st.Available(),
		"can_self_update": st.CanSelfUpdate,
	}
	if st.Latest != "" {
		d["latest"] = st.Latest
		notes := st.Notes
		if utf8.RuneCountInString(notes) > notesMax {
			notes = string([]rune(notes)[:notesMax]) + "…"
		}
		d["notes"] = notes
		if !st.Date.IsZero() {
			d["date"] = st.Date.Format(time.DateOnly)
		}
	}
	if st.Reason != "" {
		d["reason"] = st.Reason
		d["reason_text"] = st.ReasonText()
	}
	if st.Download != "" {
		d["download"] = st.Download
	}
	if st.Skipped != "" {
		d["skipped"] = st.Skipped
	}
	if st.Ready != "" {
		d["installed_pending_restart"] = st.Ready
	}
	if !st.CheckedAt.IsZero() {
		d["checked_at"] = st.CheckedAt.Format(time.RFC3339)
	}
	if st.Error != "" {
		d["error"] = st.Error
	}
	return d
}

func updateSummary(st updates.Status) string {
	switch {
	case st.Error != "":
		return st.Error
	case st.Reason == updates.ReasonNotConfigured || st.Reason == updates.ReasonDev:
		return fmt.Sprintf(i18n.Tr("当前版本 %s。"), st.Current) + st.ReasonText()
	case st.Ready != "":
		return fmt.Sprintf(i18n.Tr("%s 已安装，重启后生效"), st.Ready)
	case !st.Available():
		return fmt.Sprintf(i18n.Tr("ServerMaster %s 已是最新版本"), st.Current)
	case st.CanSelfUpdate:
		return fmt.Sprintf(i18n.Tr("有新版本 %s（当前 %s），可以直接安装"), st.Latest, st.Current)
	default:
		return fmt.Sprintf(i18n.Tr("有新版本 %s（当前 %s）。"), st.Latest, st.Current) + st.ReasonText() + " " + st.Download
	}
}
