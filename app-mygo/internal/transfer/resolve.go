package transfer

// Real-path resolution of a remote target. A write (or a read) through a symbolic link lands on the link's target, so
// a risk rating of the literal path alone can be dodged by a link /tmp/x -> /etc/sudoers.d. ResolvePath walks the path
// component by component on the server and says where it really ends, also when the last parts do not exist yet (a new
// file in a folder that is itself behind a link, a dangling link). The callers rate the literal path and the real one
// and take the higher risk (internal/files.TargetRisk).
//
// POSIX: a small sh loop with `[ -L ]` and plain `readlink` (no -f: busybox, BSD and macOS all have the bare form),
// 40 links at most (the kernel's own limit), so a loop is told apart from a long chain. Windows: PowerShell, symbolic
// links and junctions through Get-Item .Target; mount points and anything else with a reparse tag but no readable
// target make the answer "cannot tell". The Windows script is verified on Windows 11 (junctions, directory and file
// symbolic links, relative targets, chains, loops; windows_real_test.go TestWrResolve).

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// Errors of ResolvePath. ErrResolve means "could not tell": callers treat the target as high risk (writes) or refuse
// (reads that feed a model).
var (
	ErrLinkLoop = errors.New("symbolic link loop (or more than 40 links) on the path")
	ErrResolve  = errors.New("cannot resolve the real path on the server")
)

// Resolved is where a remote path really ends.
type Resolved struct {
	Path   string // the real path (symbolic links and "." / ".." resolved); equals the cleaned input when nothing is linked
	Linked bool   // at least one component was a link (or junction)
	Hops   int
}

// posixResolveScript prints "__VPSM_T__ real <path>" and "__VPSM_T__ hops <n>", or "loop" / "fail".
func posixResolveScript(p string) string {
	return "P=" + remote.Quote(p) + `
rest=$P; cur=/; hops=0
while :; do
  while :; do case $rest in /*) rest=${rest#/};; *) break;; esac; done
  [ -z "$rest" ] && break
  comp=${rest%%/*}
  if [ "$comp" = "$rest" ]; then rest=; else rest=${rest#*/}; fi
  case $comp in
    .) continue;;
    ..) cur=${cur%/*}; [ -z "$cur" ] && cur=/; continue;;
  esac
  case $cur in /) nxt=/$comp;; *) nxt=$cur/$comp;; esac
  if [ -L "$nxt" ]; then
    hops=$((hops+1))
    if [ "$hops" -gt 40 ]; then echo "__VPSM_T__ loop"; exit 0; fi
    t=$(readlink -- "$nxt") && [ -n "$t" ] || { echo "__VPSM_T__ fail"; exit 0; }
    case $t in /*) cur=/;; esac
    rest=$t/$rest
  else
    cur=$nxt
  fi
done
echo "__VPSM_T__ hops $hops"
echo "__VPSM_T__ real $cur"
`
}

// winResolveScript is the PowerShell twin of posixResolveScript for an absolute drive path.
func winResolveScript(p string) string {
	return `$ErrorActionPreference='Stop';$p=` + psq(p) + `
function Say($k,$v){ if($v){ Write-Output ('__VPSM_T__ '+$k+' '+$v) } else { Write-Output ('__VPSM_T__ '+$k) } }
$p=$p -replace '/','\'
$m=[regex]::Match($p,'^([A-Za-z]:)\\?(.*)$')
if(-not $m.Success){ Say 'fail'; exit 0 }
$drive=$m.Groups[1].Value; $cur=$drive+'\'
$rest=New-Object System.Collections.Generic.List[string]
foreach($s in ($m.Groups[2].Value -split '\\')){ if($s -ne ''){ $rest.Add($s) } }
$hops=0
while($rest.Count -gt 0){
  $c=$rest[0]; $rest.RemoveAt(0)
  if($c -eq '.'){ continue }
  if($c -eq '..'){ if($cur.Length -gt 3){ $cur=$cur.Substring(0,$cur.LastIndexOf('\')); if($cur.Length -lt 3){ $cur=$drive+'\' } }; continue }
  $nxt= if($cur.EndsWith('\')){ $cur+$c } else { $cur+'\'+$c }
  $it=$null
  try{ $it=Get-Item -LiteralPath $nxt -Force -ErrorAction Stop }catch{ $it=$null }
  if($it -and (($it.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0)){
    $t=$null
    try{ $t=@($it.Target)[0] }catch{ $t=$null }
    if(-not $t){ Say 'fail'; exit 0 }
    $hops++
    if($hops -gt 40){ Say 'loop'; exit 0 }
    $t=([string]$t) -replace '/','\' -replace '^\\\?\?\\',''  -replace '^\\\\\?\\',''
    if($t -match '^\\\\'){ Say 'fail'; exit 0 }
    $tm=[regex]::Match($t,'^([A-Za-z]:)\\?(.*)$')
    $tail=@();
    if($tm.Success){ $drive=$tm.Groups[1].Value; $cur=$drive+'\'; $tail=@($tm.Groups[2].Value -split '\\') }
    elseif($t.StartsWith('\')){ $cur=$drive+'\'; $tail=@($t -split '\\') }
    else { $tail=@($t -split '\\') }
    $new=New-Object System.Collections.Generic.List[string]
    foreach($s in $tail){ if($s -ne ''){ $new.Add($s) } }
    foreach($s in $rest){ $new.Add($s) }
    $rest=$new
  } else { $cur=$nxt }
}
Say 'hops' $hops
Say 'real' $cur`
}

// ResolvePath finds the real path of p on the server (p must be absolute). root runs the walk through sudo, so it sees
// what a root write would. ErrLinkLoop for a loop, an error wrapping ErrResolve when the answer cannot be had.
func ResolvePath(ctx context.Context, rem Remote, p string, root bool) (Resolved, error) {
	win := rem.Windows()
	if p == "" || strings.ContainsAny(p, "\x00\r\n") {
		return Resolved{}, fmt.Errorf("%w: control characters in the path", ErrResolve)
	}
	var res ExecResult
	var err error
	if win {
		if !winPath.MatchString(p) {
			return Resolved{}, fmt.Errorf("%w: not an absolute drive path", ErrResolve)
		}
		res, err = wfiExec(ctx, rem, winResolveScript(p))
		res.Stdout = wfiText(res.Stdout)
	} else {
		if !strings.HasPrefix(p, "/") {
			return Resolved{}, fmt.Errorf("%w: not an absolute path", ErrResolve)
		}
		res, err = rem.Exec(ctx, "sh -s", []byte(posixResolveScript(p)), root)
	}
	if err != nil {
		return Resolved{}, fmt.Errorf("%w: %v", ErrResolve, err)
	}
	ev := parseEvents(res.Stdout)
	switch {
	case ev.has("loop"):
		return Resolved{}, ErrLinkLoop
	case ev.has("fail"), ev.arg("real") == "":
		return Resolved{}, fmt.Errorf("%w: %s", ErrResolve, strings.TrimSpace(string(res.Stderr)))
	}
	hops, _ := strconv.Atoi(ev.arg("hops"))
	return Resolved{Path: ev.arg("real"), Linked: hops > 0, Hops: hops}, nil
}
