package transfer

// Windows (OpenSSH) helpers shared by Put, PutDir, Run, Deploy and Download. Everything here is generated PowerShell
// text plus Go-side checks, verified on Windows 11 (windows_real_test.go); see "Windows 验证清单" at the end of
// spec/design/assistant-files-contract.md.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/remote"
)

// ErrNotAdmin means the Windows login account is not an administrator. Windows has no sudo: what a transfer may touch
// is decided by the account that logged in over SSH.
var ErrNotAdmin error = wfiAdminError{}

type wfiAdminError struct{}

func (wfiAdminError) Error() string {
	return i18n.Tr("需要管理员账户登录：Windows 没有 sudo，权限由登录账户决定")
}

// wfiHint adds the administrator hint to a failure message that looks like a permission problem.
func wfiHint(res ExecResult) string {
	t := string(res.Stderr) + string(res.Stdout)
	for _, k := range []string{"Access is denied", "UnauthorizedAccess", "PermissionDenied", "Access to the path", "is not permitted"} {
		if strings.Contains(t, k) {
			return " (" + i18n.Tr("需要管理员账户登录：Windows 没有 sudo，权限由登录账户决定") + ")"
		}
	}
	return ""
}

var (
	wfiClixmlErr = regexp.MustCompile(`(?s)<S S="Error">(.*?)</S>`)
	wfiClixmlEsc = regexp.MustCompile(`_x([0-9A-Fa-f]{4})_`)
	wfiAnsi      = regexp.MustCompile("\x1b\\[[0-9;]*m")
)

// wfiText returns b as UTF-8. Windows consoles write messages in the OEM/ANSI code page (936 = GBK on a Chinese
// system), so bytes that are not valid UTF-8 are decoded as GB18030, a superset of GBK; other code pages are not guessed.
// The decision is made line by line: a script's own lines are UTF-8 while PowerShell 5.1's error records and native
// programs use the code page, in the same stream.
func wfiText(b []byte) []byte {
	if utf8.Valid(b) {
		return b
	}
	out := make([]byte, 0, len(b)+len(b)/2)
	for _, l := range bytes.SplitAfter(b, []byte("\n")) {
		if !utf8.Valid(l) {
			if u, err := simplifiedchinese.GB18030.NewDecoder().Bytes(l); err == nil {
				l = u
			}
		}
		out = append(out, l...)
	}
	return out
}

// wfiCleanStderr turns the "#< CLIXML" error stream Windows PowerShell writes when its output is redirected back into
// plain text; other text is returned unchanged.
func wfiCleanStderr(b []byte) []byte {
	b = wfiText(b)
	if !bytes.HasPrefix(bytes.TrimSpace(b), []byte("#< CLIXML")) {
		return b
	}
	var sb strings.Builder
	for _, m := range wfiClixmlErr.FindAllSubmatch(b, -1) {
		t := wfiClixmlEsc.ReplaceAllStringFunc(string(m[1]), func(x string) string {
			n, _ := strconv.ParseUint(x[2:6], 16, 32)
			return string(rune(n))
		})
		t = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&").Replace(t)
		sb.WriteString(wfiAnsi.ReplaceAllString(t, ""))
	}
	out := strings.TrimSpace(strings.ReplaceAll(sb.String(), "\r", ""))
	if out == "" {
		if bytes.Contains(b, []byte(`S="progress"`)) || bytes.Contains(b, []byte(`<Objs`)) {
			return nil // only progress records
		}
		return b
	}
	return []byte(out)
}

// wfiExecError is execError plus the administrator hint.
func wfiExecError(what string, res ExecResult) error {
	res.Stderr = wfiCleanStderr(res.Stderr)
	err := execError(what, res)
	if h := wfiHint(res); h != "" {
		return errors.New(err.Error() + h)
	}
	return err
}

