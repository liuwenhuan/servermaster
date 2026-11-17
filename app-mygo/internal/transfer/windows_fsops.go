package transfer

// PowerShell side of the file window's operations (fsops.go). Names and link targets travel as base64 of UTF-8 JSON,
// one record per line, so no console code page or newline translation can change them. Covered by text-level tests and
// the pwsh simulation, and on Windows 11 / PowerShell 5.1 (actions/winlive_fs_test.go).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func wfiListScript(dir string) string {
	return `$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue'
function B($s){ [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes([string]$s)) }
$p=` + psq(dir) + `
if($p -eq '' -or $p -eq '~'){ $p=$env:USERPROFILE }
Write-Output ('__VPSM_T__ home '+(B $env:USERPROFILE))
if($p -eq '/' -or $p -eq '\'){
  Write-Output ('__VPSM_T__ path '+(B '/'))
  Write-Output '__VPSM_T__ begin'
  foreach($d in (Get-PSDrive -PSProvider FileSystem)){
    $o=@{n=($d.Name+':');t='d';s=[int64]0;m=[int64]0;h=$false}
    Write-Output ('__VPSM_E__ '+(B ($o|ConvertTo-Json -Compress)))
  }
  exit 0
}
if(-not (Test-Path -LiteralPath $p)){ Write-Output '__VPSM_T__ missing'; exit 0 }
if(-not (Test-Path -LiteralPath $p -PathType Container)){ Write-Output '__VPSM_T__ notdir'; exit 0 }
try{ $items=@(Get-ChildItem -LiteralPath $p -Force -ErrorAction Stop) }catch{ Write-Output '__VPSM_T__ noread'; exit 0 }
Write-Output ('__VPSM_T__ path '+(B ((Get-Item -LiteralPath $p -Force).FullName)))
Write-Output '__VPSM_T__ begin'
$epoch=[datetime]'1970-01-01'
foreach($i in $items){ try{
  $t='f'; $s=[int64]0; $l=''; $ld=$false; $br=$false
  if($i.PSIsContainer){ $t='d' } else { $s=[int64]$i.Length }
  if($i.Attributes -band [IO.FileAttributes]::ReparsePoint){
    $t='l'
    try{ $l=[string]($i.Target | Select-Object -First 1) }catch{}
    $ld=[bool]$i.PSIsContainer
    if($l -ne ''){ $q=$l; if(-not [IO.Path]::IsPathRooted($q)){ $q=Join-Path ([IO.Path]::GetDirectoryName($i.FullName)) $q }; if(-not (Test-Path -LiteralPath $q)){ $br=$true } }
  }
  $h=[bool]($i.Attributes -band [IO.FileAttributes]::Hidden) -or $i.Name.StartsWith('.')
  $m=[int64](($i.LastWriteTimeUtc - $epoch).TotalSeconds)
  $o=@{n=$i.Name;t=$t;s=$s;m=$m;h=$h;l=$l;ld=$ld;b=$br}
  Write-Output ('__VPSM_E__ '+(B ($o|ConvertTo-Json -Compress)))
}catch{ Write-Output ('__VPSM_E__ '+(B (@{n=$i.Name;t='f';s=[int64]0;m=[int64]0;h=$false}|ConvertTo-Json -Compress))) } }
Write-Output '__VPSM_T__ end'`
}

type wfiRec struct {
	N  string `json:"n"`
	T  string `json:"t"`
	S  int64  `json:"s"`
	M  int64  `json:"m"`
	H  bool   `json:"h"`
	L  string `json:"l"`
	LD bool   `json:"ld"`
	B  bool   `json:"b"`
}

func wfiB64(s string) string {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return string(b)
}

