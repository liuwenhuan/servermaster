package actions

import (
	"bytes"
	"compress/zlib"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/vpsmaster/app-mygo/internal/duedate"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// A small PDF text extractor for bills: it reads the Flate-compressed (or plain) content streams and collects the text
// shown with Tj/TJ. It works on simple text PDFs (most invoices made by billing systems). Scanned bills, and PDFs whose
// fonts use their own glyph numbers (typical for Chinese text), give nothing usable: that is reported, never guessed.

func impIsPDF(data []byte) bool {
	return bytes.HasPrefix(bytes.TrimLeft(data, "\x00 \r\n\t"), []byte("%PDF-"))
}

const impPDFMaxStream = 16 << 20

func impPDFText(data []byte) (string, error) {
	var out strings.Builder
	rest := data
	streams := 0
	for streams < 5000 {
		i := bytes.Index(rest, []byte("stream"))
		if i < 0 {
			break
		}
		// "endstream" contains "stream": skip those
		if i >= 3 && bytes.Equal(rest[i-3:i], []byte("end")) {
			rest = rest[i+6:]
			continue
		}
		dictStart := max(0, i-600)
		dict := rest[dictStart:i]
		if j := bytes.LastIndex(dict, []byte("obj")); j >= 0 {
			dict = dict[j:]
		}
		body := rest[i+6:]
		body = bytes.TrimPrefix(bytes.TrimPrefix(body, []byte("\r")), []byte("\n"))
		end := bytes.Index(body, []byte("endstream"))
		if end < 0 {
			break
		}
		raw := body[:end]
		rest = body[end+9:]
		streams++
		if bytes.Contains(dict, []byte("/Image")) || bytes.Contains(dict, []byte("/XRef")) || bytes.Contains(dict, []byte("/ObjStm")) {
			continue
		}
		content := raw
		if bytes.Contains(dict, []byte("/FlateDecode")) {
			zr, err := zlib.NewReader(bytes.NewReader(raw))
			if err != nil {
				continue
			}
			b, _ := io.ReadAll(io.LimitReader(zr, impPDFMaxStream))
			content = b
		} else if bytes.Contains(dict, []byte("/Filter")) {
			continue // another encoding
		}
		if !bytes.Contains(content, []byte("BT")) {
			continue
		}
		out.WriteString(impPDFContent(content))
		out.WriteByte('\n')
	}
	text := out.String()
	letters := 0
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letters++
		}
	}
	if letters < 20 {
		return "", errors.New(i18n.Tr("无法从 PDF 提取文字（可能是扫描件，或字体编码不支持）。请改用账单的 CSV，或手动录入"))
	}
	return text, nil
}

// impPDFContent walks one content stream and returns the text of its show-text operators, one line per text move.
func impPDFContent(c []byte) string {
	var out, pend strings.Builder
	flush := func() {
		if pend.Len() > 0 {
			out.WriteString(pend.String())
			pend.Reset()
		}
	}
	nl := func() {
		flush()
		if s := out.String(); s != "" && !strings.HasSuffix(s, "\n") {
			out.WriteByte('\n')
		}
	}
	i := 0
	var arr bool
	for i < len(c) {
		switch ch := c[i]; {
		case ch == '(':
			s, n := impPDFString(c[i:])
			pend.WriteString(s)
			i += n
		case ch == '<' && i+1 < len(c) && c[i+1] == '<':
			i += 2
		case ch == '<':
			j := bytes.IndexByte(c[i:], '>')
			if j < 0 {
				return out.String()
			}
			pend.WriteString(impPDFHex(c[i+1 : i+j]))
			i += j + 1
		case ch == '[':
			arr = true
			i++
		case ch == ']':
			arr = false
			i++
		case ch == '-' || (ch >= '0' && ch <= '9') || ch == '.':
			j := i + 1
			for j < len(c) && (c[j] >= '0' && c[j] <= '9' || c[j] == '.') {
				j++
			}
			if arr && ch == '-' && j-i >= 4 { // a big negative kerning is a space
				pend.WriteByte(' ')
			}
			i = j
		case ch == '%':
			for i < len(c) && c[i] != '\n' && c[i] != '\r' {
				i++
			}
		case ch == '/':
			i++
			for i < len(c) && !strings.ContainsRune(" \t\r\n/[]()<>", rune(c[i])) {
				i++
			}
		case (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '\'' || ch == '"' || ch == '*':
			j := i + 1
			for j < len(c) && ((c[j] >= 'a' && c[j] <= 'z') || (c[j] >= 'A' && c[j] <= 'Z') || c[j] == '*' || c[j] == '\'' || c[j] == '"') {
				j++
			}
			switch string(c[i:j]) {
			case "Tj", "TJ":
				flush()
			case "'", "\"":
				nl()
			case "Td", "TD", "T*", "Tm", "ET", "BT":
				nl()
			default:
				// font, colour … operators: the text before them (if any) is dropped only when it was an operand
			}
			i = j
		default:
			i++
		}
	}
	nl()
	return out.String()
}

// impPDFString reads a (literal string) at the start of b and returns its text and the bytes used.
func impPDFString(b []byte) (string, int) {
	var sb strings.Builder
	depth := 0
	i := 0
	for i < len(b) {
		c := b[i]
		switch {
		case c == '\\' && i+1 < len(b):
			i++
			switch d := b[i]; d {
			case 'n':
				sb.WriteByte('\n')
			case 'r', 't', 'b', 'f':
				sb.WriteByte(' ')
			case '0', '1', '2', '3', '4', '5', '6', '7':
				v, k := 0, 0
				for k < 3 && i < len(b) && b[i] >= '0' && b[i] <= '7' {
					v = v*8 + int(b[i]-'0')
					i++
					k++
				}
				i--
				sb.WriteRune(rune(v))
			case '\n', '\r':
			default:
				sb.WriteRune(rune(d))
			}
		case c == '(':
			if depth > 0 {
				sb.WriteByte('(')
			}
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return sb.String(), i + 1
			}
			sb.WriteByte(')')
		default:
			if c < 0x80 {
				sb.WriteByte(c)
			} else {
				sb.WriteRune(rune(c)) // Latin-1 / WinAnsi
			}
		}
		i++
	}
	return sb.String(), len(b)
}

