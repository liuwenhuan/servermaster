#!/bin/sh
# ServerMaster speed v1 — download bandwidth of this host, measured against one URL.
# Run as: sh -s -- URL [SECONDS=10] [MAX_MB=100]   (script on stdin)
# Downloads into a mktemp -d directory with curl (or wget), samples the file size once per second,
# prints one progress line per second:  __VPSM_PROG__{"t":1,"mbps":412.3}
# and finally one result line:           __VPSM__{"v":1,"kind":"speed","url":...,"bytes":N,"seconds":S,"mbps":M,"samples":[...]}
# mbps is megabits per second (1e6 bits). Stops at SECONDS or MAX_MB, whichever comes first.
# Cancelling kills the process group; the trap removes the temp directory and the downloader.
LC_ALL=C
export LC_ALL

esc() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'; }

URL=$1
SECS=${2:-10}
MAXMB=${3:-100}
case "$SECS" in ''|*[!0-9]*) SECS=10 ;; esac
case "$MAXMB" in ''|*[!0-9]*) MAXMB=100 ;; esac
[ "$SECS" -ge 1 ] || SECS=1
[ "$MAXMB" -ge 1 ] || MAXMB=1

fail() {
  printf '__VPSM__{"v":1,"kind":"speed","url":"%s","error":"%s"}\n' "$(esc "$URL")" "$(esc "$1")"
  exit 0
}

[ -n "$URL" ] || fail "no url"
case "$URL" in http://*|https://*) ;; *) fail "only http(s) urls are allowed" ;; esac

if command -v curl >/dev/null 2>&1; then
  tool=curl
elif command -v wget >/dev/null 2>&1; then
  tool=wget
else
  fail "neither curl nor wget is installed"
fi

dir=$(mktemp -d 2>/dev/null) || fail "mktemp failed"
pid=
cleanup() {
  [ -n "$pid" ] && kill "$pid" 2>/dev/null
  rm -rf "$dir"
}
trap 'cleanup' EXIT
trap 'cleanup; exit 143' TERM INT HUP

file=$dir/payload
limit=$((MAXMB * 1000000))
case "$tool" in
  curl) curl -sSfL --connect-timeout 8 --max-time $((SECS + 5)) -o "$file" "$URL" 2>"$dir/err" & ;;
  wget) wget -q -T 8 -O "$file" "$URL" 2>"$dir/err" & ;;
esac
pid=$!

size() { [ -f "$file" ] && wc -c <"$file" | tr -d ' ' || echo 0; }

t=0
fin=0
prev=0
samples=
bytes=0
while [ "$t" -lt "$SECS" ]; do
  sleep 1
  t=$((t + 1))
  cur=$(size)
  [ -n "$cur" ] || cur=0
  mbps=$(awk -v d=$((cur - prev)) 'BEGIN{printf "%.1f", d * 8 / 1000000}')
  printf '__VPSM_PROG__{"t":%s,"mbps":%s}\n' "$t" "$mbps"
  samples="${samples:+$samples,}$mbps"
  prev=$cur
  bytes=$cur
  if [ "$cur" -ge "$limit" ]; then break; fi
  kill -0 "$pid" 2>/dev/null || { fin=1; break; }
done

kill "$pid" 2>/dev/null
wait "$pid" 2>/dev/null
pid=
bytes=$(size)
[ -n "$bytes" ] || bytes=0
if [ "$bytes" -le 0 ]; then
  msg=$(head -c 200 "$dir/err" 2>/dev/null | tr '\n' ' ')
  fail "download failed${msg:+: $msg}"
fi

# a download that ended by itself after less than 1 MB is an error/placeholder page, not a test file
if [ "$fin" = 1 ] && [ "$bytes" -lt 1000000 ]; then
  fail "the url returned only $bytes bytes, it is not a large test file"
fi

total=$(awk -v b="$bytes" -v s="$t" 'BEGIN{printf "%.1f", b * 8 / 1000000 / (s > 0 ? s : 1)}')
printf '__VPSM__{"v":1,"kind":"speed","url":"%s","bytes":%s,"seconds":%s,"mbps":%s,"samples":[%s]}\n' \
  "$(esc "$URL")" "$bytes" "$t" "$total" "$samples"
