package gui

import "github.com/egoist/mygo"

// The phone's status bar and navigation bar draw their icons over whatever the window paints at the edges. "Auto" follows
// the system's appearance, not this app's own theme, so a dark theme (or the always dark terminal) under a light system got
// dark clock and signal icons on a dark ground. The icons follow what is under them instead.

// barStyleNow is the icon colour the bars need: light icons over the dark theme and over the terminals that cover the window.
func (a *App) barStyleNow() mygo.BarStyle {
	if a.dark() || a.termsDocked() {
		return mygo.BarStyleLight
	}
	return mygo.BarStyleDark
}

// syncSystemBars tells the system the icon colour when it changed. It does nothing off a phone.
func (a *App) syncSystemBars() {
	if !a.isPhone() {
		return
	}
	style := a.barStyleNow()
	if style == a.barStyle {
		return
	}
	a.barStyle = style
	set := a.setBars
	if set == nil {
		set = mygo.SystemBars.SetStyle
	}
	set(style)
}
