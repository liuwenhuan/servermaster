package gui

import "github.com/egoist/mygo/ui"

// phoneToasts puts the toasts above what covers the bottom of a phone's window. The engine's own sit a fixed distance above the
// window's edge, which is under the gesture bar or, while the soft keyboard shows (a paste or a refused send is told while the
// user types), under the keyboard, where nobody sees them. Without insets (a computer) the engine's look is left alone.
func (a *App) phoneToasts(c *ui.Context, tk *Tokens) {
	_, _, bottom, _ := c.SafeArea()
	if bottom <= 0 {
		return
	}
	w, _ := safeSize(c)
	ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		viewport.Padding(0, 12, bottom+24, 12).AlignItems(ui.Center).Gap(8)
		for _, t := range toasts {
			p := ui.ToastBase(c, t)
			p.Root.Row().AlignItems(ui.Center).Gap(16).Padding(10, 16).Radius(8).MaxWidth(w-24).
				Background(tk.Fg).TextColor(tk.Win).Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.25))
			p.Root.Children(func() {
				if t.Description == "" {
					ui.Text(c, t.Title)
				} else {
					ui.Column(c).Shrink(1).Gap(2).Children(func() {
						ui.Text(c, t.Title).FontWeight(600)
						ui.Text(c, t.Description).TextColor(tk.Win.Alpha(0.75))
					})
				}
				if t.Action != "" {
					p.ActionButton().Padding(4, 10).Radius(6).TextColor(tk.Accent.Mix(tk.Win, 0.35)).FontWeight(600).
						Children(func() { ui.Text(c, t.Action) })
				}
			})
		}
	})
}
