package files

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"gopkg.in/yaml.v3"
)

// Limits of the local parsing: they keep a hostile or huge file from using the machine up.
const (
	maxArchiveMembers  = 500000
	maxArchiveStream   = 256 << 20 // decompressed bytes read while listing a tar
	maxArchiveListed   = 200
	maxParsedStructure = 64 << 20 // JSON bigger than this is not parsed
	maxYAMLBytes       = 8 << 20
	maxLineKept        = 64 << 10
	maxKeys            = 50
)

// ArchiveEntry is one member of an archive.
type ArchiveEntry struct {
	Name     string
	Size     int64
	Dir      bool
	Link     string // target of a symbolic or hard link
	HardLink bool   // Link is a hard link (a member name, resolved from the archive root)
}

// Summary is the L1 structure summary: made on this machine, it holds no content of the file, only its shape.
type Summary struct {
	Kind         Kind
	Lines        int
	Encoding     string // utf-8, utf-8-bom, utf-16le, utf-16be, binary, other
	CRLF         bool
	Columns      []string
	Rows         int
	Keys         []string
	Items        int
	Entries      []ArchiveEntry
	EntriesTotal int
	Unsafe       []string
	TimeFrom     time.Time
	TimeTo       time.Time
	Levels       map[string]int
	Notes        []string
}

// open returns a reader of the content of an attachment.
func (a Attachment) open() (io.ReadCloser, error) {
	if a.Generated {
		if a.Stale {
			return nil, ErrStale
		}
		return io.NopCloser(bytes.NewReader(a.content)), nil
	}
	return os.Open(a.Path)
}

// openAt returns a random-access reader (for zip).
func (a Attachment) openAt() (io.ReaderAt, int64, func(), error) {
	if a.Generated {
		if a.Stale {
			return nil, 0, nil, ErrStale
		}
		return bytes.NewReader(a.content), int64(len(a.content)), func() {}, nil
	}
	f, err := os.Open(a.Path)
	if err != nil {
		return nil, 0, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, nil, err
	}
	return f, fi.Size(), func() { f.Close() }, nil
}

// quickCheck is the cheap form of Recheck: the file is there with the size it had.
func quickCheck(a Attachment) error {
	if a.Stale {
		return ErrStale
	}
	if a.Generated {
		return nil
	}
	fi, err := os.Stat(a.Path)
	if err != nil || fi.Size() != a.Size && a.Kind != KindDir {
		return ErrStale
	}
	return nil
}

// Inspect makes the L1 summary of an attachment on this machine: line count, encoding and CRLF for text; column names
// and row count for CSV; top-level keys for JSON and YAML; the member list of tar, tar.gz and zip archives (listed,
// never unpacked, with limits against decompression bombs); time range and level counts for logs. Nothing of the
// content itself is returned except names of columns, keys and members. A hard-deny attachment gives ErrHardDeny.
func Inspect(a Attachment) (Summary, error) {
	if a.HardDeny {
		return Summary{}, ErrHardDeny
	}
	if err := quickCheck(a); err != nil {
		return Summary{}, err
	}
	sum := Summary{Kind: a.Kind}
	switch a.Kind {
	case KindDir:
		sum.EntriesTotal = a.Dir.FileCount
		for _, e := range a.Dir.Files {
			sum.Entries = append(sum.Entries, ArchiveEntry{Name: visible(e.Rel, 300), Size: e.Size})
		}
		if a.Dir.Truncated {
			sum.Notes = append(sum.Notes, i18n.Tr("文件很多，只列出了一部分"))
		}
		return sum, nil
	case KindArchive:
		return sum, inspectArchive(a, &sum)
	case KindImage, KindPDF, KindOffice, KindPackage, KindOther, KindBackup, KindKey:
		sum.Notes = append(sum.Notes, i18n.Tr("这类文件只提供名称、大小和类型"))
		return sum, nil
	}
	return sum, inspectText(a, &sum)
}

// Inspect rechecks the attachment and makes its summary.
func (s *Set) Inspect(id string) (Summary, error) {
	if err := s.Recheck(id); err != nil {
		return Summary{}, err
	}
	a, _ := s.Get(id)
	return Inspect(a)
}

