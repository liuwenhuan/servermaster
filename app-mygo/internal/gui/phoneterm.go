package gui

import (
	"fmt"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/vpsmaster/app-mygo/internal/store"
	terminal "github.com/vpsmaster/app-mygo/internal/termui"
)

// The terminals on a phone (spec/design/phone-terminal.md): the same TermWindow and tabs, shown as one full-window
// overlay of the main window instead of a window or a pane beside the overview, with a row of extra keys under the
// terminal. Going back sets the overlay aside the way a docked terminal is set aside (hidden): the sessions stay
// connected and the status bar's 终端 list brings them back.

// onPhone says whether this is a phone (tests replace it).
var onPhone = func() bool { return runtime.GOOS == "android" }

func (a *App) isPhone() bool { return onPhone() }

// termsBeside says whether the terminals are docked beside the overview (on a phone they cover the window instead).
func (a *App) termsBeside() bool { return a.termsDocked() && !a.isPhone() }

// phoneTermSize is the terminal font size of a phone, changed by the A− and A+ keys (0: the default).
var phoneTermSize float32

const (
	phoneTermDefault = 12
	phoneTermMin     = 8
	phoneTermMax     = 24
)

func phoneFontSize() float32 {
	if phoneTermSize == 0 {
		return phoneTermDefault
	}
	return phoneTermSize
}

// clipboard access of the key row (tests replace them).
var (
	clipWrite = func(s string) { mygo.Clipboard.WriteText(s) }
	clipRead  = func() string { return mygo.Clipboard.ReadText() }
)

// termSend sends a key of the row to a terminal (tests replace it).
var termSend = func(t *terminal.Terminal, l *terminal.Latch, name string) { terminal.PhoneKey(t, l, name) }

// termPaste and termSelection reach the terminal's page (tests replace them).
var (
	termPaste     = func(t *terminal.Terminal, s string) { terminal.Paste(t, s) }
	termSelection = func(t *terminal.Terminal) string { return terminal.Selection(t) }
)

func (t *termTab) latchOf() *terminal.Latch {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.latch == nil {
		t.latch = &terminal.Latch{}
	}
	return t.latch
}

// phoneBack sets the overlay aside; the sessions stay (the 终端 list of the status bar brings them back).
func (tw *TermWindow) phoneBack() {
	if len(tw.tabs) == 0 {
		tw.waiting = false
		tw.setDocked(false)
		return
	}
	tw.hidden = true
	tw.app.toastMsg = tr("终端仍在连接，可从右下角「终端」回来")
}

