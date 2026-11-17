package transfer

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// DefaultExcludes are file or directory names a directory upload leaves out unless the caller says otherwise.
var DefaultExcludes = []string{".git", "node_modules", "*.log"}

// DirOptions control directory uploads.
type DirOptions struct {
	Exclude   []string // names or path.Match patterns, matched against each file/directory name; nil = DefaultExcludes
	MaxFiles  int      // 0 = no limit
	MaxBytes  int64    // 0 = no limit
	Overwrite bool     // allow extracting into a non-empty target directory
	Root      bool
	Progress  func(Progress)
}

// DirPlan is what a directory upload will send.
type DirPlan struct {
	Files, Dirs  int
	SkippedLinks int // symbolic links and other non-regular files, never sent
	Excluded     int
	Bytes        int64
	Names        []string // relative paths of the files, at most 200, for the confirmation card
}

type dirEntry struct {
	rel  string
	full string
	info fs.FileInfo
}

func (o DirOptions) excludes() []string {
	if o.Exclude == nil {
		return DefaultExcludes
	}
	return o.Exclude
}

func excluded(name string, pats []string) bool {
	for _, p := range pats {
		if ok, _ := path.Match(p, name); ok || p == name {
			return true
		}
	}
	return false
}

// walkDir lists what would be sent, enforcing the limits. Symbolic links are never followed or sent.
func walkDir(localDir string, o DirOptions) (entries []dirEntry, plan DirPlan, err error) {
	root, err := filepath.EvalSymlinks(localDir)
	if err != nil {
		return nil, plan, err
	}
	fi, err := os.Stat(root)
	if err != nil {
		return nil, plan, err
	}
	if !fi.IsDir() {
		return nil, plan, fmt.Errorf("%s is not a directory", filepath.Base(localDir))
	}
	pats := o.excludes()
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if excluded(d.Name(), pats) {
			plan.Excluded++
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			plan.SkippedLinks++
			return nil
		case info.IsDir():
			plan.Dirs++
			entries = append(entries, dirEntry{rel, p, info})
		case info.Mode().IsRegular():
			plan.Files++
			plan.Bytes += info.Size()
			if len(plan.Names) < 200 {
				plan.Names = append(plan.Names, rel)
			}
			entries = append(entries, dirEntry{rel, p, info})
			if o.MaxFiles > 0 && plan.Files > o.MaxFiles {
				return fmt.Errorf("%w: more than %d files", ErrTooMany, o.MaxFiles)
			}
			if o.MaxBytes > 0 && plan.Bytes > o.MaxBytes {
				return fmt.Errorf("%w: more than %d bytes", ErrTooLarge, o.MaxBytes)
			}
		default:
			plan.SkippedLinks++
		}
		return nil
	})
	return entries, plan, err
}

// PlanDir says what PutDir would send, for the confirmation card. It reads nothing but directory entries.
func PlanDir(localDir string, o DirOptions) (DirPlan, error) {
	_, plan, err := walkDir(localDir, o)
	return plan, err
}

// PutDir sends a local directory as a tar stream and unpacks it on the server with tar --no-same-owner. Owners are not
// carried over, symbolic links are not sent, and every member name is checked before it is written to the stream.
func PutDir(ctx context.Context, rem Remote, localDir, dstDir string, o DirOptions) (DirPlan, error) {
	if rem.Windows() {
		return wfiPutDir(ctx, rem, localDir, dstDir, o)
	}
	if err := validRemotePath(dstDir, false); err != nil {
		return DirPlan{}, err
	}
	entries, plan, err := walkDir(localDir, o)
	if err != nil {
		return plan, err
	}
	sc := "D=" + remote.Quote(dstDir) + `
if [ -e "$D" ] && [ ! -d "$D" ]; then echo "__VPSM_T__ notdir"; exit 0; fi
if [ -d "$D" ] && [ -n "$(ls -A "$D" 2>/dev/null)" ]; then echo "__VPSM_T__ nonempty"; fi
command -v tar >/dev/null 2>&1 || { echo "__VPSM_T__ notar"; exit 0; }
mkdir -p "$D" || { echo "__VPSM_T__ nodir"; exit 0; }
if tar --no-same-owner -cf - /dev/null >/dev/null 2>&1; then echo "__VPSM_T__ flag --no-same-owner"; else echo "__VPSM_T__ flag -o"; fi
echo "__VPSM_T__ ready"
`
	res, err := rem.Exec(ctx, "sh -s", []byte(sc), o.Root)
	if err != nil {
		return plan, err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("notdir"):
		return plan, fmt.Errorf("%s exists and is not a directory", dstDir)
	case ev.has("notar"):
		return plan, errors.New("tar is not installed on the server")
	case ev.has("nodir"):
		return plan, ErrNoDir
	case !ev.has("ready"):
		return plan, execError("preflight", res)
	case ev.has("nonempty") && !o.Overwrite:
		return plan, ErrExists
	}
	flag := ev.arg("flag")
	if flag != "-o" {
		flag = "--no-same-owner"
	}

	pr, pw := io.Pipe()
	m := newMeter(ctx, strings.NewReader(""), plan.Bytes, o.Progress)
	go func() { pw.CloseWithError(writeTar(ctx, pw, entries, m, false)) }()
	cmd := "sh -c " + remote.Quote("tar "+flag+" -xf - -C "+remote.Quote(dstDir))
	er, err := rem.ExecIO(ctx, cmd, pr, io.Discard, o.Root)
	pr.CloseWithError(errors.New("extract finished"))
	if err != nil {
		if ctx.Err() != nil {
			return plan, ctx.Err()
		}
		return plan, err
	}
	if er.ExitCode != 0 {
		return plan, execError("extract", er)
	}
	m.done()
	return plan, nil
}

