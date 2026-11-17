# ServerMaster sysinfo v1 — static facts about a Windows host. Same JSON shape as sysinfo.sh.
# Status: not yet run on a real host (needs the Windows test VM).
$ErrorActionPreference = 'SilentlyContinue'
$os = Get-CimInstance Win32_OperatingSystem
$cs = Get-CimInstance Win32_ComputerSystem
$cpu = Get-CimInstance Win32_Processor | Select-Object -First 1
$tools = @('curl.exe', 'winget', 'iperf3', 'nexttrace', 'speedtest') | Where-Object { Get-Command $_ -ErrorAction SilentlyContinue }
$virt = if ($cs.Model -match 'Virtual|VMware|KVM|QEMU|HVM|Xen') { 'vm' } else { 'none' }
# Host agent status: only the meta file is checked (no data is read). Contract section 5.
$pd = $env:ProgramData; if (-not $pd) { $pd = 'C:\ProgramData' }
$dData = if ($env:VPSM_DATA) { $env:VPSM_DATA } else { Join-Path $pd 'VPSMaster\data' }
$agent = [ordered]@{ installed = $false }
$mf = Join-Path $dData 'meta'
if (Test-Path -LiteralPath $mf) {
  $mv = @{}
  foreach ($l in (Get-Content -LiteralPath $mf -Encoding UTF8)) { if ($l -match '^([a-z_]+)=(.*)$') { $mv[$Matches[1]] = $Matches[2].Trim() } }
  if ($mv['install_id']) { $agent = [ordered]@{ installed = $true; version = [int]$mv['version']; fmt = [int]$mv['fmt'] } }
}
$r = [ordered]@{
  v = 1; kind = 'sysinfo'
  os = [ordered]@{ family = 'windows'; id = 'windows'; id_like = ''; version = $os.Version; name = $os.Caption.Trim() }
  kernel = $os.BuildNumber
  arch = $env:PROCESSOR_ARCHITECTURE
  hostname = $env:COMPUTERNAME
  cpu = [ordered]@{ model = $cpu.Name.Trim(); count = [int]$cs.NumberOfLogicalProcessors }
  mem_total = [int64]$cs.TotalPhysicalMemory
  virt = $virt
  pkg = $(if (Get-Command winget -ErrorAction SilentlyContinue) { 'winget' } else { '' })
  init = 'windows'
  tools = @($tools)
  agent = $agent
}
'__VPSM__' + ($r | ConvertTo-Json -Compress -Depth 4)