// eachLine calls fn for every line (without its newline, cut to maxLineKept bytes) and reports whether lines end
// with CRLF.
func eachLine(r io.Reader, fn func(line []byte) bool) error {
	br := bufio.NewReaderSize(r, 256<<10)
	for {
		var line []byte
		for {
			part, err := br.ReadSlice('\n')
			if len(line) < maxLineKept {
				line = append(line, part[:min(len(part), maxLineKept-len(line))]...)
			}
			if err == bufio.ErrBufferFull {
				continue
			}
			if err != nil {
				if err == io.EOF {
					if len(part) == 0 && len(line) == 0 {
						return nil
					}
					if !fn(line) {
						return nil
					}
					return nil
				}
				return err
			}
			break
		}
		line = bytes.TrimSuffix(line, []byte("\n"))
		if !fn(line) {
			return nil
		}
	}
}

func detectEncoding(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte{0xEF, 0xBB, 0xBF}):
		return "utf-8-bom"
	case bytes.HasPrefix(head, []byte{0xFF, 0xFE}):
		return "utf-16le"
	case bytes.HasPrefix(head, []byte{0xFE, 0xFF}):
		return "utf-16be"
	case bytes.IndexByte(head, 0) >= 0:
		return "binary"
	}
	h := head
	// a multi-byte character may be cut at the end of the sample
	for i := 0; i < 3 && len(h) > 0 && !utf8.Valid(h); i++ {
		h = h[:len(h)-1]
	}
	if utf8.Valid(h) {
		return "utf-8"
	}
	return "other"
}

