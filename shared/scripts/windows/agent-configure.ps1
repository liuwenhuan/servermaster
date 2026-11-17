# ServerMaster 主机监控服务 · 下发配置 (Windows) · agent-configure.ps1
# ServerMaster host agent · push configuration (Windows)
# 由内置模板 agent-configure 通过 -EncodedCommand 运行；模板在本文件前面写入变量 $AGENT_CONF（agent.conf 的内容，行之间用换行或 ; 分隔；空 = 默认配置）。
# Run by the built-in template "agent-configure" through -EncodedCommand; the template prepends $AGENT_CONF (lines separated by newline or ';'; empty = defaults).
# 做什么 / What: 只写 C:\ProgramData\VPSMaster\agent.conf；net_interval_s 变了就重新设置计划任务 "VPSMaster Agent" 的触发周期。其余频率下一次运行自动生效。
#               Writes agent.conf only; if net_interval_s changed, updates the trigger period of the scheduled task. Other intervals apply on the next run by themselves.
# 需要管理员 / Needs an administrator (elevated) session.
$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'
$u8 = New-Object Text.UTF8Encoding $false
function Js($s) { $o = New-Object Text.StringBuilder; foreach ($c in "$s".ToCharArray()) { $n = [int]$c; if ($n -eq 34) { [void]$o.Append('\"') } elseif ($n -eq 92) { [void]$o.Append('\\') } elseif ($n -lt 32 -or $n -gt 126) { [void]$o.Append('\u' + $n.ToString('x4')) } else { [void]$o.Append($c) } }; '"' + $o.ToString() + '"' }
function Done($ok, $err, $pairs, $log) {
  $b = @()
  if ($pairs) { $b += '{"kind":"kv","title":"主机监控服务 / Host agent","pairs":[' + (($pairs | ForEach-Object { '[' + (Js $_[0]) + ',' + (Js $_[1]) + ']' }) -join ',') + ']}' }
  if ($log) { $b += '{"kind":"log","title":"日志 / Log","text":' + (Js $log) + '}' }
  if ($ok) { Write-Output ('__VPSM_RESULT__{"ok":true,"title":"主机监控服务 / Host agent","summary":' + (Js $err) + ',"blocks":[' + ($b -join ',') + ']}'); exit 0 }
  Write-Output ('__VPSM_RESULT__{"ok":false,"title":"主机监控服务 / Host agent","error":' + (Js $err) + ',"blocks":[' + ($b -join ',') + ']}'); exit 1
}
$Keys = 'internet_targets', 'custom_targets', 'route_targets', 'net_interval_s', 'sys_interval_s', 'route_interval_min', 'th_cpu', 'th_mem', 'th_disk', 'th_load', 'th_minutes'
function NormConf($txt) {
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
try {
  $pr = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
  if (-not $pr.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { Done $false '需要管理员账户登录（并以管理员权限运行）/ An administrator account is required (elevated session).' $null '' }
  $root = Join-Path $env:ProgramData 'VPSMaster'; $fConf = Join-Path $root 'agent.conf'
  if (-not [IO.File]::Exists((Join-Path $root 'data\meta'))) { Done $false '主机监控服务还没有安装 / The host agent is not installed' $null '' }
  $lines = NormConf $AGENT_CONF
  if ("$AGENT_CONF".Trim() -ne '' -and -not $lines.Count) { Done $false '配置里没有可用的行 / The configuration has no valid lines' $null '' }
  if (-not $lines.Count) { $lines = $DefConf }
  $txt = "# ServerMaster 主机监控服务 · agent.conf · 由 ServerMaster 应用下发 / written by the ServerMaster app`n" +
  "# 每行 键=值；脚本逐行解析，只认下面这些键，值只允许字母数字和 . : _ - 空格，不会被当作命令执行。`n" +
  "# One key=value per line; the scripts parse it line by line, accept only these keys and the characters [A-Za-z0-9.:_ -], and never execute it.`n" +
  (($lines | ForEach-Object { $_ }) -join "`n") + "`n"
  [IO.File]::WriteAllText($fConf, $txt, $u8)
  $net = 120
  foreach ($l in $lines) { if ($l -cmatch '^net_interval_s=(60|120|300)$') { $net = [int]$Matches[1] } }
  $want = "PT$([int]($net / 60))M"; $changed = '未变 / unchanged'
  $t = Get-ScheduledTask -TaskName 'VPSMaster Agent' -ErrorAction Stop
  if ($t.Triggers[0].Repetition.Interval -ne $want) {
    $t.Triggers[0].Repetition.Interval = $want
    Set-ScheduledTask -InputObject $t | Out-Null
    $changed = "已改为每 $([int]($net / 60)) 分钟 / now every $([int]($net / 60)) min"
  }
  Done $true '配置已写入 / configuration written' @(@('配置文件 / Config file', $fConf), @('联网检查间隔 / Connectivity interval', "$net s"), @('计划任务触发周期 / Task trigger', $changed)) ''
} catch {
  Done $false ('下发配置失败 / Configure failed: ' + $_.Exception.Message) $null ($_ | Out-String)
}
