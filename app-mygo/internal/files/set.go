package files

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Set holds the attachments of one assistant session.
type Set struct {
	mu    sync.Mutex
	lim   Limits
	items map[string]*item
	order []string
	next  int
}

type item struct{ att Attachment }

// NewSet makes an empty set; zero fields of l take the defaults.
func NewSet(l Limits) *Set {
	return &Set{lim: fillLimits(l), items: map[string]*item{}, next: 1}
}

func fillLimits(l Limits) Limits {
	d := DefaultLimits()
	if l.MaxFile <= 0 {
		l.MaxFile = d.MaxFile
	}
	if l.MaxTotal <= 0 {
		l.MaxTotal = d.MaxTotal
	}
	if l.MaxDirFiles <= 0 {
		l.MaxDirFiles = d.MaxDirFiles
	}
	if l.MaxListed <= 0 {
		l.MaxListed = d.MaxListed
	}
	if l.Exclude == nil {
		l.Exclude = d.Exclude
	}
	return l
}

// SetLimits changes the limits for what is added from now on.
func (s *Set) SetLimits(l Limits) { s.mu.Lock(); s.lim = fillLimits(l); s.mu.Unlock() }

// Limits returns the current limits.
func (s *Set) Limits() Limits { s.mu.Lock(); defer s.mu.Unlock(); return s.lim }

func (s *Set) totalLocked() int64 {
	var n int64
	for _, it := range s.items {
		n += it.att.Size
	}
	return n
}

// Total is the sum of the sizes of the attachments.
func (s *Set) Total() int64 { s.mu.Lock(); defer s.mu.Unlock(); return s.totalLocked() }

func (s *Set) newIDLocked() string {
	id := "f" + strconv.Itoa(s.next)
	s.next++
	return id
}

// Get returns a copy of an attachment.
func (s *Set) Get(id string) (Attachment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[id]
	if !ok {
		return Attachment{}, false
	}
	return it.att, true
}

// List returns the attachments in the order they were added.
func (s *Set) List() []Attachment {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Attachment, 0, len(s.order))
	for _, id := range s.order {
		if it, ok := s.items[id]; ok {
			out = append(out, it.att)
		}
	}
	return out
}

// Remove drops an attachment (the file itself is not touched).
func (s *Set) Remove(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[id]; !ok {
		return false
	}
	delete(s.items, id)
	for i, o := range s.order {
		if o == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	return true
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashBytes(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// readHead reads up to n bytes from the start of a file.
func readHead(p string, n int) []byte {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, int64(n)))
	return b
}

// Add attaches local files or folders. Every path succeeds or fails alone. Symbolic links are resolved to the real
// path (kept in Path; GivenPath and Linked record it); devices, pipes and sockets are refused; a folder is expanded
// into a manifest (links and special files inside it are not followed). The same real file with the same content
// added twice gives back the attachment it already is.
func (s *Set) Add(paths ...string) (added []Attachment, errs []*AddError) {
	for _, p := range paths {
		a, err := s.addOne(p)
		if err != nil {
			errs = append(errs, &AddError{Path: p, Err: err})
			continue
		}
		added = append(added, a)
	}
	return added, errs
}

func (s *Set) addOne(given string) (Attachment, error) {
	if given == "" || strings.ContainsRune(given, 0) {
		return Attachment{}, ErrNotExist
	}
	abs, err := filepath.Abs(given)
	if err != nil {
		return Attachment{}, ErrNotExist
	}
	li, err := os.Lstat(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Attachment{}, ErrNotExist
		}
		return Attachment{}, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Attachment{}, ErrNotExist
	}
	fi, err := os.Stat(real)
	if err != nil {
		return Attachment{}, ErrNotExist
	}
	lim := s.Limits()
	a := Attachment{Path: real, GivenPath: abs, Linked: li.Mode()&os.ModeSymlink != 0, ModTime: fi.ModTime(), Level: L1, Added: time.Now()}
	a.Name = DisplayName(real)
	if k := KeyListKind(real); k != "" { // by the real name and by the name it was given (a link either way round)
		a.KeyList = k
	} else {
		a.KeyList = KeyListKind(abs)
	}
	switch {
	case fi.IsDir():
		info, hash, total, err := scanDir(real, lim)
		if err != nil {
			return Attachment{}, err
		}
		a.Kind, a.Dir, a.SHA256, a.Size = KindDir, info, hash, total
		if why, ok := CheckHardDeny(real+"/", nil); ok {
			a.HardDeny, a.DenyWhy = true, why
		}
	case fi.Mode().IsRegular():
		if fi.Size() > lim.MaxFile {
			return Attachment{}, ErrTooLarge
		}
		head := readHead(real, 1<<20)
		a.Size = fi.Size()
		a.Kind = DetectKind(real, head)
		if why, ok := CheckHardDeny(real, head); ok {
			a.HardDeny, a.DenyWhy = true, why
		} else if why, ok := CheckHardDeny(abs, nil); ok { // a link with an innocent name to a key is caught by content; the reverse by name
			a.HardDeny, a.DenyWhy = true, why
		}
		if a.HardDeny && a.Kind != KindKey && privKeyRx.Match(head) {
			a.Kind = KindKey
		}
		if a.SHA256, err = hashFile(real); err != nil {
			return Attachment{}, err
		}
	default:
		return Attachment{}, ErrSpecial
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.order {
		if o := s.items[id]; o != nil && !o.att.Generated && o.att.Path == a.Path && o.att.SHA256 == a.SHA256 {
			return o.att, nil
		}
	}
	if s.totalLocked()+a.Size > s.lim.MaxTotal {
		return Attachment{}, ErrTotalTooLarge
	}
	a.ID = s.newIDLocked()
	a.lim = lim
	s.items[a.ID] = &item{att: a}
	s.order = append(s.order, a.ID)
	return a, nil
}

// scanDir walks a folder: the manifest, its hash (see Bind) and the total size.
func scanDir(root string, lim Limits) (*DirInfo, string, int64, error) {
	type ent struct {
		rel   string
		size  int64
		mtime int64
	}
	var es []ent
	info := &DirInfo{}
	var total int64
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			info.Skipped++
			return nil
		}
		if p == root {
			return nil
		}
		name := d.Name()
		for _, g := range lim.Exclude {
			if ok, _ := path.Match(g, name); ok {
				info.Excluded++
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			info.Skipped++
			return nil
		case d.IsDir():
			return nil
		case !d.Type().IsRegular():
			info.Skipped++
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			info.Skipped++
			return nil
		}
		if len(es) >= lim.MaxDirFiles {
			return ErrTooManyFiles
		}
		if fi.Size() > lim.MaxFile {
			return ErrTooLarge
		}
		rel, _ := filepath.Rel(root, p)
		es = append(es, ent{filepath.ToSlash(rel), fi.Size(), fi.ModTime().UnixNano()})
		total += fi.Size()
		return nil
	})
	if err != nil {
		return nil, "", 0, err
	}
	sort.Slice(es, func(i, j int) bool { return es[i].rel < es[j].rel })
	h := sha256.New()
	for i, e := range es {
		fmt.Fprintf(h, "%s\x00%d\x00%d\n", e.rel, e.size, e.mtime)
		if i < lim.MaxListed {
			info.Files = append(info.Files, DirEntry{Rel: e.rel, Size: e.size})
		}
	}
	info.FileCount = len(es)
	info.Truncated = len(es) > len(info.Files)
	return info, hex.EncodeToString(h.Sum(nil)), total, nil
}

