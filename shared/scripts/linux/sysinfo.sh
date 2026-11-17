#!/bin/sh
# ServerMaster sysinfo v1 — static facts about a Linux host. Same conventions as collect.sh.
LC_ALL=C
export LC_ALL

esc() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g' | tr -d '\n\r'; }
has() { command -v "$1" >/dev/null 2>&1; }

os_id=""; os_ver=""; os_name=""
if [ -r /etc/os-release ]; then
  # shellcheck disable=SC1091
  os_id=$(. /etc/os-release; printf '%s' "$ID")
  os_ver=$(. /etc/os-release; printf '%s' "$VERSION_ID")
  os_name=$(. /etc/os-release; printf '%s' "${PRETTY_NAME:-$NAME}")
fi
id_like=$( [ -r /etc/os-release ] && . /etc/os-release && printf '%s' "$ID_LIKE")

kernel=$(uname -r)
arch=$(uname -m)
host=$(hostname 2>/dev/null || cat /etc/hostname 2>/dev/null)
cpu_model=$(awk -F ': *' '/^model name/{print $2; exit} /^Hardware/{h=$2} END{if(h!="") print h}' /proc/cpuinfo | head -n 1)
ncpu=$(grep -c '^processor' /proc/cpuinfo)
mem_total=$(awk '/^MemTotal:/{printf "%.0f", $2*1024}' /proc/meminfo)

virt=""
if has systemd-detect-virt; then virt=$(systemd-detect-virt 2>/dev/null); fi
if [ -z "$virt" ] || [ "$virt" = "none" ]; then
  if [ -f /.dockerenv ] || grep -qa 'docker\|containerd' /proc/1/cgroup 2>/dev/null; then virt="docker"
  elif grep -qa 'lxc' /proc/1/environ 2>/dev/null; then virt="lxc"
  elif grep -q '^flags.* hypervisor' /proc/cpuinfo 2>/dev/null; then virt="vm"
  else virt="${virt:-none}"; fi
fi

pkg=""
for p in apt-get dnf yum apk zypper pacman; do if has "$p"; then pkg=$p; break; fi; done
init="other"
if [ -d /run/systemd/system ]; then init="systemd"; elif has rc-service; then init="openrc"; fi

tools=""
for t in vnstat curl wget iperf3 nexttrace mtr traceroute fio sysbench docker; do
  if has "$t"; then tools="$tools${tools:+,}\"$t\""; fi
done

# host monitoring service: only the meta file is looked at (installed? which script and data format?)
agent='{"installed":false}'
agent_meta="${VPSM_DATA:-/var/lib/vpsmaster}/meta"
if [ -r "$agent_meta" ]; then
  a_ver=0; a_fmt=0
  while IFS='=' read -r a_k a_v; do
    case $a_k in
      version) a_ver=$a_v ;;
      fmt) a_fmt=$a_v ;;
    esac
  done < "$agent_meta"
  case $a_ver in '' | *[!0-9]*) a_ver=0 ;; esac
  case $a_fmt in '' | *[!0-9]*) a_fmt=0 ;; esac
  agent="{\"installed\":true,\"version\":$a_ver,\"fmt\":$a_fmt}"
fi

printf '__VPSM__{"v":1,"kind":"sysinfo","os":{"family":"linux","id":"%s","id_like":"%s","version":"%s","name":"%s"},"kernel":"%s","arch":"%s","hostname":"%s","cpu":{"model":"%s","count":%s},"mem_total":%s,"virt":"%s","pkg":"%s","init":"%s","tools":[%s],"agent":%s}\n' \
  "$(esc "$os_id")" "$(esc "$id_like")" "$(esc "$os_ver")" "$(esc "$os_name")" "$(esc "$kernel")" "$(esc "$arch")" "$(esc "$host")" \
  "$(esc "$cpu_model")" "${ncpu:-1}" "${mem_total:-0}" "$(esc "$virt")" "$pkg" "$init" "$tools" "$agent"