var (
	isoTimeRx    = regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})[T ](\d{2}):(\d{2}):(\d{2})`)
	syslogTimeRx = regexp.MustCompile(`^([A-Z][a-z]{2})\s+(\d{1,2}) (\d{2}):(\d{2}):(\d{2})`)
	clfTimeRx    = regexp.MustCompile(`(\d{2})/([A-Z][a-z]{2})/(\d{4}):(\d{2}):(\d{2}):(\d{2})`)
	levelRx      = regexp.MustCompile(`\b(FATAL|CRITICAL|CRIT|ERROR|ERR|WARNING|WARN|NOTICE|INFO|DEBUG|TRACE)\b`)
)

func parseLogTime(line []byte, ref time.Time) (time.Time, bool) {
	l := line
	if len(l) > 200 {
		l = l[:200]
	}
	if m := isoTimeRx.FindSubmatch(l); m != nil {
		t, err := time.Parse("2006-01-02 15:04:05", string(m[1])+"-"+string(m[2])+"-"+string(m[3])+" "+string(m[4])+":"+string(m[5])+":"+string(m[6]))
		return t, err == nil
	}
	if m := clfTimeRx.FindSubmatch(l); m != nil {
		t, err := time.Parse("02/Jan/2006:15:04:05", string(m[0]))
		return t, err == nil
	}
	if m := syslogTimeRx.FindSubmatch(l); m != nil {
		t, err := time.Parse("2006 Jan _2 15:04:05", ref.Format("2006")+" "+string(m[1])+" "+string(m[2])+" "+string(m[3])+":"+string(m[4])+":"+string(m[5]))
		if err != nil {
			return t, false
		}
		if t.After(ref.Add(48 * time.Hour)) { // no year in the line: it was last year
			t = t.AddDate(-1, 0, 0)
		}
		return t, true
	}
	return time.Time{}, false
}

func normLevel(s string) string {
	switch s {
	case "ERR":
		return "ERROR"
	case "WARNING":
		return "WARN"
	case "CRIT", "CRITICAL":
		return "FATAL"
	}
	return s
}

func inspectText(a Attachment, sum *Summary) error {
	r, err := a.open()
	if err != nil {
		return err
	}
	defer r.Close()
	br := bufio.NewReaderSize(r, 256<<10)
	head, _ := br.Peek(64 << 10)
	sum.Encoding = detectEncoding(head)
	if sum.Encoding == "binary" {
		sum.Notes = append(sum.Notes, i18n.Tr("内容不是文本"))
		return nil
	}
	if sum.Encoding == "other" {
		sum.Notes = append(sum.Notes, i18n.Tr("编码不是 UTF-8"))
	}
	isLog := a.Kind == KindLog
	isCSV := a.Kind == KindCSV
	crlf, lf := 0, 0
	var csvHead []byte
	ref := a.ModTime
	if ref.IsZero() {
		ref = time.Now()
	}
	if isLog {
		sum.Levels = map[string]int{}
	}
	err = eachLine(br, func(line []byte) bool {
		sum.Lines++
		if n := len(line); n > 0 && line[n-1] == '\r' {
			crlf++
			line = line[:n-1]
		} else {
			lf++
		}
		if isCSV && sum.Lines == 1 {
			csvHead = append([]byte(nil), line...)
		}
		if isLog {
			if t, ok := parseLogTime(line, ref); ok {
				if sum.TimeFrom.IsZero() || t.Before(sum.TimeFrom) {
					sum.TimeFrom = t
				}
				if t.After(sum.TimeTo) {
					sum.TimeTo = t
				}
			}
			if m := levelRx.Find(line); m != nil {
				sum.Levels[normLevel(string(m))]++
			}
		}
		return true
	})
	if err != nil {
		return err
	}
	sum.CRLF = crlf > 0 && crlf >= lf
	switch a.Kind {
	case KindCSV:
		if len(csvHead) > 0 {
			sum.Columns, sum.Rows = csvShape(a, csvHead, sum)
		}
	case KindJSON:
		inspectJSON(a, sum)
	case KindYAML, KindTemplate:
		inspectYAML(a, sum)
	}
	return nil
}

func csvShape(a Attachment, first []byte, sum *Summary) ([]string, int) {
	delim := ','
	if strings.HasSuffix(strings.ToLower(a.Name), ".tsv") || bytes.Count(first, []byte{'\t'}) > bytes.Count(first, []byte{','}) {
		delim = '\t'
	} else if bytes.Count(first, []byte{';'}) > bytes.Count(first, []byte{','}) {
		delim = ';'
	}
	r, err := a.open()
	if err != nil {
		return nil, 0
	}
	defer r.Close()
	br := bufio.NewReaderSize(r, 256<<10)
	if b, _ := br.Peek(3); bytes.Equal(b, []byte{0xEF, 0xBB, 0xBF}) {
		br.Discard(3)
	}
	cr := csv.NewReader(br)
	cr.Comma = delim
	cr.LazyQuotes, cr.FieldsPerRecord, cr.ReuseRecord = true, -1, true
	var cols []string
	rows := 0
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			sum.Notes = append(sum.Notes, i18n.Tr("CSV 格式有误，行数可能不准"))
			break
		}
		if cols == nil {
			for _, c := range rec {
				cols = append(cols, visible(c, 80))
			}
			if len(cols) > 200 {
				cols = cols[:200]
			}
			continue
		}
		rows++
	}
	return cols, rows
}

func inspectJSON(a Attachment, sum *Summary) {
	if a.Size > maxParsedStructure {
		sum.Notes = append(sum.Notes, i18n.Tr("文件太大，没有解析结构"))
		return
	}
	r, err := a.open()
	if err != nil {
		return
	}
	defer r.Close()
	dec := json.NewDecoder(bufio.NewReaderSize(r, 256<<10))
	tok, err := dec.Token()
	if err != nil {
		sum.Notes = append(sum.Notes, i18n.Tr("不是有效的 JSON，可能是逐行 JSON"))
		return
	}
	switch tok {
	case json.Delim('{'):
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				break
			}
			if len(sum.Keys) < maxKeys {
				sum.Keys = append(sum.Keys, visible(k.(string), 80))
			}
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				sum.Notes = append(sum.Notes, i18n.Tr("不是有效的 JSON，可能是逐行 JSON"))
				return
			}
		}
	case json.Delim('['):
		for dec.More() {
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				sum.Notes = append(sum.Notes, i18n.Tr("不是有效的 JSON，可能是逐行 JSON"))
				return
			}
			sum.Items++
		}
	}
}

func inspectYAML(a Attachment, sum *Summary) {
	if a.Size > maxYAMLBytes {
		sum.Notes = append(sum.Notes, i18n.Tr("文件太大，没有解析结构"))
		return
	}
	r, err := a.open()
	if err != nil {
		return
	}
	defer r.Close()
	var root yaml.Node
	if err := yaml.NewDecoder(io.LimitReader(r, maxYAMLBytes)).Decode(&root); err != nil {
		if !errors.Is(err, io.EOF) {
			sum.Notes = append(sum.Notes, i18n.Tr("不是有效的 YAML"))
		}
		return
	}
	n := &root
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content) && len(sum.Keys) < maxKeys; i += 2 {
			sum.Keys = append(sum.Keys, visible(n.Content[i].Value, 80))
		}
	case yaml.SequenceNode:
		sum.Items = len(n.Content)
	}
}

// --- archives ---

type countingLimit struct {
	r io.Reader
	n int64
}

var errStreamLimit = errors.New("archive stream limit")

func (c *countingLimit) Read(p []byte) (int, error) {
	if c.n <= 0 {
		return 0, errStreamLimit
	}
	if int64(len(p)) > c.n {
		p = p[:c.n]
	}
	k, err := c.r.Read(p)
	c.n -= int64(k)
	return k, err
}

func inspectArchive(a Attachment, sum *Summary) error {
	low := strings.ToLower(a.Name)
	switch {
	case strings.HasSuffix(low, ".zip") || strings.HasSuffix(low, ".jar"):
		return inspectZip(a, sum)
	case strings.HasSuffix(low, ".tar"), strings.HasSuffix(low, ".tar.gz"), strings.HasSuffix(low, ".tgz"), strings.HasSuffix(low, ".tar.bz2"), strings.HasSuffix(low, ".tbz2"):
		return inspectTar(a, sum, low)
	}
	if r, err := a.open(); err == nil { // a zip without the extension
		var m [4]byte
		io.ReadFull(r, m[:])
		r.Close()
		if bytes.Equal(m[:], []byte("PK\x03\x04")) {
			return inspectZip(a, sum)
		}
	}
	sum.Notes = append(sum.Notes, i18n.Tr("不是 tar 或 zip 归档，没有列出内容"))
	return nil
}

func addMember(sum *Summary, e ArchiveEntry) {
	sum.EntriesTotal++
	if why, ok := checkMember(e.Name, e.Link, e.HardLink); !ok && len(sum.Unsafe) < 20 {
		sum.Unsafe = append(sum.Unsafe, why)
	}
	if len(sum.Entries) < maxArchiveListed {
		e.Name, e.Link = visible(e.Name, 300), visible(e.Link, 300)
		sum.Entries = append(sum.Entries, e)
	}
}

func inspectTar(a Attachment, sum *Summary, low string) error {
	f, err := a.open()
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	switch {
	case strings.HasSuffix(low, ".gz"), strings.HasSuffix(low, ".tgz"):
		gz, err := gzip.NewReader(f)
		if err != nil {
			sum.Notes = append(sum.Notes, i18n.Tr("压缩格式有误"))
			return nil
		}
		defer gz.Close()
		r = gz
	case strings.HasSuffix(low, ".bz2"), strings.HasSuffix(low, ".tbz2"):
		r = bzip2.NewReader(f)
	}
	tr := tar.NewReader(&countingLimit{r: r, n: maxArchiveStream})
	for sum.EntriesTotal < maxArchiveMembers {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			if errors.Is(err, errStreamLimit) {
				sum.Notes = append(sum.Notes, i18n.Tr("归档很大，只读了前面一部分，清单不完整"))
			} else {
				sum.Notes = append(sum.Notes, i18n.Tr("归档格式有误，清单可能不完整"))
			}
			return nil
		}
		e := ArchiveEntry{Name: h.Name, Size: h.Size, Dir: h.Typeflag == tar.TypeDir, Link: h.Linkname, HardLink: h.Typeflag == tar.TypeLink}
		switch h.Typeflag {
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			if len(sum.Unsafe) < 20 {
				sum.Unsafe = append(sum.Unsafe, i18n.Tr("含设备文件或管道：")+visible(h.Name, 120))
			}
		}
		addMember(sum, e)
	}
	sum.Notes = append(sum.Notes, i18n.Tr("成员太多，只数到了上限"))
	return nil
}

func inspectZip(a Attachment, sum *Summary) error {
	ra, size, closeFn, err := a.openAt()
	if err != nil {
		return err
	}
	defer closeFn()
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		sum.Notes = append(sum.Notes, i18n.Tr("压缩格式有误"))
		return nil
	}
	var total uint64
	for _, f := range zr.File {
		if sum.EntriesTotal >= maxArchiveMembers {
			sum.Notes = append(sum.Notes, i18n.Tr("成员太多，只数到了上限"))
			break
		}
		e := ArchiveEntry{Name: f.Name, Size: int64(f.UncompressedSize64), Dir: f.FileInfo().IsDir()}
		total += f.UncompressedSize64
		if f.Mode()&os.ModeSymlink != 0 && f.UncompressedSize64 <= 4096 {
			if rc, err := f.Open(); err == nil {
				b, _ := io.ReadAll(io.LimitReader(rc, 4096))
				rc.Close()
				e.Link = string(b)
			}
		}
		addMember(sum, e)
	}
	if size > 0 && (total > 4<<30 || total/uint64(size) > 200) {
		sum.Notes = append(sum.Notes, i18n.Tr("解压后体积远大于压缩包本身，可能是压缩炸弹"))
	}
	return nil
}
