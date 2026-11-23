package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

const (
	keyTermKeep        = actions.KeyTermKeep
	keyTermTmuxInstall = actions.KeyTermTmuxInstall
	keyTermKeepOnClose = actions.KeyTermKeepOnClose
)

// pageNetwork is 设置 › 网络: the proxy of the app's connections, then what a terminal does when its connection drops.
func (a *App) pageNetwork(c *ui.Context, tk *Tokens) {
	pageTitle(c, tk, tr("网络"), "")
	a.proxySection(c, tk)
	a.terminalSection(c, tk)
}

// terminalSection is the 终端 part of 设置 › 网络: what a terminal tab does when its connection drops.
func (a *App) terminalSection(c *ui.Context, tk *Tokens) {
	a.sectionTitle(c, tk, "终端", tr("网络中断（如换 Wi-Fi）后终端在 5 分钟内自动重连，屏幕内容保留"))
	a.block(c, tk, tr("断线重连"), nil, func() {
		a.termSwitch(c, tk, "termkeep", keyTermKeep, tr("断线后保持终端会话（tmux）"),
			tr("重连后接回服务器 tmux 里的原会话，运行中的命令不中断；只影响新开的标签"), tr("保持会话"))
		a.termSwitch(c, tk, "tmux-install", keyTermTmuxInstall, tr("自动安装 tmux"),
			tr("断线重连需要 tmux；打开后，服务器没有 tmux 时会先请你确认，再自动安装"), tr("自动安装"))
		a.termSwitch(c, tk, "keep-on-close", keyTermKeepOnClose, tr("关闭标签页仍保持 tmux 连接"),
			tr("关闭标签页后，下次连接会恢复会话；只有输入 exit 才会断开"), tr("关闭后保持"))
	})
}

// termSwitch is one switch row of the 终端 part, saved as it is flipped.
func (a *App) termSwitch(c *ui.Context, tk *Tokens, row, key, title, hint, label string) {
	rowi(c, tk, row, title, hint, func() {
		on := a.settingBool(key)
		v := on
		ui.Switch(c.Key(row+"-on"), &v).Label(label)
		if v != on {
			a.saveBool(key, v)
		}
	})
}
