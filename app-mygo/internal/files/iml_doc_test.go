package files

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// imlPDF builds a small PDF from objects (number -> body, with the stream given separately).
type imlPDFObj struct {
	body   string
	stream []byte
}

func imlBuildPDF(objs map[int]imlPDFObj, extraTrailer string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.5\n")
	for n := 1; n <= 20; n++ {
		o, ok := objs[n]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "%d 0 obj\n%s\n", n, o.body)
		if o.stream != nil {
			b.WriteString("stream\n")
			b.Write(o.stream)
			b.WriteString("\nendstream\n")
		}
		b.WriteString("endobj\n")
	}
	fmt.Fprintf(&b, "trailer\n<< /Root 1 0 R %s>>\n%%%%EOF\n", extraTrailer)
	return b.Bytes()
}

func imlFlate(s string) []byte {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	w.Write([]byte(s))
	w.Close()
	return b.Bytes()
}

func imlSimplePDF(content string, compress bool) []byte {
	stream := []byte(content)
	filter := ""
	if compress {
		stream, filter = imlFlate(content), "/Filter /FlateDecode "
	}
	return imlBuildPDF(map[int]imlPDFObj{
		1: {body: "<< /Type /Catalog /Pages 2 0 R >>"},
		2: {body: "<< /Type /Pages /Kids [3 0 R 6 0 R] /Count 2 >>"},
		3: {body: "<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>"},
		4: {body: fmt.Sprintf("<< %s/Length %d >>", filter, len(stream)), stream: stream},
		5: {body: "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"},
		6: {body: "<< /Type /Page /Parent 2 0 R /Contents 7 0 R /Resources << /Font << /F1 5 0 R >> >> >>"},
		7: {body: "<< /Length 62 >>", stream: []byte("BT /F1 12 Tf 72 700 Td (Page two says: disk is full) Tj ET")},
	}, "")
}

func TestPDFTextPlainAndCompressed(t *testing.T) {
	content := "BT /F1 12 Tf 72 700 Td (Hello \\(World\\) from the PDF) Tj 0 -14 Td [(Sec) -20 (ond) -400 (line)] TJ ET"
	for _, compress := range []bool{false, true} {
		text, err := ExtractTextBytes(imlSimplePDF(content, compress))
		if err != nil {
			t.Fatalf("compress=%v: %v", compress, err)
		}
		for _, want := range []string{"Hello (World) from the PDF", "Second line", "Page two says: disk is full"} {
			if !strings.Contains(text, want) {
				t.Errorf("compress=%v: %q is not in %q", compress, want, text)
			}
		}
		if strings.Index(text, "Hello") > strings.Index(text, "Page two") {
			t.Errorf("pages out of order: %q", text)
		}
	}
}

func TestPDFTextToUnicodeFont(t *testing.T) {
	cmap := `/CIDInit /ProcSet findresource begin 12 dict begin begincmap
1 begincodespacerange <0000> <FFFF> endcodespacerange
2 beginbfchar <0001> <0048> <0002> <0069> endbfchar
2 beginbfrange <0003> <0005> <0041> <0010> <0011> [<4E2D> <6587>] endbfrange
endcmap`
	content := "BT /F1 12 Tf 72 700 Td <00010002000300040005> Tj 0 -14 Td <00100011> Tj ET"
	pdf := imlBuildPDF(map[int]imlPDFObj{
		1: {body: "<< /Type /Catalog /Pages 2 0 R >>"},
		2: {body: "<< /Type /Pages /Kids [3 0 R] /Count 1 >>"},
		3: {body: "<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>"},
		4: {body: fmt.Sprintf("<< /Length %d >>", len(content)), stream: []byte(content)},
		5: {body: "<< /Type /Font /Subtype /Type0 /BaseFont /Sub /Encoding /Identity-H /ToUnicode 6 0 R >>"},
		6: {body: fmt.Sprintf("<< /Length %d >>", len(cmap)), stream: []byte(cmap)},
	}, "")
	text, err := ExtractTextBytes(pdf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "HiABC") || !strings.Contains(text, "中文") {
		t.Errorf("got %q", text)
	}
}

