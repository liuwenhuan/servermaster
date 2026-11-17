# ====================================================================================
# ServerMaster 主机监控服务 · 路由检查脚本 agent-route.ps1 · 格式版本 2
# ServerMaster host agent · route checker · format v2
#
# 为什么有它 / Why:
#   定期用 tracert 测到指定目标的路径，只在路径真的变了时写一条事件（events.tsv），供事后分析线路变化。
#   Periodically traces the path to the configured targets with tracert and logs an event only when the path really changed.
# 谁在运行它 / Run by:
#   Windows 计划任务 "VPSMaster Agent Route"（SYSTEM 账户，每 10 分钟醒一次，只在 route_interval_min 到期时才测，默认 720 分钟 = 12 小时）。
#   Scheduled task "VPSMaster Agent Route" (SYSTEM, wakes every 10 minutes, probes only when route_interval_min is due; default 720 = 12 h).
# 写什么 / Writes:  C:\ProgramData\VPSMaster\data\events.tsv、C:\ProgramData\VPSMaster\run\route.state
# 读什么 / Reads:   C:\ProgramData\VPSMaster\agent.conf（route_targets、route_interval_min）
# 网络访问 / Network: 只对 route_targets 里的目标运行 tracert（每个目标几十个小包），不发送任何主机数据。
#                     Runs tracert to the route_targets only (a few dozen small packets each); no host data is sent anywhere.
# 比较规则 / Rules: 只比逐跳 IP；* 当通配；不同的路径要连续 2 次测得一致才记；24 小时内同一对路径来回 3 次以上合并成一条。
#                   Hop IPs only; * is a wildcard; a different path must be seen twice in a row; 3+ flips between the same two paths within 24 h are merged.
# 卸载 / Remove: 在 ServerMaster 里点「卸载主机监控服务」/ use "Uninstall host agent" in ServerMaster
# ====================================================================================
$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'
$u8 = New-Object Text.UTF8Encoding $false
$inv = [Globalization.CultureInfo]::InvariantCulture
$pd = $env:ProgramData; if (-not $pd) { $pd = 'C:\ProgramData' }
$root = Join-Path $pd 'VPSMaster'
$dData = if ($env:VPSM_DATA) { $env:VPSM_DATA } else { Join-Path $root 'data' }
$dRun = if ($env:VPSM_RUN) { $env:VPSM_RUN } else { Join-Path $root 'run' }
$fConf = if ($env:VPSM_CONF) { $env:VPSM_CONF } else { Join-Path $root 'agent.conf' }
$fake = $env:VPSM_FAKE   # test hook only

function Now { if ($env:VPSM_NOW) { return [int64]$env:VPSM_NOW }; [int64]([DateTime]::UtcNow - (New-Object DateTime 1970, 1, 1, 0, 0, 0, ([DateTimeKind]::Utc))).TotalSeconds }
function RdF($p) { if ([IO.File]::Exists($p)) { try { $fs = [IO.File]::Open($p, 'Open', 'Read', 'ReadWrite,Delete'); $sr = New-Object IO.StreamReader($fs, $u8); $t = $sr.ReadToEnd(); $sr.Close(); return $t } catch {} }; '' }
function Lines($p) { foreach ($l in ((RdF $p) -split "`n")) { $l = $l.TrimEnd("`r"); if ($l -ne '') { $l } } }
function Wr($p, $s) { $t = $p + '.tmp'; [IO.File]::WriteAllText($t, $s, $u8); try { if ([IO.File]::Exists($p)) { [IO.File]::Replace($t, $p, $null) } else { [IO.File]::Move($t, $p) } } catch { [IO.File]::WriteAllText($p, $s, $u8); try { [IO.File]::Delete($t) } catch {} } }
function Js($s) { $o = New-Object Text.StringBuilder; foreach ($c in "$s".ToCharArray()) { $n = [int]$c; if ($n -eq 34) { [void]$o.Append('\"') } elseif ($n -eq 92) { [void]$o.Append('\\') } elseif ($n -lt 32 -or $n -gt 126) { [void]$o.Append('\u' + $n.ToString('x4')) } else { [void]$o.Append($c) } }; '"' + $o.ToString() + '"' }
function LoadKV($p) { $h = @{}; foreach ($l in (Lines $p)) { $i = $l.IndexOf('='); if ($i -gt 0) { $h[$l.Substring(0, $i)] = $l.Substring($i + 1) } }; $h }
function SaveKV($p, $h) { $sb = New-Object Text.StringBuilder; foreach ($k in ($h.Keys | Sort-Object)) { if ("$($h[$k])" -ne '') { [void]$sb.Append("$k=$($h[$k])`n") } }; Wr $p $sb.ToString() }
$EV = @{}
function Ev($ts, $type, $obj, $lvl, $msg, $det) {
  while ($EV.ContainsKey("$ts`t$type`t$obj")) { $ts++ }
  $EV["$ts`t$type`t$obj"] = 1
  $p = Join-Path $dData 'events.tsv'
  if (-not [IO.File]::Exists($p)) { [IO.File]::WriteAllText($p, "# ServerMaster 主机监控服务 · events.tsv · 格式版本 2 / ServerMaster host agent · events.tsv · format v2`n# 为什么记录：联网中断、路由变化、资源超阈值、重启，供事后分析。 Why: outages, route changes, threshold alerts and reboots, for after-the-fact analysis.`n# 谁记录：计划任务 VPSMaster Agent / VPSMaster Agent Route (C:\ProgramData\VPSMaster\agent-route.ps1)`n# 列 / Columns: 时间(UTC秒) 类型 对象 级别 说明 详情(JSON)  /  time (UTC s), type, object, level, summary, detail (JSON)`n", $u8) }
  [IO.File]::AppendAllText($p, "$ts`t$type`t$obj`t$lvl`t$msg`t$det`n", $u8)
}

