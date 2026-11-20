package actions

import "github.com/vpsmaster/app-mygo/internal/i18n"

// KeyTermKeep is the setting that opens new terminal tabs inside a tmux session on the server, so what runs in them
// survives a dropped connection (the tab reconnects either way; with it on it attaches to the same session again).
const KeyTermKeep = "term.keep_session"

func init() {
	RegisterSetting(Setting{Key: KeyTermKeep, Label: i18n.Tr("断线后保持终端会话（tmux）"),
		Desc: "Whether new terminal tabs run inside a tmux session on the server (one per tab, ended when the tab is closed), so commands, editors and their output survive a dropped connection: the tab reconnects by itself for five minutes in any case, and with this on it attaches to the same session again instead of starting a new shell. A server without tmux gets the plain shell; Windows servers are not affected. While on, the assistant cannot type commands into those terminals, and tmux takes over scrolling and selecting text. Off by default.",
		Type: Bool, Default: "false", AIWritable: true})
}
