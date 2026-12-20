#!/usr/bin/env bash
# Downloads the installers of a GitHub release into website/download/ under the names the download page expects.
# usage: website/tools/fetch-release.sh [tag]      (default: the tag of config/downloads.json, e.g. v0.5.1)
# needs the GitHub CLI (gh) logged in; the repository may be private.
set -euo pipefail
here="$(cd "$(dirname "$0")/.." && pwd)"
ver="$(python3 -c "import json,sys;print(json.load(open('$here/config/downloads.json'))['version'])")"
tag="${1:-v$ver}"
dest="$here/download"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
gh release download "$tag" --repo liuwenhuan/servermaster --dir "$tmp" \
  --pattern '*.exe' --pattern '*.deb' --pattern '*.rpm' --pattern '*.dmg' --pattern '*.AppImage' --pattern '*.apk' || true
# (the dmg of v0.5.1 and older is one universal image named servermaster-<version>.dmg: it is not picked up here)
mv_ () { # source-glob target-name
  local f; f="$(ls $tmp/$1 2>/dev/null | head -n1 || true)"
  if [ -n "$f" ]; then mv "$f" "$dest/$2"; echo "ok   $2"; else echo "miss $2"; fi
}
files() { python3 -c "import json;print(json.load(open('$here/config/downloads.json'))['files']['$1'])"; }
mv_ 'servermaster-setup-*-amd64.exe' "$(files win-x64)"
mv_ '*.deb' "$(files deb)"
mv_ '*.rpm' "$(files rpm)"
mv_ '*.AppImage' "$(files appimage)"
mv_ '*.apk' "$(files android)"
mv_ '*-arm64.dmg' "$(files mac-arm)"
mv_ '*-amd64.dmg' "$(files mac-x64)"
python3 "$here/tools/build.py" >/dev/null && echo "SHA256SUMS updated"
