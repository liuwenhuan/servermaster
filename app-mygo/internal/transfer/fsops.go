package transfer

// Remote file management for the two-pane file window (spec/design/file-manager.md): list a folder, make a folder,
// rename, delete, and fetch a whole folder. POSIX servers get small sh scripts (every value through remote.Quote);
// Windows servers get PowerShell (windows_fsops.go). Uploads and single-file downloads stay in put.go / download.go.

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// Errors of the file operations.
var (
	ErrNotFound   = errors.New("no such file or folder on the server")
	ErrNotDir     = errors.New("not a folder")
	ErrPermission = errors.New("permission denied")
	ErrRefused    = errors.New("refused: this path is never changed")
)

// Entry is one item of a remote folder.
type Entry struct {
	Name    string    `json:"name"`
	Kind    string    `json:"kind"` // "file", "dir", "link", "other"
	Size    int64     `json:"size"`
	MTime   time.Time `json:"mtime"`
	Perm    uint32    `json:"perm,omitempty"`  // permission bits (POSIX), 0 when unknown
	Owner   string    `json:"owner,omitempty"` // POSIX user and group names
	Group   string    `json:"group,omitempty"`
	Target  string    `json:"target,omitempty"`   // what a symbolic link points to, as stored
	LinkDir bool      `json:"link_dir,omitempty"` // a link to a folder: it opens like one
	Broken  bool      `json:"broken,omitempty"`   // a link to nothing
	Hidden  bool      `json:"hidden,omitempty"`
}

// IsDir says whether the entry opens as a folder (a folder, or a link to one).
func (e Entry) IsDir() bool { return e.Kind == "dir" || e.Kind == "link" && e.LinkDir }

// ModeString is the permission bits as ls shows them ("rwxr-xr-x"), "" when unknown.
func (e Entry) ModeString() string {
	if e.Perm == 0 && e.Owner == "" {
		return ""
	}
	const rwx = "rwxrwxrwx"
	b := []byte("---------")
	for i := 0; i < 9; i++ {
		if e.Perm&(1<<uint(8-i)) != 0 {
			b[i] = rwx[i]
		}
	}
	if e.Perm&0o4000 != 0 {
		b[2] = map[bool]byte{true: 's', false: 'S'}[b[2] == 'x']
	}
	if e.Perm&0o2000 != 0 {
		b[5] = map[bool]byte{true: 's', false: 'S'}[b[5] == 'x']
	}
	if e.Perm&0o1000 != 0 {
		b[8] = map[bool]byte{true: 't', false: 'T'}[b[8] == 'x']
	}
	return string(b)
}

// Listing is the content of one remote folder.
type Listing struct {
	Path      string  `json:"path"` // the folder, absolute ("/" on Windows is the list of drives)
	Home      string  `json:"home,omitempty"`
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated,omitempty"`
	Windows   bool    `json:"windows,omitempty"`
}

// ListOptions control List.
type ListOptions struct {
	Root bool
	Max  int // entries kept at most; 0 = 20000
}

// List reads a remote folder. An empty path (or "~") is the login user's home folder; on Windows "/" lists the drives.
func List(ctx context.Context, rem Remote, dir string, o ListOptions) (Listing, error) {
	if o.Max <= 0 {
		o.Max = 20000
	}
	if strings.ContainsAny(dir, "\x00\r\n") {
		return Listing{}, errors.New("invalid remote path")
	}
	if rem.Windows() {
		return wfiList(ctx, rem, dir, o)
	}
	if dir != "" && dir != "~" && !strings.HasPrefix(dir, "~/") && !strings.HasPrefix(dir, "/") {
		return Listing{}, errors.New("remote path must be absolute")
	}
	res, err := rem.Exec(ctx, "sh -s", []byte(posixListScript(dir)), o.Root)
	if err != nil {
		return Listing{}, err
	}
	head, body, ok := bytes.Cut(res.Stdout, []byte("__VPSM_T__ begin\n"))
	ev := parseEvents(head)
	switch {
	case ev.has("missing"):
		return Listing{}, fmt.Errorf("%w: %s", ErrNotFound, dir)
	case ev.has("notdir"):
		return Listing{}, fmt.Errorf("%w: %s", ErrNotDir, dir)
	case ev.has("noread"):
		return Listing{}, fmt.Errorf("%w: %s", ErrPermission, dir)
	case !ok || ev.arg("path") == "":
		return Listing{}, execError("list", res)
	}
	l := Listing{Path: ev.arg("path"), Home: ev.arg("home"), Entries: []Entry{}}
	l.Entries, l.Truncated = parsePosixEntries(body, o.Max)
	return l, nil
}

