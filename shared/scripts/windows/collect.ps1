# ServerMaster collect v1 — one stateless sample of a Windows host (PowerShell 5.1+).
# Sent with -EncodedCommand; prints one line: __VPSM__ followed by compact JSON, same shape as collect.sh.
# Status: written against the documented CIM classes, not yet run on a real host (needs the Windows test VM).
$ErrorActionPreference = 'SilentlyContinue'
$os = Get-CimInstance Win32_OperatingSystem
$boot = $os.LastBootUpTime
$now = Get-Date
# Processor time counters, in 100 ns units: idle = PercentIdleTime delta, total = wall-clock ticks taken right after the
# query (Timestamp_Sys100NS of the _Total instance advanced ~10x too fast between separate runs on Windows 11 26300,
# which made the CPU look 90% busy).
$cpuRaw = Get-CimInstance Win32_PerfRawData_PerfOS_Processor -Filter "Name='_Total'"
$ticks = [DateTime]::UtcNow.Ticks
$ncpu = (Get-CimInstance Win32_ComputerSystem).NumberOfLogicalProcessors
$disks = @(Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3' | ForEach-Object {
  [ordered]@{ mount = $_.DeviceID; fs = $_.FileSystem; size = [int64]$_.Size; used = [int64]($_.Size - $_.FreeSpace) }
})
$net = @(Get-NetAdapterStatistics | ForEach-Object {
  [ordered]@{ iface = $_.Name; rx = [int64]$_.ReceivedBytes; tx = [int64]$_.SentBytes }
})
$pf = Get-CimInstance Win32_PageFileUsage | Measure-Object -Property AllocatedBaseSize, CurrentUsage -Sum
$swapTotal = [int64](($pf | Where-Object Property -eq 'AllocatedBaseSize').Sum) * 1MB
$swapUsed = [int64](($pf | Where-Object Property -eq 'CurrentUsage').Sum) * 1MB
$queue = (Get-CimInstance Win32_PerfFormattedData_PerfOS_System).ProcessorQueueLength
$r = [ordered]@{
  v = 1; kind = 'collect'
  ts = [int64]([DateTimeOffset]$now).ToUnixTimeSeconds()
  boot_id = $boot.ToUniversalTime().ToString('yyyyMMddHHmmss')
  uptime = [int64]($now - $boot).TotalSeconds
  load = @([double]$queue, [double]$queue, [double]$queue)
  procs = (Get-Process).Count
  ncpu = [int]$ncpu
  cpu = [ordered]@{ total = [int64]$ticks * $ncpu; idle = [int64]$cpuRaw.PercentIdleTime * $ncpu; iowait = 0; steal = 0; unit = '100ns' }
  mem = [ordered]@{ total = [int64]$os.TotalVisibleMemorySize * 1KB; avail = [int64]$os.FreePhysicalMemory * 1KB; swap_total = $swapTotal; swap_free = $swapTotal - $swapUsed }
  disks = $disks
  net = $net
}
'__VPSM__' + ($r | ConvertTo-Json -Compress -Depth 5)
