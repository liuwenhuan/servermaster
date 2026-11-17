#!/bin/sh
# ====================================================================================
# ServerMaster 主机监控服务 · 采集脚本 agent.sh · 格式版本 2
# ServerMaster host agent · collector · format v2
#
# 为什么有它 / Why:
#   记录这台主机的流量、CPU/内存/磁盘、联网是否中断，供 ServerMaster 桌面应用长期统计和事后分析。
#   它只记录、不修改系统、不接受外部连接。
#   Records this host's traffic, CPU/memory/disk and internet outages for the ServerMaster desktop
#   app (long-term statistics, after-the-fact analysis). It only records: it changes nothing on
#   the system and accepts no connections.
# 谁在运行它 / Run by:
#   @RUNBY_ZH@
#   @RUNBY_EN@
# 写什么 / Writes:   /var/lib/vpsmaster/*.tsv, /var/lib/vpsmaster/.state, /run/vpsmaster/
# 读什么 / Reads:    /proc, df, /etc/vpsmaster/agent.conf, /var/lib/vpsmaster/meta
# 网络访问 / Network: 只向 agent.conf 里配置的目标发 ping / TCP 探测（流量极小），不发送任何主机数据。
#                    Only sends small ping / TCP probes to the targets listed in agent.conf and
#                    never sends any data about this host.
# 配置 / Config:     /etc/vpsmaster/agent.conf （逐行解析，不执行；只认已知的键和 [A-Za-z0-9.:_ -] 字符）
# 卸载 / Remove:     在 ServerMaster 里点「卸载主机监控服务」；或手动 / or by hand:
#                    systemctl disable --now vpsmaster-agent.timer vpsmaster-agent-route.timer
#                    （没有 systemd：删除 /etc/cron.d/vpsmaster-agent / without systemd: delete that cron file）
# ====================================================================================
#
# 实现说明 / Notes for readers
#  - POSIX sh + awk (busybox is fine). Nothing is sourced or eval-ed.
#  - 流量：每次运行累加增量（计数器变小 = 重启或回绕，见 wrap()），整点写 traffic.tsv。
#  - 节流：联网检查、系统采样按 agent.conf 的间隔自己判断，定时器只管每分钟叫醒它。
#  - 时钟回拨（now < last_sys）：本轮不写 sys.tsv（丢弃这一分钟），last_sys 重新锚定为 now，
#    之后按新时钟正常节流；流量和事件日志另有各自的回拨处理。
#    Clock stepped back (now < last_sys): no sys.tsv row this run (that minute is dropped) and last_sys is
#    re-anchored to now, so throttling continues on the new clock; traffic and events handle it separately.
#  - 状态：/run/vpsmaster/state（tmpfs，每次更新），每 5 分钟复制一份到 /var/lib/vpsmaster/.state，
#    重启后从那里恢复，所以重启不会丢掉进行中那个小时的流量。
#  - boot 事件的 unclean 判定（启发式）：上次采样到本次开机的间隔超过 15 分钟，或上一次开机
#    只运行了不到 2 分钟（反复崩溃），记为 true；主机上没有可靠的「正常关机」标记可看。
#  - 测试钩子 / test hooks: VPSM_PROC VPSM_NOW VPSM_DATA VPSM_RUN VPSM_CONF VPSM_NOLOCK VPSM_NOPATH

VERSION=2
FMT=2
LC_ALL=C
export LC_ALL
# cron runs with a short PATH: add the usual places (tests set VPSM_NOPATH=1 to keep their PATH exactly)
[ "$VPSM_NOPATH" = 1 ] || PATH="$PATH:/usr/local/sbin:/usr/local/bin:/usr/sbin:/sbin"
umask 022

P=${VPSM_PROC:-/proc}
DATA=${VPSM_DATA:-/var/lib/vpsmaster}
RUN=${VPSM_RUN:-/run/vpsmaster}
CONF=${VPSM_CONF:-/etc/vpsmaster/agent.conf}
NOW=${VPSM_NOW:-}
[ -n "$NOW" ] || NOW=$(date +%s)
case $NOW in '' | *[!0-9]*) exit 0 ;; esac

[ -d "$DATA" ] || mkdir -p "$DATA" 2>/dev/null || exit 0
[ -d "$RUN" ] || mkdir -p "$RUN" 2>/dev/null || exit 0

