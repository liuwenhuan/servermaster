package transfer

// Direct copy between two POSIX servers: the source server runs rsync (or scp) to the destination itself, logging in
// with the destination's key through an agent this app forwards on a connection of its own (sshx.ForwardConn). This
// file builds and checks the scripts; it never sees the private key.
//
// The destination is pinned twice: the source fetches its host key with ssh-keyscan and only the key whose
// fingerprint the app already trusts is written to a temporary known_hosts (StrictHostKeyChecking=yes); and the
// login may only use the forwarded key (IdentitiesOnly with the public key as IdentityFile, -F /dev/null so no
// configuration of the source applies). The data lands in a temporary folder next to the target, reached through a
// link with a plain name in the destination's home folder (so no remote path goes through a shell), and is checked
// (SHA-256 for a file, file count and bytes for a folder) before it is moved into place.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// DirectExec runs a command on the source server over the connection that forwards the agent.
type DirectExec interface {
	ExecIO(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) (ExecResult, error)
}

// DirectTarget is the destination as the source must reach it.
type DirectTarget struct {
	Host        string
	Port        int
	User        string
	Fingerprint string // the SHA256 fingerprint the app trusts for the destination's host key
	PublicKey   string // authorized_keys form of the key in the forwarded agent
}

func (t DirectTarget) port() int { return max(t.Port, 1) }

// Reasons a direct copy is not possible (DirectProbe.Reason).
const (
	DirectNoSSH       = "no_ssh"       // the source has no ssh client
	DirectNoKeyscan   = "no_keyscan"   // … nor ssh-keyscan
	DirectNoTool      = "no_tool"      // neither rsync (on both) nor scp (on the source)
	DirectNoAgent     = "no_agent"     // the source's sshd does not forward agents
	DirectUnreachable = "unreachable"  // the source cannot connect to the destination
	DirectHostKey     = "hostkey"      // the source sees another host key than the trusted one
	DirectNoTrust     = "no_trust"     // the app has no trusted host key for the destination yet
	DirectProbeFailed = "probe_failed" // the check itself failed
)

// DirectProbe is what the check found.
type DirectProbe struct {
	OK         bool
	Reason     string // one of the Direct* codes when not OK
	Detail     string // more about the reason (an error text)
	Tool       string // "rsync" or "scp"
	KnownHosts string // the known_hosts line of the destination as the source must see it
}

// DirectProbeTimeout bounds the whole check (the connection test itself waits 5 seconds).
var DirectProbeTimeout = 25 * time.Second

func directHostPattern(t DirectTarget) string {
	if t.port() == 22 {
		return t.Host
	}
	return "[" + t.Host + "]:" + strconv.Itoa(t.port())
}

