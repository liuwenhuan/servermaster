package i18n

import "unicode/utf16"

// splitMultiSZ splits a list of UTF-16 strings, each ended by a NUL, the list ended by an empty one.
func splitMultiSZ(buf []uint16) []string {
	var out []string
	for start := 0; start < len(buf); {
		end := start
		for end < len(buf) && buf[end] != 0 {
			end++
		}
		if end == start {
			break
		}
		out = append(out, string(utf16.Decode(buf[start:end])))
		start = end + 1
	}
	return out
}
