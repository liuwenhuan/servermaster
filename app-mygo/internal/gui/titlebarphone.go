package gui

// On a phone the title bar and the overview's tool row are one line: no icon and name of the app, but the group picker, the
// attention filter, the mode button, the view switch and 添加 where they were, and at the end the theme and settings
// buttons of the title bar. The buttons are phoneBarBtn wide (the height is the usual touch size), which is what makes
// them all fit with a group name on the narrowest phones (a folded phone at a large font scale has about 313 dp). The theme
// and settings buttons keep the full touch size; only the four tools beside the group picker are narrower.

import "github.com/egoist/mygo/ui"

// phoneBarBtn is the width of a button of that line.
const phoneBarBtn = 33

// mergedBar says whether the title bar holds the tool row too.
func (a *App) mergedBar() bool { return a.isPhone() }

// toolsInBar says whether the tool row's controls are shown in the bar now: they belong to the list of hosts, so not while
// the settings or a panel that covers the list is open (a panel beside the list leaves them be).
func (a *App) toolsInBar(w float32) bool {
	return a.settings == nil && !(a.panelOpen() && !a.docks(w))
}

// phoneTitleBar is the title bar of a phone: the tool row's controls, then the theme and settings buttons.
func (a *App) phoneTitleBar(c *ui.Context, tk *Tokens, w float32) {
	row := a.surface(ui.Row(c).Height(titleBarHeight).Shrink(0).Padding(0, 4, 0, 8).Gap(titleBarGap).AlignItems(ui.Center), tk).
		BorderWidth(0, 0, 1, 0).BorderColor(tk.Line)
	row.Children(func() {
		if a.toolsInBar(w) {
			a.barBtnW = phoneBarBtn // the tools: narrower buttons
			a.toolControls(c, tk, w, true)
			a.barBtnW = 0
		} else {
			ui.Spacer(c)
		}
		if a.iconButton(c, tk, lookIcons[a.look()], "", a.lookTip(), false, 0).Clicked() {
			a.cycleLook()
		}
		if a.ops(a.iconButton(c, tk, iGear, "", tr("设置"), a.settings != nil, 0)).Clicked() {
			if a.settings != nil {
				a.settings = nil
			} else {
				a.openSettings("")
			}
		}
	})
}
