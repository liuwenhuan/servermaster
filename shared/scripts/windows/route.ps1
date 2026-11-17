# ServerMaster route v1 (Windows) — UNVERIFIED: no Windows machine was available when this was written.
# The core prepends variable assignments before running this body via -EncodedCommand:  $TARGET = '1.2.3.4'; $ALLOW_DOWNLOAD = 0
# Runs `tracert -d` and hands the raw text to the core (tool "tracert"), which parses it. ALLOW_DOWNLOAD is ignored on Windows.
$ErrorActionPreference = 'SilentlyContinue'
function J([string]$s) { ($s -replace '\\', '\\' -replace '"', '\"' -replace "`t", '\t' -replace "`r", '' -replace "`n", '\n') -replace '[\x00-\x08\x0b\x0c\x0e-\x1f]', '' }
if (-not $TARGET -or $TARGET -notmatch '^[A-Za-z0-9.:_-]+$') {
  Write-Output ('__VPSM__{"v":1,"kind":"route","tool":"error","target":"","raw":""}'); exit 0
}
$raw = (& tracert -d -h 30 -w 1500 $TARGET 2>&1 | Out-String).Trim()
Write-Output ('__VPSM__{{"v":1,"kind":"route","tool":"tracert","target":"{0}","raw":"{1}"}}' -f (J $TARGET), (J $raw))
