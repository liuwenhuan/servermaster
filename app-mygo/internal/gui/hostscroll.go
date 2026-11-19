package gui

import "github.com/egoist/mygo/ui"

// scrollToHost brings the host that was just selected (its detail opened) to the vertical middle of the list, once:
// the card or row calls it as it is built, and the overview clears the request at the end of the frame, so a host that is
// not on screen (a phone's panel covers the list) does not scroll later, when the list comes back.
func (a *App) scrollToHost(el ui.Element, id string) {
	if a.scrollHost != id {
		return
	}
	a.scrollHost = ""
	el.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollCenter, Animation: &ui.Smooth})
}
