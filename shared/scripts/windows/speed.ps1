# ServerMaster speed v1 (Windows) — UNVERIFIED: no Windows machine was available when this was written.
# The core prepends:  $URL = 'http://...'; $SECS = 10; $MAX_MB = 100
# Streams the download with .NET HttpWebRequest into a counter (nothing is written to disk), prints one
# __VPSM_PROG__{"t":1,"mbps":x} line per second and a final __VPSM__ speed result like speed.sh.
$ErrorActionPreference = 'Stop'
function J([string]$s) { ($s -replace '\\', '\\' -replace '"', '\"') }
function Fail([string]$m) { Write-Output ('__VPSM__{{"v":1,"kind":"speed","url":"{0}","error":"{1}"}}' -f (J $URL), (J $m)); exit 0 }
if ($URL -notmatch '^https?://') { Fail 'only http(s) urls are allowed' }
if (-not $SECS) { $SECS = 10 }; if (-not $MAX_MB) { $MAX_MB = 100 }
try {
  $req = [System.Net.HttpWebRequest]::Create($URL); $req.Timeout = 8000; $req.AllowAutoRedirect = $true
  $resp = $req.GetResponse(); $st = $resp.GetResponseStream()
} catch { Fail ('download failed: ' + $_.Exception.Message) }
$buf = New-Object byte[] 65536
$sw = [Diagnostics.Stopwatch]::StartNew()
$total = 0L; $prev = 0L; $t = 0; $samples = @(); $limit = [int64]$MAX_MB * 1000000
$st.ReadTimeout = 3000
try {
  while ($t -lt $SECS -and $total -lt $limit) {
    $n = $st.Read($buf, 0, $buf.Length)
    if ($n -le 0) { break }
    $total += $n
    if ($sw.Elapsed.TotalSeconds -ge ($t + 1)) {
      $t++; $mbps = [math]::Round(($total - $prev) * 8 / 1000000, 1); $prev = $total
      $samples += $mbps.ToString([Globalization.CultureInfo]::InvariantCulture)
      Write-Output ('__VPSM_PROG__{{"t":{0},"mbps":{1}}}' -f $t, $samples[-1])
    }
  }
} catch { if ($total -le 0) { Fail ('download failed: ' + $_.Exception.Message) } }
$resp.Close()
if ($total -le 0) { Fail 'download failed' }
if ($t -lt 1) { $t = 1 }
$mbpsAll = [math]::Round($total * 8 / 1000000 / $t, 1).ToString([Globalization.CultureInfo]::InvariantCulture)
Write-Output ('__VPSM__{{"v":1,"kind":"speed","url":"{0}","bytes":{1},"seconds":{2},"mbps":{3},"samples":[{4}]}}' -f (J $URL), $total, $t, $mbpsAll, ($samples -join ','))
