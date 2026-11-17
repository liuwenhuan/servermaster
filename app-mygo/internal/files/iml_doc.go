package files

// Text of documents: PDF, Word (.docx) and Excel (.xlsx). The text is taken out on this machine, in pure Go, and then
// goes through the same read levels (L2 sample, L3 whole) and the same redaction as any text file: Peek and Full read
// the extracted text instead of the bytes. A PDF without a text layer (a scan) is not processed.

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/xml"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// KindOffice is a Word or Excel file (.docx, .xlsx).
const KindOffice Kind = "office"

// document says whether the text of a file of this kind can be extracted on this machine.
func (k Kind) document() bool { return k == KindPDF || k == KindOffice }

func (a Attachment) isDocument() bool { return a.Kind.document() }

// docError is an error whose text is in the interface language when it is asked for.
type docError int

func (e docError) Error() string {
	switch e {
	case docNoText:
		return i18n.Tr("这个文档里提取不出文字（可能是扫描件或图片 PDF），不做识别处理")
	case docEncrypted:
		return i18n.Tr("这个 PDF 已加密，不能提取文字")
	case docBad:
		return i18n.Tr("文档已损坏，提取不出文字")
	}
	return i18n.Tr("这种文档格式不支持提取文字（支持 PDF、docx、xlsx）")
}

const (
	docNoText docError = iota + 1
	docEncrypted
	docBad
	docUnsupported
)

// Errors of text extraction.
var (
	ErrNoText         error = docNoText
	ErrDocEncrypted   error = docEncrypted
	ErrDocBad         error = docBad
	ErrDocUnsupported error = docUnsupported
)

const (
	maxDocBytes  = 50 << 20 // a document bigger than this is not read
	maxDocText   = 4 << 20  // extracted text is cut here
	maxStreamOut = 32 << 20 // one decompressed stream
)

// ExtractText returns the plain text of a PDF, docx or xlsx attachment. It is RAW (not redacted).
func ExtractText(a Attachment) (string, error) {
	if a.HardDeny {
		return "", ErrHardDeny
	}
	if a.Size > maxDocBytes {
		return "", ErrTooLarge
	}
	r, err := a.open()
	if err != nil {
		return "", err
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, maxDocBytes+1))
	if err != nil {
		return "", err
	}
	return ExtractTextBytes(raw)
}

// ExtractTextBytes is ExtractText on the bytes of a document.
func ExtractTextBytes(raw []byte) (string, error) {
	var text string
	var err error
	switch {
	case bytes.HasPrefix(raw, []byte("%PDF-")):
		text, err = pdfText(raw)
	case bytes.HasPrefix(raw, []byte("PK\x03\x04")):
		text, err = zipText(raw)
	default:
		return "", ErrDocUnsupported
	}
	if err != nil {
		return "", err
	}
	text = tidyText(text)
	if len(text) > maxDocText {
		text = strings.ToValidUTF8(text[:maxDocText], "") + "\n…"
	}
	if usable(text) {
		return text, nil
	}
	return "", ErrNoText
}

// usable says whether the text has real content: enough letters or digits, and not mostly unprintable.
func usable(s string) bool {
	letters, total := 0, 0
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		total++
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letters++
		}
	}
	return letters >= 3 && letters*100 >= total*60
}

// tidyText trims line ends and squeezes runs of blank lines.
func tidyText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(s, "\n")
	var out []string
	blank := 0
	for _, l := range lines {
		l = strings.TrimRightFunc(l, unicode.IsSpace)
		if strings.TrimSpace(l) == "" {
			blank++
			if blank > 1 || len(out) == 0 {
				continue
			}
			out = append(out, "")
			continue
		}
		blank = 0
		out = append(out, l)
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
}

// textReader is what Peek and Full read: the file itself, or for a document its extracted text.
func (a Attachment) textReader() (io.ReadCloser, error) {
	if !a.isDocument() {
		return a.open()
	}
	text, err := ExtractText(a)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(strings.NewReader(text)), nil
}

// ---- docx and xlsx

func zipText(raw []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", ErrDocBad
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	switch {
	case files["word/document.xml"] != nil:
		b, err := readZip(files["word/document.xml"])
		if err != nil {
			return "", ErrDocBad
		}
		return docxText(b), nil
	case files["xl/workbook.xml"] != nil:
		return xlsxText(files)
	}
	return "", ErrDocUnsupported
}

