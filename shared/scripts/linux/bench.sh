#!/bin/sh
# ServerMaster bench v1 — a small CPU / disk / memory benchmark using only POSIX tools, dd and a hash tool.
# Run as: sh -s -- [CPU_MB=256] [DISK_MB=256]   (script on stdin). Takes roughly 1-2 minutes on a slow disk,
# generating load on every core during the multi-core step.
#
#   cpu_single / cpu_multi   hash throughput in MB/s (sha256sum, else md5sum) over CPU_MB megabytes of zeros,
#                            on one process / on one process per core (total bytes / wall time)
#   disk_seq_write_mbps      dd bs=1M of DISK_MB megabytes with conv=fsync
#   disk_seq_read_mbps       dd bs=1M back; iflag=direct when the filesystem accepts it, else page cache
#   disk_4k_mbps, disk_4k_iops   1000 x 4K synchronous writes (oflag=dsync): the closest POSIX stand-in for 4K random
#   mem_mbps                 dd bs=1M from /dev/zero to /dev/null, 2048 blocks
# MB = 1e6 bytes. Progress: __VPSM_PROG__{"stage":"cpu_single"} before each step. Result: one __VPSM__ line,
# a step that cannot run (no space, no tool) is null. Everything lives in a mktemp -d directory removed on exit.
LC_ALL=C
export LC_ALL

CPU_MB=${1:-256}
DISK_MB=${2:-256}
case "$CPU_MB" in ''|*[!0-9]*) CPU_MB=256 ;; esac
case "$DISK_MB" in ''|*[!0-9]*) DISK_MB=256 ;; esac
[ "$CPU_MB" -ge 1 ] || CPU_MB=1
[ "$DISK_MB" -ge 1 ] || DISK_MB=1

# Clock in seconds. /proc/uptime only has 0.01 s resolution (a fast CPU hashes a small buffer in under 10 ms and the
# rate becomes "null"), so use the nanosecond clock where date supports %N (GNU; busybox prints the literal text).
# Some busybox builds accept %N but always print zeros, so require the nanoseconds to really vary.
ns=
for _ in 1 2 3; do ns="$ns $(date +%N 2>/dev/null)"; done
case "$ns" in
  *[!0-9\ ]*) now() { awk '{print $1}' /proc/uptime; } ;;
  *[1-9]*) now() { date +%s.%N; } ;;
  *) now() { awk '{print $1}' /proc/uptime; } ;;
esac
# rate MB SECONDS -> MB/s with one decimal ("null" when the time is zero)
rate() { awk -v m="$1" -v s="$2" 'BEGIN{ if (s > 0) printf "%.1f", m * 1.048576 / s; else printf "null" }'; }
elapsed() { awk -v a="$1" -v b="$2" 'BEGIN{printf "%.4f", b - a}'; }
stage() { printf '__VPSM_PROG__{"stage":"%s"}\n' "$1"; }

if command -v sha256sum >/dev/null 2>&1; then
  hash=sha256sum; algo=sha256
elif command -v md5sum >/dev/null 2>&1; then
  hash=md5sum; algo=md5
else
  hash=; algo=
fi

ncpu=$(grep -c '^processor' /proc/cpuinfo 2>/dev/null)
[ "${ncpu:-0}" -ge 1 ] 2>/dev/null || ncpu=1

# scratch directory on a disk-backed filesystem if possible (/tmp is often RAM)
dir=
for base in /var/tmp "$HOME" /tmp; do
  [ -d "$base" ] && [ -w "$base" ] || continue
  dir=$(mktemp -d "$base/vpsm-bench.XXXXXX" 2>/dev/null) && break
  dir=
done
cleanup() { [ -n "$dir" ] && rm -rf "$dir"; }
trap 'cleanup' EXIT
trap 'cleanup; exit 143' TERM INT HUP

hashrun() { dd if=/dev/zero bs=1M count="$CPU_MB" 2>/dev/null | $hash >/dev/null; }

# ---- cpu
cpu1=null; cpuN=null
if [ -n "$hash" ]; then
  stage cpu_single
  t0=$(now); hashrun; t1=$(now)
  cpu1=$(rate "$CPU_MB" "$(elapsed "$t0" "$t1")")
  stage cpu_multi
  t0=$(now)
  i=0
  while [ "$i" -lt "$ncpu" ]; do hashrun & i=$((i + 1)); done
  wait
  t1=$(now)
  cpuN=$(rate $((CPU_MB * ncpu)) "$(elapsed "$t0" "$t1")")
fi

# ---- disk
dw=null; dr=null; d4=null; d4i=null; where=
if [ -n "$dir" ]; then
  free=$(df -Pk "$dir" 2>/dev/null | awk 'NR==2{print int($4/1024)}')
  if [ "${free:-0}" -gt $((DISK_MB + 64)) ] 2>/dev/null; then
    where=$(df -P "$dir" 2>/dev/null | awk 'NR==2{print $6}')
    stage disk_seq_write
    t0=$(now)
    dd if=/dev/zero of="$dir/seq" bs=1M count="$DISK_MB" conv=fsync 2>/dev/null
    t1=$(now)
    dw=$(rate "$DISK_MB" "$(elapsed "$t0" "$t1")")
    stage disk_seq_read
    t0=$(now)
    dd if="$dir/seq" of=/dev/null bs=1M iflag=direct 2>/dev/null || dd if="$dir/seq" of=/dev/null bs=1M 2>/dev/null
    t1=$(now)
    dr=$(rate "$DISK_MB" "$(elapsed "$t0" "$t1")")
    rm -f "$dir/seq"
    stage disk_4k
    t0=$(now)
    dd if=/dev/zero of="$dir/4k" bs=4k count=1000 oflag=dsync 2>/dev/null
    t1=$(now)
    sec=$(elapsed "$t0" "$t1")
    d4=$(awk -v s="$sec" 'BEGIN{ if (s > 0) printf "%.2f", 1000 * 4096 / 1000000 / s; else printf "null" }')
    d4i=$(awk -v s="$sec" 'BEGIN{ if (s > 0) printf "%.0f", 1000 / s; else printf "null" }')
    rm -f "$dir/4k"
  fi
fi

# ---- memory
stage mem
t0=$(now)
dd if=/dev/zero of=/dev/null bs=1M count=2048 2>/dev/null
t1=$(now)
mem=$(rate 2048 "$(elapsed "$t0" "$t1")")

printf '__VPSM__{"v":1,"kind":"bench","ncpu":%s,"cpu_algo":"%s","cpu_single":%s,"cpu_multi":%s,"disk_path":"%s","disk_seq_write_mbps":%s,"disk_seq_read_mbps":%s,"disk_4k_mbps":%s,"disk_4k_iops":%s,"mem_mbps":%s}\n' \
  "$ncpu" "$algo" "$cpu1" "$cpuN" "$where" "$dw" "$dr" "$d4" "$d4i" "$mem"