// AddGenerated attaches content the assistant wrote. It lives in memory only; no local path is involved.
func (s *Set) AddGenerated(name string, content []byte) (Attachment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if int64(len(content)) > s.lim.MaxFile {
		return Attachment{}, ErrTooLarge
	}
	if s.totalLocked()+int64(len(content)) > s.lim.MaxTotal {
		return Attachment{}, ErrTotalTooLarge
	}
	head := content
	if len(head) > 64<<10 {
		head = head[:64<<10]
	}
	a := Attachment{
		ID: s.newIDLocked(), Name: DisplayName(name), Size: int64(len(content)), Kind: DetectKind(name, head),
		SHA256: hashBytes(content), ModTime: time.Now(), Level: L1, Generated: true, Added: time.Now(), content: append([]byte(nil), content...),
		KeyList: KeyListKind(name),
	}
	// Generated content is written by the assistant itself, so a "private key" in it is not a leak of the user's;
	// the name and content rules still apply, though, to stay on the safe side.
	if why, ok := CheckHardDeny(name, content); ok {
		a.HardDeny, a.DenyWhy = true, why
	}
	s.items[a.ID] = &item{att: a}
	s.order = append(s.order, a.ID)
	return a, nil
}

// Content returns the bytes of a generated attachment.
func (s *Set) Content(id string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[id]
	if !ok {
		return nil, ErrNoSuchAttachment
	}
	if !it.att.Generated {
		return nil, ErrNoSuchAttachment
	}
	if it.att.Stale {
		return nil, ErrStale
	}
	return append([]byte(nil), it.att.content...), nil
}

// SetLevel changes how much of an attachment the assistant may read. A hard-deny file never goes above L1; L2 and L3
// are for text files; L4 is for images.
func (s *Set) SetLevel(id string, l Level) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[id]
	if !ok {
		return ErrNoSuchAttachment
	}
	a := &it.att
	if l < L0 || l > L4 {
		return ErrLevel
	}
	if a.HardDeny && l > L1 {
		return ErrHardDeny
	}
	if a.KeyList != "" && l > L1 {
		return ErrLevel // authorized_keys / known_hosts: counts and fingerprints only
	}
	switch l {
	case L2, L3:
		if a.Kind == KindDir || !(a.Kind.textual() || a.Generated || a.isDocument()) {
			return ErrLevel
		}
	case L4:
		if a.Kind != KindImage {
			return ErrLevel
		}
	}
	a.Level = l
	return nil
}

