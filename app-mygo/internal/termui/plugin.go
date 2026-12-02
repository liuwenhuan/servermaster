//go:build !android

// Package termui is the one place the app touches mygo's terminal plugin. On desktops it is the plugin itself (type
// aliases, nothing is added); on Android, where the plugin's libghostty-vt has no build, it is a stub whose New says
// the terminal is not available there (android.go), so the rest of the app compiles unchanged.
package termui

import (
	"github.com/egoist/mygo"
	t "github.com/egoist/mygo/plugins/terminal"

	"github.com/egoist/mygo/ui"
)

type (
	Terminal = t.Terminal
	Font     = t.Font
	Options  = t.Options
	Theme    = t.Theme
)

// New starts a terminal on opts.Conn.
func New(opts Options) (*Terminal, error) { return t.New(opts) }

// DarkTheme is the plugin's dark color theme.
func DarkTheme() *Theme { return t.DarkTheme() }

// View is the terminal's element.
func View(c *ui.Context, term *Terminal) ui.Element { return t.View(c, term) }

// What the phone's key row needs of a terminal. The plugin's Terminal has no such methods (and the alias cannot get
// any), so they are functions; on desktops they are the plain forms, and the row is not shown there anyway.

// SetWindow tells the terminals which window to put their web page in (Android only).
func SetWindow(*mygo.Window) {}

// Attach gives a terminal the key row's sticky Ctrl and Alt (Android only).
func Attach(*Terminal, *Latch) {}

// PhoneKey sends the key called name (see KeyBytes), with the modifiers latched.
func PhoneKey(term *Terminal, l *Latch, name string) {
	if l != nil {
		term.Send(l.Key(name))
		return
	}
	term.Send(KeyBytes(name, Mods{}))
}

// Selection is the text selected in the terminal ("" where the terminal does not tell).
func Selection(*Terminal) string { return "" }

// Paste types text into the terminal.
func Paste(term *Terminal, text string) { term.Send([]byte(text)) }

// PasteText pastes text as the terminal's own paste does: bracketed when the program asked for it, so that several
// lines are not run one by one (Paste above types it, for the phone's key row).
func PasteText(term *Terminal, text string) { term.Paste(text) }

// GridSize is the columns and rows of the terminal's grid.
func GridSize(term *Terminal) (cols, rows int) { return term.Size() }