// ProbeDirect checks, on the source (over a connection that forwards an agent, normally an empty one), that it has
// the tools, gets a forwarded agent, reaches the destination within 5 seconds and sees the host key the app trusts;
// and on the destination whether rsync is there.
func ProbeDirect(ctx context.Context, src DirectExec, into Remote, t DirectTarget) DirectProbe {
	if t.Fingerprint == "" {
		return DirectProbe{Reason: DirectNoTrust}
	}
	ctx, cancel := context.WithTimeout(ctx, DirectProbeTimeout)
	defer cancel()
	sc := "H=" + remote.Quote(t.Host) + "\nP=" + strconv.Itoa(t.port()) + `
command -v ssh >/dev/null 2>&1 || { echo "__VPSM_T__ nossh"; exit 0; }
command -v rsync >/dev/null 2>&1 && echo "__VPSM_T__ rsync"
command -v scp >/dev/null 2>&1 && echo "__VPSM_T__ scp"
[ -n "${SSH_AUTH_SOCK:-}" ] && [ -S "$SSH_AUTH_SOCK" ] && echo "__VPSM_T__ agent"
command -v ssh-keyscan >/dev/null 2>&1 || { echo "__VPSM_T__ nokeyscan"; exit 0; }
ssh-keyscan -T 5 -p "$P" "$H" 2>/dev/null | while read -r h k b rest; do
  case "$h" in '#'*|'') ;; *) echo "__VPSM_T__ key $k $b" ;; esac
done
echo "__VPSM_T__ done"
`
	var out bytes.Buffer
	res, err := src.ExecIO(ctx, "sh -c "+remote.Quote(sc), nil, &out)
	if err != nil {
		return DirectProbe{Reason: DirectProbeFailed, Detail: err.Error()}
	}
	text := out.String()
	ev := parseEvents(out.Bytes())
	switch {
	case ev.has("nossh"):
		return DirectProbe{Reason: DirectNoSSH}
	case !ev.has("agent"):
		return DirectProbe{Reason: DirectNoAgent}
	case ev.has("nokeyscan"):
		return DirectProbe{Reason: DirectNoKeyscan}
	case !ev.has("done"):
		res.Stdout = out.Bytes()
		return DirectProbe{Reason: DirectProbeFailed, Detail: execError("check", res).Error()}
	}
	var seen int
	var line string
	for _, l := range strings.Split(text, "\n") {
		f := strings.Fields(strings.TrimPrefix(strings.TrimSpace(l), "__VPSM_T__ "))
		if len(f) != 3 || f[0] != "key" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(f[2])
		if err != nil {
			continue
		}
		pk, err := ssh.ParsePublicKey(raw)
		if err != nil {
			continue
		}
		seen++
		if ssh.FingerprintSHA256(pk) == t.Fingerprint {
			line = directHostPattern(t) + " " + f[1] + " " + f[2]
		}
	}
	if seen == 0 {
		return DirectProbe{Reason: DirectUnreachable}
	}
	if line == "" {
		return DirectProbe{Reason: DirectHostKey}
	}
	tool := ""
	if ev.has("rsync") {
		if r, err := into.Exec(ctx, "sh -c "+remote.Quote("command -v rsync"), nil, false); err == nil && r.ExitCode == 0 && len(bytes.TrimSpace(r.Stdout)) > 0 {
			tool = "rsync"
		}
	}
	if tool == "" && ev.has("scp") {
		tool = "scp"
	}
	if tool == "" {
		return DirectProbe{Reason: DirectNoTool}
	}
	return DirectProbe{OK: true, Tool: tool, KnownHosts: line}
}

// DirectOptions control a direct copy.
type DirectOptions struct {
	Overwrite bool
	NoBackup  bool
	Progress  func(Progress)
	Poll      time.Duration // how often the destination is asked how much has arrived (default 1s)
}

// ErrDirectLinks: scp follows symbolic links inside a folder, so a folder that has some is not copied with it.
var ErrDirectLinks = errors.New("the folder holds symbolic links, which scp would follow; copy it through this machine instead")

// DirectError is a failure of rsync/scp on the source.
type DirectError struct {
	Tool, Msg string
	Code      int
}