func wfiList(ctx context.Context, rem Remote, dir string, o ListOptions) (Listing, error) {
	if dir != "" && dir != "~" && dir != "/" && dir != `\` {
		if err := wfiCheckPath(dir); err != nil {
			return Listing{}, err
		}
		if !winPath.MatchString(dir) && !(len(dir) == 2 && dir[1] == ':') {
			return Listing{}, fmt.Errorf("remote path must be an absolute Windows path like C:\\dir")
		}
		if len(dir) == 2 {
			dir += `\`
		}
	}
	res, err := wfiExec(ctx, rem, wfiListScript(dir))
	if err != nil {
		return Listing{}, err
	}
	return parseWfiListing(res, dir, o.Max)
}

func parseWfiListing(res ExecResult, dir string, max int) (Listing, error) {
	out := wfiText(res.Stdout)
	head, body, ok := strings.Cut(string(out), "__VPSM_T__ begin")
	ev := parseEvents([]byte(head))
	switch {
	case ev.has("missing"):
		return Listing{}, fmt.Errorf("%w: %s", ErrNotFound, dir)
	case ev.has("notdir"):
		return Listing{}, fmt.Errorf("%w: %s", ErrNotDir, dir)
	case ev.has("noread"):
		return Listing{}, fmt.Errorf("%w: %s", ErrPermission, dir)
	case !ok || ev.arg("path") == "":
		return Listing{}, wfiExecError("list", res)
	case res.ExitCode != 0 && !strings.Contains(body, "__VPSM_T__ end"):
		return Listing{}, wfiExecError("list", res) // stopped in the middle: a partial listing would look complete
	}
	l := Listing{Path: wfiB64(ev.arg("path")), Home: wfiB64(ev.arg("home")), Windows: true, Entries: []Entry{}}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "__VPSM_E__ ") {
			continue
		}
		if len(l.Entries) >= max {
			l.Truncated = true
			break
		}
		var r wfiRec
		if json.Unmarshal([]byte(wfiB64(strings.TrimPrefix(line, "__VPSM_E__ "))), &r) != nil || r.N == "" {
			continue
		}
		e := Entry{Name: r.N, Size: r.S, Hidden: r.H, Target: r.L, LinkDir: r.LD, Broken: r.B}
		if r.M != 0 {
			e.MTime = time.Unix(r.M, 0)
		}
		switch r.T {
		case "d":
			e.Kind = "dir"
		case "l":
			e.Kind = "link"
		default:
			e.Kind = "file"
		}
		l.Entries = append(l.Entries, e)
	}
	return l, nil
}

func wfiFsCheck(p string) error {
	if err := wfiCheckPath(p); err != nil {
		return err
	}
	if !winPath.MatchString(p) || strings.HasSuffix(p, `\`) || strings.HasSuffix(p, "/") {
		return fmt.Errorf("remote path must be an absolute Windows path like C:\\dir\\name")
	}
	return nil
}

func wfiFsResult(ctx context.Context, rem Remote, what, p, script string) error {
	res, err := wfiExec(ctx, rem, `$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue'
`+script)
	if err != nil {
		return err
	}
	ev := parseEvents(wfiText(res.Stdout))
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
	case ev.has("denied"):
		return fmt.Errorf("%w: %s%s", ErrPermission, p, wfiHint(ExecResult{Stderr: []byte("Access is denied")}))
	}
	return wfiExecError(what, res)
}

// wfiHomeGuard refuses $p when it is the login user's home folder or a folder above it (also when the caller did not
// know the home folder).
const wfiHomeGuard = `if($env:USERPROFILE){ $hf=[IO.Path]::GetFullPath($env:USERPROFILE).TrimEnd('\'); $pf=[IO.Path]::GetFullPath($p).TrimEnd('\')
if(($hf -ieq $pf) -or $hf.StartsWith($pf+'\',[StringComparison]::OrdinalIgnoreCase)){ Write-Output '__VPSM_T__ refused'; exit 0 } }
`

const wfiDenied = `catch [UnauthorizedAccessException]{ Write-Output '__VPSM_T__ denied' }catch{ if($_.FullyQualifiedErrorId -match 'UnauthorizedAccess|PermissionDenied'){ Write-Output '__VPSM_T__ denied' } else { throw } }`

func wfiMkdir(ctx context.Context, rem Remote, p string) error {
	if err := wfiFsCheck(p); err != nil {
		return err
	}
	return wfiFsResult(ctx, rem, "mkdir", p, `$p=`+psq(p)+`
if(Test-Path -LiteralPath $p){ Write-Output '__VPSM_T__ exists'; exit 0 }
if(-not (Test-Path -LiteralPath ([IO.Path]::GetDirectoryName($p)) -PathType Container)){ Write-Output '__VPSM_T__ nodir'; exit 0 }
try{ New-Item -ItemType Directory -Path $p | Out-Null; Write-Output '__VPSM_T__ ok' }`+wfiDenied)
}

func wfiRename(ctx context.Context, rem Remote, from, to string) error {
	for _, p := range []string{from, to} {
		if err := wfiFsCheck(p); err != nil {
			return err
		}
	}
	if neverChange(from, "", true) {
		return fmt.Errorf("%w: %s", ErrRefused, from)
	}
	return wfiFsResult(ctx, rem, "rename", from, `$f=`+psq(from)+`;$t=`+psq(to)+`;$p=$f
if(-not (Test-Path -LiteralPath $f)){ Write-Output '__VPSM_T__ missing'; exit 0 }
`+wfiHomeGuard+`if(Test-Path -LiteralPath $t){ Write-Output '__VPSM_T__ exists'; exit 0 }
try{ Move-Item -LiteralPath $f -Destination $t; Write-Output '__VPSM_T__ ok' }`+wfiDenied)
}

func wfiRemove(ctx context.Context, rem Remote, p string) error {
	if err := wfiFsCheck(p); err != nil {
		return err
	}
	if neverChange(p, "", true) {
		return fmt.Errorf("%w: %s", ErrRefused, p)
	}
	// a junction or directory link is removed as the link (its target stays): Delete() on the DirectoryInfo
	return wfiFsResult(ctx, rem, "delete", p, `$p=`+psq(p)+`
if(-not (Test-Path -LiteralPath $p)){ $i=Get-Item -LiteralPath $p -Force -ErrorAction SilentlyContinue; if(-not $i){ Write-Output '__VPSM_T__ missing'; exit 0 } }
`+wfiHomeGuard+`try{
  $i=Get-Item -LiteralPath $p -Force
  if($i.Attributes -band [IO.FileAttributes]::ReparsePoint){ if($i.PSIsContainer){ $i.Delete() } else { Remove-Item -LiteralPath $p -Force } }
  else { Remove-Item -LiteralPath $p -Recurse -Force }
  Write-Output '__VPSM_T__ ok'
}`+wfiDenied)
}
