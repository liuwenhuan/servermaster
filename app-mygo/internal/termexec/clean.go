package termexec

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Clean turns what a terminal received into the text a person saw: escape sequences are removed, "\r\n" is a newline,
// a lone "\r" returns to the start of the line (what follows overwrites, so a progress bar keeps its last state), "\b"
// steps back, ESC[K clears to the end of the line, other control characters are dropped.
// final says no more bytes will follow: an escape sequence or character cut off at the end is then dropped, otherwise it
// is returned in rest to be put in front of the next piece.
func Clean(raw []byte, final bool) (text string, rest []byte) {
	var out strings.Builder
	var line []rune
	col := 0
	flush := func() {
		out.WriteString(string(line))
		out.WriteByte('\n')
		line, col = line[:0], 0
	}
	put := func(r rune) {
		if col < len(line) {
			line[col] = r
		} else {
			line = append(line, r)
		}
		col++
	}
	i := 0
	for i < len(raw) {
		b := raw[i]
		switch {
		case b == 0x1b:
			n, ok := escLen(raw[i:])
			if !ok { // cut off
				if !final {
					rest = append([]byte(nil), raw[i:]...)
					i = len(raw)
					continue
				}
				i = len(raw)
				continue
			}
			seq := raw[i : i+n]
			if len(seq) >= 3 && seq[1] == '[' && seq[len(seq)-1] == 'K' {
				switch string(seq[2 : len(seq)-1]) {
				case "", "0":
					line = line[:min(col, len(line))]
				case "2":
					line = line[:0]
				}
			}
			i += n
		case b == '\n':
			flush()
			i++
		case b == '\r':
			col = 0
			i++
		case b == '\b':
			if col > 0 {
				col--
			}
			i++
		case b == '\t':
			put('\t')
			i++
		case b < 0x20 || b == 0x7f:
			i++
		case b < 0x80:
			put(rune(b))
			i++
		default:
			if !utf8.FullRune(raw[i:]) {
				if !final {
					rest = append([]byte(nil), raw[i:]...)
					i = len(raw)
					continue
				}
				i = len(raw)
				continue
			}
			r, n := utf8.DecodeRune(raw[i:])
			if r == utf8.RuneError && n == 1 {
				r = '�'
			}
			put(r)
			i += n
		}
	}
	out.WriteString(string(line))
	return out.String(), rest
}

// escLen returns the length of the escape sequence at the start of b (b[0] is ESC); ok is false when it is cut off.
func escLen(b []byte) (n int, ok bool) {
	if len(b) < 2 {
		return 0, false
	}
	switch b[1] {
	case '[': // CSI: parameters 0x30-0x3f, intermediates 0x20-0x2f, final 0x40-0x7e
		for i := 2; i < len(b); i++ {
			if b[i] >= 0x40 && b[i] <= 0x7e {
				return i + 1, true
			}
			if b[i] < 0x20 || b[i] > 0x3f {
				return i, true // malformed: drop what there is
			}
		}
		return 0, false
	case ']', 'P', 'X', '^', '_': // OSC, DCS, SOS, PM, APC: up to BEL or ST
		for i := 2; i < len(b); i++ {
			if b[i] == 0x07 {
				return i + 1, true
			}
			if b[i] == 0x1b {
				if i+1 >= len(b) {
					return 0, false
				}
				if b[i+1] == '\\' {
					return i + 2, true
				}
				return i, true
			}
		}
		return 0, false
	case '(', ')', '*', '+', '#', '%', ' ': // charset and similar: one more byte
		if len(b) < 3 {
			return 0, false
		}
		return 3, true
	}
	return 2, true
}

// Limit shortens text to about max bytes, keeping its head and its tail (the tail is the larger part, for it is
// where a command's result is). omitted is how many bytes were cut.
func Limit(text string, max int) (out string, omitted int) {
	if max <= 0 || len(text) <= max {
		return text, 0
	}
	head := max / 3
	tail := max - head
	h := cutBack(text, head)
	t := cutFront(text, len(text)-tail)
	omitted = len(text) - len(h) - len(t)
	// do not cut in the middle of a line when there is a line break close by
	return h + fmt.Sprintf("\n[… %d bytes omitted …]\n", omitted) + t, omitted
}

// cutBack returns text[:n] without a split character at the end.
func cutBack(s string, n int) string {
	for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// cutFront returns s[n:] without a split character at the start.
func cutFront(s string, n int) string {
	for n < len(s) && !utf8.RuneStart(s[n]) {
		n++
	}
	return s[n:]
}

// SignalName names the signal a shell's exit code stands for (128+n), "" when it is not one.
func SignalName(code int) string {
	if code <= 128 || code > 128+31 {
		return ""
	}
	names := map[int]string{1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 6: "SIGABRT", 7: "SIGBUS", 8: "SIGFPE", 9: "SIGKILL",
		10: "SIGUSR1", 11: "SIGSEGV", 12: "SIGUSR2", 13: "SIGPIPE", 14: "SIGALRM", 15: "SIGTERM"}
	return names[code-128]
}

// LastLines returns the last n lines of text.
func LastLines(text string, n int) string {
	text = strings.TrimRight(text, "\n")
	lines := strings.Split(text, "\n")
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
