# ServerMaster bench v1 (Windows). Checked on Windows 11 26300 / PowerShell 5.1; file streams use typed enums because string
# arguments make the FileStream constructor ambiguous.
# The core prepends:  $CPU_MB = 256; $DISK_MB = 256
# Simplified: SHA256 over a zero buffer (single thread / one runspace job per core), sequential file write+read in %TEMP%,
# 4K synchronous writes, memory copy. Same result keys as bench.sh (MB = 1e6 bytes). Steps that fail are null.
$ErrorActionPreference = 'SilentlyContinue'
if (-not $CPU_MB) { $CPU_MB = 256 }; if (-not $DISK_MB) { $DISK_MB = 256 }
$inv = [Globalization.CultureInfo]::InvariantCulture
function N($v) { if ($v -eq $null) { 'null' } else { ([double]$v).ToString('0.0', $inv) } }
function Stage([string]$s) { Write-Output ('__VPSM_PROG__{{"stage":"{0}"}}' -f $s) }
$ncpu = [Environment]::ProcessorCount
$hashBlock = {
  param($mb)
  $sha = [Security.Cryptography.SHA256]::Create(); $buf = New-Object byte[] 1048576
  $t0 = [DateTime]::UtcNow.Ticks
  for ($i = 0; $i -lt $mb; $i++) { [void]$sha.ComputeHash($buf) }
  @($t0, [DateTime]::UtcNow.Ticks)   # the job times itself: starting a PowerShell job takes seconds and is not CPU work
}
Stage 'cpu_single'
$t = & $hashBlock $CPU_MB; $cpu1 = $CPU_MB * 1.048576 / (($t[1] - $t[0]) / 1e7)
Stage 'cpu_multi'
$jobs = 1..$ncpu | ForEach-Object { Start-Job -ScriptBlock $hashBlock -ArgumentList $CPU_MB }
$jobs | Wait-Job | Out-Null
$ts = @($jobs | Receive-Job | ForEach-Object { [double]$_ }); $jobs | Remove-Job
# the window runs from the first job's start to the last job's end, so jobs that started late count against the score
$cpuN = if ($ts.Count -ge 2 * $ncpu) { $CPU_MB * $ncpu * 1.048576 / ((($ts | Measure-Object -Maximum).Maximum - ($ts | Measure-Object -Minimum).Minimum) / 1e7) } else { $null }
$dir = Join-Path $env:TEMP ('vpsm-bench-' + [guid]::NewGuid().ToString('N')); New-Item -ItemType Directory -Path $dir | Out-Null
$dw = $null; $dr = $null; $d4 = $null; $d4i = $null
try {
  $buf = New-Object byte[] 1048576
  Stage 'disk_seq_write'
  $sw = [Diagnostics.Stopwatch]::StartNew()
  $fs = [IO.FileStream]::new("$dir\seq", [IO.FileMode]::Create, [IO.FileAccess]::Write, [IO.FileShare]::None, 1048576, [IO.FileOptions]::WriteThrough)
  for ($i = 0; $i -lt $DISK_MB; $i++) { $fs.Write($buf, 0, $buf.Length) }; $fs.Flush($true); $fs.Close()
  $dw = $DISK_MB * 1.048576 / $sw.Elapsed.TotalSeconds
  Stage 'disk_seq_read'
  $sw = [Diagnostics.Stopwatch]::StartNew()
  $fs = [IO.File]::OpenRead("$dir\seq"); while ($fs.Read($buf, 0, $buf.Length) -gt 0) {}; $fs.Close()
  $dr = $DISK_MB * 1.048576 / $sw.Elapsed.TotalSeconds
  Stage 'disk_4k'
  $b4 = New-Object byte[] 4096
  $sw = [Diagnostics.Stopwatch]::StartNew()
  $fs = [IO.FileStream]::new("$dir\4k", [IO.FileMode]::Create, [IO.FileAccess]::Write, [IO.FileShare]::None, 4096, [IO.FileOptions]::WriteThrough)
  for ($i = 0; $i -lt 1000; $i++) { $fs.Write($b4, 0, 4096); $fs.Flush($true) }; $fs.Close()
  $s = $sw.Elapsed.TotalSeconds; $d4 = 1000 * 4096 / 1000000 / $s; $d4i = [math]::Round(1000 / $s)
} finally { Remove-Item -Recurse -Force $dir }
Stage 'mem'
$src = New-Object byte[] 67108864; $dst = New-Object byte[] 67108864
$sw = [Diagnostics.Stopwatch]::StartNew(); for ($i = 0; $i -lt 32; $i++) { [Buffer]::BlockCopy($src, 0, $dst, 0, $src.Length) }
$mem = 32 * 67108864 / 1000000 / $sw.Elapsed.TotalSeconds
$i4 = if ($d4i -eq $null) { 'null' } else { [string]$d4i }
Write-Output ('__VPSM__{{"v":1,"kind":"bench","ncpu":{0},"cpu_algo":"sha256","cpu_single":{1},"cpu_multi":{2},"disk_path":"{3}","disk_seq_write_mbps":{4},"disk_seq_read_mbps":{5},"disk_4k_mbps":{6},"disk_4k_iops":{7},"mem_mbps":{8}}}' -f $ncpu, (N $cpu1), (N $cpuN), ($env:TEMP -replace '\\', '\\'), (N $dw), (N $dr), (N $d4), $i4, (N $mem))