# ---- one run at a time (a stale lock older than 2 minutes is ignored) ----
LOCKF=$RUN/agent.lock
if [ "$VPSM_NOLOCK" != 1 ]; then
  if ! { set -C; echo "$NOW" > "$LOCKF"; } 2>/dev/null; then
    set +C
    lt=0
    read -r lt < "$LOCKF" 2>/dev/null
    case $lt in '' | *[!0-9]*) lt=0 ;; esac
    if [ $((NOW - lt)) -lt 120 ] && [ "$NOW" -ge "$lt" ]; then exit 0; fi
    echo "$NOW" > "$LOCKF" 2>/dev/null || exit 0
  fi
  set +C
  trap 'rm -f "$LOCKF"' EXIT
  trap 'exit 0' HUP INT TERM
fi

# ---- meta (written by the installer): scheduler decides the wording of the file headers ----
SCHED=unknown
if [ -f "$DATA/meta" ]; then
  while IFS='=' read -r mk mv; do
    case $mk in scheduler) SCHED=$mv ;; esac
  done < "$DATA/meta"
fi
case $SCHED in systemd | cron | task | unknown) ;; *) SCHED=unknown ;; esac

# ---- configuration: one awk pass; prints "key value" for every known key (defaults filled in) ----
INET=; CUSTOM=; NI=60; SI=300
TH_CPU=85; TH_MEM=90; TH_DISK=90; TH_LOAD=2; TH_MIN=5
confout=$(awk '
function ok(v) { return v ~ /^[A-Za-z0-9.:_ -]*$/ }
function targets(v, max,   a, n, i, r, c) {
  n = split(v, a, " "); r = ""; c = 0
  for (i = 1; i <= n; i++) {
    if (a[i] == "" || substr(a[i], 1, 1) == "-" || length(a[i]) > 253) continue
    if (c >= max) break
    r = r (c ? " " : "") a[i]; c++
  }
  return r
}
BEGIN {
  nk = split("internet_targets custom_targets route_targets net_interval_s sys_interval_s route_interval_min th_cpu th_mem th_disk th_load th_minutes", ks, " ")
  for (i = 1; i <= nk; i++) known[ks[i]] = 1
  cur = ""
}
/^[ \t]*#/ { next }
{
  gsub(/\r/, "")
  n = split($0, w, /[ \t]+/)
  for (i = 1; i <= n; i++) {
    tok = w[i]
    if (tok == "") continue
    j = index(tok, "=")
    if (j > 0 && substr(tok, 1, j - 1) ~ /^[a-z_]+$/) {
      cur = substr(tok, 1, j - 1)
      if (cur in known) { val[cur] = substr(tok, j + 1); has[cur] = 1 }
    } else if (cur in known) {
      val[cur] = val[cur] " " tok
    }
  }
}
function num(k, def, lo, hi,   v) {
  if (!(k in has)) return def
  v = val[k]; gsub(/^ +| +$/, "", v)
  if (v !~ /^[0-9]+(\.[0-9]+)?$/) return def
  if (v + 0 < lo || v + 0 > hi) return def
  return v
}
function lst(k, def, max,   v) {
  if (!(k in has)) return def
  v = val[k]; gsub(/^ +| +$/, "", v)
  if (!ok(v)) return def
  return targets(v, max)
}
END {
  print "internet_targets " lst("internet_targets", "1.1.1.1 8.8.8.8 223.5.5.5", 10)
  print "custom_targets " lst("custom_targets", "", 20)
  ni = num("net_interval_s", 60, 60, 300)
  if (ni != 60 && ni != 120 && ni != 300) ni = 60
  print "net_interval_s " ni
  print "sys_interval_s " num("sys_interval_s", 300, 60, 3600)
  print "th_cpu " num("th_cpu", 85, 1, 100)
  print "th_mem " num("th_mem", 90, 1, 100)
  print "th_disk " num("th_disk", 90, 1, 100)
  print "th_load " num("th_load", 2, 0.1, 1000)
  print "th_minutes " num("th_minutes", 5, 0, 1440)
}' "$CONF" 2>/dev/null)
if [ -n "$confout" ]; then
  while read -r ck cv; do
    case $ck in
      internet_targets) INET=$cv ;;
      custom_targets) CUSTOM=$cv ;;
      net_interval_s) NI=$cv ;;
      sys_interval_s) SI=$cv ;;
      th_cpu) TH_CPU=$cv ;;
      th_mem) TH_MEM=$cv ;;
      th_disk) TH_DISK=$cv ;;
      th_load) TH_LOAD=$cv ;;
      th_minutes) TH_MIN=$cv ;;
    esac
  done <<EOF