func TestPDFObjectStream(t *testing.T) {
	// the page objects live in a compressed object stream (PDF 1.5)
	inner := "<< /Type /Pages /Kids [3 0 R] /Count 1 >> << /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >> << /Type /Font /Subtype /Type1 /BaseFont /Courier >>"
	i1 := strings.Index(inner, "<< /Type /Page ")
	i2 := strings.Index(inner, "<< /Type /Font")
	header := fmt.Sprintf("2 0 3 %d 5 %d ", i1, i2)
	body := header + inner
	content := "BT /F1 12 Tf (Compressed object stream text) Tj ET"
	pdf := imlBuildPDF(map[int]imlPDFObj{
		1: {body: "<< /Type /Catalog /Pages 2 0 R >>"},
		4: {body: fmt.Sprintf("<< /Length %d >>", len(content)), stream: []byte(content)},
		6: {body: fmt.Sprintf("<< /Type /ObjStm /N 3 /First %d /Filter /FlateDecode /Length 0 >>", len(header)), stream: imlFlate(body)},
	}, "")
	text, err := ExtractTextBytes(pdf)
	if err != nil || !strings.Contains(text, "Compressed object stream text") {
		t.Fatalf("%q %v", text, err)
	}
}

func TestPDFScanAndEncrypted(t *testing.T) {
	scan := imlBuildPDF(map[int]imlPDFObj{
		1: {body: "<< /Type /Catalog /Pages 2 0 R >>"},
		2: {body: "<< /Type /Pages /Kids [3 0 R] /Count 1 >>"},
		3: {body: "<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /XObject << /Im0 5 0 R >> >> >>"},
		4: {body: "<< /Length 30 >>", stream: []byte("q 600 0 0 800 0 0 cm /Im0 Do Q")},
		5: {body: "<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length 1 >>", stream: []byte{0}},
	}, "")
	if _, err := ExtractTextBytes(scan); !errors.Is(err, ErrNoText) {
		t.Errorf("scan: %v, want ErrNoText", err)
	}
	enc := imlBuildPDF(map[int]imlPDFObj{1: {body: "<< /Type /Catalog >>"}}, "/Encrypt 9 0 R ")
	if _, err := ExtractTextBytes(enc); !errors.Is(err, ErrDocEncrypted) {
		t.Errorf("encrypted: %v, want ErrDocEncrypted", err)
	}
	if _, err := ExtractTextBytes([]byte("%PDF-1.4\nnothing here")); err == nil {
		t.Error("a PDF without objects must fail")
	}
	// a two-byte font without a map gives no text rather than garbage
	garbled := imlBuildPDF(map[int]imlPDFObj{
		1: {body: "<< /Type /Catalog /Pages 2 0 R >>"},
		2: {body: "<< /Type /Pages /Kids [3 0 R] /Count 1 >>"},
		3: {body: "<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>"},
		4: {body: "<< /Length 40 >>", stream: []byte("BT /F1 12 Tf <0102030405060708> Tj ET")},
		5: {body: "<< /Type /Font /Subtype /Type0 /Encoding /Identity-H >>"},
	}, "")
	if _, err := ExtractTextBytes(garbled); !errors.Is(err, ErrNoText) {
		t.Errorf("unmapped font: %v, want ErrNoText", err)
	}
}

func imlZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for n, c := range files {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(c))
	}
	zw.Close()
	return b.Bytes()
}

func TestDocxText(t *testing.T) {
	doc := `<?xml version="1.0"?><w:document xmlns:w="x"><w:body>
<w:p><w:r><w:t>Server inventory</w:t></w:r></w:p>
<w:p><w:r><w:t xml:space="preserve">root password is </w:t></w:r><w:r><w:t>hunter2</w:t></w:r><w:r><w:tab/><w:t>(old)</w:t></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>web-1</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>10.0.0.5</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`
	text, err := ExtractTextBytes(imlZip(t, map[string]string{"word/document.xml": doc, "[Content_Types].xml": "<x/>"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Server inventory\n", "root password is hunter2\t(old)", "web-1", "10.0.0.5"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in %q", want, text)
		}
	}
}