func readZip(f *zip.File) ([]byte, error) {
	if f.UncompressedSize64 > 64<<20 {
		return nil, ErrDocBad
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, 64<<20))
	return b, err
}

func docxText(b []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = false
	var sb strings.Builder
	inT := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inT = true
			case "tab":
				sb.WriteByte('\t')
			case "br", "cr":
				sb.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "p":
				sb.WriteByte('\n')
			case "tc":
				sb.WriteByte('\t')
			}
		case xml.CharData:
			if inT {
				sb.Write(t)
			}
		}
		if sb.Len() > maxDocText*2 {
			break
		}
	}
	return sb.String()
}

func xlsxText(files map[string]*zip.File) (string, error) {
	var shared []string
	if f := files["xl/sharedStrings.xml"]; f != nil {
		if b, err := readZip(f); err == nil {
			shared = sharedStrings(b)
		}
	}
	type sheet struct{ name, file string }
	var sheets []sheet
	rels := map[string]string{}
	if f := files["xl/_rels/workbook.xml.rels"]; f != nil {
		if b, err := readZip(f); err == nil {
			dec := xml.NewDecoder(bytes.NewReader(b))
			for {
				tok, err := dec.Token()
				if err != nil {
					break
				}
				if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
					var id, target string
					for _, at := range se.Attr {
						switch at.Name.Local {
						case "Id":
							id = at.Value
						case "Target":
							target = at.Value
						}
					}
					if strings.HasPrefix(target, "/") {
						rels[id] = strings.TrimPrefix(target, "/")
					} else {
						rels[id] = path.Join("xl", target)
					}
				}
			}
		}
	}
	if b, err := readZip(files["xl/workbook.xml"]); err == nil {
		dec := xml.NewDecoder(bytes.NewReader(b))
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "sheet" {
				var name, id string
				for _, at := range se.Attr {
					switch at.Name.Local {
					case "name":
						name = at.Value
					case "id":
						id = at.Value
					}
				}
				if f := rels[id]; f != "" && files[f] != nil {
					sheets = append(sheets, sheet{name, f})
				}
			}
		}
	}
	if len(sheets) == 0 { // no usable workbook: take the sheets by file name
		var names []string
		for n := range files {
			if strings.HasPrefix(n, "xl/worksheets/") && strings.HasSuffix(n, ".xml") {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		for _, n := range names {
			sheets = append(sheets, sheet{path.Base(n), n})
		}
	}
	var sb strings.Builder
	rows := 0
	for _, sh := range sheets {
		b, err := readZip(files[sh.file])
		if err != nil {
			continue
		}
		sb.WriteString("# " + sh.name + "\n")
		rows += sheetRows(b, shared, &sb, 20000-rows)
		if rows >= 20000 || sb.Len() > maxDocText*2 {
			break
		}
	}
	return sb.String(), nil
}

func sharedStrings(b []byte) []string {
	dec := xml.NewDecoder(bytes.NewReader(b))
	var out []string
	var cur strings.Builder
	inSI, inT, inPh := false, false, 0
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				cur.Reset()
			case "rPh":
				inPh++
			case "t":
				inT = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				out = append(out, cur.String())
				inSI = false
			case "rPh":
				inPh--
			case "t":
				inT = false
			}
		case xml.CharData:
			if inSI && inT && inPh == 0 {
				cur.Write(t)
			}
		}
	}
	return out
}

// colIndex turns the column letters of a cell reference ("AB12") into 0-based index.
func colIndex(ref string) int {
	n := 0
	for _, c := range ref {
		if c >= 'A' && c <= 'Z' {
			n = n*26 + int(c-'A') + 1
		} else if c >= 'a' && c <= 'z' {
			n = n*26 + int(c-'a') + 1
		} else {
			break
		}
	}
	return n - 1
}

