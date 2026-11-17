package gui

import (
	"log"
	"sync"

	"github.com/egoist/mygo"

	"github.com/vpsmaster/app-mygo/internal/brand"
)

var (
	iconOnce sync.Once
	iconPNG  []byte
)

// windowIconPNG is the app icon as the window manager wants it: a 256 px PNG, drawn once.
func windowIconPNG() []byte {
	iconOnce.Do(func() { iconPNG = brand.Icon(256, true) })
	return iconPNG
}

// SetWindowIcon gives a window the app's icon, which the taskbar and the window switcher show. A window of a binary
// that is run from a folder has no .desktop file to take the icon from, so without this the taskbar shows a
// generic one.
func SetWindowIcon(w *mygo.Window) {
	if w == nil {
		return
	}
	if err := w.SetIcon(windowIconPNG()); err != nil {
		log.Printf("window icon: %v", err)
	}
}
