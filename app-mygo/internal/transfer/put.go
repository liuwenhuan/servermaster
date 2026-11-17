package transfer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// PutOptions control one upload.
type PutOptions struct {
	Mode        fs.FileMode // 0 = keep the permissions of the file being replaced, 0644 for a new file
	Overwrite   bool        // false: an existing target is ErrExists, checked before anything is sent
	NoBackup    bool        // true: do not back up the file being replaced (<name>.vpsm-bak-<time>)
	MakeParents bool        // create the target directory when it is missing
	Root        bool        // run through the automatic sudo channel
	WantSHA256  string      // when set, the local content must have this hash (approval binding)
	Progress    func(Progress)
	Uploader    Uploader         // injected by tests; default NewUploader(rem, Root)
	Now         func() time.Time // injected by tests
}

// PutResult describes a finished upload.
type PutResult struct {
	Path       string
	SHA256     string
	Bytes      int64
	BackupPath string // "" when nothing was replaced or the backup is off
	Overwrote  bool
	Method     string // "sftp" or "stream"
	Duration   time.Duration
}

// Put uploads src to dst: written to a temporary name next to the target, its SHA-256 checked on the server, then
// permissions set, the old file backed up and the new one renamed into place. Any failure or cancellation removes the
// temporary file and leaves the target as it was.
func Put(ctx context.Context, rem Remote, src Source, dst string, o PutOptions) (PutResult, error) {
	start := time.Now()
	st, err := stage(ctx, rem, src, dst, stageOptions{o.Overwrite, o.MakeParents, o.Root, o.WantSHA256, o.Progress, o.Uploader})
	if err != nil {
		return PutResult{}, err
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	f := finalizeSpec{Tmp: st.Tmp, Dst: dst, Want: st.SHA, Mode: o.Mode, Overwrite: o.Overwrite, Backup: !o.NoBackup, Stamp: now().Format("20060102-150405")}
	out, err := finalize(ctx, rem, f, o.Root)
	if err != nil {
		st.cleanup(rem, o.Root)
		return PutResult{}, err
	}
	res := PutResult{Path: dst, SHA256: st.SHA, Bytes: st.Bytes, BackupPath: out.Backup, Overwrote: st.Exists, Method: st.Method, Duration: time.Since(start)}
	return res, nil
}

type stageOptions struct {
	overwrite, parents, root bool
	want                     string
	progress                 func(Progress)
	uploader                 Uploader
}

type staged struct {
	Tmp, SHA, Method string
	Bytes            int64
	Exists           bool
}

func (s *staged) cleanup(rem Remote, root bool) {
	ctx, cancel := freshCtx()
	defer cancel()
	if rem.Windows() {
		rem.Exec(ctx, remote.PowerShell("Remove-Item -Force -LiteralPath "+psq(s.Tmp)+" -ErrorAction SilentlyContinue"), nil, false)
		return
	}
	rem.Exec(ctx, "sh -c "+remote.Quote("rm -f "+remote.Quote(s.Tmp)), nil, root)
}

// stage runs the preflight checks and uploads the content to the temporary name.
func stage(ctx context.Context, rem Remote, src Source, dst string, o stageOptions) (*staged, error) {
	if err := validRemotePath(dst, rem.Windows()); err != nil {
		return nil, err
	}
	if err := checkWant(src, o.want); err != nil {
		return nil, err
	}
	dir, base := splitRemote(dst, rem.Windows())
	tmp := joinRemote(dir, "."+base+".vpsm-part", rem.Windows())
	exists, err := preflight(ctx, rem, dst, dir, o)
	if err != nil {
		return nil, err
	}
	up := o.uploader
	if up == nil {
		up = NewUploader(rem, o.root)
	}
	st := &staged{Tmp: tmp, Exists: exists}
	var m *meter
	// a Windows OpenSSH session whose stdin stops being read is abandoned by the stream code (errWfiStall); the source
	// is opened again and the whole upload retried, twice at most
	for attempt := 1; ; attempt++ {
		rd, err := src.Open()
		if err != nil {
			return nil, err
		}
		m = newMeter(ctx, rd, src.Size, o.progress)
		err = up.Upload(ctx, tmp, m, src.Size)
		rd.Close()
		if err == nil {
			break
		}
		st.cleanup(rem, o.root)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !errors.Is(err, errWfiStall) || attempt >= 3 {
			return nil, err
		}
	}
	m.done()
	st.SHA, st.Bytes, st.Method = m.sum(), m.bytes(), up.Method()
	if o.want != "" && !strings.EqualFold(st.SHA, o.want) { // changed while it was being read
		st.cleanup(rem, o.root)
		return nil, &HashChangedError{Want: strings.ToLower(o.want), Got: st.SHA}
	}
	return st, nil
}

// preflight checks the target directory, the existing target and the presence of a sha256 tool.
func preflight(ctx context.Context, rem Remote, dst, dir string, o stageOptions) (exists bool, err error) {
	var res ExecResult
	if rem.Windows() {
		ps := fmt.Sprintf(`$d=%s;$t=%s
if(-not (Test-Path -LiteralPath $d)){ if(%s){ New-Item -ItemType Directory -Force -Path $d | Out-Null } else { Write-Output '__VPSM_T__ nodir'; exit 0 } }
if(Test-Path -LiteralPath $t -PathType Container){ Write-Output '__VPSM_T__ isdir'; exit 0 }
if(Test-Path -LiteralPath $t){ Write-Output '__VPSM_T__ exists' }
Write-Output '__VPSM_T__ ready'`, psq(dir), psq(dst), psBool(o.parents))
		res, err = rem.Exec(ctx, remote.PowerShell(ps), nil, false)
	} else {
		mk := `echo "__VPSM_T__ nodir"; exit 0`
		if o.parents {
			mk = `mkdir -p "$D" || { echo "__VPSM_T__ nodir"; exit 0; }`
		}
		sc := "D=" + remote.Quote(dir) + "\nT=" + remote.Quote(dst) + `
if [ ! -d "$D" ]; then ` + mk + ` ; fi
if [ -d "$T" ] && [ ! -L "$T" ]; then echo "__VPSM_T__ isdir"; exit 0; fi
[ -e "$T" ] && echo "__VPSM_T__ exists"
if ! { command -v sha256sum || command -v shasum || command -v openssl; } >/dev/null 2>&1; then echo "__VPSM_T__ notool"; exit 0; fi
echo "__VPSM_T__ ready"
`
		res, err = rem.Exec(ctx, "sh -s", []byte(sc), o.root)
	}
	if err != nil {
		return false, err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("nodir"):
		return false, ErrNoDir
	case ev.has("isdir"):
		return false, fmt.Errorf("%s is a directory", dst)
	case ev.has("notool"):
		return false, ErrNoHashTool
	case !ev.has("ready"):
		return false, execError("preflight", res)
	}
	exists = ev.has("exists")
	if exists && !o.overwrite {
		return true, ErrExists
	}
	return exists, nil
}

type finalizeSpec struct {
	Tmp, Dst, Want      string
	Mode                fs.FileMode
	Overwrite, Backup   bool
	Stamp               string
	PreCheck, PostCheck string // shell commands that validate the candidate / the installed file
	Reload              string
	Admin               bool // Windows: the login account must be an administrator (there is no sudo)
}

type finalizeOut struct {
	Backup                                    string
	Validated, Replaced, Reloaded, RolledBack bool
	ValidateFailed, ReloadFailed              bool
	Output                                    string // validator / reload output
	events                                    events
}

// finalize verifies the hash on the server and then installs the staged file. The whole sequence is one remote script,
// so a dropped connection cannot leave it half-way between steps.
func finalize(ctx context.Context, rem Remote, f finalizeSpec, root bool) (finalizeOut, error) {
	var res ExecResult
	var err error
	if rem.Windows() {
		res, err = wfiExec(ctx, rem, winFinalize(f))
	} else {
		res, err = rem.Exec(ctx, "sh -s", []byte(posixFinalize(f)), root)
	}
	if err != nil {
		return finalizeOut{}, err
	}
	if rem.Windows() {
		res.Stdout = wfiText(res.Stdout)
	}
	ev := parseEvents(res.Stdout)
	out := finalizeOut{events: ev, Output: ev.output()}
	if b := ev.arg("backup"); b != "" {
		out.Backup = b
	}
	out.Replaced = ev.has("replaced")
	out.Validated = ev.has("validated")
	out.Reloaded = ev.has("reloaded")
	out.RolledBack = ev.has("rolledback")
	out.ValidateFailed = ev.has("validatefail")
	out.ReloadFailed = ev.has("reloadfail")
	switch res.ExitCode {
	case 0, 5, 9:
		if res.ExitCode == 0 && !ev.has("done") {
			return out, execError("install", res)
		}
		return out, nil
	case 3:
		return out, &HashMismatchError{Want: f.Want, Got: ev.arg("hashbad")}
	case 4:
		return out, ErrNoHashTool
	case 7:
		return out, ErrNotAdmin
	case 8:
		return out, ErrExists
	}
	if out.Output != "" {
		res.Stderr = append(res.Stderr, []byte(out.Output)...)
	}
	if rem.Windows() {
		return out, wfiExecError("install", res)
	}
	return out, execError("install", res)
}

// The file goes in on stdin: given a name, GNU sha256sum starts the line with a backslash when the name contains one.
const hashFunc = `vpsm_hash() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum < "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then shasum -a 256 < "$1" | cut -d' ' -f1
  elif command -v openssl >/dev/null 2>&1; then openssl dgst -sha256 < "$1" | sed 's/^.*= *//'
  else return 127; fi
}
`

func posixFinalize(f finalizeSpec) string {
	q := remote.Quote
	var b strings.Builder
	b.WriteString("TMP=" + q(f.Tmp) + "\nDST=" + q(f.Dst) + "\nWANT=" + q(f.Want) + "\nSTAMP=" + q(f.Stamp) + "\n")
	b.WriteString("PATH=\"$PATH:/usr/local/sbin:/usr/sbin:/sbin\"; export PATH\n")
	b.WriteString(hashFunc)
	b.WriteString(`t() { printf '__VPSM_T__ %s\n' "$*"; }
o() { sed 's/^/__VPSM_O__ /'; }
bail() { rm -f "$TMP"; t "$1"; exit "$2"; }
if [ -L "$DST" ]; then R=$(readlink -f "$DST" 2>/dev/null) && [ -n "$R" ] && DST=$R; fi
GOT=$(vpsm_hash "$TMP") || bail notool 4
[ "$GOT" = "$WANT" ] || { t "hashbad $GOT"; rm -f "$TMP"; exit 3; }
t hashok
HAD=0; [ -e "$DST" ] && HAD=1
`)
	if !f.Overwrite {
		b.WriteString("[ \"$HAD\" = 1 ] && bail exists 8\n")
	}
	if f.Mode != 0 {
		fmt.Fprintf(&b, "chmod %04o \"$TMP\" || bail chmodfail 6\n", f.Mode.Perm())
	} else {
		b.WriteString(`if [ "$HAD" = 1 ]; then
  M=$(stat -c %a "$DST" 2>/dev/null || stat -f %Lp "$DST" 2>/dev/null) && chmod "$M" "$TMP" 2>/dev/null
  W=$(stat -c %u:%g "$DST" 2>/dev/null || stat -f %u:%g "$DST" 2>/dev/null) && chown "$W" "$TMP" 2>/dev/null
  true
else chmod 644 "$TMP" || bail chmodfail 6; fi
`)
	}
	if f.PreCheck != "" {
		b.WriteString(`VD=$(mktemp -d 2>/dev/null) || bail mktempfail 6
VF="$VD/$(basename "$DST")"
cp "$TMP" "$VF" || bail copyfail 6
OUT=$(` + strings.ReplaceAll(f.PreCheck, "{file}", `"$VF"`) + ` 2>&1); RC=$?
rm -rf "$VD"
printf '%s\n' "$OUT" | o
if [ "$RC" -ne 0 ]; then t validatefail; rm -f "$TMP"; exit 5; fi
t validated
`)
	}
	if f.Backup {
		b.WriteString(`BAK=""
if [ "$HAD" = 1 ]; then BAK="$DST.vpsm-bak-$STAMP"; cp -p "$DST" "$BAK" || bail backupfail 6; t "backup $BAK"; fi
`)
	}
	if !f.Backup {
		b.WriteString("BAK=\"\"\n")
	}
	b.WriteString(`rollback() {
  if [ "$HAD" = 1 ] && [ -n "$BAK" ]; then cp -p "$BAK" "$DST.vpsm-rb" && mv -f "$DST.vpsm-rb" "$DST"; elif [ "$HAD" = 0 ]; then rm -f "$DST"; else return 1; fi
  t rolledback
}
mv -f "$TMP" "$DST" || bail movefail 6
t replaced
`)
	if f.PostCheck != "" {
		b.WriteString(`OUT=$(` + strings.ReplaceAll(f.PostCheck, "{file}", `"$DST"`) + ` 2>&1); RC=$?
printf '%s\n' "$OUT" | o
if [ "$RC" -ne 0 ]; then t validatefail; rollback; exit 5; fi
t validated
`)
	}
	if f.Reload != "" {
		rl := strings.ReplaceAll(f.Reload, "{file}", `"$DST"`)
		b.WriteString(`OUT=$(` + rl + ` 2>&1); RC=$?
printf '%s\n' "$OUT" | o
if [ "$RC" -ne 0 ]; then t reloadfail; rollback; OUT=$(` + rl + ` 2>&1) && t rereloaded; exit 9; fi
t reloaded
`)
	}
	b.WriteString("t done\n")
	return b.String()
}

// events are the "__VPSM_T__ key args" lines a remote script printed, plus its "__VPSM_O__" output lines.
type events struct {
	keys []string
	args map[string]string
	out  []string
}

func parseEvents(stdout []byte) events {
	ev := events{args: map[string]string{}}
	for _, line := range strings.Split(string(stdout), "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "__VPSM_T__ "):
			k, a, _ := strings.Cut(strings.TrimPrefix(line, "__VPSM_T__ "), " ")
			ev.keys = append(ev.keys, k)
			ev.args[k] = a
		case strings.HasPrefix(line, "__VPSM_O__ "):
			ev.out = append(ev.out, strings.TrimPrefix(line, "__VPSM_O__ "))
		}
	}
	return ev
}

