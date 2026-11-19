package termui

import (
	"strings"
	"sync"
	"unicode/utf8"
)

// Scrollback keeps what the terminal showed, as plain text, for the assistant's terminal_read: the page's xterm
// holds the real screen, and reading it back would take a round trip to the page. It follows the escape sequences
// that matter for reading a shell session (colors and titles are dropped, a carriage return overwrites the line,
// backspace and the cursor moves of line editing work, a clear-screen empties it) and is not a terminal emulator: a
// full-screen program (vim, top) reads as the lines it painted in order.
type Scrollback struct {
	mu    sync.Mutex
	lines [][]rune
	col   int
	max   int
	state int
	csi   []byte
	tail  []byte // an UTF-8 character cut by the end of a chunk
}

const (
	sbNormal = iota
	sbEsc
	sbCSI
	sbOSC
	sbOSCEsc
	sbSkip1 // ESC ( B, ESC # 8: one more byte to drop
)

// NewScrollback keeps at most max lines (5000 when 0).
func NewScrollback(max int) *Scrollback {
	if max <= 0 {
		max = 5000
	}
	return &Scrollback{max: max, lines: [][]rune{nil}}
}

func (s *Scrollback) cur() *[]rune { return &s.lines[len(s.lines)-1] }

func (s *Scrollback) put(r rune) {
	l := s.cur()
	for len(*l) < s.col {
		*l = append(*l, ' ')
	}
	if s.col < len(*l) {
		(*l)[s.col] = r
	} else {
		*l = append(*l, r)
	}
	s.col++
}

func (s *Scrollback) newline() {
	s.lines = append(s.lines, nil)
	s.col = 0
	if len(s.lines) > s.max {
		s.lines = append([][]rune(nil), s.lines[len(s.lines)-s.max:]...)
	}
}

// Feed adds output of the session.
func (s *Scrollback) Feed(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tail) > 0 {
		p = append(s.tail, p...)
		s.tail = nil
	}
	for len(p) > 0 {
		b := p[0]
		switch s.state {
		case sbEsc:
			p = p[1:]
			switch b {
			case '[':
				s.state, s.csi = sbCSI, s.csi[:0]
			case ']':
				s.state = sbOSC
			case '(', ')', '*', '+', '#':
				s.state = sbSkip1
			default:
				s.state = sbNormal
			}
			continue
		case sbSkip1:
			p, s.state = p[1:], sbNormal
			continue
		case sbCSI:
			p = p[1:]
			if b >= 0x40 && b <= 0x7e {
				s.doCSI(b)
				s.state = sbNormal
			} else if len(s.csi) < 32 {
				s.csi = append(s.csi, b)
			}
			continue
		case sbOSC:
			p = p[1:]
			switch b {
			case 0x07:
				s.state = sbNormal
			case 0x1b:
				s.state = sbOSCEsc
			}
			continue
		case sbOSCEsc:
			s.state = sbNormal // ESC \ ends it; anything else is a broken sequence
			if b != '\\' {
				continue
			}
			p = p[1:]
			continue
		}
		switch {
		case b == 0x1b:
			s.state = sbEsc
			p = p[1:]
		case b == '\n':
			s.newline()
			p = p[1:]
		case b == '\r':
			s.col = 0
			p = p[1:]
		case b == '\b':
			if s.col > 0 {
				s.col--
			}
			p = p[1:]
		case b == '\t':
			for next := (s.col/8 + 1) * 8; s.col < next; {
				s.put(' ')
			}
			p = p[1:]
		case b < 0x20 || b == 0x7f:
			p = p[1:]
		case b < 0x80:
			s.put(rune(b))
			p = p[1:]
		default:
			if !utf8.FullRune(p) {
				s.tail = append([]byte(nil), p...)
				return
			}
			r, n := utf8.DecodeRune(p)
			p = p[n:]
			s.put(r)
			if wide(r) {
				s.col++ // a wide character takes two cells; the second stays empty so cursor moves line up
				s.fixWide()
			}
		}
	}
}

// fixWide keeps a wide character's second cell out of the text: it is marked by a 0 rune that Text drops.
func (s *Scrollback) fixWide() {
	l := s.cur()
	for len(*l) < s.col {
		*l = append(*l, 0)
	}
}

func wide(r rune) bool {
	return r >= 0x1100 && (r <= 0x115f || (r >= 0x2e80 && r <= 0xa4cf) || (r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) || (r >= 0xfe30 && r <= 0xfe6f) || (r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) || (r >= 0x1f300 && r <= 0x1faff) || (r >= 0x20000 && r <= 0x3fffd))
}

func (s *Scrollback) param(i, def int) int {
	n, idx, have := 0, 0, false
	for _, c := range s.csi {
		if c == ';' {
			if idx == i {
				break
			}
			idx++
			n, have = 0, false
			continue
		}
		if c >= '0' && c <= '9' {
			n, have = n*10+int(c-'0'), true
		}
	}
	if idx == i && have {
		return n
	}
	return def
}

func (s *Scrollback) doCSI(final byte) {
	if len(s.csi) > 0 && (s.csi[0] == '?' || s.csi[0] == '>' || s.csi[0] == '=') {
		return // private modes (alternate screen, bracketed paste ...) change nothing in the text
	}
	switch final {
	case 'C':
		s.col += s.param(0, 1)
	case 'D':
		s.col = max(0, s.col-s.param(0, 1))
	case 'G':
		s.col = max(0, s.param(0, 1)-1)
	case 'K':
		l := s.cur()
		switch s.param(0, 0) {
		case 0:
			if s.col < len(*l) {
				*l = (*l)[:s.col]
			}
		case 1:
			for i := 0; i < s.col && i < len(*l); i++ {
				(*l)[i] = ' '
			}
		default:
			*l = nil
		}
	case 'J':
		if p := s.param(0, 0); p == 2 || p == 3 {
			s.lines, s.col = [][]rune{nil}, 0
		}
	case 'H', 'f':
		if len(s.csi) == 0 || (s.param(0, 1) == 1 && s.param(1, 1) == 1) {
			s.col = 0 // home: the next paint overwrites from the line start
		}
	case 'P': // delete characters
		l := s.cur()
		n := s.param(0, 1)
		if s.col < len(*l) {
			*l = append((*l)[:s.col], (*l)[min(len(*l), s.col+n):]...)
		}
	}
}

// Text is the whole scrollback, one line per row, without the trailing spaces.
func (s *Scrollback) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var sb strings.Builder
	for i, l := range s.lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		var row strings.Builder
		for _, r := range l {
			if r != 0 {
				row.WriteRune(r)
			}
		}
		sb.WriteString(strings.TrimRight(row.String(), " "))
	}
	return sb.String()
}