$confout
EOF
else
  INET="1.1.1.1 8.8.8.8 223.5.5.5"
fi

# ---- file headers (self-describing; kept when old rows are cleaned) ----
case $SCHED in
  systemd) WHO_ZH="systemd 定时器 vpsmaster-agent.timer（每分钟）调用 /usr/local/lib/vpsmaster/agent.sh；路由检查由 vpsmaster-agent-route.timer 调用 agent-route.sh。"
    WHO_EN="systemd timer vpsmaster-agent.timer (every minute) runs /usr/local/lib/vpsmaster/agent.sh; the route check is run by vpsmaster-agent-route.timer (agent-route.sh)." ;;
  cron) WHO_ZH="cron（/etc/cron.d/vpsmaster-agent 或 root 的 crontab，每分钟）调用 /usr/local/lib/vpsmaster/agent.sh；路由检查由同一处的 agent-route.sh 每 10 分钟调用。"
    WHO_EN="cron (/etc/cron.d/vpsmaster-agent or root's crontab, every minute) runs /usr/local/lib/vpsmaster/agent.sh; agent-route.sh runs every 10 minutes from the same place." ;;
  *) WHO_ZH="由安装时选择的定时机制（systemd 定时器或 cron）每分钟调用 /usr/local/lib/vpsmaster/agent.sh。"
    WHO_EN="Run every minute by the scheduler chosen at install time (systemd timer or cron): /usr/local/lib/vpsmaster/agent.sh." ;;
esac
mkhead() { # file name why_zh why_en columns note
  [ -s "$1" ] && return 0
  {
    printf '# ServerMaster 主机监控服务 · %s · 格式版本 %s\n' "$2" "$FMT"
    printf '# ServerMaster host agent · %s · format v%s\n' "$2" "$FMT"
    printf '# 为什么记录：%s\n' "$3"
    printf '# Why: %s\n' "$4"
    printf '# 谁记录：%s\n' "$WHO_ZH"
    printf '# Written by: %s\n' "$WHO_EN"
    printf '# 列 / Columns: %s        # %s\n' "$5" "$6"
  } > "$1" 2>/dev/null
}
mkhead "$DATA/traffic.tsv" traffic.tsv "每小时每块网卡收发了多少字节，用来统计月流量，应用没运行的时间也不会漏。" \
  "Bytes received/sent per interface per hour, for monthly traffic totals that do not depend on the app running." \
  "hour_start_utc iface rx_bytes tx_bytes" "append only; a later row for the same (hour, iface) replaces the earlier one; rows older than 400 days are removed"
mkhead "$DATA/sys.tsv" sys.tsv "每隔一段时间记一次 CPU、负载、内存、磁盘使用率，事后查看这台主机当时忙不忙。" \
  "CPU, load, memory and disk usage at intervals, to see afterwards how busy this host was." \
  "time_utc cpu% load1 mem_used% disk_max_used%" "append only; rows older than 14 days are removed"
mkhead "$DATA/sys-hour.tsv" sys-hour.tsv "sys.tsv 的小时汇总，保留更久。" \
  "Hourly summary of sys.tsv, kept longer." \
  "hour_start_utc cpu_avg cpu_peak mem_avg disk%" "append only; rows older than 400 days are removed"
mkhead "$DATA/events.tsv" events.tsv "记录联网中断、路由变化、资源超阈值、重启，供事后分析这台主机的运行状态。" \
  "Records internet outages, route changes, threshold breaches and reboots for after-the-fact analysis." \
  "time_utc kind object level summary detail_json" "append only; rows older than 400 days are removed"

# ---- state: restored from the on-disk copy after a reboot ----
STATE=$RUN/state
if [ ! -f "$STATE" ] && [ -f "$DATA/.state" ]; then
  while IFS= read -r sl; do printf '%s\n' "$sl"; done < "$DATA/.state" > "$STATE" 2>/dev/null
fi
LN=0; LS=0; LP=0; LC=; LTS=0
if [ -f "$STATE" ]; then
  while read -r sa sb sc; do
    [ "$sa" = k ] || continue
    case $sb in
      last_net) LN=$sc ;;
      last_sys) LS=$sc ;;
      last_persist) LP=$sc ;;
      last_clean) LC=$sc ;;
    esac
  done < "$STATE"
fi
case $LN in '' | *[!0-9]*) LN=0 ;; esac
case $LS in '' | *[!0-9]*) LS=0 ;; esac
case $LP in '' | *[!0-9]*) LP=0 ;; esac

