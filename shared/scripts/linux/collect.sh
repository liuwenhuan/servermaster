#!/bin/sh
# ServerMaster collect v1 — one stateless sample of a Linux host.
# Runs from stdin (`sh -s`), needs only POSIX sh, awk and coreutils/busybox.
# Prints exactly one line starting with __VPSM__ followed by compact JSON.
# Rates (CPU %, network speed) are computed by the client from two samples.
LC_ALL=C
export LC_ALL

esc() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'; }

ts=$(date +%s)
boot_id=$(cat /proc/sys/kernel/random/boot_id 2>/dev/null)
uptime=$(awk '{printf "%d", $1}' /proc/uptime 2>/dev/null)
load=$(awk '{printf "[%s,%s,%s]", $1, $2, $3}' /proc/loadavg 2>/dev/null)
procs=$(awk '{split($4, a, "/"); printf "%d", a[2]}' /proc/loadavg 2>/dev/null)

# cpu: first line of /proc/stat — user nice system idle iowait irq softirq steal
cpu=$(awk '/^cpu /{t=0; for(i=2;i<=9 && i<=NF;i++) t+=$i; printf "{\"total\":%.0f,\"idle\":%.0f,\"iowait\":%.0f,\"steal\":%.0f}", t, $5+$6, $6, (NF>=9?$9:0); exit}' /proc/stat)
ncpu=$(grep -c '^cpu[0-9]' /proc/stat)

mem=$(awk '
  /^MemTotal:/{t=$2} /^MemAvailable:/{a=$2; ha=1} /^MemFree:/{f=$2}
  /^Buffers:/{b=$2} /^Cached:/{c=$2} /^SwapTotal:/{st=$2} /^SwapFree:/{sf=$2}
  END{ if(!ha) a=f+b+c; printf "{\"total\":%.0f,\"avail\":%.0f,\"swap_total\":%.0f,\"swap_free\":%.0f}", t*1024, a*1024, st*1024, sf*1024 }' /proc/meminfo)

# disks: real filesystems from /proc/mounts, sizes from df (1K blocks), one entry per device
disks=$(
  awk '$3 !~ /^(proc|sysfs|tmpfs|devtmpfs|devpts|cgroup2?|securityfs|pstore|debugfs|tracefs|mqueue|hugetlbfs|configfs|fusectl|binfmt_misc|autofs|squashfs|nsfs|bpf|rpc_pipefs|efivarfs|ramfs|fuse\..*|nfsd|selinuxfs)$/ { print $2 "\t" $3 "\t" $1 }' /proc/mounts 2>/dev/null |
  while IFS="$(printf '\t')" read -r mnt fs dev; do
    # /proc/mounts escapes spaces as \040
    m=$(printf '%b' "$(printf '%s' "$mnt" | sed 's/\\040/ /g')")
    case "$fs" in overlay) [ "$m" = "/" ] || continue ;; esac
    line=$(df -P -k "$m" 2>/dev/null | awk 'NR==2{print $2, $3}')
    [ -n "$line" ] || continue
    set -- $line
    [ "$1" -gt 0 ] 2>/dev/null || continue
    printf '%s\t%s\t%s\t%s\t%s\n' "$dev" "$m" "$fs" "$1" "$2"
  done | awk -F '\t' '!seen[$1]++ {
      gsub(/\\/, "\\\\", $2); gsub(/"/, "\\\"", $2)
      printf "%s{\"mount\":\"%s\",\"fs\":\"%s\",\"size\":%.0f,\"used\":%.0f}", (n++ ? "," : ""), $2, $3, $4*1024, $5*1024 }'
)

# network: /proc/net/dev, skipping loopback and virtual bridges/veths
net=$(awk -F '[: ]+' 'NR>2 {
    sub(/^ +/, ""); split($0, f, /[: ]+/); name=f[1]
    if (name == "lo" || name ~ /^(veth|docker|br-|virbr|cni|flannel|cali|vxlan)/) next
    printf "%s{\"iface\":\"%s\",\"rx\":%.0f,\"tx\":%.0f}", (n++ ? "," : ""), name, f[2], f[10] }' /proc/net/dev)

printf '__VPSM__{"v":1,"kind":"collect","ts":%s,"boot_id":"%s","uptime":%s,"load":%s,"procs":%s,"ncpu":%s,"cpu":%s,"mem":%s,"disks":[%s],"net":[%s]}\n' \
  "${ts:-0}" "$(esc "$boot_id")" "${uptime:-0}" "${load:-[0,0,0]}" "${procs:-0}" "${ncpu:-1}" "${cpu:-null}" "${mem:-null}" "$disks" "$net"
