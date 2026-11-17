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

// wfiDownload is Download for a Windows server. The file is read in chunks and written to stdout as base64 text lines
// (raw bytes are not safe through every OpenSSH shell), decoded here, size-limited and compared with the SHA-256
// Get-FileHash reported before the transfer. Verified on Windows 11 / PowerShell 5.1 (windows_real_test.go).
func wfiDownload(ctx context.Context, rem Remote, remotePath, localPath string, o DownloadOptions) (DownloadResult, error) {
	size, want, err := wfiStat(ctx, rem, remotePath)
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
	dec := &wfiBase64Writer{w: lim}
	read := wfiReadScript(remotePath)
	er, err := rem.ExecIO(ctx, remote.PowerShell(read), nil, dec, false)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fail(err)
	}
	if er.ExitCode != 0 {
		return fail(wfiExecError("read", er))
	}
	if err := dec.Close(); err != nil {
		return fail(err)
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

// wfiStat is the size and SHA-256 (Get-FileHash) of a file on a Windows server.
func wfiStat(ctx context.Context, rem Remote, remotePath string) (int64, string, error) {
	if err := validRemotePath(remotePath, true); err != nil {
		return 0, "", err
	}
	ps := `$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue';$p=` + psq(remotePath) + `
if(-not (Test-Path -LiteralPath $p -PathType Leaf)){
  if(Test-Path -LiteralPath $p -PathType Container){ Write-Output '__VPSM_T__ isdir'; exit 0 }
  try{ [void](Get-Item -LiteralPath $p -Force -ErrorAction Stop); Write-Output '__VPSM_T__ nofile' }
  catch [UnauthorizedAccessException]{ Write-Output '__VPSM_T__ noread' }
  catch{ if($_.Exception -is [Management.Automation.ItemNotFoundException]){ Write-Output '__VPSM_T__ missing' } elseif($_.FullyQualifiedErrorId -match 'UnauthorizedAccess|PermissionDenied'){ Write-Output '__VPSM_T__ noread' } else { Write-Output '__VPSM_T__ nofile' } }
  exit 0
}
try{ $s=[IO.File]::Open($p,'Open','Read','ReadWrite,Delete'); $s.Close() }catch{ Write-Output '__VPSM_T__ noread'; exit 0 }
Write-Output ('__VPSM_T__ size '+(Get-Item -LiteralPath $p).Length)
Write-Output ('__VPSM_T__ hash '+(Get-FileHash -Algorithm SHA256 -LiteralPath $p).Hash.ToLower())`
	res, err := wfiExec(ctx, rem, ps)
	if err != nil {
		return 0, "", err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("missing"):
		return 0, "", fmt.Errorf("%s does not exist on the server", remotePath)
	case ev.has("isdir"):
		return 0, "", fmt.Errorf("%s is a folder on the server, not a file", remotePath)
	case ev.has("nofile"):
		return 0, "", fmt.Errorf("%s is not a regular file on the server", remotePath)
	case ev.has("noread"):
		return 0, "", fmt.Errorf("%s is not readable by the login user%s", remotePath, wfiHint(ExecResult{Stderr: []byte("Access is denied")}))
	case ev.arg("hash") == "":
		return 0, "", wfiExecError("stat", res)
	}
	size, _ := strconv.ParseInt(ev.arg("size"), 10, 64)
	return size, ev.arg("hash"), nil
}

// wfiReadScript writes a file of a Windows server to stdout as base64 lines (decoded by wfiBase64Writer).
func wfiReadScript(remotePath string) string {
	return `$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue'
$s=[IO.File]::Open(` + psq(remotePath) + `,'Open','Read','ReadWrite,Delete')
$o=[Console]::OpenStandardOutput()
try{
$buf=New-Object byte[] (57*512)
while(($n=$s.Read($buf,0,$buf.Length)) -gt 0){
  $t=[Convert]::ToBase64String($buf,0,$n,'InsertLineBreaks')
  $b=[Text.Encoding]::ASCII.GetBytes($t+[char]10)
  $o.Write($b,0,$b.Length)
}
}finally{ $s.Close(); $o.Flush() }`
}