DO_NET=0; DO_SYS=0; PERSIST=0; DO_CLEAN=0
if [ -n "$INET$CUSTOM" ]; then
  if [ "$NOW" -lt "$LN" ] || [ $((NOW - LN)) -ge $((NI - 10)) ]; then DO_NET=1; fi
fi
SYSBACK=0
if [ "$NOW" -lt "$LS" ]; then SYSBACK=1   # clock stepped back: drop this minute's sample and re-anchor last_sys to now
elif [ $((NOW - LS)) -ge $((SI - 10)) ]; then DO_SYS=1; fi
if [ "$NOW" -lt "$LP" ] || [ $((NOW - LP)) -ge 290 ]; then PERSIST=1; fi
DAY=$((NOW / 86400))
[ "$LC" = "$DAY" ] || DO_CLEAN=1

# ---- internet probes ----
TOOLS=; MISSING=
for tl in ping nc curl wget; do
  if command -v "$tl" > /dev/null 2>&1; then TOOLS="$TOOLS${TOOLS:+ }$tl"; else MISSING="$MISSING${MISSING:+ }$tl"; fi
done
PROBES=$RUN/probes
TOOL=

classify() { # text -> res
  case $1 in
    *"not known"* | *"bad address"* | *esolution* | *nodename* | *"nknown host"* | *"not resolve"* | *"ost not found"*) res=dns_fail ;;
    *"not permitted"* | *"ermission denied"* | *"nvalid option"* | *"nrecognized option"* | *"llegal option"* | *"nknown option"* | *"sage:"*) res=unusable ;;
    *refused*) res=refused ;;
    *nreachable* | *"o route"*) res=unreachable ;;
    *) res=timeout ;;
  esac
}
try_ping() {
  if [ -n "$v6" ]; then out=$(ping -6 -c1 -W2 "$t" 2>&1); else out=$(ping -c1 -W2 "$t" 2>&1); fi
  if [ $? -eq 0 ]; then res=ok; else classify "$out"; fi
}
try_nc() {
  res=timeout
  for pt in 443 80; do
    out=$(nc -z -w2 "$t" "$pt" 2>&1)
    if [ $? -eq 0 ]; then res=ok; return; fi
    classify "$out"
    case $res in unusable | dns_fail) return ;; esac
  done
}
try_curl() {
  h=$t; [ -n "$v6" ] && h="[$t]"
  out=$(curl -sS -o /dev/null -m3 --connect-timeout 3 "http://$h/" 2>&1)
  case $? in
    0 | 22 | 23 | 35 | 47 | 52 | 55 | 56 | 60) res=ok ;;
    6) res=dns_fail ;;
    7) classify "$out"; [ "$res" = timeout ] && res=refused ;;
    1 | 2 | 3 | 4) res=unusable ;;
    *) res=timeout ;;
  esac
}
try_wget() {
  h=$t; [ -n "$v6" ] && h="[$t]"
  out=$(wget -q -T3 -t1 -O /dev/null "http://$h/" 2>&1)
  rc=$?
  case $out in *"nvalid option"* | *"nrecognized option"* | *"llegal option"* | *"sage:"*)
    out=$(wget -q -T 3 -O /dev/null "http://$h/" 2>&1); rc=$? ;;
  esac
  if [ $rc -eq 0 ]; then res=ok; return; fi
  case $out in
    *"erver returned error"* | *"HTTP/"* | *"ERROR 4"* | *"ERROR 5"*) res=ok ;;
    *) classify "$out" ;;
  esac
}
probe() { # target group
  t=$1; g=$2; res=; used=; v6=
  case $t in *:*) v6=1 ;; esac
  for tl in $TOOLS; do
    case $tl in ping) try_ping ;; nc) try_nc ;; curl) try_curl ;; wget) try_wget ;; esac
    [ "$res" = unusable ] && continue
    used=$tl
    break
  done
  [ -n "$used" ] || res=unusable
  printf '%s %s %s %s\n' "$t" "$g" "$res" "${used:--}" >> "$PROBES"
}

if [ "$DO_NET" = 1 ]; then
  : > "$PROBES"
  if [ -n "$TOOLS" ]; then
    for t in $INET; do (probe "$t" inet) & done
    for t in $CUSTOM; do (probe "$t" custom) & done
    wait
    # every probe unusable (no ping permission, no nc -z ...) counts as no tool at all
    if [ -s "$PROBES" ] && ! grep -qv ' unusable ' "$PROBES" 2> /dev/null; then
      : > "$PROBES"; MISSING="ping nc curl wget"
    else
      TOOL=$TOOLS
    fi
  fi