func (e events) has(k string) bool {
	for _, x := range e.keys {
		if x == k {
			return true
		}
	}
	return false
}
func (e events) arg(k string) string { return e.args[k] }
func (e events) output() string      { return strings.TrimSpace(strings.Join(e.out, "\n")) }

func execError(what string, r ExecResult) error {
	msg := strings.TrimSpace(string(r.Stderr))
	if len(msg) > 400 {
		msg = msg[:400] + "..."
	}
	if msg == "" {
		return fmt.Errorf("%s failed (exit %d)", what, r.ExitCode)
	}
	return fmt.Errorf("%s failed (exit %d): %s", what, r.ExitCode, msg)
}

var winPath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

func validRemotePath(p string, windows bool) error {
	if p == "" || strings.ContainsAny(p, "\x00\r\n") {
		return errors.New("invalid remote path")
	}
	for _, r := range p {
		if r < 0x20 {
			return errors.New("remote path has a control character")
		}
	}
	if windows {
		if err := wfiCheckPath(p); err != nil {
			return err
		}
		if !winPath.MatchString(p) || strings.HasSuffix(p, `\`) || strings.HasSuffix(p, "/") {
			return errors.New("remote path must be an absolute Windows path like C:\\dir\\file")
		}
		return nil
	}
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return errors.New("remote path must be absolute and name a file")
	}
	if b := path.Base(p); b == "." || b == ".." || b == "/" {
		return errors.New("remote path must name a file")
	}
	return nil
}

func splitRemote(p string, windows bool) (dir, base string) {
	if windows {
		i := strings.LastIndexAny(p, `\/`)
		return p[:i], p[i+1:]
	}
	return path.Dir(p), path.Base(p)
}

func joinRemote(dir, name string, windows bool) string {
	if windows {
		return strings.TrimRight(dir, `\/`) + `\` + name
	}
	if dir == "/" {
		return "/" + name
	}
	return dir + "/" + name
}
