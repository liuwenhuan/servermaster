#!/usr/bin/env bash
# Makes ServerMaster-<version>-x86_64.AppImage from the Linux build of "mygo build" (the folder with the executable,
# libghostty-vt.so, the icon and the .desktop file).
#
#   scripts/appimage.sh [build-dir] [out-dir]
#   defaults:           build/linux-amd64   build
#
# It downloads appimagetool (pinned version, checked against APPIMAGETOOL_SHA256 when that is set) into a temporary
# folder and runs it with --appimage-extract-and-run, so no FUSE is needed. The AppImage needs the same system
# libraries as the deb package (libsecret for the keychain, libayatana-appindicator3 for the tray icon) on the computer
# that runs it. AppImages cannot update themselves: download the next one.
set -euo pipefail
cd "$(dirname "$0")/.."
src="${1:-build/linux-amd64}"
out="${2:-build}"
tool_ver="1.9.0"
version="$(python3 -c "import json;print(json.load(open('mygo.json'))['version'])")"
[ -x "$src/servermaster" ] || { echo "no $src/servermaster: run 'go tool mygo build -platform linux/amd64' first" >&2; exit 1; }

work="$(mktemp -d)"; trap 'rm -rf "$work"' EXIT
app="$work/ServerMaster.AppDir"
mkdir -p "$app/usr/bin" "$out"
cp "$src/servermaster" "$app/usr/bin/"
cp "$src"/libghostty-vt.so "$app/usr/bin/" 2>/dev/null || true
icon="$src/servermaster-256x256.png"; [ -f "$icon" ] || icon="$src/servermaster.png"
cp "$icon" "$app/servermaster.png"
cp "$icon" "$app/.DirIcon"
cp "$src/servermaster.desktop" "$app/servermaster.desktop"
grep -q '^Version=' "$app/servermaster.desktop" || sed -i '/^Type=/a Version=1.0' "$app/servermaster.desktop"
cat > "$app/AppRun" <<'RUN'
#!/bin/sh
HERE="$(dirname "$(readlink -f "$0")")"
export LD_LIBRARY_PATH="$HERE/usr/bin${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
exec "$HERE/usr/bin/servermaster" "$@"
RUN
chmod +x "$app/AppRun" "$app/usr/bin/servermaster"

tool="$work/appimagetool"
curl -fsSL -o "$tool" "https://github.com/AppImage/appimagetool/releases/download/$tool_ver/appimagetool-x86_64.AppImage"
if [ -n "${APPIMAGETOOL_SHA256:-}" ]; then echo "$APPIMAGETOOL_SHA256  $tool" | sha256sum -c -; fi
chmod +x "$tool"
target="$out/ServerMaster-$version-x86_64.AppImage"
ARCH=x86_64 "$tool" --appimage-extract-and-run --no-appstream "$app" "$target"
chmod +x "$target"
echo "$target"