fi

# ---- disk usage (only when a system sample is due) ----
DFF=$RUN/df.out
if [ "$DO_SYS" = 1 ]; then df -P -k > "$DFF" 2> /dev/null || : > "$DFF"; fi

# ---- the core: traffic, system sample, thresholds, boot, connectivity state machine ----
awk -v NOW="$NOW" -v P="$P" -v STATE="$STATE" -v STNEW="$DATA/.state.new" -v DATA="$DATA" \
  -v PERSIST="$PERSIST" -v DO_NET="$DO_NET" -v DO_SYS="$DO_SYS" -v SYSBACK="$SYSBACK" -v DO_CLEAN="$DO_CLEAN" -v DAY="$DAY" \
  -v VER="$VERSION" -v SCHED="$SCHED" -v PROBES="$PROBES" -v DFF="$DFF" -v TOOLS="$TOOL" -v MISSING="$MISSING" \
  -v INET="$INET" -v CUSTOM="$CUSTOM" \
  -v THC="$TH_CPU" -v THM="$TH_MEM" -v THD="$TH_DISK" -v THL="$TH_LOAD" -v THMIN="$TH_MIN" '
function esc(s) { gsub(/[\\"]/, "", s); gsub(/[\t\r\n]/, " ", s); return s }
function rd(f,   l) { l = ""; if ((getline l < f) > 0) { close(f); return l }; close(f); return "" }
function keys(arr, out,   k, n, i, j, t) {
  n = 0
  for (k in arr) out[++n] = k
  for (i = 2; i <= n; i++) { t = out[i]; for (j = i - 1; j >= 1 && out[j] > t; j--) out[j + 1] = out[j]; out[j + 1] = t }
  return n
}
function wrap(p, c) { if (p >= 3200000000 && p < 4294967296) return c + 4294967296 - p; return c }
function ev(ts, kind, obj, lvl, sum, det,   line, f, key) {
  if (!evl) {
    evl = 1
    while ((getline line < EVF) > 0) { if (line ~ /^#/) continue; split(line, f, "\t"); evk[sprintf("%.0f", f[1] + 0) SUBSEP f[2] SUBSEP f[3]] = 1 }
    close(EVF)
  }
  while ((sprintf("%.0f", ts) SUBSEP kind SUBSEP obj) in evk) ts++
  evk[sprintf("%.0f", ts) SUBSEP kind SUBSEP obj] = 1
  printf "%.0f\t%s\t%s\t%s\t%s\t%s\n", ts, kind, obj, lvl, sum, det >> EVF
}
function w(s) { print s > STATE; if (PERSIST == 1) print s > STNEW }
function num(s) { return s + 0 }
function inlist(list, x) { return index(" " list " ", " " x " ") > 0 }

# threshold state machine for one metric
function thr(m, val, th,   thv) {
  if (val > th) {
    if (tab[m] + 0 == 0) { tab[m] = now; tst[m] = 0; tpk[m] = val }
    if (val > tpk[m] + 0) tpk[m] = val
    if (tst[m] + 0 == 0 && now - tab[m] >= THMIN * 60) {
      tst[m] = 1
      ev(tab[m], "threshold_start", m, "warn", m " above threshold", sprintf("{\"value\":%.1f,\"threshold\":%s}", val, th))
    }
  } else {
    if (tab[m] + 0 != 0 && tst[m] + 0 == 1)
      ev(now, "threshold_end", m, "info", m " back below threshold", sprintf("{\"peak\":%.1f,\"duration_s\":%.0f,\"threshold\":%s}", tpk[m], now - tab[m], th))
    tab[m] = 0; tst[m] = 0; tpk[m] = 0
  }
}

BEGIN {
  now = NOW + 0
  hr = int(now / 3600) * 3600
  EVF = DATA "/events.tsv"; TRF = DATA "/traffic.tsv"; SYF = DATA "/sys.tsv"; SHF = DATA "/sys-hour.tsv"
  have = 0
  while ((getline line < STATE) > 0) {
    n = split(line, f, " ")
    if (f[1] == "k") { K[f[2]] = f[3]; have = 1 }
    else if (f[1] == "p") { prx[f[2]] = f[3] + 0; ptx[f[2]] = f[4] + 0 }
    else if (f[1] == "a") { arx[f[2]] = f[3] + 0; atx[f[2]] = f[4] + 0 }
    else if (f[1] == "n") { nf[f[2]] = f[3] + 0; ns[f[2]] = f[4] + 0; nd[f[2]] = f[5] + 0; nr[f[2]] = (f[6] == "-" ? "" : f[6]) }
    else if (f[1] == "t") { tab[f[2]] = f[3] + 0; tst[f[2]] = f[4] + 0; tpk[f[2]] = f[5] + 0 }
    else if (f[1] == "s") { sh = f[2] + 0; sn = f[3] + 0; scs = f[4] + 0; scp = f[5] + 0; sms = f[6] + 0; sdk = f[7] + 0 }
  }
  close(STATE)
  if (K["ver"] == "") have = 0

  bootid = rd(P "/sys/kernel/random/boot_id")
  split(rd(P "/uptime"), uf, " "); up = uf[1] + 0
  lastts = K["last_ts"] + 0
  boot_changed = 0
  if (have) {
    if (bootid != "" && K["boot_id"] != "" && K["boot_id"] != "-") boot_changed = (bootid != K["boot_id"])
    else boot_changed = (up + 0 < K["up"] + 0)
  }
  back = (have && lastts > 0 && now < lastts)

  # --- boot and agent_start events
  if (boot_changed) {
    bts = now - up; if (bts > now || bts < 0) bts = now
    pup = K["up"] + 0; gap = now - lastts; if (gap < 0) gap = 0
    unc = ((bts - lastts) > 900 || pup < 120) ? "true" : "false"
    ev(bts, "boot", "-", "info", "host booted", sprintf("{\"prev_uptime_s\":%.0f,\"gap_s\":%.0f,\"unclean\":%s}", pup, gap, unc))
  }
  if (!have || K["ver"] != VER)
    ev(now, "agent_start", "-", "info", "agent started", sprintf("{\"version\":%s,\"scheduler\":\"%s\"}", VER, esc(SCHED)))

  # --- traffic
  nifc = 0
  while ((getline line < (P "/net/dev")) > 0) {
    i = index(line, ":")
    if (i == 0) continue
    nm = substr(line, 1, i - 1); gsub(/^[ \t]+|[ \t]+$/, "", nm)
    if (nm == "" || nm == "lo" || nm ~ /^(veth|docker|br-|virbr|cni|flannel|cali|vxlan)/) continue
    split(substr(line, i + 1), v, " ")
    crx[nm] = v[1] + 0; ctx[nm] = v[9] + 0; ord[++nifc] = nm
  }
  close(P "/net/dev")

  acc_hour = (K["acc_hour"] == "" ? hr : K["acc_hour"] + 0)
  h = hr; if (h < acc_hour) h = acc_hour
  if (h > acc_hour) {
    na = keys(arx, an)
    for (i = 1; i <= na; i++) if (arx[an[i]] + atx[an[i]] > 0) printf "%.0f\t%s\t%.0f\t%.0f\n", acc_hour, an[i], arx[an[i]], atx[an[i]] >> TRF
    split("", arx); split("", atx)
    acc_hour = h
  }
  for (i = 1; i <= nifc; i++) {
    nm = ord[i]
    if (!have) { drx = 0; dtx = 0 }
    else if (boot_changed || !(nm in prx)) { drx = crx[nm]; dtx = ctx[nm] }
    else {
      drx = crx[nm] - prx[nm]; dtx = ctx[nm] - ptx[nm]
      if (drx < 0) drx = wrap(prx[nm], crx[nm])
      if (dtx < 0) dtx = wrap(ptx[nm], ctx[nm])
    }
    if (back) { drx = 0; dtx = 0 }
    arx[nm] += drx; atx[nm] += dtx
  }
  split("", prx); split("", ptx)
  for (i = 1; i <= nifc; i++) { prx[ord[i]] = crx[ord[i]]; ptx[ord[i]] = ctx[ord[i]] }

  # --- system sample (clock stepped back: no row, last_sys is re-anchored to now)
  if (SYSBACK == 1) K["last_sys"] = now
  if (DO_SYS == 1) {
    ncpu = 0; tot = 0; idl = 0
    while ((getline line < (P "/stat")) > 0) {
      if (line ~ /^cpu /) { n = split(line, c, " "); for (i = 2; i <= n && i <= 9; i++) tot += c[i]; idl = c[5] + c[6] }
      else if (line ~ /^cpu[0-9]/) ncpu++
    }
    close(P "/stat")
    if (ncpu < 1) ncpu = 1
    cpu = 0
    pt = K["cpu_t"] + 0; pi = K["cpu_i"] + 0
    if (K["cpu_t"] != "" && tot > pt) { dt = tot - pt; di = idl - pi; if (di < 0) di = 0; cpu = 100 * (dt - di) / dt }
    else if (tot > 0) cpu = 100 * (tot - idl) / tot
    if (cpu < 0) cpu = 0; if (cpu > 100) cpu = 100
    K["cpu_t"] = tot; K["cpu_i"] = idl

    split(rd(P "/loadavg"), la, " "); load1 = la[1] + 0

    mt = 0; ma = -1; mf = 0; mb = 0; mc = 0
    while ((getline line < (P "/meminfo")) > 0) {
      split(line, m, " ")
      if (m[1] == "MemTotal:") mt = m[2] + 0
      else if (m[1] == "MemAvailable:") ma = m[2] + 0
      else if (m[1] == "MemFree:") mf = m[2] + 0
      else if (m[1] == "Buffers:") mb = m[2] + 0
      else if (m[1] == "Cached:") mc = m[2] + 0
    }
    close(P "/meminfo")
    if (ma < 0) ma = mf + mb + mc
    mem = (mt > 0) ? 100 * (mt - ma) / mt : 0
    if (mem < 0) mem = 0

    disk = 0
    first = 1
    while ((getline line < DFF) > 0) {
      if (first) { first = 0; continue }
      n = split(line, d, " ")
      if (n < 6) continue
      fs = d[1]; mp = d[6]
      if (fs !~ /^\// && fs !~ /:/ && mp != "/") continue
      if (fs ~ /^\/dev\/loop/ || mp ~ /^\/(snap|run|sys|proc|dev)/) continue
      sz = d[3] + d[4]
      if (sz <= 0) continue
      pc = 100 * d[3] / sz
      if (pc > disk) disk = pc
    }
    close(DFF)

    printf "%.0f\t%.1f\t%.2f\t%.1f\t%.1f\n", now, cpu, load1, mem, disk >> SYF

    # hourly summary
    if (sh == "") sh = hr
    h2 = hr; if (h2 < sh) h2 = sh
    if (h2 > sh && sn > 0) {
      printf "%.0f\t%.1f\t%.1f\t%.1f\t%.1f\n", sh, scs / sn, scp, sms / sn, sdk >> SHF
      sn = 0; scs = 0; scp = 0; sms = 0; sdk = 0
    }
    sh = h2
    sn++; scs += cpu; sms += mem
    if (cpu > scp) scp = cpu
    if (disk > sdk) sdk = disk

    # thresholds (load is per core)
    thr("cpu", cpu, THC); thr("mem", mem, THM); thr("disk", disk, THD); thr("load", load1 / ncpu, THL)
    K["last_sys"] = now
  }

  # --- connectivity
  if (DO_NET == 1) {
    if (TOOLS == "") {
      if (MISSING != "" && K["toolmiss"] != "1") {
        ev(now, "net_tool_missing", "-", "warn", "no network probe tool available", "{\"missing\":\"" esc(MISSING) "\"}")
        K["toolmiss"] = 1
      }
    } else {
      K["toolmiss"] = 0
      np = 0; ni = 0; nok = 0; tool = ""
      while ((getline line < PROBES) > 0) {
        n = split(line, q, " ")
        if (n < 3) continue
        np++; pt_[np] = q[1]; pg[np] = q[2]; pr[np] = q[3]; ptl[np] = q[4]
        if (tool == "" && q[4] != "-") tool = q[4]
      }
      close(PROBES)
      ireas = ""; cnt = 0
      for (i = 1; i <= np; i++) if (pg[i] == "inet") {
        ni++
        if (pr[i] == "ok") nok++
        ireas = ireas (cnt++ ? "," : "") "\"" esc(pt_[i]) "\":\"" pr[i] "\""
      }
      if (ni > 0) {
        if (nok == 0) {
          nf["-inet"]++
          if (nf["-inet"] == 1) { ns["-inet"] = now; nd["-inet"] = 0 }
          if (nf["-inet"] >= 2 && nd["-inet"] == 0) {
            nd["-inet"] = 1
            ev(ns["-inet"], "net_down", "internet", "critical", "internet unreachable", sprintf("{\"started\":%.0f,\"targets\":{%s},\"tool\":\"%s\"}", ns["-inet"], ireas, esc(tool)))
          }
        } else {
          if (nd["-inet"] == 1)
            ev(now, "net_up", "internet", "info", "internet reachable again", sprintf("{\"started\":%.0f,\"duration_s\":%.0f}", ns["-inet"], now - ns["-inet"]))
          nf["-inet"] = 0; nd["-inet"] = 0; ns["-inet"] = 0
        }
        nr["-inet"] = ireas
      }
      for (i = 1; i <= np; i++) if (pg[i] == "custom") {
        t = pt_[i]
        if (pr[i] == "ok") {
          if (nd[t] == 1)
            ev(now, "target_up", t, "info", t " reachable again", sprintf("{\"started\":%.0f,\"duration_s\":%.0f}", ns[t], now - ns[t]))
          nf[t] = 0; nd[t] = 0; ns[t] = 0
        } else {
          nf[t]++
          if (nf[t] == 1) { ns[t] = now; nd[t] = 0 }
          if (nf[t] >= 2 && nd[t] == 0) {
            nd[t] = 1
            ev(ns[t], "target_down", t, "warn", t " unreachable", sprintf("{\"started\":%.0f,\"targets\":{\"%s\":\"%s\"},\"tool\":\"%s\"}", ns[t], esc(t), pr[i], esc(ptl[i])))
          }
        }
      }
    }
    K["last_net"] = now
  }

  # --- write the state
  K["ver"] = VER; K["boot_id"] = (bootid == "" ? "-" : bootid); K["up"] = up; K["last_ts"] = now
  K["acc_hour"] = acc_hour
  if (PERSIST == 1) K["last_persist"] = now
  if (DO_CLEAN == 1) K["last_clean"] = DAY
  nk = keys(K, kn)
  for (i = 1; i <= nk; i++) w("k " kn[i] " " K[kn[i]])
  nk = keys(prx, kn)
  for (i = 1; i <= nk; i++) w(sprintf("p %s %.0f %.0f", kn[i], prx[kn[i]], ptx[kn[i]]))
  nk = keys(arx, kn)
  for (i = 1; i <= nk; i++) w(sprintf("a %s %.0f %.0f", kn[i], arx[kn[i]], atx[kn[i]]))
  nk = keys(nf, kn)
  for (i = 1; i <= nk; i++) {
    t = kn[i]
    if (t == "-inet") { if (INET == "") continue }
    else if (!inlist(CUSTOM, t)) continue
    w(sprintf("n %s %.0f %.0f %.0f %s", t, nf[t], ns[t], nd[t], (nr[t] == "" ? "-" : nr[t])))
  }
  nk = keys(tab, kn)
  for (i = 1; i <= nk; i++) w(sprintf("t %s %.0f %.0f %.1f", kn[i], tab[kn[i]], tst[kn[i]], tpk[kn[i]]))
  if (sh != "") w(sprintf("s %.0f %.0f %.3f %.3f %.3f %.3f", sh, sn, scs, scp, sms, sdk))
  close(STATE)
  if (PERSIST == 1) close(STNEW)
  close(EVF); close(TRF); close(SYF); close(SHF)
}
'

[ "$PERSIST" = 1 ] && [ -f "$DATA/.state.new" ] && mv -f "$DATA/.state.new" "$DATA/.state"

# ---- clean-up, once a day: keep the "#" header, drop old rows ----
if [ "$DO_CLEAN" = 1 ]; then
  CL=$RUN/clean.list
  : > "$CL"
  awk -v NOW="$NOW" -v DATA="$DATA" -v LIST="$CL" '
  function clean(f, days,   cut, l, drop, keep) {
    cut = NOW - days * 86400; drop = 0
    while ((getline l < f) > 0) { if (l !~ /^#/ && (l + 0) < cut) drop++ }
    close(f)
    if (drop == 0) return
    while ((getline l < f) > 0) { if (l ~ /^#/ || (l + 0) >= cut) print l > (f ".tmp") }
    close(f); close(f ".tmp")
    print f > LIST
  }
  BEGIN {
    clean(DATA "/traffic.tsv", 400); clean(DATA "/sys.tsv", 14)
    clean(DATA "/sys-hour.tsv", 400); clean(DATA "/events.tsv", 400)
  }'
  while IFS= read -r cf; do
    [ -f "$cf.tmp" ] && mv -f "$cf.tmp" "$cf"
  done < "$CL"
fi
exit 0
