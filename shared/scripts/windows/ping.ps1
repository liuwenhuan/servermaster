# ServerMaster ping v1 (Windows) — UNVERIFIED: no Windows machine was available when this was written.
# The core prepends variable assignments before running this body via -EncodedCommand:  $TARGET = '1.2.3.4'; $COUNT = 10
# Runs `ping -n COUNT` (1..50; Windows ping sends one a second, so the core asks for 3) and hands the last lines of its output
# to the core (tool "ping"), which parses it in
# English and Chinese.
$ErrorActionPreference = 'SilentlyContinue'
function J([string]$s) { ($s -replace '\\', '\\' -replace '"', '\"' -replace "`t", '\t' -replace "`r", '' -replace "`n", '\n') -replace '[\x00-\x08\x0b\x0c\x0e-\x1f]', '' }
if (-not $TARGET -or $TARGET -notmatch '^[A-Za-z0-9.:_-]+$') {
  Write-Output ('__VPSM__{"v":1,"kind":"ping","tool":"error","target":"","raw":""}'); exit 0
}
if (-not $COUNT -or $COUNT -lt 1) { $COUNT = 10 }
if ($COUNT -gt 50) { $COUNT = 50 }
$raw = (& ping -n $COUNT -w 2000 $TARGET 2>&1 | Select-Object -Last 4 | Out-String).Trim()
Write-Output ('__VPSM__{{"v":1,"kind":"ping","tool":"ping","target":"{0}","raw":"{1}"}}' -f (J $TARGET), (J $raw))
