package gui

import "github.com/egoist/mygo/ui"

// rowWrap is rowCustom for rows whose right side holds several controls: when the window is narrow or the text
// large (the content is zoomed, so it has less width to spend) the controls drop under the text instead of
// squeezing it to an ellipsis.
func rowWrap(c *ui.Context, tk *Tokens, key string, left, end func()) {
	ui.Row(c.Key(key)).Padding(9, 12).GapX(10).GapY(6).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Column(c).Grow(1).Basis(150).MinWidth(0).Gap(1).Children(left)
		if end != nil {
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(end)
		}
	})
}
