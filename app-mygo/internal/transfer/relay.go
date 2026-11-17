package transfer

// Copying between two servers through this machine without touching its disk (like scp -3): the source writes the
// file (cat) or the folder (tar) to stdout, the bytes go through a bounded in-memory pipe and are written to the
// destination by the same code as an upload (Put: temporary name, SHA-256 on the server, rename) or by tar on the
// destination (into a temporary sibling folder that is counted and then moved into place).

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// RelayOptions control a copy between two servers through this machine.
type RelayOptions struct {
	Overwrite bool // replace a file of the same name; a folder is merged
	NoBackup  bool // do not keep the replaced file as <name>.vpsm-bak-<time>
	Progress  func(Progress)
	Buffer    int           // the most bytes one pipe holds in memory (0: RelayBuffer)
	Peak      *atomic.Int64 // tests: the most bytes any pipe of the copy held
}

// RelayResult describes a finished copy between servers.
type RelayResult struct {
	Bytes      int64
	SHA256     string // a file: the hash read on the source, of the stream and on the destination (all equal)
	Files      int
	Dirs       int
	Skipped    int // a folder: symbolic links, devices and other special entries that were not copied
	BackupPath string
	Method     string // "stream", or the tool of a direct copy ("rsync", "scp")
}

var errExtractEnded = errors.New("the receiving side stopped reading")

// remoteReader streams a file of a server through a bounded pipe. At the end of the stream it checks that the size
// and the SHA-256 are what the source reported before the transfer: a mismatch is an error instead of io.EOF, so the
// receiving side never accepts different content.
type remoteReader struct {
	p      *bpipe
	h      hash.Hash
	got    int64
	size   int64
	want   string
	name   string
	cancel context.CancelFunc
	done   chan struct{}
}

func openRemoteFile(ctx context.Context, rem Remote, p string, size int64, want string, o RelayOptions) io.ReadCloser {
	cctx, cancel := context.WithCancel(ctx)
	pp := newBPipe(cctx, o.Buffer, o.Peak)
	rr := &remoteReader{p: pp, h: sha256.New(), size: size, want: strings.ToLower(want), name: p, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(rr.done)
		lim := &limitWriter{w: pp, left: size}
		var res ExecResult
		var err error
		if rem.Windows() {
			dec := &wfiBase64Writer{w: lim}
			res, err = rem.ExecIO(cctx, remote.PowerShell(wfiReadScript(p)), nil, dec, false)
			if err == nil && res.ExitCode == 0 {
				err = dec.Close()
			} else if err == nil {
				err = wfiExecError("read", res)
			}
		} else {
			res, err = rem.ExecIO(cctx, "sh -c "+remote.Quote("cat -- "+remote.Quote(p)), nil, lim, false)
			if err == nil && res.ExitCode != 0 {
				err = execError("read", res)
			}
		}
		if lim.over {
			err = fmt.Errorf("%w: the file grew while it was being read", ErrTooLarge)
		}
		if err != nil && cctx.Err() != nil {
			err = cctx.Err()
		}
		pp.CloseWrite(err)
	}()
	return rr
}

func (r *remoteReader) Read(b []byte) (int, error) {
	n, err := r.p.Read(b)
	if n > 0 {
		r.h.Write(b[:n])
		r.got += int64(n)
	}
	if err == io.EOF {
		if r.got != r.size {
			return n, fmt.Errorf("%s: %d bytes read, the source reported %d", r.name, r.got, r.size)
		}
		if got := hex.EncodeToString(r.h.Sum(nil)); r.want != "" && got != r.want {
			return n, &HashMismatchError{Want: r.want, Got: got}
		}
	}
	return n, err
}

func (r *remoteReader) Close() error {
	r.cancel()
	r.p.CloseRead(errPipeClosed)
	<-r.done
	r.p.release()
	return nil
}

