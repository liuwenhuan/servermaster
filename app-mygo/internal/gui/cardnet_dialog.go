package gui

import (
	"github.com/egoist/mygo/ui"
)

// cardNetDialog asks before the 三网 switch is turned on: it makes the app log in to every host on a schedule and put
// the route tool on the hosts that lack it. Nothing happens until the user agrees.
func (a *App) cardNetDialog(c *ui.Context, tk *Tokens, w float32) {
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.netConfirm = false
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("cardnet-ask")).Width(min(420, w-32)).Radius(14), tk).Border(1, tk.Line).Padding(18).Gap(12).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Text(c, tr("开启三网信息")).FontWeight(650).FontSize(15)
				ui.Text(c, tr("开启后，应用会登录每台主机：每次采集时测一次主机到电信、联通、移动的延迟和丢包，并从本机连接主机测一次延迟，每天追踪一次回程路由。")).TextColor(tk.Muted).FontSize(12.5)
				ui.Text(c, tr("追踪回程路由需要 nexttrace。主机上没有时，会自动下载并安装到该主机登录用户的 ~/.vpsmaster/bin（校验 SHA-256 后保存，不改动系统其他软件）。Windows 主机使用自带的 tracert，不安装任何东西。")).TextColor(tk.Muted).FontSize(12.5)
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if smallButton(c, tk, tr("取消"), nil).Clicked() {
						a.netConfirm = false
					}
					if accentButton(c, tk, tr("开启并安装"), nil).Clicked() {
						a.netConfirm = false
						a.setCardNet(true)
					}
				})
			})
		})
	})
}
