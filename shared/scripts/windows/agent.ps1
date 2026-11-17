# ====================================================================================
# ServerMaster 主机监控服务 · 采集脚本 agent.ps1 · 格式版本 2
# ServerMaster host agent · collector · format v2
#
# 为什么有它 / Why:
#   记录这台主机的流量、CPU/内存/磁盘、联网是否中断，供 ServerMaster 桌面应用长期统计和事后分析。
#   它只记录、不修改系统、不接受外部连接。
#   Records this host's traffic, CPU/memory/disk and internet outages for the ServerMaster desktop app
#   (long-term statistics and after-the-fact analysis). It only records: it changes nothing and listens on no port.
# 谁在运行它 / Run by:
#   Windows 计划任务 "VPSMaster Agent"（SYSTEM 账户，每 net_interval_s 秒一次，默认 120 秒）。
#   Scheduled task "VPSMaster Agent" (SYSTEM account, every net_interval_s seconds, default 120).
# 写什么 / Writes:  C:\ProgramData\VPSMaster\data\*.tsv 和 C:\ProgramData\VPSMaster\run\
# 读什么 / Reads:   网卡计数器（.NET）、WMI(CIM) 里的 CPU/内存/磁盘、C:\ProgramData\VPSMaster\agent.conf
# 网络访问 / Network: 只向 agent.conf 里配置的目标发 ping/TCP 探测（流量极小），不发送任何主机数据。
#                     Only small ping/TCP probes to the targets listed in agent.conf; no host data is sent anywhere.
# 路由检查在另一个脚本 agent-route.ps1 / Route checks live in agent-route.ps1
# 卸载 / Remove: 在 ServerMaster 里点「卸载主机监控服务」，或手动：
#                Unregister-ScheduledTask "VPSMaster Agent","VPSMaster Agent Route" -Confirm:$false
# ====================================================================================
$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'
$inv = [Globalization.CultureInfo]::InvariantCulture
$u8 = New-Object Text.UTF8Encoding $false
$pd = $env:ProgramData; if (-not $pd) { $pd = 'C:\ProgramData' }
$root = Join-Path $pd 'VPSMaster'
$dData = if ($env:VPSM_DATA) { $env:VPSM_DATA } else { Join-Path $root 'data' }
$dRun = if ($env:VPSM_RUN) { $env:VPSM_RUN } else { Join-Path $root 'run' }
$fConf = if ($env:VPSM_CONF) { $env:VPSM_CONF } else { Join-Path $root 'agent.conf' }
$fake = $env:VPSM_FAKE   # test hook only: a directory with fake system readings
$errs = New-Object Collections.ArrayList

function Now { if ($env:VPSM_NOW) { return [int64]$env:VPSM_NOW }; [int64]([DateTime]::UtcNow - (New-Object DateTime 1970, 1, 1, 0, 0, 0, ([DateTimeKind]::Utc))).TotalSeconds }
function RdF($p) { if ([IO.File]::Exists($p)) { try { $fs = [IO.File]::Open($p, 'Open', 'Read', 'ReadWrite,Delete'); $sr = New-Object IO.StreamReader($fs, $u8); $t = $sr.ReadToEnd(); $sr.Close(); return $t } catch {} }; '' }
function Lines($p) { foreach ($l in ((RdF $p) -split "`n")) { $l = $l.TrimEnd("`r"); if ($l -ne '') { $l } } }
function Wr($p, $s) { $t = $p + '.tmp'; [IO.File]::WriteAllText($t, $s, $u8); try { if ([IO.File]::Exists($p)) { [IO.File]::Replace($t, $p, $null) } else { [IO.File]::Move($t, $p) } } catch { [IO.File]::WriteAllText($p, $s, $u8); try { [IO.File]::Delete($t) } catch {} } }
function F1($v) { ([double]$v).ToString('0.0', $inv) }
function Js($s) { $o = New-Object Text.StringBuilder; foreach ($c in "$s".ToCharArray()) { $n = [int]$c; if ($n -eq 34) { [void]$o.Append('\"') } elseif ($n -eq 92) { [void]$o.Append('\\') } elseif ($n -lt 32 -or $n -gt 126) { [void]$o.Append('\u' + $n.ToString('x4')) } else { [void]$o.Append($c) } }; '"' + $o.ToString() + '"' }
function Tg($h) { '{' + ((@($h.Keys | Sort-Object) | ForEach-Object { (Js $_) + ':' + (Js $h[$_]) }) -join ',') + '}' }