# 配置：只读 route_targets / route_interval_min（逐行、白名单、不执行）/ config: only route_targets and route_interval_min, line by line
function Conf {
  $c = @{ route_targets = '1.1.1.1 223.5.5.5'; route_interval_min = 720 }
  foreach ($l in (Lines $fConf)) {
    if ($l -cmatch '^\s*(route_targets|route_interval_min)=([A-Za-z0-9.:_ -]*?)\s*$') {
      $k = $Matches[1]; $v = $Matches[2]
      if ($k -eq 'route_targets') { $c[$k] = (($v -split ' ' | Where-Object { $_ -cmatch '^[A-Za-z0-9][A-Za-z0-9.:_-]*$' } | Select-Object -First 5) -join ' ') }
      elseif ($v -cmatch '^\d{1,5}$' -and [int]$v -ge 10 -and [int]$v -le 10080) { $c[$k] = [int]$v }
    }
  }
  $c
}

# ---- tracert 输出解析：只认数字、ms、*、IP，与系统语言无关 / parse tracert output: digits, ms, * and IPs only (language independent) ----
function NormIp($s) { $a = $null; if ([Net.IPAddress]::TryParse($s, [ref]$a)) { $a.ToString() } else { $s } }
function ParseTr($txt, $t) {
  $hops = New-Object Collections.ArrayList; $dest = $null; $a = $null
  if ([Net.IPAddress]::TryParse($t, [ref]$a)) { $dest = $a.ToString() }
  foreach ($l in ($txt -split "`n")) {
    $l = $l.TrimEnd("`r")
    if (-not $dest -and $l -match '\[([0-9A-Fa-f:.]+)\]') { $dest = NormIp $Matches[1] }   # "Tracing route to host [ip]"
    if ($l -match '^\s*(\d{1,2})\s+(.*)$') {
      $ip = '*'; $rtt = $null; $prev = ''
      foreach ($tok in ($Matches[2] -split '\s+')) {
        if ($tok -ceq 'ms' -and $prev -match '^<?\d+$' -and $rtt -eq $null) { $rtt = if ($prev[0] -eq '<') { 0.5 } else { [double]$prev } }
        elseif ($tok -match '^\d{1,3}(\.\d{1,3}){3}$' -or ($tok -match '^[0-9A-Fa-f:.%]+$' -and ($tok.Split(':').Count - 1) -ge 2)) { if ($ip -eq '*') { $ip = NormIp ($tok -replace '%.*$', '') } }
        $prev = $tok
      }
      [void]$hops.Add([pscustomobject]@{ ip = $ip; rtt = $rtt })
    }
  }
  if (-not $hops.Count) { return $null }
  while ($hops.Count -and $hops[$hops.Count - 1].ip -eq '*') { $hops.RemoveAt($hops.Count - 1) }   # 末尾连续无响应的跳不算 / trailing silent hops are dropped
  if (-not $hops.Count) { return $null }
  [pscustomobject]@{ hops = @($hops); reached = [bool]($dest -and $hops[$hops.Count - 1].ip -eq $dest) }
}
function Trace($targets, $round) {   # 并行跑 tracert / run tracerts in parallel → target -> parsed path or $null
  $res = @{}; $run = @{}
  foreach ($t in $targets) {
    if ($fake) { $f = Join-Path $fake "tracert/$t.$round.txt"; if (-not [IO.File]::Exists($f)) { $f = Join-Path $fake "tracert/$t.txt" }; $res[$t] = ParseTr (RdF $f) $t; continue }
    $psi = New-Object Diagnostics.ProcessStartInfo
    $psi.FileName = Join-Path $env:SystemRoot 'System32\tracert.exe'; $psi.Arguments = "-d -h 20 -w 800 $t"
    $psi.UseShellExecute = $false; $psi.RedirectStandardOutput = $true; $psi.CreateNoWindow = $true
    $p = [Diagnostics.Process]::Start($psi); $run[$t] = @($p, $p.StandardOutput.ReadToEndAsync())
  }
  foreach ($t in @($run.Keys)) {
    $p = $run[$t][0]
    if (-not $p.WaitForExit(100000)) { try { $p.Kill() } catch {} }
    $res[$t] = if ($run[$t][1].Wait(3000)) { ParseTr $run[$t][1].Result $t } else { $null }
  }
  $res
}
function Same($a, $b) {   # * 当通配 / * is a wildcard
  if ($a.reached -ne $b.reached -or $a.hops.Count -ne $b.hops.Count) { return $false }
  for ($i = 0; $i -lt $a.hops.Count; $i++) { $x = $a.hops[$i].ip; $y = $b.hops[$i].ip; if ($x -ne '*' -and $y -ne '*' -and $x -ne $y) { return $false } }
  $true
}
function Merge($a, $b) {
  $h = @(); for ($i = 0; $i -lt $a.hops.Count; $i++) { $h += $(if ($a.hops[$i].ip -ne '*') { $a.hops[$i] } else { $b.hops[$i] }) }
  [pscustomobject]@{ hops = $h; reached = $a.reached }
}
function Ser($p) { "$([int]$p.reached);" + (($p.hops | ForEach-Object { "$($_.ip)@$(if ($_.rtt -ne $null) { $_.rtt.ToString($inv) })" }) -join ',') }
function Des($s) {
  if (-not $s) { return $null }
  $q = $s.Split(';', 2)
  [pscustomobject]@{ reached = ($q[0] -eq '1'); hops = @($q[1].Split(',') | ForEach-Object { $z = $_.Split('@'); [pscustomobject]@{ ip = $z[0]; rtt = $(if ($z[1]) { [double]$z[1] } else { $null }) } }) }
}
function HopsJson($p) { '[' + ((@($p.hops) | ForEach-Object -Begin { $n = 0 } -Process { $n++; if ($_.ip -eq '*') { "{`"n`":$n,`"ip`":`"*`"}" } elseif ($_.rtt -ne $null) { "{`"n`":$n,`"ip`":$(Js $_.ip),`"rtt`":$($_.rtt.ToString('0.0', $inv))}" } else { "{`"n`":$n,`"ip`":$(Js $_.ip)}" } }) -join ',') + ']' }
function Sig($p) { ($p.hops | ForEach-Object { $_.ip }) -join ',' }
function PairKey($a, $b) { $s = (@((Sig $a), (Sig $b)) | Sort-Object) -join '|'; $h = [Security.Cryptography.SHA256]::Create().ComputeHash($u8.GetBytes($s)); ([BitConverter]::ToString($h, 0, 6) -replace '-', '').ToLower() }

# ====================================================================================
$lock = $null
try {
  New-Item -ItemType Directory -Force -Path $dData, $dRun | Out-Null
  if ($env:VPSM_NOLOCK -ne '1') { try { $lock = [IO.File]::Open((Join-Path $dRun 'route.lock'), 'OpenOrCreate', 'ReadWrite', 'None') } catch { exit 0 } }   # 防并发 / no concurrent runs
  $fSt = Join-Path $dRun 'route.state'
  $c = Conf; $st = LoadKV $fSt; $now = Now
  if ($st['last_route'] -and $now -lt [int64]$st['last_route']) { $st['last_route'] = "$now" }   # 时钟回跳 / clock stepped back
  # 路由定时器每 10 分钟醒一次；到期（舍入到最近的 10 分钟）才测 / wakes every 10 min; probe only when due (rounded to the nearest wake-up)
  if (($now - [int64]$st['last_route']) -lt ($c.route_interval_min * 60 - 300)) { SaveKV $fSt $st; exit 0 }
  $ts = @($c.route_targets -split ' ' | Where-Object { $_ })
  if ($ts.Count) {
    $r1 = Trace $ts 1; $again = @()
    foreach ($t in $ts) {
      $m = $r1[$t]; if (-not $m) { continue }   # tracert 没有结果（解析不了主机名等）：这次跳过 / no usable output: skip this round
      $cur = Des $st["rt_${t}_cur"]
      if (-not $cur) { Ev $now 'route_baseline' $t 'info' "route baseline to $t" ('{"hops":' + (HopsJson $m) + ',"reached":' + $m.reached.ToString().ToLower() + ',"tool":"tracert"}'); $st["rt_${t}_cur"] = Ser $m }
      elseif (-not (Same $cur $m)) { $again += $t }
    }
    if ($again.Count) {   # 不同：立刻再测一次，连续 2 次一致才确认 / differs: probe again right away, confirm only if both agree
      $r2 = Trace $again 2
      foreach ($t in $again) {
        $m = $r1[$t]; $m2 = $r2[$t]
        if (-not $m2 -or -not (Same $m $m2)) { continue }
        $cur = Des $st["rt_${t}_cur"]; $new = Merge $m $m2
        $ch = @(); $n = [math]::Min($cur.hops.Count, $new.hops.Count)
        for ($i = 0; $i -lt $n; $i++) { $x = $cur.hops[$i].ip; $y = $new.hops[$i].ip; if ($x -ne '*' -and $y -ne '*' -and $x -ne $y) { $ch += "{`"hop`":$($i + 1),`"from`":$(Js $x),`"to`":$(Js $y)}" } }
        # 抖动抑制：同一对路径 24 小时内来回 ≥ 3 次合并成一条 / flap suppression: 3+ flips of the same pair within 24 h become one record
        $key = PairKey $cur $new
        $fl = @(("$($st["rt_${t}_fl"])" -split ';') | Where-Object { $_ -match '^\d+:[0-9a-f]+$' } | Where-Object { $now - [int64]($_.Split(':')[0]) -lt 86400 })
        $fl += "${now}:$key"; $fl = @($fl | Select-Object -Last 12); $st["rt_${t}_fl"] = $fl -join ';'
        $cnt = @($fl | Where-Object { $_.EndsWith(":$key") }).Count
        $log = $true
        if ($cnt -ge 3) { if ($st["rt_${t}_mk"] -eq $key -and $now - [int64]$st["rt_${t}_mt"] -lt 86400) { $log = $false } else { $st["rt_${t}_mk"] = $key; $st["rt_${t}_mt"] = "$now" } } else { $st.Remove("rt_${t}_mk") }
        if ($log) {
          $flaps = if ($cnt -ge 3) { $cnt } else { 0 }
          $txt = "route to $t changed"; if ($ch.Count) { $txt += ' (hop ' + (($ch | Select-Object -First 3 | ForEach-Object { if ($_ -match '"hop":(\d+),"from":"([^"]*)","to":"([^"]*)"') { "$($Matches[1]) $($Matches[2]) -> $($Matches[3])" } }) -join ', ') + ')' }
          if ($cnt -ge 3) { $txt = "route to $t flapping between two paths ($cnt times in 24h)" }
          Ev $now 'route_change' $t 'warn' $txt ('{"hops":' + (HopsJson $new) + ',"reached":' + $new.reached.ToString().ToLower() + ',"old":' + (HopsJson $cur) + ',"old_reached":' + $cur.reached.ToString().ToLower() + ',"changes":[' + ($ch -join ',') + '],"old_len":' + $cur.hops.Count + ',"new_len":' + $new.hops.Count + ',"flaps":' + $flaps + ',"tool":"tracert"}')
        }
        $st["rt_${t}_cur"] = Ser $new
      }
    }
  }
  $st['last_route'] = "$now"
  SaveKV $fSt $st
} catch {
  try { Wr (Join-Path $dRun 'route-error.log') ("fatal: $($_.Exception.Message)`n") } catch {}
  exit 1
} finally { if ($lock) { $lock.Close() } }
