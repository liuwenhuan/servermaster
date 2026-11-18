package actions

import "github.com/vpsmaster/app-mygo/internal/i18n"

// The window's two modes (设置 › 外观 › 管理模式): in 查看 only reads are possible, in 管理 everything is.
const (
	KeyDefaultMode = "ui.default_mode"     // "manage" (the default) or "view": the mode the app starts in
	KeyModeHint    = "ui.mode_hint_shown"  // "true" once the first switch told the user about the password
	ManagePwSecret = "app:manage_password" // the keychain item holding the management password
	ModeManage     = "manage"              //
	ModeView       = "view"                //
)

func init() {
	RegisterSetting(Setting{Key: KeyDefaultMode, Label: i18n.Tr("启动时的模式"),
		Desc: "Which mode the app window starts in: manage (everything allowed) or view (only looking at the servers; no commands, terminals, assistant, tests, edits). Only the user can change it.",
		Type: Enum, Enum: []string{ModeManage, ModeView}, Default: ModeManage, AIWritable: false})
	RegisterNotOpen(KeyModeHint, "whether the first switch to manage mode already told the user about the management password (a one-time notice)")
}
