package gui

import (
	"math"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// With the interface zoomed (fontprefs.go) the content is laid out in a window 1/zoom as wide, so the smallest window
// the design works in (MinWindowWidth: every title-bar button fits) has to grow with the zoom, or the window buttons
// would be cut off at the edge of a narrow window.

// scaledMin is a minimum size in window DIPs for the zoom z.
func scaledMin(v int, z float32) int { return int(math.Ceil(float64(float32(v) * z))) }

// minWindowFor is the narrowest main window at zoom z.
func minWindowFor(z float32) int { return scaledMin(MinWindowWidth, z) }

// syncMinSize gives win the minimum size for the zoom c has now; last remembers what was set. win may be nil.
func syncMinSize(c *ui.Context, win *mygo.Window, w, h int, last *float32) {
	z := c.Zoom()
	if win == nil || z == *last {
		return
	}
	*last = z
	win.SetMinimumSize(scaledMin(w, z), scaledMin(h, z))
}