// wfiSFTPPath converts C:\dir\file to the /C:/dir/file form the Windows OpenSSH sftp-server accepts.
func wfiSFTPPath(p string) string {
	return "/" + strings.ReplaceAll(p, `\`, "/")
}

// wfiSFTPUpload is sftpUpload for a Windows server. created says whether the remote file could be opened at all: when
// it could not (an SFTP subsystem that is listed but unusable, or a path form it rejects) r has not been read and the
// caller falls back to the stdin stream.
func wfiSFTPUpload(ctx context.Context, fs SFTP, dst string, r io.Reader) (created bool, err error) {
	f, cerr := fs.Create(wfiSFTPPath(dst))
	if cerr != nil {
		return false, cerr
	}
	stop := context.AfterFunc(ctx, func() { f.Close() })
	_, err = io.Copy(f, r)
	cerr = f.Close()
	stop()
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if err != nil {
		return true, err
	}
	return true, cerr
}

// wfiBase64Writer decodes base64 text lines written to it and passes the bytes to w. Blank lines and CR are ignored.
type wfiBase64Writer struct {
	w   io.Writer
	buf []byte
}

func (b *wfiBase64Writer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	for {
		i := bytes.IndexByte(b.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := strings.TrimSpace(string(b.buf[:i]))
		b.buf = b.buf[i+1:]
		if err := b.emit(line); err != nil {
			return 0, err
		}
	}
}

func (b *wfiBase64Writer) emit(line string) error {
	if line == "" {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(line)
	if err != nil {
		return err
	}
	_, err = b.w.Write(raw)
	return err
}

// Close decodes a last line that had no newline.
func (b *wfiBase64Writer) Close() error {
	line := strings.TrimSpace(string(b.buf))
	b.buf = nil
	return b.emit(line)
}

var wfiReserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$`)

// wfiSafeMember is safeMember plus what Windows file systems refuse or treat specially: backslashes and drive colons
// (alternate streams, absolute paths), the characters < > " | ? *, device names and a trailing dot or space.
func wfiSafeMember(name string) error {
	if err := safeMember(name); err != nil {
		return err
	}
	for _, part := range strings.Split(name, "/") {
		if strings.ContainsAny(part, "\\:<>\"|?*") || wfiReserved.MatchString(part) ||
			strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return errorsWrapMember(name)
		}
		for _, r := range part {
			if r < 0x20 {
				return errorsWrapMember(name)
			}
		}
	}
	return nil
}

func errorsWrapMember(name string) error {
	return &wfiMemberError{name}
}

type wfiMemberError struct{ name string }

func (e *wfiMemberError) Error() string {
	return ErrUnsafeMember.Error() + ": " + e.name + " (not a valid Windows file name)"
}
func (e *wfiMemberError) Is(target error) bool { return target == ErrUnsafeMember }

// wfiJoin turns a slash-separated relative path into a Windows path below dir.
func wfiJoin(dir, rel string) string {
	return strings.TrimRight(dir, `\/`) + `\` + strings.ReplaceAll(rel, "/", `\`)
}

// wfiCommand is remote.PowerShellAuto with the stdin as a reader (nil when the script fits on the command line).
func wfiCommand(script string) (string, io.Reader) {
	cmd, in := remote.PowerShellAuto(script)
	if in == nil {
		return cmd, nil
	}
	return cmd, bytes.NewReader(in)
}

// wfiCheckPath refuses Windows paths that name something other than a plain file: reserved device names, an NTFS
// alternate data stream (a colon after the drive), trailing dots or spaces (Windows silently drops them, so the file
// would not have the name that was approved), ".." components and anything of 260 characters or more (MAX_PATH; long
// path support is off by default).
func wfiCheckPath(p string) error {
	if len(p) >= 260 {
		return fmt.Errorf(i18n.Tr("远端路径有 %d 个字符：Windows 路径须少于 260 个字符（服务器通常没有开启长路径支持），请换一个短一些的目录"), len(p))
	}
	rest := p
	if len(p) >= 2 && p[1] == ':' {
		rest = p[2:]
	}
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' }) {
		if part == ".." {
			return errors.New("remote path must not contain ..")
		}
		if strings.ContainsAny(part, ":<>\"|?*") || wfiReserved.MatchString(part) || strings.HasSuffix(part, ".") && part != "." || strings.HasSuffix(part, " ") {
			return fmt.Errorf("remote path component %q is not a valid Windows file name", part)
		}
	}
	return nil
}