func sheetRows(b []byte, shared []string, sb *strings.Builder, budget int) int {
	dec := xml.NewDecoder(bytes.NewReader(b))
	rows := 0
	var cells []string
	var ref, typ string
	var val strings.Builder
	inRow, inV, inT := false, false, false
	for rows < budget {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				inRow, cells = true, cells[:0]
			case "c":
				ref, typ = "", ""
				val.Reset()
				for _, at := range t.Attr {
					switch at.Name.Local {
					case "r":
						ref = at.Value
					case "t":
						typ = at.Value
					}
				}
			case "v":
				inV = true
			case "t":
				inT = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inV = false
			case "t":
				inT = false
			case "c":
				if !inRow {
					break
				}
				s := val.String()
				if typ == "s" {
					if i, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && i >= 0 && i < len(shared) {
						s = shared[i]
					}
				}
				i := colIndex(ref)
				if i < 0 || i > 2000 {
					i = len(cells)
				}
				for len(cells) <= i {
					cells = append(cells, "")
				}
				cells[i] = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s)
			case "row":
				inRow = false
				last := -1
				for i, c := range cells {
					if c != "" {
						last = i
					}
				}
				if last >= 0 {
					sb.WriteString(strings.Join(cells[:last+1], "\t") + "\n")
					rows++
				}
			}
		case xml.CharData:
			if inV || inT {
				val.Write(t)
			}
		}
	}
	return rows
}

// ---- PDF

type (
	pdfName string
	pdfRef  int
	pdfKw   string
	pdfStr  struct {
		b   []byte
		hex bool
	}
	pdfDict map[string]any
)

type pdfObj struct {
	val    any
	stream []byte // raw (still encoded) stream data
	has    bool
}

type pdfLex struct {
	b   []byte
	pos int
}