func TestXlsxText(t *testing.T) {
	files := map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="r"><sheets><sheet name="Hosts" sheetId="1" r:id="rId1"/><sheet name="Costs" sheetId="2" r:id="rId2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Target="worksheets/sheet2.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<sst><si><t>name</t></si><si><t>ip</t></si><si><r><t>web</t></r><r><t>-1</t></r></si><si><t>10.0.0.5</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
<row r="2"><c r="A2" t="s"><v>2</v></c><c r="C2" t="s"><v>3</v></c></row>
</sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml": `<worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>monthly</t></is></c><c r="B1"><v>12.5</v></c></row></sheetData></worksheet>`,
	}
	text, err := ExtractTextBytes(imlZip(t, files))
	if err != nil {
		t.Fatal(err)
	}
	want := "# Hosts\nname\tip\nweb-1\t\t10.0.0.5\n# Costs\nmonthly\t12.5\n"
	if text != want {
		t.Errorf("got %q\nwant %q", text, want)
	}
}

func TestDocUnsupportedAndEmpty(t *testing.T) {
	if _, err := ExtractTextBytes([]byte("plain text")); !errors.Is(err, ErrDocUnsupported) {
		t.Errorf("%v", err)
	}
	if _, err := ExtractTextBytes(imlZip(t, map[string]string{"a.txt": "x"})); !errors.Is(err, ErrDocUnsupported) {
		t.Errorf("zip without office parts: %v", err)
	}
	empty := `<w:document xmlns:w="x"><w:body><w:p/></w:body></w:document>`
	if _, err := ExtractTextBytes(imlZip(t, map[string]string{"word/document.xml": empty})); !errors.Is(err, ErrNoText) {
		t.Errorf("empty docx: %v", err)
	}
	if _, err := ExtractTextBytes([]byte("PK\x03\x04 not really a zip")); !errors.Is(err, ErrDocBad) {
		t.Errorf("damaged zip: %v", err)
	}
}

// Peek and Full read the extracted text under the same levels as any text file.
func TestPeekAndFullOnDocuments(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`<w:document xmlns:w="x"><w:body>`)
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&sb, "<w:p><w:r><w:t>line %d of the report</w:t></w:r></w:p>", i)
	}
	sb.WriteString(`<w:p><w:r><w:t>ERROR: backup failed</w:t></w:r></w:p></w:body></w:document>`)
	s, a := imlSet(t, "report.docx", imlZip(t, map[string]string{"word/document.xml": sb.String()}))
	if a.Kind != KindOffice {
		t.Fatalf("kind %s", a.Kind)
	}
	if _, err := s.Peek(a.ID, PeekOptions{}); !errors.Is(err, ErrLevel) {
		t.Errorf("at L1: %v, want ErrLevel", err)
	}
	if err := s.SetLevel(a.ID, L2); err != nil {
		t.Fatal(err)
	}
	p, err := s.Peek(a.ID, PeekOptions{Grep: []string{"backup"}, Head: 1})
	if err != nil || !strings.Contains(p.Text, "ERROR: backup failed") || !strings.Contains(p.Text, "1: line 1 of the report") {
		t.Fatalf("%q %v", p.Text, err)
	}
	if _, err := s.Full(a.ID, 0); !errors.Is(err, ErrLevel) {
		t.Errorf("whole text at L2: %v", err)
	}
	if err := s.SetLevel(a.ID, L3); err != nil {
		t.Fatal(err)
	}
	f, err := s.Full(a.ID, 1<<20)
	if err != nil || f.Lines != 101 {
		t.Fatalf("lines=%d err=%v", f.Lines, err)
	}
	if _, err := s.Full(a.ID, 200); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a long text over the limit: %v", err)
	}
}

func TestPeekScannedPDFExplains(t *testing.T) {
	scan := imlBuildPDF(map[int]imlPDFObj{
		1: {body: "<< /Type /Catalog /Pages 2 0 R >>"},
		2: {body: "<< /Type /Pages /Kids [3 0 R] /Count 1 >>"},
		3: {body: "<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << >> >>"},
		4: {body: "<< /Length 4 >>", stream: []byte("q Q ")},
	}, "")
	s, a := imlSet(t, "scan.pdf", scan)
	if err := s.SetLevel(a.ID, L2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Peek(a.ID, PeekOptions{}); !errors.Is(err, ErrNoText) {
		t.Errorf("%v, want ErrNoText", err)
	}
}
