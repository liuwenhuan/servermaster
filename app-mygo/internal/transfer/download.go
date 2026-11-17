package transfer

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// DownloadOptions control Download.
type DownloadOptions struct {
	MaxBytes   int64 // 0 = no limit; checked before anything is transferred
	Root       bool
	WantSHA256 string // optional expected hash of the remote file
	Progress   func(Progress)
}

// DownloadResult describes a finished download.
type DownloadResult struct {
	LocalPath, SHA256 string
	Bytes             int64
}

// Download copies a server file to localPath, which must come from the user's save dialog (this package does not
// judge it). The data goes to <localPath>.vpsm-part first and is renamed once its size and SHA-256 match the server's.
func Download(ctx context.Context, rem Remote, remotePath, localPath string, o DownloadOptions) (DownloadResult, error) {
	if rem.Windows() {
		return wfiDownload(ctx, rem, remotePath, localPath, o)
	}
	size, want, err := posixStat(ctx, rem, remotePath, o.Root)
	if err != nil {
		return DownloadResult{}, err
	}
	if o.MaxBytes > 0 && size > o.MaxBytes {
		return DownloadResult{}, fmt.Errorf("%w: %d bytes, limit %d", ErrTooLarge, size, o.MaxBytes)
	}
	if o.WantSHA256 != "" && !strings.EqualFold(o.WantSHA256, want) {
		return DownloadResult{}, &HashChangedError{Want: strings.ToLower(o.WantSHA256), Got: want}
	}
	part := localPath + ".vpsm-part"
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return DownloadResult{}, err
	}
	fail := func(err error) (DownloadResult, error) {
		f.Close()
		os.Remove(part)
		return DownloadResult{}, err
	}
	m := newMeter(ctx, nil, size, o.Progress)
	lim := &limitWriter{w: io.MultiWriter(f, m), left: size}
	er, err := rem.ExecIO(ctx, "sh -c "+remote.Quote("cat -- "+remote.Quote(remotePath)), nil, lim, o.Root)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fail(err)
	}
	if er.ExitCode != 0 {
		return fail(execError("read", er))
	}
	if lim.over {
		return fail(fmt.Errorf("%w: the file grew while it was being read", ErrTooLarge))
	}
	m.done()
	if got := m.sum(); got != want {
		return fail(&HashMismatchError{Want: want, Got: got})
	}
	if err := f.Close(); err != nil {
		os.Remove(part)
		return DownloadResult{}, err
	}
	if err := os.Rename(part, localPath); err != nil {
		os.Remove(part)
		return DownloadResult{}, err
	}
	return DownloadResult{LocalPath: localPath, SHA256: want, Bytes: m.bytes()}, nil
}

// posixStat is the size and SHA-256 of a regular file on a POSIX server, read before its content is fetched.
func posixStat(ctx context.Context, rem Remote, remotePath string, root bool) (int64, string, error) {
	if err := validRemotePath(remotePath, false); err != nil {
		return 0, "", err
	}
	sc := "P=" + remote.Quote(remotePath) + "\n" + hashFunc + `
if [ ! -f "$P" ]; then echo "__VPSM_T__ nofile"; exit 0; fi
if [ ! -r "$P" ]; then echo "__VPSM_T__ noread"; exit 0; fi
echo "__VPSM_T__ size $(wc -c < "$P" | tr -d ' ')"
H=$(vpsm_hash "$P") || { echo "__VPSM_T__ notool"; exit 0; }
echo "__VPSM_T__ hash $H"
`
	res, err := rem.Exec(ctx, "sh -s", []byte(sc), root)
	if err != nil {
		return 0, "", err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("nofile"):
		return 0, "", fmt.Errorf("%s is not a regular file on the server", remotePath)
	case ev.has("noread"):
		return 0, "", fmt.Errorf("%s is not readable by the login user", remotePath)
	case ev.has("notool"):
		return 0, "", ErrNoHashTool
	case ev.arg("hash") == "":
		return 0, "", execError("stat", res)
	}
	size, _ := strconv.ParseInt(ev.arg("size"), 10, 64)
	return size, ev.arg("hash"), nil
}

// StatFile is the size and SHA-256 of a regular file on a server (POSIX or Windows).
func StatFile(ctx context.Context, rem Remote, remotePath string, root bool) (int64, string, error) {
	if rem.Windows() {
		return wfiStat(ctx, rem, remotePath)
	}
	return posixStat(ctx, rem, remotePath, root)
}

// limitWriter refuses bytes beyond the size announced by the server.
type limitWriter struct {
	w    io.Writer
	left int64
	over bool
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		l.over = true
		return 0, fmt.Errorf("%w: more data than the server announced", ErrTooLarge)
	}
	l.left -= int64(len(p))
	return l.w.Write(p)
}
