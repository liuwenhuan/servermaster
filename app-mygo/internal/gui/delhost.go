package gui

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// delHostDialog is the confirmation the host menu's "删除主机" opens.
type delHostDialog struct{ id, name string }

func (a *App) delHostWindow(c *ui.Context, tk *Tokens, w float32) {
	d := a.delHost
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.delHost = nil
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("delhost")).Width(min(380, w-32)).Radius(14), tk).Border(1, tk.Line).Padding(18).Gap(12).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Text(c, tr("删除主机")).FontWeight(650).FontSize(15)
				ui.Text(c, fmt.Sprintf(tr("将从应用中删除「%s」及其监控数据、保存的密码和密钥。服务器本身不受影响。"), d.name)).TextColor(tk.Muted).FontSize(12.5)
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if smallButton(c, tk, tr("取消"), nil).Clicked() {
						a.delHost = nil
					}
					if dangerButton(c, tk, tr("删除"), true).Clicked() {
						id := d.id
						a.delHost = nil
						a.deleteServer(id)
					}
				})
			})
		})
	})
}
