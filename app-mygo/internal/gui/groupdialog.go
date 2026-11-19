package gui

import (
	"github.com/egoist/mygo/ui"
)

// newGroupDialog is the small window the "new group" choice of the group picker opens.
type newGroupDialog struct {
	name string
	err  string
}

// groupDialog asks for the name of a new group; the new group is shown at once.
func (a *App) groupDialog(c *ui.Context, tk *Tokens, w float32) {
	d := a.newGrp
	create := func() {
		if err := a.newGroup(d.name); err != nil {
			d.err = err.Error()
			return
		}
		for i, g := range a.groups {
			if g == a.cleanGroup(d.name) {
				a.groupIdx = i + 1
			}
		}
		a.newGrp = nil
	}
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.newGrp = nil
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("newgroup")).Width(min(360, w-32)).Radius(14), tk).Border(1, tk.Line).Padding(18).Gap(12).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Text(c, tr("新建分组")).FontWeight(650).FontSize(15)
				in := ui.TextInput(c, &d.name).AutoFocus()
				errorBox(c, tk, d.err)
				if in.Submitted() {
					create()
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if smallButton(c, tk, tr("取消"), nil).Clicked() {
						a.newGrp = nil
					}
					if accentButton(c, tk, tr("创建"), iCheck).Clicked() {
						create()
					}
				})
			})
		})
	})
}
