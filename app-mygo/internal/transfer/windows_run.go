package transfer

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
)

// wfiInterpreters are the Windows interpreters Run knows how to start. The caller's Allowed list must still name them.
var wfiInterpreters = map[string]string{
	"powershell": "ps", "powershell.exe": "ps", "pwsh": "ps", "pwsh.exe": "ps",
	"cmd": "cmd", "cmd.exe": "cmd",
}

// wfiArgQuote quotes one argument the way CommandLineToArgvW (and so PowerShell and most programs) reads it back.
func wfiArgQuote(a string) string {
	if a != "" && !strings.ContainsAny(a, " \t\n\v\"") {
		return a
	}
	var b strings.Builder
	b.WriteByte('"')
	n := 0
	for _, r := range a {
		switch r {
		case '\\':
			n++
			continue
		case '"':
			b.WriteString(strings.Repeat(`\`, 2*n+1))
		default:
			b.WriteString(strings.Repeat(`\`, n))
		}
		n = 0
		b.WriteRune(r)
	}
	b.WriteString(strings.Repeat(`\`, 2*n))
	b.WriteByte('"')
	return b.String()
}

// WindowsInterpreters is what Run accepts as Interpreter on a Windows server.
func WindowsInterpreters() []string { return []string{"powershell", "pwsh", "cmd"} }

// wfiNativeExt are file types Run never executes on its own: an uploaded executable is not a script.
var wfiNativeExt = []string{".exe", ".com", ".msi", ".scr", ".dll", ".cpl", ".msc"}

// wfiRun is Run for a Windows server: the script is uploaded to %TEMP%\servermaster-upload\<random>, started with
// powershell/pwsh (-File) or cmd (/c call) and the directory is removed afterwards. Verified on Windows 11 / PowerShell 5.1 (windows_real_test.go).
func wfiRun(ctx context.Context, rem Remote, src Source, o RunOptions) (RunResult, error) {
	kind := wfiInterpreters[strings.ToLower(o.Interpreter)]
	if kind == "" || !slices.Contains(o.Allowed, o.Interpreter) {
		return RunResult{}, fmt.Errorf("%w: %q", ErrInterpreterNotAllowed, o.Interpreter)
	}
	lower := strings.ToLower(src.Name)
	for _, x := range wfiNativeExt {
		if strings.HasSuffix(lower, x) {
			return RunResult{}, fmt.Errorf("%w: %s is an executable, only scripts are run", ErrInterpreterNotAllowed, src.Name)
		}
	}
	if kind == "cmd" {
		if !strings.HasSuffix(lower, ".bat") && !strings.HasSuffix(lower, ".cmd") {
			return RunResult{}, fmt.Errorf("%w: cmd runs .bat or .cmd files", ErrInterpreterNotAllowed)
		}
		for _, a := range o.Args {
			if strings.ContainsAny(a, "&|<>^%!\"\r\n") {
				return RunResult{}, fmt.Errorf("argument %q has characters cmd.exe would interpret", a)
			}
		}
	} else if !strings.HasSuffix(lower, ".ps1") {
		return RunResult{}, fmt.Errorf("%w: %s runs .ps1 files", ErrInterpreterNotAllowed, o.Interpreter)
	}
	if err := checkWant(src, o.WantSHA256); err != nil {
		return RunResult{}, err
	}
	res, err := wfiExec(ctx, rem, `$ErrorActionPreference='Stop'
$d=Join-Path ([IO.Path]::GetTempPath()) ('servermaster-upload'+[IO.Path]::DirectorySeparatorChar+[guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $d | Out-Null
Write-Output ('__VPSM_T__ dir '+$d)`)
	if err != nil {
		return RunResult{}, err
	}
	dir := parseEvents(res.Stdout).arg("dir")
	if res.ExitCode != 0 || !winPath.MatchString(dir) || strings.ContainsAny(dir, "\r\n") {
		return RunResult{}, wfiExecError("create temporary directory", res)
	}
	defer func() {
		cctx, cancel := freshCtx()
		defer cancel()
		wfiExec(cctx, rem, "Remove-Item -Recurse -Force -LiteralPath "+psq(dir)+" -ErrorAction SilentlyContinue")
	}()
	script := wfiJoin(dir, safeName(src.Name))
	put, err := Put(ctx, rem, src, script, PutOptions{Overwrite: true, NoBackup: true, WantSHA256: o.WantSHA256, Progress: o.Progress})
	if err != nil {
		return RunResult{}, err
	}
	// The interpreter is started as a .NET process with both streams read as UTF-8, not with & : Windows PowerShell 5.1
	// decodes a native program's stderr in the OEM code page while the session's console writes UTF-8, which turned
	// every non-ASCII stderr line into mojibake. Its stdin is closed at once (it must not read the SSH channel).
	var args []string
	for _, a := range o.Args {
		args = append(args, wfiArgQuote(a))
	}
	var sb strings.Builder
	sb.WriteString("$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue'\n$d=" + psq(dir) + ";$script=" + psq(script) + ";$rest=" + psq(strings.Join(args, " ")) + "\n")
	if kind == "ps" {
		// Windows PowerShell 5.1 reads a .ps1 without a byte order mark in the ANSI code page, so the Chinese in a
		// UTF-8 script came out garbled. The uploaded copy (already checked against the approved hash) gets a BOM
		// when it is valid UTF-8; a script in the ANSI code page is not valid UTF-8 and is left as it is.
		sb.WriteString(`$b=[IO.File]::ReadAllBytes($script)
if(-not ($b.Length -ge 3 -and $b[0] -eq 0xEF -and $b[1] -eq 0xBB -and $b[2] -eq 0xBF)){ try{ $t=(New-Object Text.UTF8Encoding($false,$true)).GetString($b); [IO.File]::WriteAllText($script,$t,(New-Object Text.UTF8Encoding($true))) }catch{} }
`)
		sb.WriteString("$exe=(Get-Command " + psq(o.Interpreter) + " -CommandType Application | Select-Object -First 1).Source\n")
		sb.WriteString("$line='-NoProfile -NonInteractive -ExecutionPolicy Bypass -File \"'+$script+'\" '+$rest\n")
	} else {
		sb.WriteString("$exe=$env:ComSpec; if(-not $exe){ $exe=(Get-Command cmd.exe -CommandType Application | Select-Object -First 1).Source }\n")
		sb.WriteString("$line='/d /c call \"'+$script+'\" '+$rest\n")
	}
	sb.WriteString(`$psi=New-Object Diagnostics.ProcessStartInfo
$psi.FileName=$exe; $psi.Arguments=$line; $psi.WorkingDirectory=$d; $psi.UseShellExecute=$false
$psi.RedirectStandardInput=$true; $psi.RedirectStandardOutput=$true; $psi.RedirectStandardError=$true
$psi.StandardOutputEncoding=[Text.Encoding]::UTF8; $psi.StandardErrorEncoding=[Text.Encoding]::UTF8
$p=[Diagnostics.Process]::Start($psi)
$p.StandardInput.Close()
$eo=$p.StandardError.ReadToEndAsync()
$out=[Console]::Out
while($null -ne ($l=$p.StandardOutput.ReadLine())){ $out.WriteLine($l); $out.Flush() }
$p.WaitForExit()
[Console]::Error.Write($eo.Result); [Console]::Error.Flush()
exit $p.ExitCode`)
	rctx := ctx
	if o.Timeout > 0 {
		var cancel context.CancelFunc
		rctx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	out := &capBuf{max: orDefault(o.MaxOutput)}
	cmd, in := wfiCommand(sb.String())
	er, err := rem.ExecIO(rctx, cmd, in, io.Writer(out), false)
	rr := RunResult{Stdout: out.b.Bytes(), Stderr: capBytes(er.Stderr, orDefault(o.MaxOutput)), ExitCode: er.ExitCode,
		Truncated: out.cut, SHA256: put.SHA256, Bytes: put.Bytes}
	return rr, err
}