func (e *DirectError) Error() string {
	switch {
	case strings.Contains(e.Msg, "Host key verification failed"), strings.Contains(e.Msg, "REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return e.Tool + ": the destination's host key as seen from the source is not the trusted one"
	case strings.Contains(e.Msg, "Permission denied"):
		return e.Tool + ": the destination refused the login with the forwarded key: " + e.Msg
	}
	if e.Msg == "" {
		return fmt.Sprintf("%s failed (exit %d)", e.Tool, e.Code)
	}
	return fmt.Sprintf("%s failed (exit %d): %s", e.Tool, e.Code, e.Msg)
}

// directSource reads the facts of what is copied on the source: a file's size and hash, a folder's counts.
type directSource struct {
	size        int64
	hash        string
	files       int
	bytes       int64
	links, spec int
}

func directStat(ctx context.Context, from Remote, p string, isDir bool) (directSource, error) {
	if !isDir {
		size, h, err := StatFile(ctx, from, p, false)
		return directSource{size: size, hash: h, files: 1, bytes: size}, err
	}
	sc := "P=" + remote.Quote(p) + "\n" + countFunc + `
[ -d "$P" ] || { echo "__VPSM_T__ notdir"; exit 0; }
[ -r "$P" ] && [ -x "$P" ] || { echo "__VPSM_T__ noread"; exit 0; }
echo "__VPSM_T__ count $(vpsm_count "$P")"
echo "__VPSM_T__ links $(find "$P" -type l | wc -l | tr -d ' ')"
echo "__VPSM_T__ special $(find "$P" ! -type f ! -type d ! -type l | wc -l | tr -d ' ')"
`
	res, err := from.Exec(ctx, "sh -s", []byte(sc), false)
	if err != nil {
		return directSource{}, err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("notdir"):
		return directSource{}, fmt.Errorf("%w: %s", ErrNotDir, p)
	case ev.has("noread"):
		return directSource{}, fmt.Errorf("%w: %s", ErrPermission, p)
	}
	c := strings.Fields(ev.arg("count"))
	if len(c) != 2 {
		return directSource{}, execError("count", res)
	}
	var s directSource
	s.files, _ = strconv.Atoi(c[0])
	s.bytes, _ = strconv.ParseInt(c[1], 10, 64)
	s.links, _ = strconv.Atoi(ev.arg("links"))
	s.spec, _ = strconv.Atoi(ev.arg("special"))
	return s, nil
}

// DirectCommand is the script the source runs: a temporary folder for known_hosts and the public key (removed on
// exit, also when killed with TERM), then rsync or scp to <user>@<host>:<link>/ with only the forwarded key.
func DirectCommand(tool, src string, isDir bool, t DirectTarget, knownHosts, link string) string {
	q := remote.Quote
	opts := "-F /dev/null -o UserKnownHostsFile=\"$D/kh\" -o GlobalKnownHostsFile=/dev/null -o StrictHostKeyChecking=yes" +
		" -o BatchMode=yes -o IdentitiesOnly=yes -o IdentityFile=\"$D/id.pub\" -o ForwardAgent=no" +
		" -o PreferredAuthentications=publickey -o ForwardX11=no -o ClearAllForwardings=yes" +
		" -o ControlMaster=no -o ControlPath=none -o ConnectTimeout=10 -o ServerAliveInterval=15"
	host := t.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	dest := q(t.User + "@" + host + ":" + link + "/")
	var b strings.Builder
	b.WriteString(`umask 077
D=$(mktemp -d "${TMPDIR:-/tmp}/vpsm-direct.XXXXXX") || { echo "__VPSM_T__ mktempfail"; exit 90; }
trap 'rm -rf "$D"' EXIT
trap 'exit 143' TERM HUP INT
echo "__VPSM_T__ tmp $D"
case "$D" in *[[:space:]]*) echo "__VPSM_T__ badtmp"; exit 91 ;; esac
`)
	b.WriteString("printf '%s\\n' " + q(knownHosts) + " > \"$D/kh\"\n")
	b.WriteString("printf '%s\\n' " + q(t.PublicKey) + " > \"$D/id.pub\"\n")
	switch tool {
	case "rsync":
		b.WriteString("rsync -rtp -e \"ssh -p " + strconv.Itoa(t.port()) + " " + strings.ReplaceAll(opts, `"`, ``) + "\" -- " + q(src) + " " + dest + "\n")
	default:
		r := ""
		if isDir {
			r = "-r "
		}
		b.WriteString("scp -q -p " + r + "-P " + strconv.Itoa(t.port()) + " " + opts + " -- " + q(src) + " " + dest + "\n")
	}
	b.WriteString(`RC=$?
echo "__VPSM_T__ exit $RC"
exit $RC
`)
	return b.String()
}

// directDest is the destination of a direct copy: a temporary folder next to the target and a link to it in the
// login user's home folder.
type directDest struct {
	into           Remote
	dst, tmp, link string
	isDir          bool
}

func (d *directDest) prepare(ctx context.Context, overwrite bool) error {
	parent, base := splitRemote(d.dst, false)
	r := relayRand()
	d.tmp = joinRemote(parent, "."+base+".vpsm-part-"+r, false)
	d.link = ".vpsm-direct-" + r
	over := "0"
	if overwrite {
		over = "1"
	}
	check := `if [ -d "$D" ] && [ ! -L "$D" ]; then echo "__VPSM_T__ isdir"; exit 0; fi
if [ -e "$D" ] && [ "$OVER" = 0 ]; then echo "__VPSM_T__ exists"; exit 0; fi
` + hashFunc + `if ! { command -v sha256sum || command -v shasum || command -v openssl; } >/dev/null 2>&1; then echo "__VPSM_T__ notool"; exit 0; fi
`
	if d.isDir {
		check = `if [ -e "$D" ] && [ ! -d "$D" ]; then echo "__VPSM_T__ notdir"; exit 0; fi
if [ -d "$D" ] && [ -n "$(ls -A "$D" 2>/dev/null)" ] && [ "$OVER" = 0 ]; then echo "__VPSM_T__ exists"; exit 0; fi
`
	}
	sc := "D=" + remote.Quote(d.dst) + "\nP=" + remote.Quote(parent) + "\nT=" + remote.Quote(d.tmp) + "\nL=\"$HOME\"/" + d.link + "\nOVER=" + over + `
[ -d "$P" ] || { echo "__VPSM_T__ nodir"; exit 0; }
` + check + `mkdir "$T" 2>/dev/null && chmod 700 "$T" || { echo "__VPSM_T__ mkfail"; exit 0; }
ln -s "$T" "$L" || { rm -rf "$T"; echo "__VPSM_T__ linkfail"; exit 0; }
echo "__VPSM_T__ ready"
`
	res, err := d.into.Exec(ctx, "sh -s", []byte(sc), false)
	if err != nil {
		return err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("nodir"):
		return ErrNoDir
	case ev.has("isdir"):
		return fmt.Errorf("%s is a folder", d.dst)
	case ev.has("notdir"):
		return fmt.Errorf("%s exists and is not a folder", d.dst)
	case ev.has("exists"):
		return ErrExists
	case ev.has("notool"):
		return ErrNoHashTool
	case ev.has("mkfail"), ev.has("linkfail"):
		return fmt.Errorf("%w: cannot make a temporary folder next to %s", ErrPermission, d.dst)
	case !ev.has("ready"):
		return execError("prepare", res)
	}
	return nil
}

func (d *directDest) cleanup() {
	ctx, cancel := freshCtx()
	defer cancel()
	d.into.Exec(ctx, "sh -c "+remote.Quote("rm -rf -- "+remote.Quote(d.tmp)+"; rm -f -- \"$HOME\"/"+d.link), nil, false)
}

// arrived is how many bytes are in the temporary folder.
func (d *directDest) arrived(ctx context.Context) int64 {
	r, err := d.into.Exec(ctx, "sh -c "+remote.Quote("du -sb "+remote.Quote(d.tmp)+" 2>/dev/null || du -sk "+remote.Quote(d.tmp)+" | awk '{print $1*1024}'"), nil, false)
	if err != nil {
		return -1
	}
	f := strings.Fields(string(r.Stdout))
	if len(f) == 0 {
		return -1
	}
	n, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return -1
	}
	return n
}