func posixListScript(dir string) string {
	return "P=" + remote.Quote(dir) + `
case $P in ''|'~') P=$HOME;; '~/'*) P=$HOME/${P#??};; esac
[ -n "$P" ] || P=/
if [ ! -e "$P" ]; then echo "__VPSM_T__ missing"; exit 0; fi
if [ ! -d "$P" ]; then echo "__VPSM_T__ notdir"; exit 0; fi
cd "$P" 2>/dev/null || { echo "__VPSM_T__ noread"; exit 0; }
[ -r . ] || { echo "__VPSM_T__ noread"; exit 0; }
echo "__VPSM_T__ path $(pwd)"
echo "__VPSM_T__ home $HOME"
if find . -maxdepth 0 -printf '' >/dev/null 2>&1; then
  echo "__VPSM_T__ begin"
  find . -mindepth 1 -maxdepth 1 -printf '%y\0%s\0%T@\0%m\0%u\0%g\0%Y\0%f\0%l\0' 2>/dev/null
else
  echo "__VPSM_T__ begin"
  for f in .[!.]* ..?* *; do
    if [ ! -e "$f" ] && [ ! -L "$f" ]; then continue; fi
    l=; Y=
    if [ -L "$f" ]; then t=l; l=$(readlink "$f"); if [ -d "$f" ]; then Y=d; elif [ -e "$f" ]; then Y=f; else Y=N; fi
    elif [ -d "$f" ]; then t=d; Y=d
    elif [ -f "$f" ]; then t=f; Y=f
    else t=o; Y=o; fi
    s=$(stat -c '%s %Y %a %U %G' -- "$f" 2>/dev/null || stat -f '%z %m %Lp %Su %Sg' -- "$f" 2>/dev/null)
    set -- $s
    printf '%s\0%s\0%s\0%s\0%s\0%s\0%s\0%s\0%s\0' "$t" "$1" "$2" "$3" "$4" "$5" "$Y" "$f" "$l"
  done
fi
`
}

// parsePosixEntries reads the NUL-separated records of the list script: type, size, mtime, mode, user, group, type of
// a link's target, name, link target.
func parsePosixEntries(b []byte, max int) ([]Entry, bool) {
	f := strings.Split(string(b), "\x00")
	out := []Entry{}
	for i := 0; i+9 <= len(f); i += 9 {
		if len(out) >= max {
			return out, true
		}
		name := strings.TrimPrefix(f[i+7], "./")
		if name == "" || name == "." || name == ".." {
			continue
		}
		e := Entry{Name: name, Owner: f[i+4], Group: f[i+5], Hidden: strings.HasPrefix(name, ".")}
		e.Size, _ = strconv.ParseInt(f[i+1], 10, 64)
		if sec, err := strconv.ParseFloat(f[i+2], 64); err == nil {
			e.MTime = time.Unix(int64(sec), int64((sec-float64(int64(sec)))*1e9))
		}
		if p, err := strconv.ParseUint(f[i+3], 8, 32); err == nil {
			e.Perm = uint32(p) & 0o7777
		}
		switch f[i] {
		case "f":
			e.Kind = "file"
		case "d":
			e.Kind = "dir"
		case "l":
			e.Kind, e.Target = "link", f[i+8]
			switch f[i+6] {
			case "d":
				e.LinkDir = true
			case "N", "L", "?":
				e.Broken = true
			}
		default:
			e.Kind = "other"
		}
		out = append(out, e)
	}
	return out, false
}

