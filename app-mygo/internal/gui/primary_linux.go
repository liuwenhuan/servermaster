//go:build linux && (amd64 || arm64)

package gui

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The framework reads and writes the CLIPBOARD selection only. The primary selection is reached the same way it
// reaches the clipboard: through the GTK the window already runs on (GTK speaks X11's PRIMARY and Wayland's
// primary-selection protocol alike). The library is only borrowed when the process has it loaded and a display is
// open, so tests and headless runs never touch it. Calls are on the main thread, as the framework's own clipboard calls.

const rtldNoLoad = 0x4 // glibc and musl: open only a library already loaded

type systemPrimary struct{}

var gtkPrimary struct {
	once      sync.Once
	ok        bool
	display   func() uintptr
	intern    func(name string, onlyIfExists int32) uintptr
	get       func(atom uintptr) uintptr
	setText   func(cb uintptr, text string, n int32)
	waitText  func(cb uintptr) *byte
	free      func(p *byte)
	selection uintptr
}

func gtkPrimaryInit() bool {
	g := &gtkPrimary
	g.once.Do(func() {
		gtk, err := purego.Dlopen("libgtk-3.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL|rtldNoLoad)
		if err != nil {
			return
		}
		gdk, err := purego.Dlopen("libgdk-3.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL|rtldNoLoad)
		if err != nil {
			return
		}
		glib, err := purego.Dlopen("libglib-2.0.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL|rtldNoLoad)
		if err != nil {
			return
		}
		for _, sym := range []struct {
			lib  uintptr
			name string
		}{{gdk, "gdk_display_get_default"}, {gdk, "gdk_atom_intern"}, {gtk, "gtk_clipboard_get"}, {gtk, "gtk_clipboard_set_text"}, {gtk, "gtk_clipboard_wait_for_text"}, {glib, "g_free"}} {
			if _, err := purego.Dlsym(sym.lib, sym.name); err != nil {
				return
			}
		}
		purego.RegisterLibFunc(&g.display, gdk, "gdk_display_get_default")
		purego.RegisterLibFunc(&g.intern, gdk, "gdk_atom_intern")
		purego.RegisterLibFunc(&g.get, gtk, "gtk_clipboard_get")
		purego.RegisterLibFunc(&g.setText, gtk, "gtk_clipboard_set_text")
		purego.RegisterLibFunc(&g.waitText, gtk, "gtk_clipboard_wait_for_text")
		purego.RegisterLibFunc(&g.free, glib, "g_free")
		g.ok = true
	})
	if !g.ok || g.display() == 0 {
		return false
	}
	if g.selection == 0 {
		g.selection = g.get(g.intern("PRIMARY", 0))
	}
	return g.selection != 0
}

func (systemPrimary) ReadPrimary() (string, bool) {
	if !gtkPrimaryInit() {
		return primaryByCommand()
	}
	p := gtkPrimary.waitText(gtkPrimary.selection)
	if p == nil {
		return "", true
	}
	defer gtkPrimary.free(p)
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 && n < 16<<20 {
		n++
	}
	return string(unsafe.Slice(p, n)), true
}

func (systemPrimary) WritePrimary(s string) {
	if !gtkPrimaryInit() {
		return
	}
	gtkPrimary.setText(gtkPrimary.selection, s, int32(len(s)))
}

// primaryByCommand reads the primary selection with a desktop tool, where GTK is not there to ask (not in the app's
// own window, which always runs on GTK): wl-paste on Wayland, xclip or xsel on X11, whichever is installed.
func primaryByCommand() (string, bool) {
	var cmds [][]string
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		cmds = append(cmds, []string{"wl-paste", "--primary", "--no-newline"})
	}
	if os.Getenv("DISPLAY") != "" {
		cmds = append(cmds, []string{"xclip", "-o", "-selection", "primary"}, []string{"xsel", "-p", "-o"})
	}
	for _, c := range cmds {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		out, err := exec.CommandContext(ctx, c[0], c[1:]...).Output()
		cancel()
		if err == nil {
			return string(out), true
		}
	}
	return "", false
}
