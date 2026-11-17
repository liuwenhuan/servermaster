package transfer

// PowerShell side of the transfer commands. Verified on Windows 11 / PowerShell 5.1 (windows_real_test.go); the
// generated text is also covered by unit tests and by a pwsh 7 simulation (windows_test.go).

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// psq quotes s as a PowerShell single-quoted string. PowerShell treats the typographic single quotes (U+2018, U+2019,
// U+201A, U+201B) as quote characters too, so they are doubled like the ASCII one.
func psq(s string) string {
	var sb strings.Builder
	sb.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
			sb.WriteRune(r)
		}
		sb.WriteRune(r)
	}
	sb.WriteByte('\'')
	return sb.String()
}

func psBool(b bool) string {
	if b {
		return "$true"
	}
	return "$false"
}

// psStreamCommand reads base64 lines (76 columns) from stdin and writes the decoded bytes to dst. Base64 text survives
// every stdin newline translation that raw bytes would not. The file is written chunk by chunk, so memory stays flat
// for any size.
func psStreamCommand(dst string) string {
	return remote.PowerShell(`$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue'
` + wfiScriptHead + `try{
$o=[IO.File]::Create(` + psq(dst) + `)
try{
` + wfiReadLoop() + `
}finally{ $o.Close() }
}catch{ $w.WriteByte(70);$w.Flush(); throw }`)
}

// wfiExec runs a PowerShell script of any length on a Windows server (long scripts go through stdin, see
// remote.PowerShellAuto). Windows has no sudo: elevation is whatever the login account has.
func wfiExec(ctx context.Context, rem Remote, script string) (ExecResult, error) {
	cmd, in := remote.PowerShellAuto(script)
	return rem.Exec(ctx, cmd, in, false)
}