// DirectCopy copies src (a file or a folder) from the source to dst on the destination with rsync/scp run on the
// source (see ProbeDirect). from and into are the app's own connections to the two servers (facts, temporary folder,
// progress, the final check and move); src runs the transfer itself over the connection that forwards the agent.
// Cancelling ctx kills rsync/scp on the source and removes the temporary folders on both sides.
func DirectCopy(ctx context.Context, srcx DirectExec, from Remote, src string, isDir bool, into Remote, dst string, t DirectTarget, p DirectProbe, o DirectOptions) (RelayResult, error) {
	if from.Windows() || into.Windows() {
		return RelayResult{}, ErrUnsupportedOS
	}
	if !p.OK || p.KnownHosts == "" || p.Tool == "" {
		return RelayResult{}, errors.New("the direct copy was not checked")
	}
	if err := validRemotePath(src, false); err != nil {
		return RelayResult{}, err
	}
	if err := validRemotePath(dst, false); err != nil {
		return RelayResult{}, err
	}
	fact, err := directStat(ctx, from, src, isDir)
	if err != nil {
		return RelayResult{}, err
	}
	if isDir && fact.links > 0 && p.Tool == "scp" {
		return RelayResult{}, ErrDirectLinks
	}
	d := &directDest{into: into, dst: dst, isDir: isDir}
	if err := d.prepare(ctx, o.Overwrite); err != nil {
		return RelayResult{}, err
	}
	defer d.cleanup()

	// progress: ask the destination how much has arrived
	stop := make(chan struct{})
	var wg sync.WaitGroup
	if o.Progress != nil {
		poll := o.Poll
		if poll <= 0 {
			poll = time.Second
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			last, lastN, rate := time.Now(), int64(0), 0.0
			tk := time.NewTicker(poll)
			defer tk.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ctx.Done():
					return
				case <-tk.C:
				}
				n := d.arrived(ctx)
				if n < 0 {
					continue
				}
				n = min(n, fact.bytes)
				now := time.Now()
				if dt := now.Sub(last).Seconds(); dt > 0 {
					inst := float64(n-lastN) / dt
					if rate == 0 {
						rate = inst
					} else {
						rate = 0.6*rate + 0.4*inst
					}
				}
				last, lastN = now, n
				o.Progress(Progress{Sent: n, Total: fact.bytes, BytesPerSec: max(rate, 0)})
			}
		}()
	}
	var out bytes.Buffer
	res, err := srcx.ExecIO(ctx, "sh -c "+remote.Quote(DirectCommand(p.Tool, src, isDir, t, p.KnownHosts, d.link)), nil, &out)
	close(stop)
	wg.Wait()
	ev := parseEvents(out.Bytes())
	if err != nil || ctx.Err() != nil {
		if tmp := ev.arg("tmp"); strings.HasPrefix(tmp, "/") && strings.Contains(tmp, "/vpsm-direct.") {
			c, cancel := freshCtx()
			from.Exec(c, "sh -c "+remote.Quote("rm -rf -- "+remote.Quote(tmp)), nil, false)
			cancel()
		}
		if ctx.Err() != nil {
			return RelayResult{}, ctx.Err()
		}
		return RelayResult{}, err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(string(res.Stderr))
		if len(msg) > 400 {
			msg = msg[:400] + "..."
		}
		return RelayResult{}, &DirectError{Tool: p.Tool, Msg: msg, Code: res.ExitCode}
	}
	// check and move into place on the destination
	base := splitBase(src)
	arrived := joinRemote(d.tmp, base, false)
	result := RelayResult{Method: p.Tool}
	if isDir {
		r, err := into.Exec(ctx, "sh -s", []byte(posixPlace(arrived, dst, fact.files, fact.bytes, "")), false)
		if err != nil {
			return RelayResult{}, err
		}
		pev := parseEvents(r.Stdout)
		if pev.has("count") {
			return RelayResult{}, &CountMismatchError{Want: fmt.Sprintf("%d %d", fact.files, fact.bytes), Got: pev.arg("count")}
		}
		if !pev.has("done") {
			return RelayResult{}, execError("move into place", r)
		}
		result.Files, result.Bytes, result.Skipped = fact.files, fact.bytes, fact.links+fact.spec
	} else {
		f := finalizeSpec{Tmp: arrived, Dst: dst, Want: fact.hash, Overwrite: o.Overwrite, Backup: !o.NoBackup, Stamp: time.Now().Format("20060102-150405")}
		fo, err := finalize(ctx, into, f, false)
		if err != nil {
			return RelayResult{}, err
		}
		result.Files, result.Bytes, result.SHA256, result.BackupPath = 1, fact.size, fact.hash, fo.Backup
	}
	if o.Progress != nil {
		o.Progress(Progress{Sent: fact.bytes, Total: fact.bytes})
	}
	return result, nil
}

func splitBase(p string) string {
	_, b := splitRemote(p, false)
	return b
}

// DirectHostPort is the destination's address as the source connects to it.
func DirectHostPort(t DirectTarget) string { return net.JoinHostPort(t.Host, strconv.Itoa(t.port())) }