// writeTar writes the entries as a tar stream; m counts the content bytes for progress.
// writeTar writes the entries as a tar stream. GNU headers carry names as raw bytes, which GNU tar and busybox take as
// UTF-8; Windows' bsdtar reads raw names in the ANSI code page and fails on any non-ASCII name ("Invalid empty
// pathname"), so pax (whose path records are UTF-8 by definition) is used for Windows.
func writeTar(ctx context.Context, w io.Writer, entries []dirEntry, m *meter, pax bool) error {
	format := tar.FormatGNU
	if pax {
		format = tar.FormatPAX
	}
	tw := tar.NewWriter(w)
	for _, e := range entries {
		if err := safeMember(e.rel); err != nil {
			return err
		}
		h := &tar.Header{Name: e.rel, Mode: int64(e.info.Mode().Perm()), ModTime: e.info.ModTime(), Format: format}
		if e.info.IsDir() {
			h.Typeflag, h.Name = tar.TypeDir, e.rel+"/"
		} else {
			h.Typeflag, h.Size = tar.TypeReg, e.info.Size()
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if e.info.IsDir() {
			continue
		}
		f, err := os.Open(e.full)
		if err != nil {
			return err
		}
		_, err = io.CopyN(tw, io.TeeReader(&ctxReader{ctx, f}, m), e.info.Size())
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", e.rel, err)
		}
	}
	return tw.Close()
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// safeMember rejects names that could escape the extraction directory or confuse the receiving side.
func safeMember(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\x00\r\n") {
		return fmt.Errorf("%w: %q", ErrUnsafeMember, name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return fmt.Errorf("%w: %q", ErrUnsafeMember, name)
		}
	}
	return nil
}

// CheckTarMembers reads a (optionally gzip-compressed) tar archive and returns its member names, or ErrUnsafeMember
// at the first member with an absolute path, a ".." component, a link that points outside, or a device/fifo entry.
// Nothing is extracted. The caller bounds the size it is willing to read.
func CheckTarMembers(r io.Reader) ([]string, error) {
	br := bufio.NewReader(r)
	if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		zr, err := gzip.NewReader(br)
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		br = bufio.NewReader(zr)
	}
	tr := tar.NewReader(br)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return names, nil
		}
		if err != nil {
			return names, err
		}
		if err := safeMember(h.Name); err != nil {
			return names, err
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeDir, tar.TypeXGlobalHeader:
		case tar.TypeSymlink, tar.TypeLink:
			if err := safeLink(h.Name, h.Linkname, h.Typeflag == tar.TypeSymlink); err != nil {
				return names, err
			}
		default:
			return names, fmt.Errorf("%w: %q has type %q", ErrUnsafeMember, h.Name, string(h.Typeflag))
		}
		names = append(names, h.Name)
	}
}

func safeLink(name, target string, symlink bool) error {
	if target == "" || strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\x00\r\n") {
		return fmt.Errorf("%w: link %q -> %q", ErrUnsafeMember, name, target)
	}
	resolved := target
	if symlink { // a symlink target is relative to the link's own directory
		resolved = path.Join(path.Dir(name), target)
	}
	if resolved == ".." || strings.HasPrefix(resolved, "../") {
		return fmt.Errorf("%w: link %q -> %q", ErrUnsafeMember, name, target)
	}
	return nil
}
