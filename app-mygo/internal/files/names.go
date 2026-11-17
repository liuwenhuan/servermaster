package files

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// baseOf is the last element of a path with either kind of separator.
func baseOf(raw string) string {
	if i := strings.LastIndexAny(raw, `/\`); i >= 0 {
		raw = raw[i+1:]
	}
	return raw
}

func isBidi(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C ||
		r == 0xFEFF || (r >= 0x200B && r <= 0x200D)
}

// DisplayName is the name shown to the user and given to the model: the base name only (no folders, which often
// hold a user name), with control characters, newlines and bidirectional marks made visible as escapes.
func DisplayName(raw string) string {
	if s := visible(baseOf(raw), 120); s != "" {
		return s
	}
	return "file"
}

// visible makes control characters, newlines and bidirectional marks of s visible as escapes, and cuts it to max runes.
func visible(raw string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range raw {
		if n >= max {
			b.WriteString("…")
			break
		}
		n++
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == utf8.RuneError:
			b.WriteString(`�`)
		case r < 0x80 && (unicode.IsControl(r)):
			fmt.Fprintf(&b, `\x%02x`, r)
		case unicode.IsControl(r) || isBidi(r) || r == 0x2028 || r == 0x2029:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// RemoteName makes a name safe to use as a file name on a server: base name only; control characters, separators,
// quotes, shell metacharacters and wildcards become "_"; it does not start with "-" or "." (a "_" is put in front);
// at most 120 bytes with the extension kept; "file" when nothing is left.
func RemoteName(raw string) string {
	raw = strings.TrimSpace(baseOf(raw))
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r == utf8.RuneError, unicode.IsControl(r), isBidi(r), r == 0x2028, r == 0x2029:
			b.WriteByte('_')
		case strings.ContainsRune("/\\\"'`;&|$<>*?!#(){}[]~^:%=,", r), unicode.IsSpace(r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	s := strings.TrimRight(b.String(), ". ")
	if s == "" {
		return "file"
	}
	if s[0] == '-' || s[0] == '.' {
		s = "_" + s
	}
	if len(s) > 120 {
		ext := ""
		if i := strings.LastIndexByte(s, '.'); i > 0 && len(s)-i <= 16 {
			ext = s[i:]
			s = s[:i]
		}
		room := 120 - len(ext)
		if len(s) > room {
			s = s[:room]
			for !utf8.ValidString(s) && len(s) > 0 {
				s = s[:len(s)-1]
			}
		}
		s += ext
	}
	return s
}
