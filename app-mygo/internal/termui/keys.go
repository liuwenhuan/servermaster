package termui

import (
	"strings"
	"sync"
	"unicode/utf8"
)

// The phone's extra keys: what each key sends to the shell, and the one-shot Ctrl and Alt of the key row. Pure Go, so
// it is tested on desktops; the key row itself is in the gui package.

// Mods are the modifiers held for a key.
type Mods struct{ Ctrl, Alt bool }

// KeyBytes is what the key called name sends. Names: esc tab up down left right home end pgup pgdn del enter
// backspace shift-tab; any other name is the text itself (one character, as "|" or "c"). Cursor keys are the normal
// mode ones (application cursor mode is not tracked); with Ctrl or Alt they carry the xterm modifier, ESC [ 1 ; m A.
func KeyBytes(name string, m Mods) []byte {
	mod := 1
	if m.Alt {
		mod += 2
	}
	if m.Ctrl {
		mod += 4
	}
	csi := func(final string) []byte {
		if mod > 1 {
			return []byte("\x1b[1;" + string(rune('0'+mod)) + final)
		}
		return []byte("\x1b[" + final)
	}
	tilde := func(n string) []byte {
		if mod > 1 {
			return []byte("\x1b[" + n + ";" + string(rune('0'+mod)) + "~")
		}
		return []byte("\x1b[" + n + "~")
	}
	switch name {
	case "up":
		return csi("A")
	case "down":
		return csi("B")
	case "right":
		return csi("C")
	case "left":
		return csi("D")
	case "home":
		return csi("H")
	case "end":
		return csi("F")
	case "pgup":
		return tilde("5")
	case "pgdn":
		return tilde("6")
	case "del":
		return tilde("3")
	case "ins":
		return tilde("2")
	case "shift-tab":
		return []byte("\x1b[Z")
	}
	var b []byte
	switch name {
	case "esc":
		b = []byte{0x1b}
	case "tab":
		b = []byte{'\t'}
	case "enter":
		b = []byte{'\r'}
	case "backspace":
		b = []byte{0x7f}
	default:
		if name == "" {
			return nil
		}
		b = []byte(name)
		if m.Ctrl {
			if r, n := utf8.DecodeRuneInString(name); n == len(name) {
				if c, ok := ctrlByte(r); ok {
					b = []byte{c}
				}
			}
		}
	}
	if m.Alt {
		b = append([]byte{0x1b}, b...)
	}
	return b
}

// ctrlByte is the control character of Ctrl+r: letters (either case) give 1..26, and @ [ \ ] ^ _ space ? the rest.
func ctrlByte(r rune) (byte, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(r-'a') + 1, true
	case r >= 'A' && r <= 'Z':
		return byte(r-'A') + 1, true
	}
	switch r {
	case '@', ' ':
		return 0, true
	case '[':
		return 0x1b, true
	case '\\':
		return 0x1c, true
	case ']':
		return 0x1d, true
	case '^':
		return 0x1e, true
	case '_':
		return 0x1f, true
	case '?':
		return 0x7f, true
	}
	return 0, false
}

// Latch is the sticky Ctrl and Alt of the key row: tap once, and the next key is sent with it (the key row's, or a
// letter typed on the soft keyboard in the terminal page), then it lets go.
type Latch struct {
	mu        sync.Mutex
	ctrl, alt bool
}

// Toggle flips "ctrl" or "alt".
func (l *Latch) Toggle(which string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch which {
	case "ctrl":
		l.ctrl = !l.ctrl
	case "alt":
		l.alt = !l.alt
	}
}

// State says which are latched.
func (l *Latch) State() Mods {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Mods{l.ctrl, l.alt}
}

// take returns the latched modifiers and lets them go.
func (l *Latch) take() Mods {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := Mods{l.ctrl, l.alt}
	l.ctrl, l.alt = false, false
	return m
}

// Key is the bytes of the key name with the latched modifiers (which it releases).
func (l *Latch) Key(name string) []byte { return KeyBytes(name, l.take()) }

// Typed is what typed text becomes: with a modifier latched and one character typed, the key with the modifier;
// anything else (several characters, an IME's text) goes as it is and keeps the latch.
func (l *Latch) Typed(s string) []byte {
	if l == nil {
		return []byte(s)
	}
	if st := l.State(); (st.Ctrl || st.Alt) && s != "" && utf8.RuneCountInString(s) == 1 && !strings.ContainsAny(s, "\r\n\t\x1b\x7f") {
		return KeyBytes(s, l.take())
	}
	return []byte(s)
}
