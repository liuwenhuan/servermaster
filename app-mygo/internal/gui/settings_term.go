package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

const keyTermKeep = actions.KeyTermKeep

// pageTerminal is 设置 › 终端: what a terminal tab does when its connection drops.
func (a *App) pageTerminal(c *ui.Context, tk *Tokens) {
	pageTitle(c, tk, tr("终端"), tr("网络中断（如换 Wi-Fi）后终端在 5 分钟内自动重连，屏幕内容保留"))
	a.block(c, tk, tr("断线重连"), nil, func() {
		rowi(c, tk, "termkeep", tr("断线后保持终端会话（tmux）"),
			tr("重连后接回服务器 tmux 里的原会话，运行中的命令不中断；只影响新开的标签"),
			func() {
				on := a.settingBool(keyTermKeep)
				v := on
				ui.Switch(c.Key("on"), &v).Label(tr("保持会话"))
				if v != on {
					a.saveBool(keyTermKeep, v)
				}
			})
		rowi(c, tk, "termkeep-note", tr("注意"), tr("开启后助手不能在这些终端里执行命令，滚动和选中文字由 tmux 接管"), nil)
		rowi(c, tk, "termkeep-end", tr("会话何时结束"), tr("关闭标签或退出应用时结束；服务器没装 tmux 时照常打开普通终端"), nil)
	})
}