// RelayFile copies one file from a server to another through this machine, streaming. The source's size and SHA-256
// are read first; the stream is hashed as it passes and must match them; the destination writes it next to the target
// (.<name>.vpsm-part), checks the SHA-256 on its side and renames it into place (Put), so all three agree. Nothing is
// written on this machine. Without Overwrite an existing target is ErrExists.
func RelayFile(ctx context.Context, from Remote, src string, into Remote, dst string, o RelayOptions) (RelayResult, error) {
	size, want, err := StatFile(ctx, from, src, false)
	if err != nil {
		return RelayResult{}, err
	}
	s := Source{Name: path.Base(strings.ReplaceAll(src, `\`, "/")), Size: size, Open: func() (io.ReadCloser, error) {
		return openRemoteFile(ctx, from, src, size, want, o), nil
	}}
	r, err := Put(ctx, into, s, dst, PutOptions{Overwrite: o.Overwrite, NoBackup: o.NoBackup, Progress: o.Progress})
	if err != nil {
		return RelayResult{}, err
	}
	if !strings.EqualFold(r.SHA256, want) { // cannot happen: the reader refuses a different stream
		return RelayResult{}, &HashMismatchError{Want: want, Got: r.SHA256}
	}
	return RelayResult{Bytes: r.Bytes, SHA256: strings.ToLower(want), Files: 1, BackupPath: r.BackupPath, Method: "stream"}, nil
}

// retar writes the clean tar stream the destination unpacks: only folders and regular files, every name checked
// (Windows names too when the destination is Windows), counted for the check at the end.
type retar struct {
	tw       *tar.Writer
	format   tar.Format
	win      bool
	m        *meter
	files    int
	dirs     int
	bytes    int64
	skipped  int
	rootMode int64
}

func (o *retar) check(name string) error {
	if o.win {
		return wfiSafeMember(name)
	}
	return safeMember(name)
}

func (o *retar) dir(name string, mode int64, mt time.Time) error {
	if err := o.check(name); err != nil {
		return err
	}
	o.dirs++
	return o.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: mode & 0o7777, ModTime: mt, Format: o.format})
}

func (o *retar) file(ctx context.Context, name string, mode int64, mt time.Time, size int64, r io.Reader) error {
	if err := o.check(name); err != nil {
		return err
	}
	if err := o.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode & 0o7777, ModTime: mt, Size: size, Format: o.format}); err != nil {
		return err
	}
	n, err := io.CopyN(o.tw, io.TeeReader(&ctxReader{ctx, r}, o.m), size)
	o.bytes += n
	if err != nil {
		if err == io.EOF {
			err = fmt.Errorf("%s: shorter than its header said", name)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	o.files++
	return nil
}

// relayName cleans a member name of the source's tar ("./a/b" is "a/b"; "." is the folder itself, "").
func relayName(n string) string {
	n = strings.TrimPrefix(path.Clean(strings.TrimPrefix(n, "./")), "./")
	if n == "." {
		return ""
	}
	return n
}

// relayTarSource reads `tar -cf - .` from a POSIX server and passes its folders and regular files on.
func relayTarSource(ctx context.Context, from Remote, srcDir, flags string, out *retar, o RelayOptions) error {
	a := newBPipe(ctx, o.Buffer, o.Peak)
	defer a.release()
	type res struct {
		r   ExecResult
		err error
	}
	done := make(chan res, 1)
	go func() {
		cmd := "sh -c " + remote.Quote("cd "+remote.Quote(srcDir)+" && tar "+flags+"-cf - .")
		r, err := from.ExecIO(ctx, cmd, nil, a, false)
		switch {
		case err != nil:
			a.CloseWrite(err)
		case r.ExitCode != 0 && r.ExitCode != 1: // GNU tar: 1 = a file changed while it was read
			a.CloseWrite(execError("tar", r))
		default:
			a.CloseWrite(nil)
		}
		done <- res{r, err}
	}()
	err := func() error {
		tr := tar.NewReader(a)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				io.Copy(io.Discard, a) // the padding after the end-of-archive blocks
				return nil
			}
			if err != nil {
				return err
			}
			name := relayName(h.Name)
			if name == "" {
				if h.Typeflag == tar.TypeDir {
					out.rootMode = h.Mode & 0o7777
				}
				continue
			}
			if err := safeMember(name); err != nil {
				return err
			}
			switch h.Typeflag {
			case tar.TypeDir:
				err = out.dir(name, h.Mode, h.ModTime)
			case tar.TypeReg:
				err = out.file(ctx, name, h.Mode, h.ModTime, h.Size, tr)
			case tar.TypeXGlobalHeader, tar.TypeXHeader:
			default:
				out.skipped++
			}
			if err != nil {
				return err
			}
		}
	}()
	if err != nil {
		a.CloseRead(err)
	}
	r := <-done
	if err != nil {
		return err
	}
	if r.err != nil {
		return r.err
	}
	if r.r.ExitCode != 0 && r.r.ExitCode != 1 {
		return execError("tar", r.r)
	}
	return nil
}

// relayListSource walks a folder with List and streams its files one by one (Windows servers, servers without tar).
// Every file's size and SHA-256 are read first and its stream must match them.
func relayListSource(ctx context.Context, from Remote, srcDir string, items []relayItem, out *retar, o RelayOptions) error {
	for _, it := range items {
		if it.dir {
			if err := out.dir(it.rel, it.mode, it.mtime); err != nil {
				return err
			}
			continue
		}
		size, want, err := StatFile(ctx, from, it.remote, false)
		if err != nil {
			return fmt.Errorf("%s: %w", it.rel, err)
		}
		r := openRemoteFile(ctx, from, it.remote, size, want, o)
		err = out.file(ctx, it.rel, it.mode, it.mtime, size, r)
		if err == nil {
			// the hash is checked when the reader sees the end of the stream
			var one [1]byte
			if _, rerr := r.Read(one[:]); rerr != io.EOF {
				err = fmt.Errorf("%s: %w", it.rel, rerr)
				if rerr == nil {
					err = fmt.Errorf("%s: longer than its size", it.rel)
				}
			}
		}
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

type relayItem struct {
	rel, remote string
	dir         bool
	mode        int64
	mtime       time.Time
	size        int64
}

// relayWalk lists a remote folder recursively (folders before what they hold).
func relayWalk(ctx context.Context, rem Remote, root string) (items []relayItem, total int64, skipped int, err error) {
	var walk func(dir, rel string, depth int) error
	walk = func(dir, rel string, depth int) error {
		if depth > 64 {
			return fmt.Errorf("%w: folders nested too deep", ErrTooMany)
		}
		l, err := List(ctx, rem, dir, ListOptions{})
		if err != nil {
			return err
		}
		for _, e := range l.Entries {
			if err := safeMember(e.Name); err != nil || strings.ContainsAny(e.Name, `/\`) {
				return fmt.Errorf("%w: %q", ErrUnsafeMember, e.Name)
			}
			r := e.Name
			if rel != "" {
				r = rel + "/" + e.Name
			}
			rp := joinRemote(dir, e.Name, rem.Windows())
			mode := int64(0o644)
			if e.Perm != 0 {
				mode = int64(e.Perm)
			}
			switch e.Kind {
			case "dir":
				if e.Perm == 0 {
					mode = 0o755
				}
				items = append(items, relayItem{rel: r, remote: rp, dir: true, mode: mode, mtime: e.MTime})
				if err := walk(rp, r, depth+1); err != nil {
					return err
				}
			case "file":
				items = append(items, relayItem{rel: r, remote: rp, mode: mode, mtime: e.MTime, size: e.Size})
				total += e.Size
			default:
				skipped++
			}
		}
		return nil
	}
	err = walk(root, "", 0)
	return items, total, skipped, err
}

// relayDest is the receiving side of a folder copy: a temporary sibling folder that tar fills.
type relayDest struct {
	into     Remote
	dst, tmp string
	flag     string // POSIX tar flag that drops owners
}

func relayRand() string {
	var b [4]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// prepare checks the destination and makes the temporary folder.
func (d *relayDest) prepare(ctx context.Context, overwrite bool) error {
	win := d.into.Windows()
	parent, base := splitRemote(d.dst, win)
	if win && len(parent) == 2 {
		parent += `\`
	}
	d.tmp = joinRemote(parent, "."+base+".vpsm-part-"+relayRand(), win)
	var res ExecResult
	var err error
	if win {
		ps := fmt.Sprintf(`$ErrorActionPreference='Stop';$d=%s;$p=%s;$t=%s;$over=%s
if(Test-Path -LiteralPath $d -PathType Leaf){ Write-Output '__VPSM_T__ notdir'; exit 0 }
if((Test-Path -LiteralPath $d -PathType Container) -and (Get-ChildItem -Force -LiteralPath $d | Select-Object -First 1)){ if(-not $over){ Write-Output '__VPSM_T__ exists'; exit 0 } }
if(-not (Test-Path -LiteralPath $p -PathType Container)){ Write-Output '__VPSM_T__ nodir'; exit 0 }
$tar=Join-Path $env:WINDIR 'System32\tar.exe'
if(-not (Test-Path -LiteralPath $tar)){ if(-not (Get-Command tar.exe -ErrorAction SilentlyContinue)){ Write-Output '__VPSM_T__ notar'; exit 0 } }
try{ New-Item -ItemType Directory -Path $t | Out-Null }catch{ Write-Output '__VPSM_T__ mkfail'; exit 0 }
Write-Output '__VPSM_T__ ready'`, psq(d.dst), psq(parent), psq(d.tmp), psBool(overwrite))
		res, err = wfiExec(ctx, d.into, ps)
	} else {
		over := "0"
		if overwrite {
			over = "1"
		}
		sc := "D=" + remote.Quote(d.dst) + "\nP=" + remote.Quote(parent) + "\nT=" + remote.Quote(d.tmp) + "\nOVER=" + over + `
if [ -e "$D" ] && [ ! -d "$D" ]; then echo "__VPSM_T__ notdir"; exit 0; fi
if [ -d "$D" ] && [ -n "$(ls -A "$D" 2>/dev/null)" ] && [ "$OVER" = 0 ]; then echo "__VPSM_T__ exists"; exit 0; fi
[ -d "$P" ] || { echo "__VPSM_T__ nodir"; exit 0; }
command -v tar >/dev/null 2>&1 || { echo "__VPSM_T__ notar"; exit 0; }
if tar --no-same-owner -cf - /dev/null >/dev/null 2>&1; then echo "__VPSM_T__ flag --no-same-owner"; else echo "__VPSM_T__ flag -o"; fi
mkdir "$T" 2>/dev/null && chmod 700 "$T" || { echo "__VPSM_T__ mkfail"; exit 0; }
echo "__VPSM_T__ ready"
`
		res, err = d.into.Exec(ctx, "sh -s", []byte(sc), false)
	}
	if err != nil {
		return err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("notdir"):
		return fmt.Errorf("%s exists and is not a folder", d.dst)
	case ev.has("exists"):
		return ErrExists
	case ev.has("nodir"):
		return ErrNoDir
	case ev.has("notar"):
		return errors.New("tar is not installed on the destination server")
	case ev.has("mkfail"):
		return fmt.Errorf("%w: cannot make a temporary folder next to %s", ErrPermission, d.dst)
	case !ev.has("ready"):
		if win {
			return wfiExecError("prepare", res)
		}
		return execError("prepare", res)
	}
	d.flag = ev.arg("flag")
	if d.flag != "-o" {
		d.flag = "--no-same-owner"
	}
	return nil
}

// extract unpacks the stream r into the temporary folder.
func (d *relayDest) extract(ctx context.Context, r io.Reader) error {
	if d.into.Windows() {
		er, err := wfiStdinCommand(ctx, d.into, wfiExtractCommand(d.tmp), r)
		if err != nil {
			return err
		}
		switch er.ExitCode {
		case 0:
			return nil
		case 4:
			return fmt.Errorf("%w: the archive has a member outside the target folder", ErrUnsafeMember)
		}
		return wfiExecError("extract", er)
	}
	er, err := d.into.ExecIO(ctx, "sh -c "+remote.Quote("tar "+d.flag+" -xf - -C "+remote.Quote(d.tmp)), r, io.Discard, false)
	if err != nil {
		return err
	}
	if er.ExitCode != 0 {
		return execError("extract", er)
	}
	return nil
}

// countFunc prints "<files> <bytes>" of the regular files below a folder (GNU find -printf when there is one).
const countFunc = `vpsm_count() {
  if find "$1" -maxdepth 0 -printf '' >/dev/null 2>&1; then
    find "$1" -type f -printf '%s\n'
  else
    find "$1" -type f -exec sh -c 'for f; do wc -c < "$f"; done' sh {} +
  fi | awk '{n++; s+=$1} END{printf "%.0f %.0f\n", n, s}'
}
`

// posixPlace is the script that checks a filled temporary folder against the expected counts and moves it into place:
// renamed when the target does not exist, merged into it otherwise (files of the same name replaced). mode "" keeps
// the folder's permissions.
func posixPlace(tmp, dst string, files int, bytes int64, mode string) string {
	q := remote.Quote
	sc := "T=" + q(tmp) + "\nD=" + q(dst) + "\nWANT=" + q(fmt.Sprintf("%d %d", files, bytes)) + "\n" + countFunc + `
GOT=$(vpsm_count "$T")
if [ "$GOT" != "$WANT" ]; then echo "__VPSM_T__ count $GOT"; exit 3; fi
`
	if mode != "" {
		sc += "chmod " + mode + " \"$T\" 2>/dev/null\n"
	}
	sc += `if [ ! -e "$D" ]; then mv "$T" "$D" || { echo "__VPSM_T__ movefail"; exit 6; }
else cp -Rp "$T/." "$D/" || { echo "__VPSM_T__ mergefail"; exit 6; }; fi
echo "__VPSM_T__ done"
`
	return sc
}

// wfiPlace is posixPlace for Windows.
func wfiPlace(tmp, dst string, files int, bytes int64) string {
	return fmt.Sprintf(`$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue';$t=%s;$d=%s;$wf=%d;$wb=%d
$fs=@(Get-ChildItem -LiteralPath $t -Recurse -Force -File)
$s=($fs | Measure-Object -Property Length -Sum).Sum; if($null -eq $s){ $s=0 }
if(($fs.Count -ne $wf) -or ($s -ne $wb)){ Write-Output ('__VPSM_T__ count '+$fs.Count+' '+$s); exit 3 }
if(-not (Test-Path -LiteralPath $d)){ Move-Item -LiteralPath $t -Destination $d }
else {
  $all=@(Get-ChildItem -LiteralPath $t -Recurse -Force | Sort-Object { $_.FullName.Length })
  foreach($i in $all){
    $to=Join-Path $d ($i.FullName.Substring($t.Length).TrimStart('\'))
    if($i.PSIsContainer){ if(-not (Test-Path -LiteralPath $to -PathType Container)){ New-Item -ItemType Directory -Path $to | Out-Null } }
    else { Move-Item -LiteralPath $i.FullName -Destination $to -Force }
  }
}
Write-Output '__VPSM_T__ done'`, psq(tmp), psq(dst), files, bytes)
}

// place checks the counts and moves the folder into place.
func (d *relayDest) place(ctx context.Context, files int, bytes int64, mode string) error {
	var res ExecResult
	var err error
	if d.into.Windows() {
		res, err = wfiExec(ctx, d.into, wfiPlace(d.tmp, d.dst, files, bytes))
	} else {
		res, err = d.into.Exec(ctx, "sh -s", []byte(posixPlace(d.tmp, d.dst, files, bytes, mode)), false)
	}
	if err != nil {
		return err
	}
	ev := parseEvents(res.Stdout)
	if ev.has("count") {
		return &CountMismatchError{Want: fmt.Sprintf("%d %d", files, bytes), Got: ev.arg("count")}
	}
	if !ev.has("done") {
		if d.into.Windows() {
			return wfiExecError("move into place", res)
		}
		return execError("move into place", res)
	}
	return nil
}

// cleanup removes the temporary folder (whatever happened; it is gone already after a rename).
func (d *relayDest) cleanup() {
	if d.tmp == "" {
		return
	}
	ctx, cancel := freshCtx()
	defer cancel()
	if d.into.Windows() {
		wfiExec(ctx, d.into, "Remove-Item -LiteralPath "+psq(d.tmp)+" -Recurse -Force -ErrorAction SilentlyContinue")
		return
	}
	d.into.Exec(ctx, "sh -c "+remote.Quote("rm -rf -- "+remote.Quote(d.tmp)), nil, false)
}

// CountMismatchError means the folder that arrived does not hold what was sent ("<files> <bytes>").
type CountMismatchError struct{ Want, Got string }

func (e *CountMismatchError) Error() string {
	w := strings.Fields(e.Want)
	g := strings.Fields(e.Got)
	if len(w) == 2 && len(g) == 2 {
		return fmt.Sprintf("the copied folder holds %s files / %s bytes, %s files / %s bytes were sent", g[0], g[1], w[0], w[1])
	}
	return fmt.Sprintf("the copied folder does not hold what was sent (%s, want %s)", e.Got, e.Want)
}

// posixDirPrep checks a source folder and says whether tar can read it ("" flags: no tar).
func posixDirPrep(ctx context.Context, from Remote, srcDir string) (total int64, flags string, notar bool, err error) {
	sc := "P=" + remote.Quote(srcDir) + `
if [ ! -d "$P" ]; then echo "__VPSM_T__ notdir"; exit 0; fi
cd "$P" 2>/dev/null && [ -r . ] || { echo "__VPSM_T__ noread"; exit 0; }
s=$(du -sb . 2>/dev/null | cut -f1)
[ -n "$s" ] || s=$(( $(du -sk . 2>/dev/null | cut -f1) * 1024 ))
echo "__VPSM_T__ size $s"
command -v tar >/dev/null 2>&1 || { echo "__VPSM_T__ notar"; exit 0; }
tar --hard-dereference -cf - /dev/null >/dev/null 2>&1 && echo "__VPSM_T__ hardderef"
echo "__VPSM_T__ ready"
`
	res, err := from.Exec(ctx, "sh -s", []byte(sc), false)
	if err != nil {
		return 0, "", false, err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("notdir"):
		return 0, "", false, fmt.Errorf("%w: %s", ErrNotDir, srcDir)
	case ev.has("noread"):
		return 0, "", false, fmt.Errorf("%w: %s", ErrPermission, srcDir)
	}
	total, _ = strconv.ParseInt(ev.arg("size"), 10, 64)
	if ev.has("notar") {
		return total, "", true, nil
	}
	if !ev.has("ready") {
		return 0, "", false, execError("prepare", res)
	}
	if ev.has("hardderef") {
		flags = "--hard-dereference "
	}
	return total, flags, false, nil
}

// RelayDir copies a folder from a server to another through this machine, streaming: the source's tar stream (a
// listing and one stream per file on Windows or without tar) is read here, only folders and regular files are passed
// on (checked names, no links, no owners) as a new tar stream that the destination unpacks into a temporary sibling
// folder (.<name>.vpsm-part-*). The folder is then counted on the destination (files and bytes must be what was sent)
// and renamed into place, or merged into an existing folder when Overwrite is set. A failure or a cancel removes the
// temporary folder; nothing is written on this machine.
func RelayDir(ctx context.Context, from Remote, srcDir string, into Remote, dstDir string, o RelayOptions) (RelayResult, error) {
	if err := validRemotePath(srcDir, from.Windows()); err != nil {
		return RelayResult{}, err
	}
	if err := validRemotePath(dstDir, into.Windows()); err != nil {
		return RelayResult{}, err
	}
	// what the source has
	var total int64
	var flags string
	var items []relayItem
	var skipped int
	listed := from.Windows()
	if !listed {
		var notar bool
		var err error
		if total, flags, notar, err = posixDirPrep(ctx, from, srcDir); err != nil {
			return RelayResult{}, err
		}
		listed = notar
	}
	if listed {
		var err error
		if items, total, skipped, err = relayWalk(ctx, from, srcDir); err != nil {
			return RelayResult{}, err
		}
	}
	d := &relayDest{into: into, dst: dstDir}
	if err := d.prepare(ctx, o.Overwrite); err != nil {
		return RelayResult{}, err
	}
	defer d.cleanup()

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b := newBPipe(cctx, o.Buffer, o.Peak)
	defer b.release()
	m := newMeter(cctx, nil, total, o.Progress)
	out := &retar{tw: tar.NewWriter(b), format: tar.FormatGNU, win: into.Windows(), m: m, skipped: skipped, rootMode: 0o755}
	if into.Windows() {
		out.format = tar.FormatPAX // bsdtar reads GNU names in the ANSI code page; pax names are UTF-8
	}
	prod := make(chan error, 1)
	go func() {
		var err error
		if listed {
			err = relayListSource(cctx, from, srcDir, items, out, o)
		} else {
			err = relayTarSource(cctx, from, srcDir, flags, out, o)
		}
		if err == nil {
			err = out.tw.Close()
		}
		b.CloseWrite(err)
		if err != nil {
			cancel()
		}
		prod <- err
	}()
	xerr := d.extract(cctx, b)
	b.CloseRead(errExtractEnded)
	if xerr != nil {
		cancel()
	}
	perr := <-prod
	switch {
	case ctx.Err() != nil:
		return RelayResult{}, ctx.Err()
	case perr != nil && !errors.Is(perr, context.Canceled) && !errors.Is(perr, errExtractEnded):
		return RelayResult{}, perr
	case xerr != nil:
		return RelayResult{}, xerr
	case perr != nil:
		return RelayResult{}, perr
	}
	if err := d.place(ctx, out.files, out.bytes, fmt.Sprintf("%o", out.rootMode)); err != nil {
		return RelayResult{}, err
	}
	m.done()
	return RelayResult{Bytes: out.bytes, Files: out.files, Dirs: out.dirs, Skipped: out.skipped, Method: "stream"}, nil
}