// neverChange says whether a path is one no file operation removes or renames: a root, a drive, a top-level system
// folder or the home folder itself. home may be "".
func neverChange(p, home string, windows bool) bool {
	if windows {
		q := strings.ToLower(strings.TrimRight(strings.ReplaceAll(p, "/", `\`), `\`))
		if len(q) <= 2 || strings.Count(q, `\`) == 0 {
			return true // "C:" or a bare name
		}
		switch q[2:] {
		case `\windows`, `\users`, `\program files`, `\program files (x86)`, `\programdata`, `\windows\system32`:
			return true
		}
		h := strings.ToLower(strings.TrimRight(strings.ReplaceAll(home, "/", `\`), `\`))
		return h != "" && q == h
	}
	q := path.Clean("/" + strings.TrimPrefix(p, "/"))
	if q == "/" || strings.Count(q, "/") == 1 {
		return true // the root and every top-level folder (/etc, /usr, /home, /root, /var …)
	}
	switch q {
	case "/usr/bin", "/usr/sbin", "/usr/lib", "/usr/local", "/var/lib", "/var/log", "/etc/ssh", "/etc/systemd":
		return true
	}
	return home != "" && q == path.Clean(home)
}

// NeverChange is neverChange for the callers: it says whether a delete or rename of p is refused whatever the user
// says.
func NeverChange(p, home string, windows bool) bool { return neverChange(p, home, windows) }

// Mkdir makes one folder; its parent must exist. An existing name is ErrExists.
func Mkdir(ctx context.Context, rem Remote, p string, root bool) error {
	if rem.Windows() {
		return wfiMkdir(ctx, rem, p)
	}
	if err := validRemotePath(p, false); err != nil {
		return err
	}
	sc := "P=" + remote.Quote(p) + `
if [ -e "$P" ] || [ -L "$P" ]; then echo "__VPSM_T__ exists"; exit 0; fi
D=$(dirname -- "$P")
if [ ! -d "$D" ]; then echo "__VPSM_T__ nodir"; exit 0; fi
mkdir -- "$P" && echo "__VPSM_T__ ok"
`
	return fsResult(ctx, "mkdir", rem, sc, root, p)
}

// Rename gives a remote item a new path; an existing target is ErrExists (nothing is replaced).
func Rename(ctx context.Context, rem Remote, from, to string, root bool) error {
	if rem.Windows() {
		return wfiRename(ctx, rem, from, to)
	}
	for _, p := range []string{from, to} {
		if err := validRemotePath(p, false); err != nil {
			return err
		}
	}
	if neverChange(from, "", false) {
		return fmt.Errorf("%w: %s", ErrRefused, from)
	}
	sc := "F=" + remote.Quote(from) + "\nT=" + remote.Quote(to) + "\nP=\"$F\"" + `
if [ ! -e "$F" ] && [ ! -L "$F" ]; then echo "__VPSM_T__ missing"; exit 0; fi
# the home folder itself and the folders above it are never changed, also when the caller did not know the home
HP=$(cd ~ 2>/dev/null && pwd -P); PP=$(cd "$(dirname -- "$P")" 2>/dev/null && pwd -P)/$(basename -- "$P")
case "$HP/" in "$PP/"*) echo "__VPSM_T__ refused"; exit 0;; esac
if [ -e "$T" ] || [ -L "$T" ]; then echo "__VPSM_T__ exists"; exit 0; fi
mv -- "$F" "$T" && echo "__VPSM_T__ ok"
`
	return fsResult(ctx, "rename", rem, sc, root, from)
}

// Remove deletes a remote file, link or folder (with everything in it). A link is removed, never what it points to.
func Remove(ctx context.Context, rem Remote, p string, root bool) error {
	if rem.Windows() {
		return wfiRemove(ctx, rem, p)
	}
	if err := validRemotePath(p, false); err != nil {
		return err
	}
	if neverChange(p, "", false) {
		return fmt.Errorf("%w: %s", ErrRefused, p)
	}
	sc := "P=" + remote.Quote(p) + `
if [ ! -e "$P" ] && [ ! -L "$P" ]; then echo "__VPSM_T__ missing"; exit 0; fi
# the home folder itself and the folders above it are never changed, also when the caller did not know the home
HP=$(cd ~ 2>/dev/null && pwd -P); PP=$(cd "$(dirname -- "$P")" 2>/dev/null && pwd -P)/$(basename -- "$P")
case "$HP/" in "$PP/"*) echo "__VPSM_T__ refused"; exit 0;; esac
rm -rf -- "$P" && echo "__VPSM_T__ ok"
`
	return fsResult(ctx, "delete", rem, sc, root, p)
}

func fsResult(ctx context.Context, what string, rem Remote, sc string, root bool, p string) error {
	res, err := rem.Exec(ctx, "sh -s", []byte(sc), root)
	if err != nil {
		return err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("ok"):
		return nil
	case ev.has("missing"):
		return fmt.Errorf("%w: %s", ErrNotFound, p)
	case ev.has("exists"):
		return ErrExists
	case ev.has("nodir"):
		return ErrNoDir
	case ev.has("refused"):
		return fmt.Errorf("%w: %s", ErrRefused, p)
	}
	if bytes.Contains(bytes.ToLower(res.Stderr), []byte("permission denied")) || bytes.Contains(bytes.ToLower(res.Stderr), []byte("operation not permitted")) {
		return fmt.Errorf("%w: %s", ErrPermission, strings.TrimSpace(string(res.Stderr)))
	}
	return execError(what, res)
}

// GetDirOptions control GetDir.
type GetDirOptions struct {
	Overwrite bool // merge into an existing local folder (files of the same name are replaced)
	Root      bool
	MaxFiles  int // 0 = no limit
	Progress  func(Progress)
	// NoTar forces the file-by-file path (tests).
	NoTar bool
}

// GetDir copies a remote folder to localDir (the folder to create). It is filled in a temporary sibling
// (.<name>.vpsm-part-*) and moved into place at the end, so a failure or a cancel leaves nothing behind. POSIX servers
// with tar send one tar stream whose members are checked here (no absolute or climbing names, only files and folders:
// links and devices are skipped); Windows servers and servers without tar go file by file through Download (SHA-256
// checked each). Owners and permissions beyond the executable bit are not kept.
func GetDir(ctx context.Context, rem Remote, remoteDir, localDir string, o GetDirOptions) (DirPlan, error) {
	if err := validRemotePath(remoteDir, rem.Windows()); err != nil {
		return DirPlan{}, err
	}
	if fi, err := os.Lstat(localDir); err == nil {
		if !fi.IsDir() {
			return DirPlan{}, fmt.Errorf("%s exists and is not a folder", filepath.Base(localDir))
		}
		if !o.Overwrite {
			return DirPlan{}, ErrExists
		}
	}
	parent := filepath.Dir(localDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return DirPlan{}, err
	}
	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(localDir)+".vpsm-part-")
	if err != nil {
		return DirPlan{}, err
	}
	defer os.RemoveAll(tmp)
	var plan DirPlan
	if rem.Windows() || o.NoTar {
		plan, err = getDirFiles(ctx, rem, remoteDir, tmp, o)
	} else {
		plan, err = getDirTar(ctx, rem, remoteDir, tmp, o)
		if errors.Is(err, errNoTar) {
			plan, err = getDirFiles(ctx, rem, remoteDir, tmp, o)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return plan, ctx.Err()
		}
		return plan, err
	}
	if _, err := os.Lstat(localDir); os.IsNotExist(err) {
		return plan, os.Rename(tmp, localDir)
	}
	return plan, mergeInto(tmp, localDir)
}

var errNoTar = errors.New("tar is not installed on the server")

func getDirTar(ctx context.Context, rem Remote, remoteDir, tmp string, o GetDirOptions) (DirPlan, error) {
	var plan DirPlan
	sc := "P=" + remote.Quote(remoteDir) + `
if [ ! -d "$P" ]; then echo "__VPSM_T__ notdir"; exit 0; fi
cd "$P" 2>/dev/null && [ -r . ] || { echo "__VPSM_T__ noread"; exit 0; }
command -v tar >/dev/null 2>&1 || { echo "__VPSM_T__ notar"; exit 0; }
s=$(du -sb . 2>/dev/null | cut -f1)
[ -n "$s" ] || s=$(( $(du -sk . 2>/dev/null | cut -f1) * 1024 ))
echo "__VPSM_T__ size $s"
echo "__VPSM_T__ ready"
`
	res, err := rem.Exec(ctx, "sh -s", []byte(sc), o.Root)
	if err != nil {
		return plan, err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("notdir"):
		return plan, fmt.Errorf("%w: %s", ErrNotDir, remoteDir)
	case ev.has("noread"):
		return plan, fmt.Errorf("%w: %s", ErrPermission, remoteDir)
	case ev.has("notar"):
		return plan, errNoTar
	case !ev.has("ready"):
		return plan, execError("prepare", res)
	}
	total, _ := strconv.ParseInt(ev.arg("size"), 10, 64)
	m := newMeter(ctx, nil, total, o.Progress)
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		p, err := untar(ctx, pr, tmp, m, o.MaxFiles)
		plan = p
		if err == nil {
			io.Copy(io.Discard, pr) // the padding after the end-of-archive blocks
		}
		pr.CloseWithError(errors.New("extract stopped"))
		done <- err
	}()
	cmd := "sh -c " + remote.Quote("cd "+remote.Quote(remoteDir)+" && tar -cf - .")
	er, err := rem.ExecIO(ctx, cmd, nil, pw, o.Root)
	pw.Close()
	xerr := <-done
	switch {
	case xerr != nil:
		return plan, xerr
	case err != nil:
		return plan, err
	case er.ExitCode != 0 && er.ExitCode != 1: // GNU tar: 1 = a file changed while it was read
		return plan, execError("tar", er)
	}
	m.done()
	return plan, nil
}

// untar extracts a tar stream into dir: only regular files and folders, every name checked.
func untar(ctx context.Context, r io.Reader, dir string, m *meter, maxFiles int) (DirPlan, error) {
	var plan DirPlan
	tr := tar.NewReader(r)
	for {
		if err := ctx.Err(); err != nil {
			return plan, err
		}
		h, err := tr.Next()
		if err == io.EOF {
			return plan, nil
		}
		if err != nil {
			return plan, err
		}
		name := strings.TrimPrefix(path.Clean(strings.TrimPrefix(h.Name, "./")), "./")
		if name == "." || name == "" {
			continue
		}
		if err := safeMember(name); err != nil {
			return plan, err
		}
		dst := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			plan.Dirs++
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return plan, err
			}
		case tar.TypeReg:
			plan.Files++
			if maxFiles > 0 && plan.Files > maxFiles {
				return plan, fmt.Errorf("%w: more than %d files", ErrTooMany, maxFiles)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return plan, err
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
			if err != nil {
				return plan, err
			}
			n, err := io.Copy(io.MultiWriter(f, m), tr)
			f.Close()
			plan.Bytes += n
			if err != nil {
				return plan, err
			}
			if len(plan.Names) < 200 {
				plan.Names = append(plan.Names, name)
			}
			if !h.ModTime.IsZero() {
				os.Chtimes(dst, h.ModTime, h.ModTime)
			}
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
		default:
			plan.SkippedLinks++
		}
	}
}

// getDirFiles walks the remote folder with List and downloads every file.
func getDirFiles(ctx context.Context, rem Remote, remoteDir, tmp string, o GetDirOptions) (DirPlan, error) {
	var plan DirPlan
	type item struct {
		remote, local string
		exec          bool
	}
	var filesTo []item
	var walk func(rdir, ldir string, depth int) error
	walk = func(rdir, ldir string, depth int) error {
		if depth > 64 {
			return fmt.Errorf("%w: folders nested too deep", ErrTooMany)
		}
		l, err := List(ctx, rem, rdir, ListOptions{Root: o.Root})
		if err != nil {
			return err
		}
		for _, e := range l.Entries {
			if err := safeMember(e.Name); err != nil || strings.ContainsAny(e.Name, `/\`) {
				return fmt.Errorf("%w: %q", ErrUnsafeMember, e.Name)
			}
			rp := joinRemote(rdir, e.Name, rem.Windows())
			lp := filepath.Join(ldir, e.Name)
			switch e.Kind {
			case "dir":
				plan.Dirs++
				if err := os.MkdirAll(lp, 0o755); err != nil {
					return err
				}
				if err := walk(rp, lp, depth+1); err != nil {
					return err
				}
			case "file":
				plan.Files++
				plan.Bytes += e.Size
				if o.MaxFiles > 0 && plan.Files > o.MaxFiles {
					return fmt.Errorf("%w: more than %d files", ErrTooMany, o.MaxFiles)
				}
				filesTo = append(filesTo, item{rp, lp, e.Perm&0o111 != 0})
				if len(plan.Names) < 200 {
					rel, _ := filepath.Rel(tmp, lp)
					plan.Names = append(plan.Names, filepath.ToSlash(rel))
				}
			default:
				plan.SkippedLinks++
			}
		}
		return nil
	}
	if err := walk(remoteDir, tmp, 0); err != nil {
		return plan, err
	}
	var done int64
	for _, f := range filesTo {
		base := done
		var prog func(Progress)
		if o.Progress != nil {
			prog = func(p Progress) {
				o.Progress(Progress{Sent: base + p.Sent, Total: plan.Bytes, BytesPerSec: p.BytesPerSec})
			}
		}
		r, err := Download(ctx, rem, f.remote, f.local, DownloadOptions{Root: o.Root, Progress: prog})
		if err != nil {
			return plan, err
		}
		if f.exec {
			os.Chmod(f.local, 0o755)
		}
		done += r.Bytes
	}
	if o.Progress != nil {
		o.Progress(Progress{Sent: done, Total: done})
	}
	return plan, nil
}

// mergeInto moves what is in src into dst, replacing files of the same name.
func mergeInto(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			if fi, err := os.Lstat(to); err == nil && !fi.IsDir() {
				return fmt.Errorf("%s exists and is not a folder", rel)
			}
			return os.MkdirAll(to, 0o755)
		}
		if fi, err := os.Lstat(to); err == nil && fi.IsDir() {
			return fmt.Errorf("%s exists and is a folder", rel)
		}
		return os.Rename(p, to)
	})
}

// JoinPath joins a folder and a name the way the server writes paths. On Windows, "/" is the list of drives: a drive
// name ("C:") joined to it is the drive's root.
func JoinPath(dir, name string, windows bool) string {
	if windows {
		if dir == "/" || dir == `\` || dir == "" {
			return strings.TrimRight(name, `\/`) + `\`
		}
		return strings.TrimRight(dir, `\/`) + `\` + name
	}
	return joinRemote(dir, name, false)
}

// ParentPath is the folder above p ("" when p is already the top: "/" on POSIX, the list of drives on Windows).
func ParentPath(p string, windows bool) string {
	if windows {
		if p == "/" || p == `\` || p == "" {
			return ""
		}
		q := strings.TrimRight(p, `\/`)
		if len(q) <= 2 { // "C:"
			return "/"
		}
		i := strings.LastIndexAny(q, `\/`)
		if i <= 2 {
			return q[:2] + `\`
		}
		return q[:i]
	}
	if p == "/" || p == "" {
		return ""
	}
	return path.Dir(strings.TrimRight(p, "/"))
}

// BaseName is the last element of a remote path.
func BaseName(p string, windows bool) string {
	if windows {
		q := strings.TrimRight(p, `\/`)
		return q[strings.LastIndexAny(q, `\/`)+1:]
	}
	return path.Base(p)
}