// impPDFHex reads <48656C6C6F>: one-byte characters only. Two-byte glyph numbers (CID fonts) cannot be read.
func impPDFHex(h []byte) string {
	var raw []byte
	var cur, n int
	for _, c := range h {
		var v int
		switch {
		case c >= '0' && c <= '9':
			v = int(c - '0')
		case c >= 'a' && c <= 'f':
			v = int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v = int(c-'A') + 10
		default:
			continue
		}
		cur = cur<<4 | v
		if n++; n == 2 {
			raw = append(raw, byte(cur))
			cur, n = 0, 0
		}
	}
	var sb strings.Builder
	for _, b := range raw {
		if b >= 0x20 && b < 0x7f {
			sb.WriteByte(b)
		}
	}
	if sb.Len() < len(raw)*3/4 {
		return ""
	}
	return sb.String()
}

var (
	impIPRx      = regexp.MustCompile(`\b(\d{1,3}\.){3}\d{1,3}\b`)
	impMoneyRx   = regexp.MustCompile(`(?i)(US\$|HK\$|[$¥￥€£]|USD|CNY|RMB|EUR|GBP|HKD|JPY)?\s?(\d{1,3}(?:,\d{3})+(?:\.\d{1,2})?|\d+(?:\.\d{1,2})?)\s?(USD|CNY|RMB|EUR|GBP|HKD|JPY|元)?`)
	impTotalRx   = regexp.MustCompile(`(?i)total|amount due|balance due|grand|合计|总计|应付|实付|总额|金额`)
	impDueLineRx = regexp.MustCompile(`(?i)due|expir|renew|到期|续费|next`)
	impDateRx    = regexp.MustCompile(`(?i)\d{4}\s?[-/.年]\s?\d{1,2}\s?[-/.月]\s?\d{1,2}日?|\d{1,2}[-/.]\d{1,2}[-/.]\d{4}|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\.?\s+\d{1,2},?\s+\d{4}|\d{1,2}\s+(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\.?\s+\d{4}`)
	impCycleWdRx = regexp.MustCompile(`(?i)\b(monthly|quarterly|semi-?annual(?:ly)?|annual(?:ly)?|yearly|biennial(?:ly)?)\b|月付|季付|半年付|年付`)
)

// impPDFTable turns the text of a bill into a one-row table: the server (named by the call, or the one address of the
// text that is a known server), the total, the due date and the cycle. Whatever it cannot find is left empty and shows
// up as a problem of the row, for the user to settle.
func impPDFTable(text string, servers []store.Server, server string) (impTable, error) {
	t := impTable{Format: "pdf", Header: []string{"server", "amount", "due", "cycle"}}
	ref := strings.TrimSpace(server)
	if ref == "" {
		found := map[string]bool{}
		for _, ip := range impIPRx.FindAllString(text, -1) {
			for _, s := range servers {
				if s.Host == ip {
					found[ip] = true
				}
			}
		}
		if len(found) == 1 {
			for ip := range found {
				ref = ip
			}
		}
	}
	amount, due, cycle := "", "", ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if impTotalRx.MatchString(line) {
			if ms := impMoneyRx.FindAllStringSubmatch(line, -1); len(ms) > 0 {
				m := ms[len(ms)-1]
				amount = strings.TrimSpace(m[1] + m[2] + " " + m[3])
			}
		}
		if due == "" && impDueLineRx.MatchString(line) {
			if d := impDateRx.FindString(line); d != "" {
				if v, ok := duedate.Parse(d, time.Now()); ok {
					due = v
				}
			}
		}
		if cycle == "" {
			if m := impCycleWdRx.FindString(line); m != "" {
				cycle = m
			}
		}
	}
	if amount == "" {
		return t, errors.New(i18n.Tr("PDF 里没有找到金额（合计/Total）。请改用账单的 CSV，或手动录入"))
	}
	t.Rows = []impRawRow{{Line: 1, Cells: []string{ref, amount, due, cycle}}}
	return t, nil
}
