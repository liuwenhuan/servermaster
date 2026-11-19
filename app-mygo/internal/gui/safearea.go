package gui

import "github.com/egoist/mygo/ui"

// On a phone the system covers the edges of the window: the status bar on top, the gesture bar at the bottom and, while it
// shows, the soft keyboard (the bottom value then includes it). The root view keeps inside them by itself; what an
// overlay draws is relative to the whole window, so it takes them into account here.

// safePad is the padding of an overlay that wants base on every side and stays inside the system's bars and the keyboard
// (its scrim still fills the window; the dialog centers in what is left).
func safePad(c *ui.Context, base float32) []float32 {
	t, r, b, l := c.SafeArea()
	return []float32{base + t, base + r, base + b, base + l}
}

// roomAbove is how tall a panel can be that opens upward from target (as that of a control at the bottom of a sheet) and
// stays under the status bar. It is at most limit; the target's place is that of the last frame (limit on the first one).
func roomAbove(c *ui.Context, target ui.Element, limit float32) float32 {
	top, _, _, _ := c.SafeArea()
	y := target.Bounds().Y
	if y <= 0 {
		return limit
	}
	return max(96, min(limit, y-top-8))
}

// safeSize is the size of the window without what the system covers of it: the room a dialog has.
func safeSize(c *ui.Context) (w, h float32) {
	w, h = c.Size()
	t, r, b, l := c.SafeArea()
	return max(0, w-l-r), max(0, h-t-b)
}
