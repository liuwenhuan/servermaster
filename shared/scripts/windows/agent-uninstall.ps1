# ServerMaster 主机监控服务 · 卸载 (Windows) · agent-uninstall.ps1
# ServerMaster host agent · uninstall (Windows)
# 由内置模板 agent-uninstall 通过 -EncodedCommand 运行；模板在本文件前面写入变量 $DELETE_DATA（true/false，默认 false）。
# Run by the built-in template "agent-uninstall" through -EncodedCommand; the template prepends $DELETE_DATA (true/false, default false).
# 做什么 / What: 停用并删除两个计划任务和脚本；$DELETE_DATA 为 true 时连数据目录和配置一起删，否则保留数据和配置（meta 会删除，重装会得到新的 install_id）。
#               Stops and removes both scheduled tasks and the scripts; with $DELETE_DATA the data folder and config go too, otherwise they are kept (meta is removed, so a reinstall gets a new install_id).
# 需要管理员 / Needs an administrator (elevated) session.
$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'
function Js($s) { $o = New-Object Text.StringBuilder; foreach ($c in "$s".ToCharArray()) { $n = [int]$c; if ($n -eq 34) { [void]$o.Append('\"') } elseif ($n -eq 92) { [void]$o.Append('\\') } elseif ($n -lt 32 -or $n -gt 126) { [void]$o.Append('\u' + $n.ToString('x4')) } else { [void]$o.Append($c) } }; '"' + $o.ToString() + '"' }
function Done($ok, $err, $pairs, $log) {
  $b = @()
  if ($pairs) { $b += '{"kind":"kv","title":"主机监控服务 / Host agent","pairs":[' + (($pairs | ForEach-Object { '[' + (Js $_[0]) + ',' + (Js $_[1]) + ']' }) -join ',') + ']}' }
  if ($log) { $b += '{"kind":"log","title":"日志 / Log","text":' + (Js $log) + '}' }
  if ($ok) { Write-Output ('__VPSM_RESULT__{"ok":true,"title":"主机监控服务 / Host agent","summary":' + (Js $err) + ',"blocks":[' + ($b -join ',') + ']}'); exit 0 }
  Write-Output ('__VPSM_RESULT__{"ok":false,"title":"主机监控服务 / Host agent","error":' + (Js $err) + ',"blocks":[' + ($b -join ',') + ']}'); exit 1
}
try {
  $pr = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
  if (-not $pr.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { Done $false '需要管理员账户登录（并以管理员权限运行）/ An administrator account is required (elevated session).' $null '' }
  $del = "$DELETE_DATA" -match '^(?i:true|1|\$true)$'
  $root = Join-Path $env:ProgramData 'VPSMaster'; $dData = Join-Path $root 'data'; $dRun = Join-Path $root 'run'
  foreach ($n in 'VPSMaster Agent', 'VPSMaster Agent Route') {
    Stop-ScheduledTask -TaskName $n -ErrorAction SilentlyContinue
    Unregister-ScheduledTask -TaskName $n -Confirm:$false -ErrorAction SilentlyContinue
  }
  Start-Sleep -Milliseconds 800
  if ($del) {
    if (Test-Path -LiteralPath $root) { Remove-Item -LiteralPath $root -Recurse -Force }
  } else {
    # 保留数据：把正在累计的这一小时流量写进 traffic.tsv，免得丢 / keeping data: flush the hour in progress to traffic.tsv first
    try {
      $fc = Join-Path $dRun 'traffic.cur'; $fs = Join-Path $dRun 'state'; $h = ''
      if ([IO.File]::Exists($fs)) { foreach ($l in [IO.File]::ReadAllLines($fs)) { if ($l -match '^cur_h=(\d+)$') { $h = $Matches[1] } } }
      if ($h -and [IO.File]::Exists($fc)) {
        $sb = New-Object Text.StringBuilder
        foreach ($l in [IO.File]::ReadAllLines($fc)) { $q = $l -split "`t"; if ($q.Count -ge 3) { [void]$sb.Append("$h`t$($q[0])`t$($q[1])`t$($q[2])`n") } }
        if ($sb.Length) { [IO.File]::AppendAllText((Join-Path $dData 'traffic.tsv'), $sb.ToString(), (New-Object Text.UTF8Encoding $false)) }
      }
    } catch {}
    foreach ($f in 'agent.ps1', 'agent-route.ps1') { Remove-Item -LiteralPath (Join-Path $root $f) -Force -ErrorAction SilentlyContinue }
    Remove-Item -LiteralPath (Join-Path $dData 'meta') -Force -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $dRun) { Remove-Item -LiteralPath $dRun -Recurse -Force -ErrorAction SilentlyContinue }
  }
  $left = if ($del) { '已全部删除 / everything removed' } else { "已保留数据和配置 / data and config kept: $root" }
  Done $true '已卸载 / uninstalled' @(@('计划任务 / Scheduled tasks', '已删除 / removed'), @('脚本 / Scripts', '已删除 / removed'), @('数据 / Data', $left)) ''
} catch {
  Done $false ('卸载失败 / Uninstall failed: ' + $_.Exception.Message) $null ($_ | Out-String)
}
