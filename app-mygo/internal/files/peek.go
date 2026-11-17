package files

import (
	"bytes"
	"io"
	"sort"
	"strconv"
	"strings"
)

// PeekOptions chooses what Peek returns. With no Head, Tail or Grep the first and last 20 lines are returned.
type PeekOptions struct {
	Head, Tail int      // number of lines from the start and from the end
	Grep       []string // keywords, case-insensitive: the lines that contain one
	MaxGrep    int      // at most this many matching lines (default 50)
	Context    int      // lines kept around a match
	MaxBytes   int      // limit of the text returned (default 32 KB)
}

// Peeked is text taken from a file. It is raw: nothing has been redacted.
type Peeked struct {
	Text      string // lines prefixed with their number ("123: "), gaps marked with a line of "…"
	Lines     int    // how many lines the text holds: the number to tell the user when it is sent to a model
	Bytes     int
	Truncated bool // MaxBytes cut the text, or a line was cut
}

const maxPeekLine = 2000

func (a Attachment) readable(min Level) error {
	if a.HardDeny {
		return ErrHardDeny
	}
	if a.Level < min || a.KeyList != "" && min > L1 {
		return ErrLevel
	}
	if !(a.Kind.textual() || a.Generated || a.isDocument()) {
		return ErrLevel
	}
	return quickCheck(a)
}

type numbered struct {
	n    int
	text string
}

// Peek returns a sample of the text of a file: its head, its tail and the lines that contain keywords. It needs the
// attachment to be at level L2 or higher (ErrLevel), refuses hard-deny files (ErrHardDeny) and stale ones (ErrStale).
//
// The text is RAW. Peek does not redact anything: the caller must run it through internal/redact before it is shown
// to a model, tell the user "N lines of <name> were sent to the model" (Peeked.Lines) and keep that out of the audit
// trail as content.
func Peek(a Attachment, o PeekOptions) (Peeked, error) {
	if err := a.readable(L2); err != nil {
		return Peeked{}, err
	}
	if o.Head <= 0 && o.Tail <= 0 && len(o.Grep) == 0 {
		o.Head, o.Tail = 20, 20
	}
	if o.MaxGrep <= 0 {
		o.MaxGrep = 50
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = 32 << 10
	}
	o.Head, o.Tail, o.Context = min(o.Head, 5000), min(o.Tail, 5000), max(0, min(o.Context, 20))
	kw := make([][]byte, 0, len(o.Grep))
	for _, g := range o.Grep {
		if g = strings.TrimSpace(g); g != "" {
			kw = append(kw, []byte(strings.ToLower(g)))
		}
	}
	r, err := a.textReader() // a document: its extracted text
	if err != nil {
		return Peeked{}, err
	}
	defer r.Close()

	picked := map[int]string{}
	var tail []numbered // ring
	var before []numbered
	matches, after := 0, 0
	cut := false
	total := 0
	err = eachLine(r, func(line []byte) bool {
		total++
		text := string(bytes.TrimSuffix(line, []byte("\r")))
		if len(text) > maxPeekLine {
			text, cut = text[:maxPeekLine]+"…", true
		}
		n := total
		if n <= o.Head {
			picked[n] = text
		}
		if o.Tail > 0 {
			if len(tail) == o.Tail {
				tail = append(tail[:0], tail[1:]...)
			}
			tail = append(tail, numbered{n, text})
		}
		if len(kw) > 0 {
			if after > 0 {
				picked[n] = text
				after--
			}
			low := bytes.ToLower(line)
			hit := false
			if matches < o.MaxGrep {
				for _, k := range kw {
					if bytes.Contains(low, k) {
						hit = true
						break
					}
				}
			}
			if hit {
				matches++
				for _, b := range before {
					picked[b.n] = b.text
				}
				picked[n] = text
				after = o.Context
			}
			if o.Context > 0 {
				if len(before) == o.Context {
					before = append(before[:0], before[1:]...)
				}
				before = append(before, numbered{n, text})
			}
		}
		return true
	})
	if err != nil {
		return Peeked{}, err
	}
	for _, t := range tail {
		picked[t.n] = t.text
	}
	return assemble(picked, o.MaxBytes, cut), nil
}

func assemble(picked map[int]string, maxBytes int, truncated bool) Peeked {
	nums := make([]int, 0, len(picked))
	for n := range picked {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	var b strings.Builder
	out := Peeked{Truncated: truncated}
	prev := 0
	for _, n := range nums {
		line := strconv.Itoa(n) + ": " + strings.ToValidUTF8(picked[n], "�") + "\n"
		gap := ""
		if prev != 0 && n != prev+1 {
			gap = "…\n"
		}
		if b.Len()+len(gap)+len(line) > maxBytes {
			out.Truncated = true
			break
		}
		b.WriteString(gap)
		b.WriteString(line)
		out.Lines++
		prev = n
	}
	out.Text, out.Bytes = b.String(), b.Len()
	return out
}

// Full returns the whole text of a file, RAW (not redacted: see Peek). It needs level L3. A file bigger than maxBytes
// (default 64 KB) is not read and gives ErrTooLarge.
func Full(a Attachment, maxBytes int) (Peeked, error) {
	if err := a.readable(L3); err != nil {
		return Peeked{}, err
	}
	if maxBytes <= 0 {
		maxBytes = 64 << 10
	}
	if a.Size > int64(maxBytes) && !a.isDocument() {
		return Peeked{}, ErrTooLarge
	}
	r, err := a.textReader()
	if err != nil {
		return Peeked{}, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, int64(maxBytes)+1))
	if err != nil {
		return Peeked{}, err
	}
	if len(b) > maxBytes {
		return Peeked{}, ErrTooLarge
	}
	text := strings.ToValidUTF8(string(b), "�")
	lines := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		lines++
	}
	return Peeked{Text: text, Lines: lines, Bytes: len(text)}, nil
}

// Peek rechecks the attachment and samples it.
func (s *Set) Peek(id string, o PeekOptions) (Peeked, error) {
	if err := s.Recheck(id); err != nil {
		return Peeked{}, err
	}
	a, _ := s.Get(id)
	return Peek(a, o)
}

// Full rechecks the attachment and returns its text.
func (s *Set) Full(id string, maxBytes int) (Peeked, error) {
	if err := s.Recheck(id); err != nil {
		return Peeked{}, err
	}
	a, _ := s.Get(id)
	return Full(a, maxBytes)
}