# ---- 自述头 / self-describing headers (每个数据文件开头 / top of every data file) ----
$HW = @{
  'traffic.tsv'  = @('记录每小时每个网卡收发了多少字节，用来统计月流量（应用没运行的时间也不会漏）。', 'Bytes received/sent per network adapter per hour, so monthly traffic is not lost while the app is closed.', '小时起点(UTC秒) 网卡 收字节 发字节', 'hour start (UTC s), adapter, rx bytes, tx bytes', '400 天 / days')
  'sys.tsv'      = @('记录 CPU、负载、内存、磁盘的使用情况，供事后分析资源是否吃紧。', 'CPU, load, memory and disk usage, for after-the-fact analysis of resource pressure.', '时间(UTC秒) cpu% load1(处理器队列长度) 内存已用% 磁盘最高已用%', 'time (UTC s), cpu %, load1 (processor queue length), memory used %, highest disk used %', '14 天 / days')
  'sys-hour.tsv' = @('每小时的 CPU/内存/磁盘汇总，用来看长期趋势。', 'Hourly CPU/memory/disk summary for long-term trends.', '小时起点(UTC秒) cpu均值 cpu峰值 内存均值 磁盘%', 'hour start (UTC s), cpu avg, cpu peak, memory avg, disk %', '400 天 / days')
  'events.tsv'   = @('记录联网中断、路由变化、资源超阈值、重启，供事后分析这台主机的运行状态。', 'Internet outages, route changes, resource threshold alerts and reboots, for after-the-fact analysis of this host.', '时间(UTC秒) 类型 对象 级别 说明 详情(JSON)', 'time (UTC s), type, object, level, summary, detail (JSON)', '400 天 / days')
}
function Hd($f) {
  $w = $HW[$f]
  "# ServerMaster 主机监控服务 · $f · 格式版本 2`n# ServerMaster host agent · $f · format v2`n" +
  "# 为什么记录：$($w[0])`n# Why: $($w[1])`n" +
  "# 谁记录：Windows 计划任务「VPSMaster Agent」（SYSTEM 账户，每 net_interval_s 秒，默认 120 秒）运行 C:\ProgramData\VPSMaster\agent.ps1；路由检查由计划任务「VPSMaster Agent Route」（每 10 分钟醒一次，按 route_interval_min 节流，默认 12 小时）运行 agent-route.ps1。`n" +
  "# Run by: scheduled task `"VPSMaster Agent`" (SYSTEM, every net_interval_s seconds, default 120) runs C:\ProgramData\VPSMaster\agent.ps1; route checks by `"VPSMaster Agent Route`" (wakes every 10 min, throttled by route_interval_min, default 12 h) running agent-route.ps1.`n" +
  "# 列 / Columns: $($w[2])  /  $($w[3])`n# 本文件只追加；超过 $($w[4]) 的行由脚本自动清理 / append-only; rows older than $($w[4]) are pruned automatically`n"
}
function Ap($f, $s) { $p = Join-Path $dData $f; if (-not [IO.File]::Exists($p)) { [IO.File]::WriteAllText($p, (Hd $f), $u8) }; if ($s) { [IO.File]::AppendAllText($p, $s, $u8) } }
$EV = @{}
function Ev($ts, $type, $obj, $lvl, $msg, $det) {
  while ($EV.ContainsKey("$ts`t$type`t$obj")) { $ts++ }
  $EV["$ts`t$type`t$obj"] = 1
  Ap 'events.tsv' "$ts`t$type`t$obj`t$lvl`t$msg`t$det`n"
}

# ---- 配置 / config: 逐行解析，只认白名单键，不执行任何内容 / line by line, whitelisted keys only, nothing is executed ----
function Conf {
  $c = @{ internet_targets = '1.1.1.1 8.8.8.8 223.5.5.5'; custom_targets = ''; net_interval_s = 120; sys_interval_s = 300; th_cpu = 85; th_mem = 90; th_disk = 90; th_load = 2.0; th_minutes = 5 }
  foreach ($l in (Lines $fConf)) {
    if ($l -cmatch '^\s*([a-z_]+)=([A-Za-z0-9.:_ -]*?)\s*$' -and $c.ContainsKey($Matches[1])) {
      $k = $Matches[1]; $v = $Matches[2]
      if ($k -like '*_targets') { $c[$k] = (($v -split ' ' | Where-Object { $_ -cmatch '^[A-Za-z0-9][A-Za-z0-9.:_-]*$' } | Select-Object -First 10) -join ' ') }
      elseif ($k -eq 'th_load') { if ($v -cmatch '^\d{1,3}(\.\d{1,2})?$' -and [double]$v -ge 0.1 -and [double]$v -le 100) { $c[$k] = [double]$v } }
      elseif ($v -cmatch '^\d{1,5}$') {
        $n = [int]$v
        $ok = switch ($k) { 'net_interval_s' { $n -in 60, 120, 300 } 'sys_interval_s' { $n -ge 60 -and $n -le 3600 } 'th_minutes' { $n -ge 1 -and $n -le 1440 } default { $n -ge 1 -and $n -le 100 } }
        if ($ok) { $c[$k] = $n }
      }
    }
  }
  $c
}

