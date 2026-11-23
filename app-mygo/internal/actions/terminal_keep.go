package actions

import "github.com/vpsmaster/app-mygo/internal/i18n"

// KeyTermKeep is the setting that opens new terminal tabs inside a tmux session on the server, so what runs in them
// survives a dropped connection (the tab reconnects either way; with it on it attaches to the same session again).
const KeyTermKeep = "term.keep_session"

// KeyTermTmuxInstall installs tmux on a server that lacks it when a kept terminal opens there (with root or sudo).
const KeyTermTmuxInstall = "term.tmux_install"

// KeyTermKeepOnClose leaves a kept terminal's tmux session on the server when its tab is closed; the next terminal of
// the server takes it over, and typing exit in it is what ends it.
const KeyTermKeepOnClose = "term.keep_on_close"

func init() {
	RegisterSetting(Setting{Key: KeyTermKeep, Label: i18n.Tr("断线后保持终端会话（tmux）"),
		Desc: "Whether new terminal tabs run inside a tmux session on the server (one per tab, ended when the tab is closed unless term.keep_on_close is on), so commands, editors and their output survive a dropped connection: the tab reconnects by itself for five minutes in any case, and with this on it attaches to the same session again instead of starting a new shell. A server without tmux gets the plain shell (or installs it first, with term.tmux_install); Windows servers are not affected. While on, tmux takes over scrolling and selecting text; terminal.run still works there (a command keeps running in tmux across a dropped connection and is followed on once the tab reconnects). Off by default.",
		Type: Bool, Default: "false", AIWritable: true})
	RegisterSetting(Setting{Key: KeyTermTmuxInstall, Label: i18n.Tr("自动安装 tmux"),
		Desc: "Whether a kept terminal (term.keep_session) opened on a server without tmux installs it first with the server's package manager (apt, dnf, yum, apk, pacman or zypper), as root or through sudo, visibly in that terminal after the terminal asked the user to confirm (nothing is installed until they answer y; Ctrl+C or any other answer opens the plain shell); sudo may then ask for the password there. Without it such a server gets the plain shell. Off by default. Not writable by the assistant: it installs software as root on the servers.",
		Type: Bool, Default: "false", AIWritable: false})
	RegisterSetting(Setting{Key: KeyTermKeepOnClose, Label: i18n.Tr("关闭标签页仍保持 tmux 连接"),
		Desc: "Whether closing a kept terminal's tab (or quitting the app) leaves its tmux session running on the server instead of ending it: the next terminal opened on that server takes the session over, with what ran in it, and only typing exit in the session ends it. Off by default.",
		Type: Bool, Default: "false", AIWritable: true})
}
