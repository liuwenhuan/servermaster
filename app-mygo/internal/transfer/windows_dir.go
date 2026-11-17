package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// wfiPutDir is PutDir for a Windows server. With tar.exe (Windows 10 1803+ ships bsdtar in System32) the tar stream is
// sent as base64 lines into a temporary .tar, the member names are listed and checked on the server, and then it is
// extracted with --no-same-owner. Without tar.exe every file goes through Put. The tar path is verified on Windows 11
// (bsdtar 3.x); the per-file fallback only with the pwsh simulation.
func wfiPutDir(ctx context.Context, rem Remote, localDir, dstDir string, o DirOptions) (DirPlan, error) {
	if err := validRemotePath(dstDir, true); err != nil {
		return DirPlan{}, err
	}
	entries, plan, err := walkDir(localDir, o)
	if err != nil {
		return plan, err
	}
	for _, e := range entries {
		if err := wfiSafeMember(e.rel); err != nil {
			return plan, err
		}
	}
	ps := fmt.Sprintf(`$ErrorActionPreference='Stop';$d=%s
if(Test-Path -LiteralPath $d -PathType Leaf){ Write-Output '__VPSM_T__ notdir'; exit 0 }
if((Test-Path -LiteralPath $d -PathType Container) -and (Get-ChildItem -Force -LiteralPath $d | Select-Object -First 1)){ Write-Output '__VPSM_T__ nonempty' }
$tar=Join-Path $env:WINDIR 'System32\tar.exe'
if(-not (Test-Path -LiteralPath $tar)){ $c=Get-Command tar.exe -ErrorAction SilentlyContinue; if($c){ $tar=$c.Source } else { $tar='' } }
if($tar -ne ''){ Write-Output '__VPSM_T__ tar' }
try{ New-Item -ItemType Directory -Force -Path $d | Out-Null }catch{ Write-Output '__VPSM_T__ nodir'; exit 0 }
Write-Output '__VPSM_T__ ready'`, psq(dstDir))
	res, err := wfiExec(ctx, rem, ps)
	if err != nil {
		return plan, err
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("notdir"):
		return plan, fmt.Errorf("%s exists and is not a directory", dstDir)
	case ev.has("nodir"):
		return plan, ErrNoDir
	case !ev.has("ready"):
		return plan, wfiExecError("preflight", res)
	case ev.has("nonempty") && !o.Overwrite:
		return plan, ErrExists
	}
	if !ev.has("tar") {
		return plan, wfiPutFiles(ctx, rem, entries, plan, dstDir, o)
	}

	pr, pw := io.Pipe()
	m := newMeter(ctx, strings.NewReader(""), plan.Bytes, o.Progress)
	go func() { pw.CloseWithError(writeTar(ctx, pw, entries, m, true)) }()
	er, err := wfiStdinCommand(ctx, rem, wfiExtractCommand(dstDir), pr)
	pr.CloseWithError(errors.New("extract finished"))
	if err != nil {
		if ctx.Err() != nil {
			return plan, ctx.Err()
		}
		return plan, err
	}
	switch er.ExitCode {
	case 0:
	case 4:
		return plan, fmt.Errorf("%w: the archive has a member outside the target directory", ErrUnsafeMember)
	default:
		return plan, wfiExecError("extract", er)
	}
	m.done()
	return plan, nil
}

// wfiExtractCommand reads base64 lines from stdin into a temporary .tar, lists its members, refuses absolute, drive or
// ".." names, extracts with tar.exe and removes the temporary file whatever happens. Exit 4 = unsafe member.
func wfiExtractCommand(dstDir string) string {
	return remote.PowerShell(`$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue';$d=` + psq(dstDir) + `
` + wfiScriptHead + `$t=Join-Path ([IO.Path]::GetTempPath()) ('vpsm-'+[guid]::NewGuid().ToString('N')+'.tar')
$code=0
try{
$tar=Join-Path $env:WINDIR 'System32\tar.exe'
if(-not (Test-Path -LiteralPath $tar)){ $tar=(Get-Command tar.exe).Source }
$o=[IO.File]::Create($t)
try{
` + wfiReadLoop() + `
}finally{ $o.Close() }
$ErrorActionPreference='Continue'
$lst=@(& $tar -tf $t 2>&1 | ForEach-Object { [string]$_ })
if($LASTEXITCODE -ne 0){ [Console]::Error.WriteLine('tar -tf failed ('+$LASTEXITCODE+'): '+(($lst -join [string][char]10).Trim())); $code=2 }
else { foreach($n in $lst){ if(($n -match '^([A-Za-z]:|[\\/])') -or ($n -match '(^|[\\/])\.\.([\\/]|$)')){ [Console]::Error.WriteLine('unsafe member '+$n); $code=4; break } } }
if($code -eq 0){ $xo=@(& $tar --no-same-owner -xf $t -C $d 2>&1 | ForEach-Object { [string]$_ }); $code=$LASTEXITCODE; if($null -eq $code){ $code=0 }; if($code -ne 0){ [Console]::Error.WriteLine('tar -x failed ('+$code+'): '+(($xo -join [string][char]10).Trim())) } }
}catch{ $w.WriteByte(70);$w.Flush(); throw }finally{ Remove-Item -Force -LiteralPath $t -ErrorAction SilentlyContinue }
exit $code`)
}

// wfiPutFiles is the fallback without tar.exe: directories are created in one script, then every file is a Put.
func wfiPutFiles(ctx context.Context, rem Remote, entries []dirEntry, plan DirPlan, dstDir string, o DirOptions) error {
	var dirs []string
	for _, e := range entries {
		if e.info.IsDir() {
			dirs = append(dirs, psq(wfiJoin(dstDir, e.rel)))
		}
	}
	if len(dirs) > 0 {
		ps := "$ErrorActionPreference='Stop'\nforeach($p in @(" + strings.Join(dirs, ",") + ")){ New-Item -ItemType Directory -Force -Path $p | Out-Null }"
		if res, err := wfiExec(ctx, rem, ps); err != nil {
			return err
		} else if res.ExitCode != 0 {
			return wfiExecError("create directories", res)
		}
	}
	var done int64
	for _, e := range entries {
		if e.info.IsDir() {
			continue
		}
		src, err := FileSource(e.full)
		if err != nil {
			return err
		}
		base := done
		po := PutOptions{Overwrite: true, NoBackup: true, MakeParents: true}
		if o.Progress != nil {
			po.Progress = func(p Progress) {
				o.Progress(Progress{Sent: base + p.Sent, Total: plan.Bytes, BytesPerSec: p.BytesPerSec})
			}
		}
		if _, err := Put(ctx, rem, src, wfiJoin(dstDir, e.rel), po); err != nil {
			return fmt.Errorf("%s: %w", e.rel, err)
		}
		done += e.info.Size()
	}
	return nil
}