// winFinalize verifies the hash with Get-FileHash, optionally validates the candidate, backs up and swaps the file in
// (File.Replace for an existing target, which keeps its ACL and attributes, Move-Item -Force when that is not possible
// and for a new file), then checks and
// reloads, putting the backup back when that fails. PreCheck/PostCheck/Reload are PowerShell snippets that see the
// candidate as $file; a non-zero $LASTEXITCODE or a thrown error means failure. Exit codes match posixFinalize, plus 7
// for "the account is not an administrator".
func winFinalize(f finalizeSpec) string {
	var b strings.Builder
	b.WriteString(`$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue'
`)
	fmt.Fprintf(&b, "$tmp=%s;$dst=%s;$want=%s;$over=%s;$bak=%s\n", psq(f.Tmp), psq(f.Dst), psq(f.Want), psBool(f.Overwrite), psq(winBackup(f)))
	b.WriteString(`function T($s){ Write-Output ('__VPSM_T__ '+$s) }
function O($s){ foreach($l in ($s -split "\r?\n")){ if($l.Trim() -ne ''){ Write-Output ('__VPSM_O__ '+$l) } } }
function Chk($sb,$file){ $ErrorActionPreference='Continue'; $global:LASTEXITCODE=0
  try{ $o=(& $sb $file 2>&1 | Out-String); $rc=$LASTEXITCODE; if($null -eq $rc){$rc=0} }catch{ $o=$_.Exception.Message; $rc=1 }
  return @($rc,$o) }
function Drop(){ Remove-Item -Force -LiteralPath $tmp -ErrorAction SilentlyContinue }
`)
	if f.Admin {
		b.WriteString(`if(-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)){ Drop; T 'notadmin'; exit 7 }
`)
	}
	b.WriteString(`$got=(Get-FileHash -Algorithm SHA256 -LiteralPath $tmp).Hash.ToLower()
if($got -ne $want){ Drop; T ('hashbad '+$got); exit 3 }
T 'hashok'
$had=Test-Path -LiteralPath $dst -PathType Leaf
if($had -and -not $over){ Drop; T 'exists'; exit 8 }
`)
	if f.PreCheck != "" {
		b.WriteString("$pre={ param($file) " + strings.ReplaceAll(f.PreCheck, "{file}", "$file") + " }\n")
		b.WriteString(`$vd=Join-Path ([IO.Path]::GetTempPath()) ('vpsm-chk-'+[guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $vd | Out-Null
$vf=Join-Path $vd (Split-Path -Leaf $dst)
Copy-Item -LiteralPath $tmp -Destination $vf
$r=Chk $pre $vf
Remove-Item -Recurse -Force -LiteralPath $vd -ErrorAction SilentlyContinue
O $r[1]
if($r[0] -ne 0){ Drop; T 'validatefail'; exit 5 }
T 'validated'
`)
	}
	b.WriteString(`$bk='';$acl=$null
if($had){ try{ $acl=Get-Acl -LiteralPath $dst }catch{} }
if($had -and $bak -ne ''){ try{ Copy-Item -LiteralPath $dst -Destination $bak -Force }catch{ Drop; T 'backupfail'; O $_.Exception.Message; exit 6 }; $bk=$bak; T ('backup '+$bak) }
function RB(){ if($had -and $bk -ne ''){ Copy-Item -LiteralPath $bk -Destination $dst -Force; T 'rolledback' } elseif(-not $had){ Remove-Item -Force -LiteralPath $dst -ErrorAction SilentlyContinue; T 'rolledback' } }
try{ if($had){ try{ [IO.File]::Replace($tmp,$dst,$null) }catch{ Move-Item -Force -LiteralPath $tmp -Destination $dst } } else { Move-Item -Force -LiteralPath $tmp -Destination $dst } }catch{ Drop; T 'movefail'; O $_.Exception.Message; exit 6 }
if($acl){ try{ Set-Acl -LiteralPath $dst -AclObject $acl }catch{ T 'aclskip' } }
T 'replaced'
`)
	if f.PostCheck != "" {
		b.WriteString("$post={ param($file) " + strings.ReplaceAll(f.PostCheck, "{file}", "$file") + " }\n")
		b.WriteString(`$r=Chk $post $dst
O $r[1]
if($r[0] -ne 0){ T 'validatefail'; RB; exit 5 }
T 'validated'
`)
	}
	if f.Reload != "" {
		b.WriteString("$rl={ param($file) " + strings.ReplaceAll(f.Reload, "{file}", "$file") + " }\n")
		b.WriteString(`$r=Chk $rl $dst
O $r[1]
if($r[0] -ne 0){ T 'reloadfail'; RB; $r=Chk $rl $dst; if($r[0] -eq 0){ T 'rereloaded' }; exit 9 }
T 'reloaded'
`)
	}
	b.WriteString("T 'done'\n")
	return b.String()
}

func winBackup(f finalizeSpec) string {
	if !f.Backup {
		return ""
	}
	return f.Dst + ".vpsm-bak-" + f.Stamp
}

// base64Lines is a reader that yields r as base64 text, 76 columns per line, each ending in \n.
type base64Lines struct {
	r       io.Reader
	raw     []byte
	pending []byte
	eof     bool
	ended   bool
}

// wfiEndMarker is the last line of every base64 stdin stream. Windows OpenSSH does not reliably deliver the end of
// stdin when a lot of data was queued (seen at 300 KB: the script received everything and then waited for ever), so the
// receiving script stops at this line instead of waiting for end-of-file. It cannot be mistaken for base64 data.
const wfiEndMarker = "#END"

func newBase64Lines(r io.Reader) io.Reader { return &base64Lines{r: r, raw: make([]byte, 57*64)} }

func (b *base64Lines) Read(p []byte) (int, error) {
	for len(b.pending) == 0 {
		if b.ended {
			return 0, io.EOF
		}
		if b.eof {
			b.ended = true
			b.pending = []byte(wfiEndMarker + "\n")
			continue
		}
		n, err := io.ReadFull(b.r, b.raw)
		if err != nil {
			if err != io.EOF && err != io.ErrUnexpectedEOF {
				return 0, err
			}
			b.eof = true
		}
		var sb strings.Builder
		for off := 0; off < n; off += 57 {
			end := min(off+57, n)
			sb.WriteString(base64.StdEncoding.EncodeToString(b.raw[off:end]))
			sb.WriteByte('\n')
		}
		b.pending = []byte(sb.String())
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}
