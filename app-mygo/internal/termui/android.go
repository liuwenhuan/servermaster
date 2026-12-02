//go:build android

package termui

import (
	"errors"
	"fmt"
	"io"
	"log"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// On Android the terminal is a system web view running xterm.js (page.go), joined to the SSH session by Session
// (session.go): the plugin the desktops use (libghostty-vt) has no Android build. Design: spec/design/phone-terminal.md.

// Font, Theme and Options carry what the app sets on the plugin's types.
type Font struct {
	Family string
	Size   float32
	Weight int
}

type Theme struct {
	Foreground, Background ui.Color
	Cursor, CursorText     ui.Color
	Palette                [16]ui.Color
}

type Options struct {
	Conn             io.ReadWriteCloser
	Font             Font
	Theme, DarkTheme *Theme
	OnTitle          func(string)
	OnExit           func(int)
	OpenLink         func(string) bool
}

// Terminal is one web terminal.
type Terminal struct {
	s  *Session
	wv *mygo.WebView
}

var (
	winMu sync.Mutex
	win   *mygo.Window
)

func init() { mygo.Bind(TermBridge{}) }

// SetWindow tells the terminals which window to put their web page in: the main window, the one that shows them.
func SetWindow(w *mygo.Window) {
	winMu.Lock()
	win = w
	winMu.Unlock()
}

// ErrUnsupported is why New fails when no window was given.
var ErrUnsupported = errors.New("the terminal has no window to show in")

type pageEval struct{ wv *mygo.WebView }

func (p pageEval) Eval(js string) error {
	if p.wv.IsDestroyed() {
		return errors.New("page closed")
	}
	_, err := p.wv.Page().Eval(js)
	return err
}

func css(c ui.Color) string {
	if c.A == 0 {
		return ""
	}
	return fmt.Sprintf("rgba(%d,%d,%d,%.3f)", c.R, c.G, c.B, float64(c.A)/255)
}

func config(id string, f Font, th *Theme) PageConfig {
	cfg := PageConfig{ID: id, FontFamily: f.Family, FontSize: f.Size, Background: "#11111b", Foreground: "#cdd6f4", Cursor: "#89b4fa"}
	if th != nil {
		cfg.Background, cfg.Foreground, cfg.Cursor = css(th.Background), css(th.Foreground), css(th.Cursor)
		for i, c := range th.Palette {
			cfg.Palette[i] = css(c)
		}
	}
	return cfg
}

// New starts a terminal on opts.Conn: the page loads, says it is ready, and the shell's output flows to it.
func New(opts Options) (*Terminal, error) {
	winMu.Lock()
	w := win
	winMu.Unlock()
	if w == nil {
		return nil, ErrUnsupported
	}
	th := opts.Theme
	if th == nil {
		th = DarkTheme()
	}
	wv, err := w.NewWebView(mygo.WebViewOptions{BackgroundColor: css(th.Background)})
	if err != nil {
		return nil, err
	}
	s := NewSession(opts.Conn, pageEval{wv}, SessionOptions{OnTitle: opts.OnTitle, OnExit: opts.OnExit, OpenLink: opts.OpenLink})
	wv.Page().LoadHTML(BuildPage(config(s.ID, opts.Font, th)), "mygo://localhost/terminal")
	log.Printf("terminal page %s loaded", s.ID)
	return &Terminal{s: s, wv: wv}, nil
}

// Send types bytes into the shell.
func (t *Terminal) Send(b []byte) { t.s.Send(b) }

// Text is the scrollback as plain text.
func (t *Terminal) Text() string { return t.s.Text() }

// Close ends the session and closes the page.
func (t *Terminal) Close() error {
	err := t.s.Close()
	t.wv.Destroy()
	return err
}

// SetFont changes the font and size.
func (t *Terminal) SetFont(f Font) {
	if f.Size <= 0 {
		f.Size = 13
	}
	t.s.SetFont(f.Family, f.Size)
}

// DarkTheme is a dark color theme (Catppuccin Mocha); the app overrides what it has tokens for.
func DarkTheme() *Theme {
	h := func(s string) ui.Color { return ui.Hex(s) }
	return &Theme{
		Foreground: h("#cdd6f4"), Background: h("#11111b"), Cursor: h("#89b4fa"), CursorText: h("#11111b"),
		Palette: [16]ui.Color{h("#45475a"), h("#f38ba8"), h("#a6e3a1"), h("#f9e2af"), h("#89b4fa"), h("#f5c2e7"), h("#94e2d5"), h("#bac2de"),
			h("#585b70"), h("#f38ba8"), h("#a6e3a1"), h("#f9e2af"), h("#89b4fa"), h("#f5c2e7"), h("#94e2d5"), h("#a6adc8")},
	}
}

// View is the terminal's element: the web view, in the room its container gives.
func View(c *ui.Context, t *Terminal) ui.Element { return ui.WebView(c, t.wv) }

// Attach gives a terminal the key row's sticky Ctrl and Alt.
func Attach(t *Terminal, l *Latch) { t.s.SetLatch(l) }

// PhoneKey sends the key called name with the latched modifiers.
func PhoneKey(t *Terminal, _ *Latch, name string) { t.s.Key(name) }

// Selection is the text selected in the page.
func Selection(t *Terminal) string { return t.s.Selection() }

// Paste hands text to the page, which pastes it.
func Paste(t *Terminal, text string) { t.s.Paste(text) }

// PasteText pastes text as the terminal's own paste does (the page's: bracketed when the program asked for it).
func PasteText(t *Terminal, text string) { t.s.Paste(text) }

// GridSize is the columns and rows of the terminal's grid.
func GridSize(t *Terminal) (cols, rows int) { return t.s.Grid() }