// Recheck says whether the attachment is still usable: the file is there and its SHA-256 is the one it had when it
// was added (a file whose size and modification time are unchanged is not read again). Otherwise the attachment is
// marked Stale and ErrStale is returned. Generated content is always valid.
func (s *Set) Recheck(id string) error {
	s.mu.Lock()
	it, ok := s.items[id]
	if !ok {
		s.mu.Unlock()
		return ErrNoSuchAttachment
	}
	a := it.att
	s.mu.Unlock()
	if a.Generated {
		if a.Stale {
			return ErrStale
		}
		return nil
	}
	valid, mt := currentMatches(a)
	s.mu.Lock()
	defer s.mu.Unlock()
	if it, ok = s.items[id]; !ok {
		return ErrNoSuchAttachment
	}
	it.att.Stale = !valid
	if valid {
		it.att.ModTime = mt
		return nil
	}
	return ErrStale
}

func currentMatches(a Attachment) (bool, time.Time) {
	fi, err := os.Stat(a.Path)
	if err != nil {
		return false, a.ModTime
	}
	if a.Kind == KindDir {
		if !fi.IsDir() {
			return false, a.ModTime
		}
		_, h, _, err := scanDir(a.Path, unlimited(a.lim))
		return err == nil && h == a.SHA256, fi.ModTime()
	}
	if !fi.Mode().IsRegular() || fi.Size() != a.Size {
		return false, a.ModTime
	}
	if fi.ModTime().Equal(a.ModTime) {
		return true, a.ModTime
	}
	h, err := hashFile(a.Path)
	return err == nil && h == a.SHA256, fi.ModTime()
}

// unlimited is l without the count and size caps: a folder that was accepted is only rescanned to compare.
func unlimited(l Limits) Limits {
	l.MaxDirFiles, l.MaxFile = 1<<30, 1<<62
	return l
}

// PathFor rechecks an attachment and returns its real local path, for the transfer and import actions. Generated
// content has no path: it returns "" and ErrNoSuchAttachment; use Content.
func (s *Set) PathFor(id string) (string, error) {
	if err := s.Recheck(id); err != nil {
		return "", err
	}
	a, _ := s.Get(id)
	if a.Generated {
		return "", ErrNoSuchAttachment
	}
	return a.Path, nil
}

// Meta is what a chat history keeps about an attachment: no file content is copied.
type Meta struct {
	ID, Name, Path, SHA256 string
	Size                   int64
	Kind                   Kind
	Level                  Level
	Generated              bool
}

// Metas lists the attachments as metadata, for saving with the chat.
func (s *Set) Metas() []Meta {
	var out []Meta
	for _, a := range s.List() {
		out = append(out, Meta{ID: a.ID, Name: a.Name, Path: a.Path, SHA256: a.SHA256, Size: a.Size, Kind: a.Kind, Level: a.Level, Generated: a.Generated})
	}
	return out
}

// Restore brings the attachments of a reopened chat back: the ones whose file is still there with the same SHA-256
// are valid, the others (and all generated ones, whose content is gone) are Stale. IDs are kept and new ones follow.
func (s *Set) Restore(ms []Meta) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range ms {
		if _, dup := s.items[m.ID]; dup || m.ID == "" {
			continue
		}
		a := Attachment{ID: m.ID, Name: m.Name, Path: m.Path, GivenPath: m.Path, Size: m.Size, Kind: m.Kind, SHA256: m.SHA256, Level: m.Level, Generated: m.Generated, Added: time.Now(), lim: s.lim}
		if a.KeyList = KeyListKind(m.Path); a.KeyList == "" {
			a.KeyList = KeyListKind(m.Name)
		}
		if a.KeyList != "" && a.Level > L1 {
			a.Level = L1
		}
		if m.Generated {
			a.Stale = true
		} else {
			valid, mt := currentMatches(a)
			a.Stale, a.ModTime = !valid, mt
			if valid && a.Kind != KindDir {
				head := readHead(a.Path, 1<<20)
				if why, ok := CheckHardDeny(a.Path, head); ok {
					a.HardDeny, a.DenyWhy = true, why
				}
			}
			if valid && a.Kind == KindDir {
				if info, _, _, err := scanDir(a.Path, unlimited(a.lim)); err == nil {
					a.Dir = info
				}
			}
		}
		if a.HardDeny && a.Level > L1 {
			a.Level = L1
		}
		s.items[a.ID] = &item{att: a}
		s.order = append(s.order, a.ID)
		if n, err := strconv.Atoi(strings.TrimPrefix(m.ID, "f")); err == nil && n >= s.next {
			s.next = n + 1
		}
	}
}
