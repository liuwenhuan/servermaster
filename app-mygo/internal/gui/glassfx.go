package gui

import (
	"fmt"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// Liquid Glass: an optional look in which the bars, side panels, cards and dialogs are panes of glass (the mygo
// glass plugin) over a soft coloured backdrop, so that what is behind a pane shows through it, frosted.

// Glass levels, as saved in the ui.glass setting.
const (
	glassOff = iota
	glassRegular
	glassClear
)

var glassNames = [...]string{"off", "regular", "clear"}

func parseGlass(s string) int {
	for i, n := range glassNames {
		if n == s {
			return i
		}
	}
	return glassOff
}

// glassOn reports whether the glass look is on.
func (a *App) glassOn() bool { return a.glass != glassOff }

// setGlass changes and saves the look. The last level that was not "off" is remembered for the quick toggle.
func (a *App) setGlass(level int) {
	if level < glassOff || level > glassClear || level == a.glass {
		return
	}
	a.glass = level
	a.saveSetting(keyGlass, glassNames[level])
	a.rememberGlass()
}

// rememberGlass keeps the level of glass that is on as the one to come back to, saved (ui.glass_last) so that a
// restart with the glass off still comes back to it.
func (a *App) rememberGlass() {
	if a.glass == glassOff {
		return
	}
	a.glassLast = a.glass
	if a.setting(keyGlassLast, "") != glassNames[a.glass] {
		a.saveSetting(keyGlassLast, glassNames[a.glass])
	}
}

// loadGlassLast reads the level to come back to: the glass on now (set on the settings page or by the assistant),
// else the one saved, else regular.
func (a *App) loadGlassLast() {
	a.glassLast = max(parseGlass(a.setting(keyGlassLast, "")), glassRegular)
	a.rememberGlass()
}

// toggleGlass switches the glass look off, or back on at the level last used.
func (a *App) toggleGlass() {
	if a.glassOn() {
		a.setGlass(glassOff)
		return
	}
	a.setGlass(max(a.glassLast, glassRegular))
}

// The title bar's appearance button steps through four looks: light, light glass, dark, dark glass, and round.
const (
	lookLight = iota
	lookLightGlass
	lookDark
	lookDarkGlass
)

var lookIcons = [...]*ui.SVG{iSun, iSunGlass, iMoon, iMoonGlass}

// look is the look shown now. With the theme following the system it is the system's light or dark.
func (a *App) look() int {
	l := lookLight
	if a.dark() {
		l = lookDark
	}
	if a.glassOn() {
		l++
	}
	return l
}

func lookName(l int) string {
	switch l {
	case lookLightGlass:
		return tr("浅色·玻璃")
	case lookDark:
		return tr("深色")
	case lookDarkGlass:
		return tr("深色·玻璃")
	}
	return tr("浅色")
}

// lookTip is the appearance button's tip (and accessible name): the look now and the one a click goes to.
func (a *App) lookTip() string {
	l := a.look()
	return fmt.Sprintf(tr("外观：%s（点击切换到 %s）"), lookName(l), lookName((l+1)%4))
}

// cycleLook is a click on the appearance button: the next look. The theme becomes an explicit light or dark (a
// theme following the system starts from what the system shows); glass comes on at the level last used (glassLast).
// Both are saved as the settings page saves them, which shows the same choice.
func (a *App) cycleLook() { a.setLook((a.look() + 1) % 4) }

func (a *App) setLook(l int) {
	if l >= lookDark {
		a.setTheme(ThemeDark)
	} else {
		a.setTheme(ThemeLight)
	}
	if l == lookLightGlass || l == lookDarkGlass {
		if !a.glassOn() {
			a.setGlass(max(a.glassLast, glassRegular))
		}
	} else {
		a.setGlass(glassOff)
	}
}

// surface gives an element its panel surface: the theme's panel colour, or a pane of glass when the look is on.
// The element's Radius is the shape of the pane.
func (a *App) surface(e ui.Element, tk *Tokens) ui.Element {
	if !a.glassOn() {
		return e.Background(tk.Panel)
	}
	g := glass.Glass{}
	if a.glass == glassClear {
		g.Style = glass.Clear
	} else {
		g.Clarity = 0.35 // large panes let the backdrop read through a little more than macOS's default
	}
	return e.Material(g)
}

// glassBackdrop paints the soft colour field the glass shows. It is the first child of the root, over the window
// background and under everything else.
func (a *App) glassBackdrop(c *ui.Context, tk *Tokens) { a.glassBackdropIn(c, tk, 0, 0) }

// glassBackdropIn is glassBackdrop for a layer that covers only part of the window (a panel over the window): it
// paints the same field, laid out over the whole window, of which the layer shows its part. top and bottom are how far
// the layer's edges are from the window's; the layer clips what is outside it.
func (a *App) glassBackdropIn(c *ui.Context, tk *Tokens, top, bottom float32) {
	if !a.glassOn() {
		return
	}
	k := float32(0.30)
	if tk.Dark {
		k = 0.42
	}
	blob := func(col ui.Color, x, y, r float32) func(p *ui.Painter, rc ui.Rect) {
		return func(p *ui.Painter, rc ui.Rect) {
			p.FillRadialGradient(rc, ui.RadialGradient{Center: ui.Point{X: x, Y: y}, Radius: r * max(rc.W, rc.H),
				Stops: []ui.GradientStop{{Color: col.Alpha(k), At: 0}, {Color: col.Alpha(0), At: 1}}}, 0)
		}
	}
	box := ui.Box(c.Key("glass-backdrop")).Absolute().Left(0).Top(-top).Right(0).Bottom(-bottom).PassThrough()
	draws := []func(p *ui.Painter, rc ui.Rect){
		blob(tk.Accent, 0.12, 0.10, 0.55),
		blob(tk.C2, 0.92, 0.28, 0.5),
		blob(tk.OK, 0.30, 0.95, 0.5),
		blob(tk.Warn, 0.85, 0.92, 0.35),
	}
	box.Draw(func(p *ui.Painter, rc ui.Rect) {
		for _, d := range draws {
			d(p, rc)
		}
	})
}

// dialogSurface is surface for modal dialogs. Text on a dialog has to stay readable over whatever the scrim and
// the backdrop leave behind it, so the glass is frostier (less clarity) and tinted with the panel colour.
func (a *App) dialogSurface(e ui.Element, tk *Tokens) ui.Element {
	if !a.glassOn() {
		return e.Background(tk.Panel)
	}
	g := glass.Glass{Clarity: 0.1, Tint: tk.Panel.Alpha(0.6)}
	if a.glass == glassClear {
		g.Style = glass.Clear
		g.Tint = tk.Panel.Alpha(0.75)
	}
	return e.Material(g)
}

// popoverSurface is surface for what floats by an element over the window without a scrim: popovers, the menus
// the app draws, tooltips. Whatever is under it can be busy, so it is the frosty, tinted glass of dialogs.
func (a *App) popoverSurface(e ui.Element, tk *Tokens) ui.Element { return a.dialogSurface(e, tk) }

// menuLook is the options of a PopoverMenuButton: with the glass look on, its panel (and each submenu's) is a pane
// of glass; off, the zero options leave the theme's menu as it is.
func (a *App) menuLook(tk *Tokens) ui.PopoverMenuButtonOptions {
	if !a.glassOn() {
		return ui.PopoverMenuButtonOptions{}
	}
	return ui.PopoverMenuButtonOptions{Panel: func(panel ui.Element) { a.popoverSurface(panel, tk) }}
}

// tooltip is Tooltip, and with the glass look on a tip of glass in the place Tooltip puts its own (above el,
// centered, below where there is no room).
func (a *App) tooltip(c *ui.Context, tk *Tokens, el ui.Element, s string) {
	if !a.glassOn() || s == "" {
		el.Tooltip(s)
		return
	}
	el.Description(s)
	ui.TooltipBase(c, el, func(tip ui.Element) {
		a.glassTip(tip, tk)
		tip.AttachTo(el, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 6, 0)
		tip.Children(func() { ui.Text(c, s) })
	})
}

// glassTip is the look of a tip of glass: the glass of popovers with the panel's text on it.
func (a *App) glassTip(tip ui.Element, tk *Tokens) {
	tip.MaxWidth(320).Padding(5, 8).Radius(6).Border(1, tk.Line).TextColor(tk.Fg).FontSize(12).
		Shadow(0, 4, 14, -2, ui.RGBA(0, 0, 0, 0.22))
	a.popoverSurface(tip, tk)
}

// glassDrop is the drop of glass the appearance icons add, at the bottom right.
const glassDrop = `<path d="M12 8.6c1.4 1.6 2.3 2.7 2.3 3.9a2.3 2.3 0 0 1-4.6 0c0-1.2.9-2.3 2.3-3.9z" fill="currentColor" stroke="none"/>`

// The appearance button's four looks: sun, moon, and each smaller with a drop of glass.
var (
	iSun       = icon(`<circle cx="8" cy="8" r="2.8"/><path d="M8 1.5v1.6M8 12.9v1.6M1.5 8h1.6M12.9 8h1.6M3.4 3.4l1.1 1.1M11.5 11.5l1.1 1.1M3.4 12.6l1.1-1.1M11.5 4.5l1.1-1.1"/>`, ``)
	iMoon      = icon(`<path d="M13.2 9.8A5.6 5.6 0 1 1 6.2 2.8a4.5 4.5 0 0 0 7 7z"/>`, ``)
	iSunGlass  = icon(`<circle cx="6" cy="6" r="2.2"/><path d="M6 1v1.3M6 9.7V11M1 6h1.3M9.7 6H11M2.5 2.5l.9.9M9.5 2.5l-.9.9M2.5 9.5l.9-.9"/>`+glassDrop, ``)
	iMoonGlass = icon(`<path d="M10.4 7.6A4.4 4.4 0 1 1 4.9 2.1a3.5 3.5 0 0 0 5.5 5.5z"/>`+glassDrop, ``)
)
