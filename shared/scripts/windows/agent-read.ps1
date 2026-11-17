# ServerMaster agent-read v2 (Windows) — reads the host agent's data and prints ONE line: __VPSM__<JSON>  (contract: spec/design/host-agent-contract.md section 5)
# The app prepends variable assignments (remote.SharedArgs):  $SINCE_TRAFFIC = 0; $SINCE_SYS = 0; $SINCE_EVENT = 0; $LIMIT = 5000
# Rows with time >= SINCE_* are returned, oldest first, at most LIMIT per kind; "truncated" is true when a kind hit the limit.
# Read-only; needs no administrator rights (the data folder is readable by Users). Non-ASCII is escaped as \uXXXX so any console code page is safe.
$ErrorActionPreference = 'SilentlyContinue'; $ProgressPreference = 'SilentlyContinue'
$u8 = New-Object Text.UTF8Encoding $false
$pd = $env:ProgramData; if (-not $pd) { $pd = 'C:\ProgramData' }
$root = Join-Path $pd 'VPSMaster'
$dData = if ($env:VPSM_DATA) { $env:VPSM_DATA } else { Join-Path $root 'data' }
$dRun = if ($env:VPSM_RUN) { $env:VPSM_RUN } else { Join-Path $root 'run' }
function GInt($v, $d) { $n = [int64]0; if ($null -ne $v -and [int64]::TryParse("$v", [ref]$n)) { $n } else { $d } }
$cT = GInt $SINCE_TRAFFIC 0; $cS = GInt $SINCE_SYS 0; $cE = GInt $SINCE_EVENT 0; $lim = [int](GInt $LIMIT 5000); if ($lim -lt 1) { $lim = 5000 }
function Js($s) { $o = New-Object Text.StringBuilder; foreach ($c in "$s".ToCharArray()) { $n = [int]$c; if ($n -eq 34) { [void]$o.Append('\"') } elseif ($n -eq 92) { [void]$o.Append('\\') } elseif ($n -lt 32 -or $n -gt 126) { [void]$o.Append('\u' + $n.ToString('x4')) } else { [void]$o.Append($c) } }; '"' + $o.ToString() + '"' }
function RdF($p) { if ([IO.File]::Exists($p)) { try { $fs = [IO.File]::Open($p, 'Open', 'Read', 'ReadWrite,Delete'); $sr = New-Object IO.StreamReader($fs, $u8); $t = $sr.ReadToEnd(); $sr.Close(); return $t } catch {} }; '' }
function Lines($p) { foreach ($l in ((RdF $p) -split "`n")) { $l = $l.TrimEnd("`r"); if ($l -ne '' -and $l[0] -ne '#') { $l } } }
function Out($o) { Write-Output ('__VPSM__' + $o) }
$meta = @{}
foreach ($l in (Lines (Join-Path $dData 'meta'))) { $i = $l.IndexOf('='); if ($i -gt 0) { $meta[$l.Substring(0, $i)] = $l.Substring($i + 1) } }
if (-not $meta.ContainsKey('install_id')) { Out '{"v":1,"kind":"agent","installed":false}'; exit 0 }
try {
  $now = if ($env:VPSM_NOW) { [int64]$env:VPSM_NOW } else { [int64]([DateTime]::UtcNow - (New-Object DateTime 1970, 1, 1, 0, 0, 0, ([DateTimeKind]::Utc))).TotalSeconds }
  $st = @{}
  foreach ($l in (Lines (Join-Path $dRun 'state'))) { $i = $l.IndexOf('='); if ($i -gt 0) { $st[$l.Substring(0, $i)] = $l.Substring($i + 1) } }
  $trunc = $false
  # kind: 't' traffic, 's' sys, 'e' events. Each row is checked for the right shape, so a damaged line can never break the JSON.
  function Rows($file, $since, $kind) {
    $rows = New-Object Collections.ArrayList; $idx = 0
    foreach ($l in (Lines (Join-Path $dData $file))) {
      $q = $l -split "`t"; $ts = [int64]0
      if (-not [int64]::TryParse($q[0], [ref]$ts) -or $ts -lt $since) { continue }
      $j = $null
      if ($kind -eq 't' -and $q.Count -ge 4 -and $q[2] -match '^\d{1,19}$' -and $q[3] -match '^\d{1,19}$') { $j = "[$ts,$(Js $q[1]),$($q[2]),$($q[3])]" }
      elseif ($kind -eq 's' -and $q.Count -ge 5 -and -not ($q[1..4] | Where-Object { $_ -notmatch '^-?\d{1,9}(\.\d{1,3})?$' })) { $j = "[$ts,$($q[1]),$($q[2]),$($q[3]),$($q[4])]" }
      elseif ($kind -eq 'e' -and $q.Count -ge 6) { $d = $q[5]; if ($d -notmatch '^\{.*\}$') { $d = '{}' }; $j = "[$ts,$(Js $q[1]),$(Js $q[2]),$(Js $q[3]),$(Js $q[4]),$d]" }
      if ($j) { [void]$rows.Add([pscustomobject]@{ ts = $ts; i = $idx++; j = $j }) }
    }
    $s = @($rows | Sort-Object ts, i)
    if ($s.Count -gt $lim) { $script:trunc = $true; $s = @($s | Select-Object -First $lim) }
    '[' + (($s | ForEach-Object { $_.j }) -join ',') + ']'
  }
  $tr = Rows 'traffic.tsv' $cT 't'; $sy = Rows 'sys.tsv' $cS 's'; $ev = Rows 'events.tsv' $cE 'e'
  $cur = @()
  foreach ($l in (Lines (Join-Path $dRun 'traffic.cur'))) { $q = $l -split "`t"; if ($q.Count -ge 3 -and $q[1] -match '^\d{1,19}$' -and $q[2] -match '^\d{1,19}$' -and $st['cur_h'] -match '^\d+$') { $cur += "[$($st['cur_h']),$(Js $q[0]),$($q[1]),$($q[2])]" } }
  $fmt = GInt $meta['fmt'] 2; $ver = GInt $meta['version'] 2
  $ia = GInt $meta['installed_at'] 0; $ls = GInt $st['last_wake'] 0
  Out ('{"v":1,"kind":"agent","installed":true,"fmt":' + $fmt + ',"version":' + $ver + ',"install_id":' + (Js $meta['install_id']) + ',"installed_at":' + $ia + ',"scheduler":' + (Js $(if ($meta['scheduler']) { $meta['scheduler'] } else { 'task' })) + ',"now":' + $now + ',"last_sample":' + $ls + ',"traffic":' + $tr + ',"traffic_cur":[' + ($cur -join ',') + '],"sys":' + $sy + ',"events":' + $ev + ',"truncated":' + $trunc.ToString().ToLower() + '}')
} catch {
  Out ('{"v":1,"kind":"agent","installed":true,"error":' + (Js $_.Exception.Message) + '}')
}