func isPDFSpace(c byte) bool {
	return c == 0 || c == '\t' || c == '\n' || c == '\f' || c == '\r' || c == ' '
}
func isPDFDelim(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func (l *pdfLex) skip() {
	for l.pos < len(l.b) {
		c := l.b[l.pos]
		if isPDFSpace(c) {
			l.pos++
		} else if c == '%' {
			for l.pos < len(l.b) && l.b[l.pos] != '\n' && l.b[l.pos] != '\r' {
				l.pos++
			}
		} else {
			return
		}
	}
}

// next reads one object; ok is false at the end of the data. A closing bracket comes back as pdfKw("]") or ">>".
func (l *pdfLex) next(depth int) (any, bool) {
	l.skip()
	if l.pos >= len(l.b) || depth > 40 {
		return nil, false
	}
	c := l.b[l.pos]
	switch {
	case c == '/':
		l.pos++
		st := l.pos
		for l.pos < len(l.b) && !isPDFSpace(l.b[l.pos]) && !isPDFDelim(l.b[l.pos]) {
			l.pos++
		}
		return pdfName(unescapeName(string(l.b[st:l.pos]))), true
	case c == '(':
		return l.litString(), true
	case c == '<' && l.pos+1 < len(l.b) && l.b[l.pos+1] == '<':
		l.pos += 2
		d := pdfDict{}
		for {
			k, ok := l.next(depth + 1)
			if !ok {
				return d, true
			}
			if kw, isKw := k.(pdfKw); isKw && kw == ">>" {
				return d, true
			}
			name, isName := k.(pdfName)
			v, ok := l.next(depth + 1)
			if !ok {
				return d, true
			}
			if kw, isKw := v.(pdfKw); isKw && kw == ">>" {
				return d, true
			}
			if isName {
				d[string(name)] = v
			}
		}
	case c == '<':
		l.pos++
		st := l.pos
		for l.pos < len(l.b) && l.b[l.pos] != '>' {
			l.pos++
		}
		h := string(l.b[st:min(l.pos, len(l.b))])
		l.pos++
		return pdfStr{b: hexBytes(h), hex: true}, true
	case c == '>' && l.pos+1 < len(l.b) && l.b[l.pos+1] == '>':
		l.pos += 2
		return pdfKw(">>"), true
	case c == '[':
		l.pos++
		arr := []any{}
		for {
			v, ok := l.next(depth + 1)
			if !ok {
				return arr, true
			}
			if kw, isKw := v.(pdfKw); isKw && kw == "]" {
				return arr, true
			}
			arr = append(arr, v)
		}
	case c == ']':
		l.pos++
		return pdfKw("]"), true
	}
	st := l.pos
	for l.pos < len(l.b) && !isPDFSpace(l.b[l.pos]) && !isPDFDelim(l.b[l.pos]) {
		l.pos++
	}
	if l.pos == st { // a stray delimiter
		l.pos++
		return pdfKw(string(l.b[st:l.pos])), true
	}
	tok := string(l.b[st:l.pos])
	if f, err := strconv.ParseFloat(tok, 64); err == nil {
		// "12 0 R" is a reference
		if n := int(f); float64(n) == f && n >= 0 && isDigits(tok) {
			if end, ok := l.refTail(); ok {
				l.pos = end
				return pdfRef(n), true
			}
		}
		return f, true
	}
	return pdfKw(tok), true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// refTail looks, after an integer, for " <generation> R" and returns the position after the R.
func (l *pdfLex) refTail() (int, bool) {
	p := l.pos
	skipSp := func() {
		for p < len(l.b) && isPDFSpace(l.b[p]) {
			p++
		}
	}
	skipSp()
	st := p
	for p < len(l.b) && l.b[p] >= '0' && l.b[p] <= '9' {
		p++
	}
	if p == st || p-st > 5 {
		return 0, false
	}
	skipSp()
	if p < len(l.b) && l.b[p] == 'R' && (p+1 == len(l.b) || isPDFSpace(l.b[p+1]) || isPDFDelim(l.b[p+1])) {
		return p + 1, true
	}
	return 0, false
}

func unescapeName(s string) string {
	if !strings.Contains(s, "#") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func hexBytes(h string) []byte {
	var nib []byte
	for i := 0; i < len(h); i++ {
		c := h[i]
		switch {
		case c >= '0' && c <= '9':
			nib = append(nib, c-'0')
		case c >= 'a' && c <= 'f':
			nib = append(nib, c-'a'+10)
		case c >= 'A' && c <= 'F':
			nib = append(nib, c-'A'+10)
		}
	}
	if len(nib)%2 == 1 {
		nib = append(nib, 0)
	}
	out := make([]byte, len(nib)/2)
	for i := range out {
		out[i] = nib[2*i]<<4 | nib[2*i+1]
	}
	return out
}

func (l *pdfLex) litString() pdfStr {
	l.pos++ // (
	var out []byte
	depth := 1
	for l.pos < len(l.b) {
		c := l.b[l.pos]
		l.pos++
		switch c {
		case '\\':
			if l.pos >= len(l.b) {
				break
			}
			e := l.b[l.pos]
			l.pos++
			switch e {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case '\r':
				if l.pos < len(l.b) && l.b[l.pos] == '\n' {
					l.pos++
				}
			case '\n':
			default:
				if e >= '0' && e <= '7' {
					v := int(e - '0')
					for k := 0; k < 2 && l.pos < len(l.b) && l.b[l.pos] >= '0' && l.b[l.pos] <= '7'; k++ {
						v = v*8 + int(l.b[l.pos]-'0')
						l.pos++
					}
					out = append(out, byte(v))
				} else {
					out = append(out, e)
				}
			}
		case '(':
			depth++
			out = append(out, c)
		case ')':
			depth--
			if depth == 0 {
				return pdfStr{b: out}
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return pdfStr{b: out}
}

type pdfDoc struct {
	objs   map[int]*pdfObj
	budget int // decompressed bytes still allowed
}

var objRx = regexp.MustCompile(`(?:^|[\r\n\s])(\d{1,9})\s+(\d{1,5})\s+obj\b`)

func parsePDF(raw []byte) *pdfDoc {
	d := &pdfDoc{objs: map[int]*pdfObj{}, budget: 256 << 20}
	for _, m := range objRx.FindAllSubmatchIndex(raw, -1) {
		num, _ := strconv.Atoi(string(raw[m[2]:m[3]]))
		lex := &pdfLex{b: raw, pos: m[1]}
		v, ok := lex.next(0)
		if !ok {
			continue
		}
		o := &pdfObj{val: v}
		if dict, isDict := v.(pdfDict); isDict {
			lex.skip()
			if bytes.HasPrefix(raw[lex.pos:], []byte("stream")) {
				st := lex.pos + 6
				if st < len(raw) && raw[st] == '\r' {
					st++
				}
				if st < len(raw) && raw[st] == '\n' {
					st++
				}
				end := -1
				if n, isNum := dict["Length"].(float64); isNum && int(n) >= 0 && st+int(n) <= len(raw) {
					rest := raw[st+int(n):]
					if t := bytes.TrimLeft(rest[:min(len(rest), 16)], "\r\n "); bytes.HasPrefix(t, []byte("endstream")) {
						end = st + int(n)
					}
				}
				if end < 0 {
					if i := bytes.Index(raw[st:], []byte("endstream")); i >= 0 {
						end = st + i
					}
				}
				if end >= st {
					o.stream, o.has = raw[st:end], true
				}
			}
		}
		if _, dup := d.objs[num]; !dup || o.has { // the first definition wins; a later update does not matter for text
			d.objs[num] = o
		}
	}
	d.expandObjStms()
	return d
}

func (d *pdfDoc) get(v any) any {
	for i := 0; i < 8; i++ {
		r, ok := v.(pdfRef)
		if !ok {
			return v
		}
		o := d.objs[int(r)]
		if o == nil {
			return nil
		}
		v = o.val
	}
	return nil
}

func (d *pdfDoc) dict(v any) pdfDict {
	m, _ := d.get(v).(pdfDict)
	return m
}

// decode returns the decoded data of a stream object (Flate only; no predictors).
func (d *pdfDoc) decode(o *pdfObj) ([]byte, bool) {
	if o == nil || !o.has {
		return nil, false
	}
	dict, _ := o.val.(pdfDict)
	var filters []any
	switch f := d.get(dict["Filter"]).(type) {
	case pdfName:
		filters = []any{f}
	case []any:
		filters = f
	}
	data := o.stream
	for _, f := range filters {
		switch d.get(f) {
		case pdfName("FlateDecode"), pdfName("Fl"):
			if pr := d.dict(dict["DecodeParms"]); pr != nil {
				if p, _ := d.get(pr["Predictor"]).(float64); p > 1 {
					return nil, false
				}
			}
			zr, err := zlib.NewReader(bytes.NewReader(data))
			if err != nil {
				return nil, false
			}
			out, err := io.ReadAll(io.LimitReader(zr, maxStreamOut))
			if len(out) == 0 && err != nil {
				return nil, false
			}
			if d.budget -= len(out); d.budget < 0 {
				return nil, false
			}
			data = out
		default:
			return nil, false
		}
	}
	return data, true
}

func (d *pdfDoc) expandObjStms() {
	var nums []int
	for n, o := range d.objs {
		if dict, ok := o.val.(pdfDict); ok && o.has && dict["Type"] == pdfName("ObjStm") {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	for _, n := range nums {
		o := d.objs[n]
		dict := o.val.(pdfDict)
		data, ok := d.decode(o)
		if !ok {
			continue
		}
		cnt, _ := dict["N"].(float64)
		first, _ := dict["First"].(float64)
		if cnt <= 0 || cnt > 100000 || int(first) > len(data) {
			continue
		}
		head := &pdfLex{b: data[:int(first)]}
		type ent struct{ num, off int }
		var ents []ent
		for i := 0; i < int(cnt); i++ {
			a, ok1 := head.next(0)
			b, ok2 := head.next(0)
			an, isA := a.(float64)
			bn, isB := b.(float64)
			if !ok1 || !ok2 || !isA || !isB {
				break
			}
			ents = append(ents, ent{int(an), int(bn)})
		}
		for _, e := range ents {
			p := int(first) + e.off
			if p < 0 || p >= len(data) {
				continue
			}
			lex := &pdfLex{b: data, pos: p}
			if v, ok := lex.next(0); ok {
				if _, dup := d.objs[e.num]; !dup {
					d.objs[e.num] = &pdfObj{val: v}
				}
			}
		}
	}
}

type pdfFont struct {
	cmap    map[uint32]string
	codeLen int
}

var (
	cmapTokRx  = regexp.MustCompile(`<([0-9A-Fa-f\s]*)>|\[|\]`)
	cmapSectRx = regexp.MustCompile(`(?s)begin(bfchar|bfrange|codespacerange)(.*?)end(?:bfchar|bfrange|codespacerange)`)
)

func utf16Hex(b []byte) string {
	if len(b) == 1 {
		return string(rune(b[0]))
	}
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
	}
	return string(utf16.Decode(u))
}

func beUint(b []byte) uint32 {
	var v uint32
	for _, c := range b {
		v = v<<8 | uint32(c)
	}
	return v
}

func (d *pdfDoc) font(ref any) *pdfFont {
	fd := d.dict(ref)
	if fd == nil {
		return nil
	}
	f := &pdfFont{codeLen: 1}
	if fd["Subtype"] == pdfName("Type0") {
		f.codeLen = 2
	}
	tu, _ := fd["ToUnicode"].(pdfRef)
	if o := d.objs[int(tu)]; o != nil {
		if data, ok := d.decode(o); ok {
			f.cmap = map[uint32]string{}
			f.parseCMap(data)
		}
	}
	return f
}

func (f *pdfFont) parseCMap(data []byte) {
	for _, sec := range cmapSectRx.FindAllSubmatch(data, -1) {
		var toks [][]byte // hex contents; nil entries stand for "[" and "]"
		for _, t := range cmapTokRx.FindAllSubmatch(sec[2], -1) {
			switch string(t[0]) {
			case "[":
				toks = append(toks, []byte("["))
			case "]":
				toks = append(toks, []byte("]"))
			default:
				toks = append(toks, append([]byte("<"), t[1]...))
			}
		}
		hexAt := func(i int) ([]byte, bool) {
			if i >= len(toks) || len(toks[i]) == 0 || toks[i][0] != '<' {
				return nil, false
			}
			return hexBytes(string(toks[i][1:])), true
		}
		switch string(sec[1]) {
		case "codespacerange":
			if lo, ok := hexAt(0); ok && len(lo) > 0 && len(lo) <= 4 {
				f.codeLen = len(lo)
			}
		case "bfchar":
			for i := 0; i+1 < len(toks); i += 2 {
				src, ok1 := hexAt(i)
				dst, ok2 := hexAt(i + 1)
				if ok1 && ok2 && len(src) > 0 && len(src) <= 4 {
					f.cmap[beUint(src)] = utf16Hex(dst)
				}
			}
		case "bfrange":
			for i := 0; i+2 < len(toks); {
				lo, ok1 := hexAt(i)
				hi, ok2 := hexAt(i + 1)
				if !ok1 || !ok2 || len(lo) == 0 || len(lo) > 4 {
					break
				}
				l, h := beUint(lo), beUint(hi)
				if h < l || h-l > 65535 {
					i += 3
					continue
				}
				if string(toks[i+2]) == "[" {
					j, n := i+3, uint32(0)
					for j < len(toks) && string(toks[j]) != "]" {
						if dst, ok := hexAt(j); ok && l+n <= h {
							f.cmap[l+n] = utf16Hex(dst)
						}
						n++
						j++
					}
					i = j + 1
					continue
				}
				if dst, ok := hexAt(i + 2); ok && len(dst) > 0 {
					base := []rune(utf16Hex(dst))
					for c := l; c <= h; c++ {
						r := append([]rune(nil), base...)
						r[len(r)-1] += rune(c - l)
						f.cmap[c] = string(r)
					}
				}
				i += 3
			}
		}
	}
}

// show decodes a string shown with this font.
func (f *pdfFont) show(s pdfStr) string {
	b := s.b
	if f == nil || f.cmap == nil {
		if len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF {
			return utf16Hex(b[2:])
		}
		if f != nil && f.codeLen == 2 { // a two-byte font without a map: the codes mean nothing here
			return ""
		}
		var sb strings.Builder
		for _, c := range b {
			if c >= 32 && c != 127 {
				sb.WriteRune(rune(c)) // Latin-1, close enough to WinAnsi for text
			}
		}
		return sb.String()
	}
	n := max(1, f.codeLen)
	var sb strings.Builder
	for i := 0; i+n <= len(b); i += n {
		if r, ok := f.cmap[beUint(b[i:i+n])]; ok {
			sb.WriteString(r)
		}
	}
	return sb.String()
}

func pdfText(raw []byte) (string, error) {
	if bytes.Contains(raw, []byte("/Encrypt")) {
		return "", ErrDocEncrypted
	}
	d := parsePDF(raw)
	if len(d.objs) == 0 {
		return "", ErrDocBad
	}
	type page struct {
		contents any
		res      pdfDict
	}
	var pages []page
	seen := map[int]bool{}
	var walk func(v any, res pdfDict, depth int)
	walk = func(v any, res pdfDict, depth int) {
		if r, ok := v.(pdfRef); ok {
			if seen[int(r)] {
				return
			}
			seen[int(r)] = true
		}
		nd := d.dict(v)
		if nd == nil || depth > 30 {
			return
		}
		if r := d.dict(nd["Resources"]); r != nil {
			res = r
		}
		if nd["Type"] == pdfName("Pages") || nd["Kids"] != nil {
			kids, _ := d.get(nd["Kids"]).([]any)
			for _, k := range kids {
				walk(k, res, depth+1)
			}
			return
		}
		pages = append(pages, page{nd["Contents"], res})
	}
	var roots []int
	for n, o := range d.objs {
		if dict, ok := o.val.(pdfDict); ok && dict["Type"] == pdfName("Pages") && dict["Parent"] == nil {
			roots = append(roots, n)
		}
	}
	sort.Ints(roots)
	for _, n := range roots {
		walk(pdfRef(n), nil, 0)
	}
	if len(pages) == 0 { // no page tree found: every page object in file order
		var nums []int
		for n, o := range d.objs {
			if dict, ok := o.val.(pdfDict); ok && dict["Type"] == pdfName("Page") {
				nums = append(nums, n)
			}
		}
		sort.Ints(nums)
		for _, n := range nums {
			walk(pdfRef(n), nil, 0)
		}
	}
	if len(pages) == 0 {
		return "", ErrNoText
	}
	fonts := map[int]*pdfFont{}
	var sb strings.Builder
	for pi, pg := range pages {
		var content []byte
		var refs []any
		switch c := d.get(pg.contents).(type) {
		case []any:
			refs = c
		default:
			refs = []any{pg.contents}
		}
		for _, r := range refs {
			if ref, ok := r.(pdfRef); ok {
				if data, ok := d.decode(d.objs[int(ref)]); ok {
					content = append(content, data...)
					content = append(content, '\n')
				}
			}
		}
		fmap := map[string]*pdfFont{}
		for name, fr := range d.dict(pg.res["Font"]) {
			if ref, ok := fr.(pdfRef); ok {
				f, cached := fonts[int(ref)]
				if !cached {
					f = d.font(ref)
					fonts[int(ref)] = f
				}
				fmap[name] = f
			}
		}
		if pi > 0 && sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		pdfContentText(content, fmap, &sb)
		if sb.Len() > maxDocText*2 {
			break
		}
	}
	return sb.String(), nil
}

func pdfContentText(content []byte, fonts map[string]*pdfFont, sb *strings.Builder) {
	lex := &pdfLex{b: content}
	var stack []any
	var cur *pdfFont
	lastY := 0.0
	haveY := false
	space := func() {
		if s := sb.String(); len(s) > 0 && s[len(s)-1] != ' ' && s[len(s)-1] != '\n' {
			sb.WriteByte(' ')
		}
	}
	newline := func() {
		if s := sb.String(); len(s) > 0 && s[len(s)-1] != '\n' {
			sb.WriteByte('\n')
		}
	}
	num := func(i int) float64 {
		if i >= 0 && i < len(stack) {
			f, _ := stack[i].(float64)
			return f
		}
		return 0
	}
	for sb.Len() < maxDocText*2 {
		v, ok := lex.next(0)
		if !ok {
			return
		}
		kw, isKw := v.(pdfKw)
		if !isKw {
			stack = append(stack, v)
			if len(stack) > 64 {
				stack = stack[1:]
			}
			continue
		}
		switch kw {
		case "Tf":
			if len(stack) >= 2 {
				if n, ok := stack[len(stack)-2].(pdfName); ok {
					cur = fonts[string(n)]
				}
			}
		case "Tj", "'", "\"":
			if kw != "Tj" {
				newline()
			}
			if len(stack) > 0 {
				if s, ok := stack[len(stack)-1].(pdfStr); ok {
					sb.WriteString(cur.show(s))
				}
			}
		case "TJ":
			if len(stack) > 0 {
				if arr, ok := stack[len(stack)-1].([]any); ok {
					for _, el := range arr {
						switch e := el.(type) {
						case pdfStr:
							sb.WriteString(cur.show(e))
						case float64:
							if e < -250 {
								space()
							}
						}
					}
				}
			}
		case "Td", "TD":
			ty := num(len(stack) - 1)
			tx := num(len(stack) - 2)
			switch {
			case ty != 0:
				newline()
			case tx > 0:
				space()
			}
		case "T*":
			newline()
		case "Tm":
			y := num(len(stack) - 1)
			if haveY && y != lastY {
				newline()
			} else if haveY {
				space()
			}
			lastY, haveY = y, true
		case "ET":
			newline()
			haveY = false
		case "BI": // inline image: skip to EI
			if i := bytes.Index(content[lex.pos:], []byte("\nEI")); i >= 0 {
				lex.pos += i + 3
			}
		}
		stack = stack[:0]
	}
}