# ---- 状态 / state（run 目录；每个键 key=value 一行）----
function LoadKV($p) { $h = @{}; foreach ($l in (Lines $p)) { $i = $l.IndexOf('='); if ($i -gt 0) { $h[$l.Substring(0, $i)] = $l.Substring($i + 1) } }; $h }
function SaveKV($p, $h) { $sb = New-Object Text.StringBuilder; foreach ($k in ($h.Keys | Sort-Object)) { if ("$($h[$k])" -ne '') { [void]$sb.Append("$k=$($h[$k])`n") } }; Wr $p $sb.ToString() }
function LoadT($p) { $h = @{}; foreach ($l in (Lines $p)) { $q = $l -split "`t"; if ($q.Count -ge 3 -and $q[0][0] -ne '#') { $h[$q[0]] = @([int64]$q[1], [int64]$q[2]) } }; $h }
function SaveT($p, $h) { $sb = New-Object Text.StringBuilder; foreach ($k in ($h.Keys | Sort-Object)) { [void]$sb.Append("$k`t$($h[$k][0])`t$($h[$k][1])`n") }; Wr $p $sb.ToString() }

# ---- 系统读数 / system readings (真实读取 or VPSM_FAKE 测试夹具) ----
function Fk($n) { Lines (Join-Path $fake $n) }
function Epoch($d) { [int64]($d.ToUniversalTime() - (New-Object DateTime 1970, 1, 1, 0, 0, 0, ([DateTimeKind]::Utc))).TotalSeconds }
# 开机时刻 / boot time. CIM 的 LastBootUpTime 要加载 CIM（约 0.25 秒 CPU），所以平时用 System 进程（PID 4）的启动时间
# （同一次开机内不变，实测比 LastBootUpTime 晚约 3 秒），只有它变了（可能重启）或取不到时才用 CIM 校正。
# CIM's LastBootUpTime costs ~0.25 s of CPU to load CIM, so normally the start time of the System process (PID 4) is used
# (fixed for one boot; measured ~3 s after LastBootUpTime) and CIM is asked only when that changes (a possible reboot) or fails.
function BootCim {
  if ($fake) { return [int64](Fk 'boot.txt' | Select-Object -First 1) }
  Epoch (Get-CimInstance Win32_OperatingSystem).LastBootUpTime
}
function BootLight {   # $null = 取不到 / unavailable
  if ($fake) { $l = @(Fk 'boot-light.txt'); if (-not $l.Count) { $l = @(Fk 'boot.txt') }; if ($l.Count -and $l[0] -ne 'fail') { return [int64]$l[0] }; return $null }
  try { Epoch ([Diagnostics.Process]::GetProcessById(4).StartTime) } catch { $null }
}
function BootEpoch {
  $bl = BootLight
  if ($null -ne $bl -and $st['boot'] -and $st['boot_l'] -and [math]::Abs($bl - [int64]$st['boot_l']) -le 120) { $b = [int64]$st['boot'] } else { $b = BootCim }
  $st['boot_l'] = "$bl"   # 空串不保存 / an empty value is not saved
  $b
}
# 网卡 / adapters. 计数器用 .NET（GetIPStatistics，64 位，与 Get-NetAdapterStatistics 逐字节一致），不加载 NetAdapter 模块
# （约 0.9 秒 CPU、+75 MB 内存）。「哪些是物理网卡」仍由 Get-NetAdapter -Physical 判定，结果缓存在 run\nics，
# 只有 .NET 看到的网卡集合（ID、名字、状态）变了才重取。
# Counters come from .NET (GetIPStatistics, 64-bit, byte-identical to Get-NetAdapterStatistics) so the NetAdapter module
# (~0.9 s CPU, +75 MB) is not loaded. Which adapters are physical is still decided by Get-NetAdapter -Physical; the answer
# is cached in run\nics and fetched again only when the set of adapters .NET sees (id, name, status) changes.
function NicList {   # @(@(名字 name, ID, 状态 status, 收 rx, 发 tx)) ；计数器只对物理网卡读取 / counters are read for physical ones only
  if ($fake) { return @(foreach ($l in (Fk 'net.tsv')) { $q = $l -split "`t"; , @($q[0], $(if ($q.Count -gt 3) { $q[3] } else { $q[0] }), $(if ($q.Count -gt 4) { $q[4] } else { 'Up' }), [int64]$q[1], [int64]$q[2]) }) }
  @(foreach ($n in [Net.NetworkInformation.NetworkInterface]::GetAllNetworkInterfaces()) { , @($n.Name, $n.Id, "$($n.OperationalStatus)", $n) })
}
function PhysIds {   # 物理且已连接的网卡 ID；失败返回 $null（不缓存）/ ids of physical connected adapters; $null on failure (not cached)
  if ($fake) { [IO.File]::AppendAllText((Join-Path $fake 'phys.calls'), "1`n"); $p = Join-Path $fake 'phys.txt'; if ([IO.File]::Exists($p)) { $l = @(Fk 'phys.txt'); if ($l.Count -and $l[0] -eq 'fail') { return $null }; return , $l }; return , @(NicList | ForEach-Object { $_[1] }) }
  # 物理且已连接；排除 Loopback、vEthernet（Hyper-V 虚拟交换机）、isatap、Teredo。
  # Physical and connected only; excludes Loopback, vEthernet (Hyper-V virtual switch), isatap, Teredo.
  try { return , @(Get-NetAdapter -Physical -ErrorAction Stop | Where-Object { $_.Status -eq 'Up' -and $_.Name -notmatch 'Loopback|vEthernet|isatap|Teredo' -and $_.InterfaceDescription -notmatch 'Loopback|Hyper-V Virtual Ethernet|isatap|Teredo' } | ForEach-Object { "$($_.InterfaceGuid)" }) } catch { return $null }
}
function Adapters {
  $h = @{}; $ns = @(NicList)
  $sig = (@($ns | ForEach-Object { "$($_[1])|$($_[0])|$($_[2])" } | Sort-Object) -join ';') -replace '[\x00-\x1f=]', ' '
  $fn = Join-Path $dRun 'nics'; $ca = LoadKV $fn
  if ($ca['sig'] -ceq $sig -and $ca.ContainsKey('phys')) { $ids = @($ca['phys'] -split ' ' | Where-Object { $_ }) }
  else { $ids = PhysIds; if ($null -ne $ids) { Wr $fn ("sig=$sig`nphys=$(@($ids) -join ' ')`n") } else { $ids = @() } }
  $ok = @{}; foreach ($i in $ids) { $ok[$i] = 1 }
  foreach ($n in $ns) {
    if ($ok.ContainsKey($n[1]) -and $n[2] -eq 'Up') {
      if ($fake) { $rx = $n[3]; $tx = $n[4] } else { $s = $n[3].GetIPStatistics(); $rx = [int64]$s.BytesReceived; $tx = [int64]$s.BytesSent }
      $h[($n[0] -replace '[\x00-\x1f]', ' ')] = @($rx, $tx)
    }
  }
  $h
}
function CpuRaw {   # core -> @(idle, total) 100ns counters
  $h = @{}
  if ($fake) { foreach ($l in (Fk 'cpu.tsv')) { $q = $l -split "`t"; $h[$q[0]] = @([double]$q[1], [double]$q[2]) }; return $h }
  foreach ($o in @(Get-CimInstance Win32_PerfRawData_PerfOS_Processor)) { if ($o.Name -ne '_Total') { $h[$o.Name] = @([double]$o.PercentIdleTime, [double]$o.Timestamp_Sys100NS) } }
  $h
}
function Misc {   # @(ncpu, memUsedPct, diskMaxPct, queueLength)
  if ($fake) { $k = @{}; foreach ($l in (Fk 'misc.txt')) { $q = $l -split '='; $k[$q[0]] = [double]$q[1] }; return @($k.ncpu, $k.mem, $k.disk, $k.queue) }
  $mem = Get-CimInstance Win32_PerfRawData_PerfOS_Memory; $os = Get-CimInstance Win32_OperatingSystem
  $tot = [double]$os.TotalVisibleMemorySize * 1024
  $av = if ($mem -and $mem.AvailableBytes) { [double]$mem.AvailableBytes } else { [double]$os.FreePhysicalMemory * 1024 }   # AvailableBytes 含备用缓存，更接近任务管理器 / includes the standby cache, like Task Manager
  $dk = 0.0
  foreach ($d in @(Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3')) { if ($d.Size -gt 0) { $u = ([double]$d.Size - [double]$d.FreeSpace) * 100 / [double]$d.Size; if ($u -gt $dk) { $dk = $u } } }
  $q = (Get-CimInstance Win32_PerfRawData_PerfOS_System).ProcessorQueueLength
  @([Environment]::ProcessorCount, (100 - $av * 100 / $tot), $dk, [double]$q)
}

# ---- 联网探测 / connectivity probes: ping → TCP 443 → TCP 80；返回 目标 -> ok|timeout|refused|unreachable|dns_fail ----
$rank = @{ ok = 0; timeout = 1; unreachable = 2; refused = 3 }
function Probe($targets) {
  $r = @{}
  if ($fake) { foreach ($l in (Fk 'probe.txt')) { $q = $l -split '='; $r[$q[0]] = $q[1] }; foreach ($t in $targets) { if (-not $r.ContainsKey($t)) { $r[$t] = 'ok' } }; return $r }
  $TK = [Threading.Tasks.Task]
  $ips = @{}; $dns = @{}
  foreach ($t in $targets) { $a = $null; if ([Net.IPAddress]::TryParse($t, [ref]$a)) { $ips[$t] = $a } else { $dns[$t] = [Net.Dns]::GetHostAddressesAsync($t) } }
  if ($dns.Count) { try { [void]$TK::WaitAll([Threading.Tasks.Task[]]@($dns.Values), 3000) } catch {} }
  foreach ($t in @($dns.Keys)) {
    $k = $dns[$t]; $a = $null
    if ($k.Status -eq 'RanToCompletion') { $a = @($k.Result | Where-Object { $_.AddressFamily -eq 'InterNetwork' } | Select-Object -First 1); if (-not $a) { $a = @($k.Result | Select-Object -First 1) } }
    if ($a -and $a[0]) { $ips[$t] = $a[0] } else { $r[$t] = 'dns_fail' }
  }
  $pg = @{}; $pk = @{}
  foreach ($t in @($ips.Keys)) { $p = New-Object Net.NetworkInformation.Ping; $pg[$t] = $p; $pk[$t] = $p.SendPingAsync($ips[$t], 2000) }
  if ($pk.Count) { try { [void]$TK::WaitAll([Threading.Tasks.Task[]]@($pk.Values), 3500) } catch {} }
  $why = @{}; $retry = @()
  foreach ($t in @($pk.Keys)) {
    $k = $pk[$t]
    if ($k.Status -eq 'RanToCompletion' -and $k.Result.Status -eq 'Success') { $r[$t] = 'ok' }
    else { $retry += $t; $why[$t] = if ($k.Status -eq 'RanToCompletion' -and "$($k.Result.Status)" -notmatch 'Unreachable') { 'timeout' } else { 'unreachable' } }
    try { $pg[$t].Dispose() } catch {}
  }
  $cs = @{}; $ck = @{}
  foreach ($t in $retry) { foreach ($port in 443, 80) { $c = New-Object Net.Sockets.TcpClient; $cs["$t|$port"] = $c; $ck["$t|$port"] = $c.ConnectAsync($ips[$t], $port) } }
  if ($ck.Count) { try { [void]$TK::WaitAll([Threading.Tasks.Task[]]@($ck.Values), 2500) } catch {} }
  foreach ($key in @($ck.Keys)) {
    $t = $key.Split('|')[0]; $k = $ck[$key]; $w = 'timeout'
    if ($k.Status -eq 'RanToCompletion' -and $cs[$key].Connected) { $r[$t] = 'ok' }
    elseif ($k.Status -eq 'Faulted') { $e = "$($k.Exception.GetBaseException().SocketErrorCode)"; $w = if ($e -eq 'ConnectionRefused') { 'refused' } elseif ($e -match 'Unreachable') { 'unreachable' } else { 'timeout' } }
    if ($r[$t] -ne 'ok' -and $rank[$w] -gt $rank[$why[$t]]) { $why[$t] = $w }
    try { $cs[$key].Close() } catch {}
  }
  foreach ($t in $retry) { if ($r[$t] -ne 'ok') { $r[$t] = $why[$t] } }
  $r
}

# ====================================================================================
$lock = $null
try {
  New-Item -ItemType Directory -Force -Path $dData, $dRun | Out-Null
  if ($env:VPSM_NOLOCK -ne '1') { try { $lock = [IO.File]::Open((Join-Path $dRun 'agent.lock'), 'OpenOrCreate', 'ReadWrite', 'None') } catch { exit 0 } }   # 已有一个在跑 / another run is active
  $fSt = Join-Path $dRun 'state'
  $c = Conf; $st = LoadKV $fSt; $now = Now
  foreach ($f in 'traffic.tsv', 'sys.tsv', 'sys-hour.tsv', 'events.tsv') { Ap $f '' }

  # 时钟回跳（校时）：这一次丢弃，不写负数 / clock stepped back: drop this wake, never write negatives
  if ($st['last_wake'] -and $now -lt [int64]$st['last_wake']) {
    foreach ($k in @($st.Keys | Where-Object { $_ -like 'last_*' })) { $st[$k] = "$now" }
    SaveKV $fSt $st; exit 0
  }
  $fl = Join-Path $dRun 'agent_start'
  if ([IO.File]::Exists($fl)) { Ev $now 'agent_start' '-' 'info' 'agent started' '{"version":2,"scheduler":"task"}'; [IO.File]::Delete($fl) }

  # ---- 流量 + 重启 / traffic + reboot ----
  try {
    $boot = BootEpoch; $ad = Adapters
    $rebooted = $false
    if ($st['boot'] -and [math]::Abs($boot - [int64]$st['boot']) -gt 120) {
      $rebooted = $true
      # 重启事件：时间 = 开机时刻。unclean = 本次开机后系统日志里有 6008（上次关机不正常）。
      # Boot event: time = boot time. unclean = the System log has event 6008 (unexpected shutdown) since this boot.
      $un = $false
      try { $e = Get-WinEvent -FilterHashtable @{ LogName = 'System'; Id = 6008 } -MaxEvents 1 -ErrorAction Stop; if ($e) { $un = (($e.TimeCreated.ToUniversalTime() - (New-Object DateTime 1970, 1, 1, 0, 0, 0, ([DateTimeKind]::Utc))).TotalSeconds -ge $boot - 60) } } catch {}
      $prevUp = [math]::Max(0, [int64]$st['last_wake'] - [int64]$st['boot'])
      Ev $boot 'boot' '-' 'info' 'host rebooted' ('{"prev_uptime_s":' + $prevUp + ',"gap_s":' + [math]::Max(0, $now - [int64]$st['last_wake']) + ',"unclean":' + $(if ($un) { 'true' } else { 'false' }) + '}')
    }
    $st['boot'] = "$boot"
    $last = LoadT (Join-Path $dRun 'traffic.last'); $cur = LoadT (Join-Path $dRun 'traffic.cur')
    $H = $now - ($now % 3600); $ch = [int64]$st['cur_h']
    if ($ch -and $ch -lt $H -and $cur.Count) {   # 跨整点：把上一小时落盘 / hour rolled over: flush the finished hour
      $sb = New-Object Text.StringBuilder
      foreach ($k in ($cur.Keys | Sort-Object)) { [void]$sb.Append("$ch`t$k`t$($cur[$k][0])`t$($cur[$k][1])`n") }
      Ap 'traffic.tsv' $sb.ToString(); $cur = @{}
    }
    $st['cur_h'] = "$H"
    foreach ($k in $ad.Keys) {
      $d = @(0, 0)
      if ($last.ContainsKey($k) -or $rebooted) {
        for ($i = 0; $i -lt 2; $i++) { $d[$i] = if ($rebooted -or $last[$k] -eq $null -or $ad[$k][$i] -lt $last[$k][$i]) { $ad[$k][$i] } else { $ad[$k][$i] - $last[$k][$i] } }   # 重启或计数器变小 = 重置 / reboot or smaller counter = reset
      }
      if (-not $cur.ContainsKey($k)) { $cur[$k] = @(0, 0) }
      $cur[$k] = @(($cur[$k][0] + $d[0]), ($cur[$k][1] + $d[1]))
    }
    SaveT (Join-Path $dRun 'traffic.last') $ad; SaveT (Join-Path $dRun 'traffic.cur') $cur
  } catch { [void]$errs.Add("traffic: $($_.Exception.Message)") }

  # 节流：舍入到最近的唤醒周期 / throttle: rounded to the nearest wake-up period
  $slack = [math]::Floor($c.net_interval_s / 2)

  # ---- 系统指标 + 阈值 / system metrics + thresholds ----
  # 时钟回拨：本轮不写样本，last_sys 重新锚定为 now / clock stepped back: no sample this wake, last_sys re-anchored to now
  if ($now -lt [int64]$st['last_sys']) { $st['last_sys'] = "$now" }
  elseif (($now - [int64]$st['last_sys']) -ge ($c.sys_interval_s - $slack)) {
    try {
      $cpu = CpuRaw; $pv = @{}
      foreach ($e in ("$($st['cpu'])" -split ';')) { $q = $e -split ':'; if ($q.Count -eq 3) { $pv[$q[0]] = @([double]$q[1], [double]$q[2]) } }
      if (-not $pv.Count -and -not $fake) { Start-Sleep -Seconds 1; $pv = $cpu; $cpu = CpuRaw }   # 第一次：隔 1 秒再读 / first time: read twice, 1 s apart
      $sum = 0.0; $n = 0
      foreach ($k in $cpu.Keys) { if ($pv.ContainsKey($k)) { $dd = $cpu[$k][1] - $pv[$k][1]; if ($dd -gt 0) { $b = 100 * (1 - ($cpu[$k][0] - $pv[$k][0]) / $dd); $sum += [math]::Min(100, [math]::Max(0, $b)); $n++ } } }
      $cp = if ($n) { $sum / $n } else { 0.0 }
      $st['cpu'] = (($cpu.Keys | ForEach-Object { "${_}:$($cpu[$_][0]):$($cpu[$_][1])" }) -join ';')
      $m = Misc; $ncpu = [math]::Max(1, $m[0]); $mem = $m[1]; $dsk = $m[2]; $ld = $m[3]
      Ap 'sys.tsv' ("$now`t$(F1 $cp)`t$(F1 $ld)`t$(F1 $mem)`t$(F1 $dsk)`n")
      # 每小时汇总 / hourly roll-up
      if ($st['hr_h'] -and [int64]$st['hr_h'] -ne $H -and [int]$st['hr_n'] -gt 0) {
        $hn = [int]$st['hr_n']
        Ap 'sys-hour.tsv' ("$($st['hr_h'])`t$(F1 ([double]$st['hr_cs'] / $hn))`t$(F1 $st['hr_cm'])`t$(F1 ([double]$st['hr_ms'] / $hn))`t$(F1 $st['hr_d'])`n")
        foreach ($k in 'hr_n', 'hr_cs', 'hr_cm', 'hr_ms', 'hr_d') { $st.Remove($k) }
      }
      $st['hr_h'] = "$H"; $st['hr_n'] = "$([int]$st['hr_n'] + 1)"
      $st['hr_cs'] = "$([double]$st['hr_cs'] + $cp)"; $st['hr_ms'] = "$([double]$st['hr_ms'] + $mem)"
      $st['hr_cm'] = "$([math]::Max([double]$st['hr_cm'], $cp))"; $st['hr_d'] = "$([math]::Max([double]$st['hr_d'], $dsk))"
      # 阈值：超过并持续 th_minutes 分钟才记 threshold_start，回落记 threshold_end / threshold events
      foreach ($mt in @(@('cpu', $cp, $c.th_cpu), @('mem', $mem, $c.th_mem), @('disk', $dsk, $c.th_disk), @('load', ($ld / $ncpu), $c.th_load))) {
        $nm = $mt[0]; $v = [double]$mt[1]; $th = [double]$mt[2]; $ks = "th_${nm}_s"; $kp = "th_${nm}_p"; $ka = "th_${nm}_a"
        if ($v -gt $th) {
          if (-not $st[$ks]) { $st[$ks] = "$now"; $st[$kp] = "$v"; $st[$ka] = '0' }
          if ($v -gt [double]$st[$kp]) { $st[$kp] = "$v" }
          if ($st[$ka] -ne '1' -and ($now - [int64]$st[$ks]) -ge $c.th_minutes * 60) {
            Ev ([int64]$st[$ks]) 'threshold_start' $nm 'warn' "$nm above threshold" ('{"value":' + (F1 $v) + ',"threshold":' + $th.ToString($inv) + '}'); $st[$ka] = '1'
          }
        } elseif ($st[$ks]) {
          if ($st[$ka] -eq '1') { Ev $now 'threshold_end' $nm 'info' "$nm back below threshold" ('{"peak":' + (F1 $st[$kp]) + ',"duration_s":' + ($now - [int64]$st[$ks]) + ',"threshold":' + $th.ToString($inv) + '}') }
          foreach ($k in $ks, $kp, $ka) { $st.Remove($k) }
        }
      }
      # 按网格推进（上次 + 间隔），不是「现在」，这样 300 秒的采样间隔不会被 120 秒的唤醒周期取整成 240 秒
      # advance on a grid (last + interval) instead of 'now', so a 300 s interval is not rounded to 240 s by the 120 s wake-up period
      $ls = [int64]$st['last_sys']
      $st['last_sys'] = $(if ($ls -gt 0 -and ($now - $ls) -lt 2 * $c.sys_interval_s) { "$($ls + $c.sys_interval_s)" } else { "$now" })
    } catch { [void]$errs.Add("sys: $($_.Exception.Message)") }
  }

  # ---- 联网检查 / connectivity ----
  if (($now - [int64]$st['last_net']) -ge ($c.net_interval_s - 10)) {
    try {
      $it = @($c.internet_targets -split ' ' | Where-Object { $_ }); $ct = @($c.custom_targets -split ' ' | Where-Object { $_ })
      $all = @($it + $ct | Select-Object -Unique)
      if ($all.Count) {
        $pr = Probe $all
        $groups = @()
        if ($it.Count) { $bad = @($it | Where-Object { $pr[$_] -ne 'ok' }); $tg = @{}; foreach ($t in $it) { $tg[$t] = $pr[$t] }; $groups += , @('internet', ($bad.Count -eq $it.Count), $tg, 'net_down', 'net_up', 'critical', 'internet unreachable', 'internet reachable again') }
        foreach ($t in $ct) { $groups += , @($t, ($pr[$t] -ne 'ok'), @{ $t = $pr[$t] }, 'target_down', 'target_up', 'warn', "$t unreachable", "$t reachable again") }
        foreach ($g in $groups) {
          $kf = "net_$($g[0])_f"; $ks = "net_$($g[0])_s"; $kd = "net_$($g[0])_d"
          if ($g[1]) {
            $st[$kf] = "$([int]$st[$kf] + 1)"
            if ([int]$st[$kf] -eq 1) { $st[$ks] = "$now" }   # 回溯用：第一次失败的时刻 / remembers the first failure
            if ([int]$st[$kf] -ge 2 -and $st[$kd] -ne '1') {   # 连续 2 次失败才确认，时间回溯到第一次失败 / confirmed after 2 failures, stamped at the first
              Ev ([int64]$st[$ks]) $g[3] $g[0] $g[5] $g[6] ('{"started":' + [int64]$st[$ks] + ',"targets":' + (Tg $g[2]) + ',"tool":"ping"}'); $st[$kd] = '1'
            }
          } else {
            if ($st[$kd] -eq '1') { Ev $now $g[4] $g[0] 'info' $g[7] ('{"started":' + [int64]$st[$ks] + ',"duration_s":' + [math]::Max(0, $now - [int64]$st[$ks]) + '}') }
            foreach ($k in $kf, $ks, $kd) { $st.Remove($k) }
          }
        }
      }
      # 配置里已去掉的目标：结束它还没结束的中断，否则会永远停在「中断中」/ targets removed from the config: close their open outage
      $live = @($ct); if ($it.Count) { $live += 'internet' }
      $gone = @($st.Keys | Where-Object { $_ -cmatch '^net_(.+)_[fsd]$' -and ($_ -creplace '^net_(.+)_[fsd]$', '$1') -notin $live })
      foreach ($k in $gone) {
        $nm = $k -creplace '^net_(.+)_[fsd]$', '$1'
        if ($k.EndsWith('_d') -and $st[$k] -eq '1') {
          Ev $now $(if ($nm -eq 'internet') { 'net_up' } else { 'target_up' }) $nm 'info' "$nm removed from the configuration" ('{"started":' + [int64]$st["net_${nm}_s"] + ',"duration_s":' + [math]::Max(0, $now - [int64]$st["net_${nm}_s"]) + ',"removed":true}')
        }
      }
      foreach ($k in $gone) { $st.Remove($k) }
      $st['last_net'] = "$now"
    } catch { [void]$errs.Add("net: $($_.Exception.Message)") }
  }

  # ---- 每天清理一次 / daily pruning: 400 天（sys.tsv 14 天）；重写文件并保留头部 / header kept ----
  if (($now - [int64]$st['last_clean']) -ge 86400) {
    try {
      foreach ($pf in @(@('traffic.tsv', 400), @('sys-hour.tsv', 400), @('events.tsv', 400), @('sys.tsv', 14))) {
        $p = Join-Path $dData $pf[0]; $cut = $now - $pf[1] * 86400; $sb = New-Object Text.StringBuilder; $drop = 0
        foreach ($l in (Lines $p)) { $ts = [int64]0; if ($l[0] -ne '#' -and [int64]::TryParse(($l -split "`t")[0], [ref]$ts) -and $ts -lt $cut) { $drop++ } else { [void]$sb.Append("$l`n") } }
        if ($drop) { Wr $p $sb.ToString() }
      }
      $st['last_clean'] = "$now"
    } catch { [void]$errs.Add("clean: $($_.Exception.Message)") }
  }
  $st['last_wake'] = "$now"
  SaveKV $fSt $st
  $fe = Join-Path $dRun 'error.log'
  if ($errs.Count) { Wr $fe ("$now`n" + ($errs -join "`n") + "`n") } elseif ([IO.File]::Exists($fe)) { [IO.File]::Delete($fe) }
} catch {
  try { Wr (Join-Path $dRun 'error.log') ("fatal: $($_.Exception.Message)`n") } catch {}
  exit 1
} finally { if ($lock) { $lock.Close() } }
