package core

import (
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// keepInstallPrompt is what a kept terminal on a server without tmux shows before it installs tmux, and waits for the
// answer to. The server's terminal cannot tell this program's language, so every text is in English and, unless the
// interface is English, in the interface's language after it.
func keepInstallPrompt() *sshx.KeepInstall {
	why := i18n.Both("[ServerMaster] 这台服务器上没有 tmux。你开启了「断线后保持终端会话」和「自动安装 tmux」，现在准备自动安装 tmux。")
	how := i18n.Both("[ServerMaster] 需要你确认后才会安装（可能还要输入 sudo 密码）；输入 n 或按 Ctrl+C 则不安装，本次打开普通终端。")
	var ask []string
	for i := range why {
		ask = append(ask, why[i], how[i])
	}
	return &sshx.KeepInstall{
		Ask:        ask,
		Question:   strings.Join(i18n.Both("现在安装 tmux 吗？"), " / "),
		Installing: strings.Join(i18n.Both("[ServerMaster] 正在安装 tmux（Ctrl+C 跳过）…"), " / "),
		Declined:   strings.Join(i18n.Both("[ServerMaster] 已跳过安装 tmux，本次使用普通终端。"), " / "),
	}
}
