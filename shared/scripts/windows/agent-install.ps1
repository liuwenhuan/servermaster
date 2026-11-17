# ServerMaster 主机监控服务 · 安装/升级 (Windows) · agent-install.ps1
# ServerMaster host agent · install / upgrade (Windows)
# 由内置模板 agent-install 通过 -EncodedCommand 运行；模板在本文件前面写入变量 $AGENT_CONF（agent.conf 的内容，行之间用换行或 ; 分隔，可为空）。
# Run by the built-in template "agent-install" through -EncodedCommand; the template prepends $AGENT_CONF (agent.conf text; lines separated by newline or ';'; may be empty).
# 做什么 / What: 写入 C:\ProgramData\VPSMaster\{agent.ps1,agent-route.ps1,agent.conf}，注册计划任务 "VPSMaster Agent"（默认每 120 秒）和 "VPSMaster Agent Route"（每 10 分钟醒一次），
#               立刻跑一次自检；已安装则升级并保留数据。 / writes the scripts and config, registers the two scheduled tasks, runs a self-test; an existing install is upgraded and its data kept.
# 需要管理员 / Needs an administrator (elevated) session. 不尝试绕过 UAC / It never tries to bypass UAC.
$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'
$B64_AGENT = '{{@gzb64 scripts/windows/agent.ps1}}'
$B64_ROUTE = '{{@gzb64 scripts/windows/agent-route.ps1}}'
$u8 = New-Object Text.UTF8Encoding $false
$u8b = New-Object Text.UTF8Encoding $true
$inv = [Globalization.CultureInfo]::InvariantCulture
function Js($s) { $o = New-Object Text.StringBuilder; foreach ($c in "$s".ToCharArray()) { $n = [int]$c; if ($n -eq 34) { [void]$o.Append('\"') } elseif ($n -eq 92) { [void]$o.Append('\\') } elseif ($n -lt 32 -or $n -gt 126) { [void]$o.Append('\u' + $n.ToString('x4')) } else { [void]$o.Append($c) } }; '"' + $o.ToString() + '"' }
function Done($ok, $err, $pairs, $log) {
  $b = @()
  if ($pairs) { $b += '{"kind":"kv","title":"主机监控服务 / Host agent","pairs":[' + (($pairs | ForEach-Object { '[' + (Js $_[0]) + ',' + (Js $_[1]) + ']' }) -join ',') + ']}' }
  if ($log) { $b += '{"kind":"log","title":"日志 / Log","text":' + (Js $log) + '}' }
  if ($ok) { Write-Output ('__VPSM_RESULT__{"ok":true,"title":"主机监控服务 / Host agent","summary":' + (Js $err) + ',"blocks":[' + ($b -join ',') + ']}'); exit 0 }
  Write-Output ('__VPSM_RESULT__{"ok":false,"title":"主机监控服务 / Host agent","error":' + (Js $err) + ',"blocks":[' + ($b -join ',') + ']}'); exit 1
}
function Unz($b64) { $ms = New-Object IO.MemoryStream(, [Convert]::FromBase64String($b64)); $gz = New-Object IO.Compression.GZipStream($ms, [IO.Compression.CompressionMode]::Decompress); $sr = New-Object IO.StreamReader($gz, $u8); $t = $sr.ReadToEnd(); $sr.Close(); $t -replace "`r`n", "`n" }
$Keys = 'internet_targets', 'custom_targets', 'route_targets', 'net_interval_s', 'sys_interval_s', 'route_interval_min', 'th_cpu', 'th_mem', 'th_disk', 'th_load', 'th_minutes'
function NormConf($txt) {   # 逐行、白名单键、值字符过滤；不执行任何内容 / line by line, whitelisted keys, filtered values; nothing is executed
  $o = @()
  foreach ($l in ("$txt" -split '[;\r\n]')) {
    $l = $l.Trim()
    if ($l -cmatch '^([a-z_]+)=([A-Za-z0-9.:_ -]*)$' -and $Keys -ccontains $Matches[1]) {
      if ($Matches[1] -eq 'net_interval_s' -and $Matches[2] -notin '60', '120', '300') { continue }
      $o += $l
    }
  }
  , $o
}
$DefConf = 'internet_targets=1.1.1.1 8.8.8.8 223.5.5.5', 'custom_targets=', 'route_targets=1.1.1.1 223.5.5.5', 'net_interval_s=120', 'sys_interval_s=300', 'route_interval_min=720', 'th_cpu=85', 'th_mem=90', 'th_disk=90', 'th_load=2', 'th_minutes=5'
function ConfText($lines) {
  "# ServerMaster 主机监控服务 · agent.conf · 由 ServerMaster 应用下发 / written by the ServerMaster app`n" +
  "# 每行 键=值；脚本逐行解析，只认下面这些键，值只允许字母数字和 . : _ - 空格，不会被当作命令执行。`n" +
  "# One key=value per line; the scripts parse it line by line, accept only these keys and the characters [A-Za-z0-9.:_ -], and never execute it.`n" +
  "# 改了之后下一次计划任务运行时生效（net_interval_s 要由 ServerMaster 的「配置」重新注册任务）/ changes apply on the next run (net_interval_s needs the app's configure step to re-register the task)`n" +
  (($lines | ForEach-Object { $_ }) -join "`n") + "`n"
}
function TaskXml($desc, $script, $min, $lim) {
  $d = [Security.SecurityElement]::Escape($desc)
  $ps = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
  $a = [Security.SecurityElement]::Escape("-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$script`"")
  $sb = (Get-Date).AddMinutes(1).ToString('yyyy-MM-ddTHH:mm:ss', $inv)
  "<Task version=`"1.2`" xmlns=`"http://schemas.microsoft.com/windows/2004/02/mit/task`"><RegistrationInfo><Author>ServerMaster</Author><Description>$d</Description></RegistrationInfo>" +
  "<Triggers><TimeTrigger><Repetition><Interval>PT${min}M</Interval></Repetition><StartBoundary>$sb</StartBoundary><Enabled>true</Enabled></TimeTrigger></Triggers>" +
  "<Principals><Principal id=`"Author`"><UserId>S-1-5-18</UserId><RunLevel>HighestAvailable</RunLevel></Principal></Principals>" +
  "<Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><AllowHardTerminate>true</AllowHardTerminate><StartWhenAvailable>true</StartWhenAvailable><RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable><IdleSettings><StopOnIdleEnd>false</StopOnIdleEnd><RestartOnIdle>false</RestartOnIdle></IdleSettings><AllowStartOnDemand>true</AllowStartOnDemand><Enabled>true</Enabled><Hidden>true</Hidden><WakeToRun>false</WakeToRun><ExecutionTimeLimit>PT${lim}M</ExecutionTimeLimit><Priority>7</Priority></Settings>" +
  "<Actions Context=`"Author`"><Exec><Command>$([Security.SecurityElement]::Escape($ps))</Command><Arguments>$a</Arguments></Exec></Actions></Task>"
}

try {
  $pr = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
  if (-not $pr.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { Done $false '需要管理员账户登录（并以管理员权限运行）/ An administrator account is required (elevated session). Log in with an account in the Administrators group.' $null '' }
  if ($PSVersionTable.PSVersion.Major -lt 5) { Done $false "需要 PowerShell 5.1 或更新 / PowerShell 5.1 or newer is required (found $($PSVersionTable.PSVersion))" $null '' }
  $root = Join-Path $env:ProgramData 'VPSMaster'; $dData = Join-Path $root 'data'; $dRun = Join-Path $root 'run'
  $fMeta = Join-Path $dData 'meta'; $fConf = Join-Path $root 'agent.conf'
  New-Item -ItemType Directory -Force -Path $root, $dData, $dRun | Out-Null
  # 目录权限：SYSTEM 和管理员可写，普通用户只读（SID 写法，与系统语言无关）/ ACL: SYSTEM + Administrators full, Users read-only (by SID, language independent)
  & icacls.exe $root /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-32-545:(OI)(CI)RX' | Out-Null
  if ($LASTEXITCODE -ne 0) { Done $false "设置目录权限失败 / icacls failed ($LASTEXITCODE)" $null '' }

  $old = @{}
  if ([IO.File]::Exists($fMeta)) { foreach ($l in [IO.File]::ReadAllLines($fMeta)) { $i = $l.IndexOf('='); if ($l[0] -ne '#' -and $i -gt 0) { $old[$l.Substring(0, $i)] = $l.Substring($i + 1).Trim() } } }
  $upgrade = [bool]$old['install_id']

  # 配置 / config
  $lines = NormConf $AGENT_CONF
  if ("$AGENT_CONF".Trim() -ne '' -and -not $lines.Count) { Done $false '配置里没有可用的行 / The configuration has no valid lines' $null '' }
  if ($lines.Count) { [IO.File]::WriteAllText($fConf, (ConfText $lines), $u8) }
  elseif (-not ($upgrade -and [IO.File]::Exists($fConf))) { [IO.File]::WriteAllText($fConf, (ConfText $DefConf), $u8) }
  $net = 120
  foreach ($l in [IO.File]::ReadAllLines($fConf)) { if ($l -cmatch '^net_interval_s=(60|120|300)$') { $net = [int]$Matches[1] } }

  # 先停掉在跑的任务再换脚本 / stop running tasks before replacing the scripts
  foreach ($n in 'VPSMaster Agent', 'VPSMaster Agent Route') { Stop-ScheduledTask -TaskName $n -ErrorAction SilentlyContinue }
  # 脚本：UTF-8 带 BOM（Windows PowerShell 5.1 才会按 UTF-8 读中文注释）/ scripts are UTF-8 with BOM so PowerShell 5.1 reads the comments correctly
  $fA = Join-Path $root 'agent.ps1'; $fR = Join-Path $root 'agent-route.ps1'
  [IO.File]::WriteAllText($fA, (Unz $B64_AGENT), $u8b); [IO.File]::WriteAllText($fR, (Unz $B64_ROUTE), $u8b)

  # meta：已安装则沿用 install_id 和 installed_at / meta: an upgrade keeps install_id and installed_at
  $now = [int64]([DateTime]::UtcNow - (New-Object DateTime 1970, 1, 1, 0, 0, 0, ([DateTimeKind]::Utc))).TotalSeconds
  if ($upgrade) { $iid = $old['install_id']; $ia = $old['installed_at'] } else { $b = New-Object byte[] 8; [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b); $iid = ($b | ForEach-Object { $_.ToString('x2') }) -join ''; $ia = "$now" }
  if (-not $ia) { $ia = "$now" }
  [IO.File]::WriteAllText($fMeta, "# ServerMaster 主机监控服务 · meta · 格式版本 2`n# ServerMaster host agent · meta · format v2`n# 为什么有它：记录安装的版本、安装时间和 install_id（卸载重装会换新的），供应用判断要不要重读缓存。`n# Why: the installed version, install time and install_id (a reinstall gets a new one) so the app knows when to rebuild its cache.`nfmt=2`nversion=2`ninstall_id=$iid`ninstalled_at=$ia`nscheduler=task`n", $u8)
  [IO.File]::WriteAllText((Join-Path $dRun 'agent_start'), '1', $u8)   # 让采集脚本写一条 agent_start 事件 / makes the collector log agent_start

  # 计划任务 / scheduled tasks
  $m1 = [int]($net / 60)
  $d1 = "ServerMaster 主机监控服务：每 $m1 分钟（间隔见 agent.conf 的 net_interval_s）记录流量、CPU/内存/磁盘和联网状态，写入 C:\ProgramData\VPSMaster\data，只记录、不修改系统、不监听端口。`nServerMaster host agent: every $m1 min (see net_interval_s in agent.conf) records traffic, CPU/memory/disk and internet status to C:\ProgramData\VPSMaster\data. It only records: it changes nothing and listens on no port."
  $d2 = "ServerMaster 主机监控服务（路由检查）：每 10 分钟醒一次，按 agent.conf 的 route_interval_min（默认 12 小时）用 tracert 检查到指定目标的路径，路径变化时记一条事件。`nServerMaster host agent (route check): wakes every 10 min and, per route_interval_min in agent.conf (default 12 h), traces the path to the configured targets and logs an event when it changes."
  Register-ScheduledTask -TaskName 'VPSMaster Agent' -Xml (TaskXml $d1 $fA $m1 1) -Force | Out-Null
  Register-ScheduledTask -TaskName 'VPSMaster Agent Route' -Xml (TaskXml $d2 $fR 10 3) -Force | Out-Null

  # 自检：立刻以计划任务（SYSTEM）运行一次，确认写入了第一条记录并能读回 / self-test: run the task now (as SYSTEM) and read the result back
  $t0 = $now; $okRun = $false; $fSt = Join-Path $dRun 'state'
  Start-ScheduledTask -TaskName 'VPSMaster Agent'
  for ($i = 0; $i -lt 45 -and -not $okRun; $i++) {
    Start-Sleep -Seconds 1
    if ([IO.File]::Exists($fSt)) { foreach ($l in [IO.File]::ReadAllLines($fSt)) { if ($l -match '^last_wake=(\d+)$' -and [int64]$Matches[1] -ge $t0) { $okRun = $true } } }
  }
  $res = (Get-ScheduledTaskInfo -TaskName 'VPSMaster Agent').LastTaskResult
  $fe = Join-Path $dRun 'error.log'; $errTxt = if ([IO.File]::Exists($fe)) { [IO.File]::ReadAllText($fe) } else { '' }
  $rows = 0; $fS = Join-Path $dData 'sys.tsv'
  if ([IO.File]::Exists($fS)) { $rows = @([IO.File]::ReadAllLines($fS) | Where-Object { $_ -and $_[0] -ne '#' }).Count }
  $first = ''
  if ($okRun) { foreach ($l in [IO.File]::ReadAllLines($fSt)) { if ($l -match '^last_wake=(\d+)$') { $first = ([DateTime]'1970-01-01Z').ToUniversalTime().AddSeconds([int64]$Matches[1]).ToString('yyyy-MM-dd HH:mm:ss', $inv) + ' UTC' } } }
  if (-not $okRun -or $rows -lt 1) { Done $false "自检失败：计划任务没有写出第一条记录 / Self-test failed: the scheduled task did not write a first sample (LastTaskResult=$res)" @(, @('数据目录 / Data folder', $dData)) $errTxt }
  $pairs = @(@('版本 / Version', '2'), @('模式 / Mode', $(if ($upgrade) { '升级（数据保留）/ upgraded, data kept' } else { '新安装 / fresh install' })), @('调度方式 / Scheduler', "Windows 计划任务 'VPSMaster Agent'（每 $m1 分钟）+ 'VPSMaster Agent Route'（每 10 分钟醒一次）"), @('数据目录 / Data folder', $dData), @('首次采样时间 / First sample', $first), @('自检 / Self-test', "通过 / passed: sys.tsv $rows 行 / rows, LastTaskResult=$res"), @('install_id', $iid))
  if ($errTxt) { $pairs += , @('警告 / Warning', ($errTxt -replace '\s+', ' ')) }
  Done $true $(if ($upgrade) { '已升级，自检通过 / upgraded, self-test passed' } else { '已安装，自检通过 / installed, self-test passed' }) $pairs ''
} catch {
  Done $false ("安装失败 / Install failed: " + $_.Exception.Message) $null ($_ | Out-String)
}