// phoneOverlay is the terminals covering the whole window.
func (tw *TermWindow) phoneOverlay(c *ui.Context) {
	tk := &dark
	w, _ := c.Size()
	top, right, bottom, left := c.SafeArea() // the status bar, the gesture bar and the keyboard: the terminal's own bars stay clear of them
	ui.Overlay(c, func() {
		// Not Modal, and no Escape shortcut of its own: Android asks right when its back arrives whether the content took it,
		// and the toolkit counts only the window's shortcuts for that, which a modal overlay switches off, and not an
		// overlay's. So back is taken by the window's Escape shortcut in View (backHasWork, phoneBack), as on the settings page,
		// and the app stays in front instead of going to the background as well.
		back := ui.Column(c.Key("term-phone")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(tk.TermBg).
			Padding(top, right, bottom, left).Font(fontUI).FontSize(12.5).TextColor(tk.TermFg)
		back.Children(func() { tw.content(c, tk, w-left-right, true) })
	})
}

type phoneKeyDef struct {
	label, name string
	tip         string
}

// phoneKeyRow lists the extra keys: modifiers and navigation first (the ones a soft keyboard lacks), then the
// symbols that are hard to find on it.
var phoneKeyRow = []phoneKeyDef{
	{"Esc", "esc", ""}, {"Tab", "tab", ""}, {"Ctrl", "ctrl", ""}, {"Alt", "alt", ""},
	{"↑", "up", ""}, {"↓", "down", ""}, {"←", "left", ""}, {"→", "right", ""},
	{"Home", "home", ""}, {"End", "end", ""}, {"PgUp", "pgup", ""}, {"PgDn", "pgdn", ""},
	{"|", "|", ""}, {"~", "~", ""}, {"/", "/", ""}, {"-", "-", ""}, {"_", "_", ""}, {"\\", "\\", ""},
	{"$", "$", ""}, {"&", "&", ""}, {"*", "*", ""}, {"`", "`", ""}, {"\"", "\"", ""}, {"'", "'", ""},
}

// phoneKeys is the row of extra keys under the terminal: the keys, 粘贴, 复制 and the font size.
func (tw *TermWindow) phoneKeys(c *ui.Context, tk *Tokens, t *termTab) {
	term := t.getTerm()
	if term == nil {
		return
	}
	l := t.latchOf()
	st := l.State()
	btn := func(key, label string, on bool, label2 string) bool {
		b := ui.ButtonBase(c.Key(key)).Height(34).MinWidth(38).Shrink(0).Padding(0, 9).Radius(7).Center().Cursor(ui.CursorPointer).Label(label2)
		switch {
		case on:
			b.Background(tk.TermBlue)
		case b.Hovered():
			b.Background(tk.TermLine.Alpha(0.8))
		default:
			b.Background(tk.TermLine)
		}
		fg := tk.TermFg
		if on {
			fg = tk.TermBg
		}
		b.Children(func() { ui.Text(c, label).TextColor(fg).FontSize(13).FontWeight(560).SingleLine() })
		return b.Clicked()
	}
	ui.ScrollHorizontal(c.Key("phone-keys")).Height(44).Shrink(0).Padding(5, 6).Gap(5).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(tk.TermLine).Children(func() {
		for _, k := range phoneKeyRow {
			switch k.name {
			case "ctrl", "alt":
				if btn("k-"+k.name, k.label, (k.name == "ctrl" && st.Ctrl) || (k.name == "alt" && st.Alt), fmt.Sprintf(tr("粘滞键 %s"), k.label)) {
					l.Toggle(k.name)
				}
			default:
				if btn("k-"+k.name, k.label, false, k.label) {
					termSend(term, l, k.name)
				}
			}
		}
		if btn("paste", tr("粘贴"), false, tr("粘贴剪贴板")) {
			if s := clipRead(); s != "" {
				termPaste(term, s)
			}
		}
		if btn("copy", tr("复制"), false, tr("复制选中的文字")) {
			if s := termSelection(term); s != "" {
				clipWrite(s)
				tw.app.toastMsg = tr("已复制")
			} else {
				tw.app.toastMsg = tr("没有选中文字：在终端里长按文字来选择")
			}
		}
		if btn("fs-", "A−", false, tr("字号减小")) {
			tw.phoneFont(-1)
		}
		if btn("fs+", "A+", false, tr("字号增大")) {
			tw.phoneFont(1)
		}
	})
}

// phoneFont changes the font size of every open terminal by delta points.
func (tw *TermWindow) phoneFont(delta float32) {
	phoneTermSize = min(phoneTermMax, max(phoneTermMin, phoneFontSize()+delta))
	tw.app.applyTermFont()
}

// openExternalSSH hands the host to an SSH app of the phone (Termux, ConnectBot, Termius ...) through the action
// server.open_external_ssh, which builds the ssh:// link (no password in it) and says when no app takes it.
func (a *App) openExternalSSH(s store.Server) {
	go func() {
		m, err := a.formAction("server.open_external_ssh", map[string]any{"alias": s.Alias})
		a.update(func() {
			switch {
			case err != nil:
				a.toastMsg = err.Error()
			case m["note"] != nil:
				a.toastMsg = fmt.Sprint(m["note"])
			}
		})
	}()
}
