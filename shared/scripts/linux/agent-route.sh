#!/bin/sh
# ====================================================================================
# ServerMaster 主机监控服务 · 路由检查脚本 agent-route.sh · 格式版本 2
# ServerMaster host agent · route check · format v2
#
# 为什么有它 / Why:
#   定期测一下从这台主机到几个指定目标的网络路径（逐跳），路径变了就记一条事件，
#   方便事后分析「那天为什么变慢 / 变绕」。只记录、不修改系统。
#   Periodically traces the network path (hop by hop) from this host to a few targets and logs an
#   event when the path changes, so a slowdown or detour can be explained afterwards. It only
#   records; it changes nothing.
# 谁在运行它 / Run by:
#   @RUNBY_ZH@
#   @RUNBY_EN@
# 写什么 / Writes:   /var/lib/vpsmaster/events.tsv, /var/lib/vpsmaster/.route-*, /run/vpsmaster/
# 读什么 / Reads:    /etc/vpsmaster/agent.conf
# 网络访问 / Network: 向 agent.conf 里 route_targets 的目标发 traceroute（每跳一个小包），不发送任何主机数据。
#                    Sends traceroute probes (one small packet per hop) to the route_targets in
#                    agent.conf and never sends any data about this host.
# 卸载 / Remove:     在 ServerMaster 里点「卸载主机监控服务」，或见 agent.sh 开头。 See the top of agent.sh.
# ====================================================================================
#
# 用法 / Usage: agent-route.sh [now]     "now" 跳过间隔判断，立刻检查 / skip the interval check
#
# 规则 / Rules (spec/design/host-agent-contract.md section 4):
#  - traceroute -> tracepath -> mtr -> hop-by-hop ping; only hop IPs are compared, "*" matches anything.
#  - A different path counts only when two measurements in a row agree (the second one is taken at once).
#  - Unchanged = nothing written. The same pair of paths swapping 3+ times in 24 h = one "flaps" record.
#  - 目录锁防并发；锁超过 15 分钟视为过期。
# 测试钩子 / test hooks: VPSM_NOW VPSM_DATA VPSM_RUN VPSM_CONF VPSM_NOLOCK VPSM_NOPATH VPSM_FORCE

VERSION=2
FMT=2
LC_ALL=C
export LC_ALL
# cron runs with a short PATH: add the usual places (tests set VPSM_NOPATH=1 to keep their PATH exactly)
[ "$VPSM_NOPATH" = 1 ] || PATH="$PATH:/usr/local/sbin:/usr/local/bin:/usr/sbin:/sbin"
umask 022

DATA=${VPSM_DATA:-/var/lib/vpsmaster}
RUN=${VPSM_RUN:-/run/vpsmaster}
CONF=${VPSM_CONF:-/etc/vpsmaster/agent.conf}
NOW=${VPSM_NOW:-}
[ -n "$NOW" ] || NOW=$(date +%s)
case $NOW in '' | *[!0-9]*) exit 0 ;; esac
FORCE=0
{ [ "$1" = now ] || [ "$VPSM_FORCE" = 1 ]; } && FORCE=1

[ -d "$DATA" ] || mkdir -p "$DATA" 2> /dev/null || exit 0
[ -d "$RUN" ] || mkdir -p "$RUN" 2> /dev/null || exit 0

# ---- configuration: only route_targets and route_interval_min matter here ----
RT="1.1.1.1 223.5.5.5"; RI=720
confout=$(awk '
BEGIN { cur = "" }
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
      if (cur == "route_targets" || cur == "route_interval_min") { val[cur] = substr(tok, j + 1); has[cur] = 1 }
    } else if (cur == "route_targets" || cur == "route_interval_min") val[cur] = val[cur] " " tok
  }
}
END {
  rt = "1.1.1.1 223.5.5.5"
  if ("route_targets" in has) {
    v = val["route_targets"]; gsub(/^ +| +$/, "", v)
    if (v ~ /^[A-Za-z0-9.:_ -]*$/) {
      n = split(v, a, " "); rt = ""; c = 0
      for (i = 1; i <= n; i++) {
        if (a[i] == "" || substr(a[i], 1, 1) == "-" || length(a[i]) > 253 || c >= 5) continue
        rt = rt (c ? " " : "") a[i]; c++
      }
    }
  }
  ri = 720
  if ("route_interval_min" in has) {
    v = val["route_interval_min"]; gsub(/^ +| +$/, "", v)
    if (v ~ /^[0-9]+$/ && v + 0 >= 10 && v + 0 <= 10080) ri = v
  }
  print "route_targets " rt
  print "route_interval_min " ri
}' "$CONF" 2> /dev/null)
if [ -n "$confout" ]; then
  while read -r ck cv; do
    case $ck in
      route_targets) RT=$cv ;;
      route_interval_min) RI=$cv ;;
    esac
  done <<EOF
$confout
EOF
fi
[ -n "$RT" ] || exit 0

# ---- interval (the timer wakes up every 10 minutes; most wake-ups find nothing due) ----
LASTF=$RUN/route.last
last=0
[ -f "$LASTF" ] && read -r last < "$LASTF"
case $last in '' | *[!0-9]*) last=0 ;; esac
if [ "$FORCE" != 1 ] && [ "$NOW" -ge "$last" ] && [ $((NOW - last)) -lt $((RI * 60 - 60)) ]; then exit 0; fi

# ---- directory lock (a lock older than 15 minutes is stale and removed) ----
LOCK=$RUN/route.lock
if [ "$VPSM_NOLOCK" != 1 ]; then
  if ! mkdir "$LOCK" 2> /dev/null; then
    lt=0
    read -r lt < "$LOCK/t" 2> /dev/null
    case $lt in '' | *[!0-9]*) lt=0 ;; esac
    if [ "$NOW" -ge "$lt" ] && [ $((NOW - lt)) -lt 900 ]; then exit 0; fi
    rm -rf "$LOCK"
    mkdir "$LOCK" 2> /dev/null || exit 0
  fi
  echo "$NOW" > "$LOCK/t"
  trap 'rm -rf "$LOCK"' EXIT
  trap 'exit 0' HUP INT TERM
fi
echo "$NOW" > "$LASTF"

# ---- meta -> wording of the header of events.tsv, if this script has to create it ----
SCHED=unknown
if [ -f "$DATA/meta" ]; then
  while IFS='=' read -r mk mv; do
    case $mk in scheduler) SCHED=$mv ;; esac
  done < "$DATA/meta"
fi
EVF=$DATA/events.tsv
if [ ! -s "$EVF" ]; then
  case $SCHED in
    systemd) WZ="systemd 定时器 vpsmaster-agent.timer（每分钟）调用 agent.sh；路由变化由 vpsmaster-agent-route.timer 调用 /usr/local/lib/vpsmaster/agent-route.sh。"
      WE="systemd timer vpsmaster-agent.timer (every minute) runs agent.sh; route changes come from vpsmaster-agent-route.timer (/usr/local/lib/vpsmaster/agent-route.sh)." ;;
    cron) WZ="cron（/etc/cron.d/vpsmaster-agent 或 root 的 crontab）调用 agent.sh（每分钟）和 /usr/local/lib/vpsmaster/agent-route.sh（每 10 分钟）。"
      WE="cron (/etc/cron.d/vpsmaster-agent or root's crontab) runs agent.sh (every minute) and /usr/local/lib/vpsmaster/agent-route.sh (every 10 minutes)." ;;
    *) WZ="由安装时选择的定时机制（systemd 定时器或 cron）调用 agent.sh 和 agent-route.sh。"
      WE="Run by the scheduler chosen at install time (systemd timer or cron): agent.sh and agent-route.sh." ;;
  esac
  {
    printf '# ServerMaster 主机监控服务 · events.tsv · 格式版本 %s\n' "$FMT"
    printf '# ServerMaster host agent · events.tsv · format v%s\n' "$FMT"
    printf '# 为什么记录：记录联网中断、路由变化、资源超阈值、重启，供事后分析这台主机的运行状态。\n'
    printf '# Why: Records internet outages, route changes, threshold breaches and reboots for after-the-fact analysis.\n'
    printf '# 谁记录：%s\n' "$WZ"
    printf '# Written by: %s\n' "$WE"
    printf '# 列 / Columns: time_utc kind object level summary detail_json        # append only; rows older than 400 days are removed\n'
  } > "$EVF" 2> /dev/null
fi

# ---- tools ----
RTOOLS=
for tl in traceroute tracepath mtr ping; do
  command -v "$tl" > /dev/null 2>&1 && RTOOLS="$RTOOLS${RTOOLS:+ }$tl"
done
[ -n "$RTOOLS" ] || exit 0

# ---- one awk program for everything about paths ----
# MODE=norm   RAW TOOL DEST        -> normalised hop list on stdout ("tool X", "reached 0|1", "N ip rtt"...)
# MODE=cmp    FA FB                -> exit 0 same path, 1 different
# MODE=baseline FA BASE TOOL TARGET   -> write BASE, emit route_baseline
# MODE=change OLD FA FB HIST TOOL TARGET -> emit route_change (or fold into a flaps record), write OLD
PROG='
function esc(s) { gsub(/[\\"]/, "", s); gsub(/[\t\r\n]/, " ", s); return s }
function setHop(h, ipx, r) { if (!(h in hip)) { hip[h] = ipx; hrt[h] = r; if (h > hmax) hmax = h } }
function load(f, w,   l, n, a, i) {
  cnt[w] = 0; rch[w] = 0; tl[w] = ""
  while ((getline l < f) > 0) {
    n = split(l, a, " ")
    if (a[1] == "tool") tl[w] = a[2]
    else if (a[1] == "reached") rch[w] = a[2] + 0
    else if (a[1] ~ /^[0-9]+$/) { cnt[w]++; ip[w, cnt[w]] = a[2]; rt[w, cnt[w]] = a[3] }
  }
  close(f)
}
function same(x, y,   i) {
  if (cnt[x] == 0 || cnt[y] == 0) return 0
  if (rch[x] != rch[y] || cnt[x] != cnt[y]) return 0
  for (i = 1; i <= cnt[x]; i++) if (ip[x, i] != "*" && ip[y, i] != "*" && ip[x, i] != ip[y, i]) return 0
  return 1
}
function merge(x, y, w,   i) { # prefer y (the later measurement); fill its gaps from x
  cnt[w] = cnt[y]; rch[w] = rch[y]; tl[w] = tl[y]
  for (i = 1; i <= cnt[y]; i++) {
    if (ip[y, i] == "*" && ip[x, i] != "*") { ip[w, i] = ip[x, i]; rt[w, i] = rt[x, i] }
    else { ip[w, i] = ip[y, i]; rt[w, i] = rt[y, i] }
  }
}
function hops(w,   i, s) {
  s = ""
  for (i = 1; i <= cnt[w]; i++) {
    s = s (i > 1 ? "," : "") "{\"n\":" i ",\"ip\":\"" esc(ip[w, i]) "\""
    if (ip[w, i] != "*" && rt[w, i] ~ /^[0-9.]+$/) s = s ",\"rtt\":" rt[w, i]
    s = s "}"
  }
  return "[" s "]"
}
function sig(w,   i, s) { s = rch[w] ":"; for (i = 1; i <= cnt[w]; i++) s = s (i > 1 ? "," : "") ip[w, i]; return s }
function ssame(a, b,   p, q, x, y, n, m, i) {
  p = index(a, ":"); q = index(b, ":")
  if (substr(a, 1, p - 1) != substr(b, 1, q - 1)) return 0
  n = split(substr(a, p + 1), x, ","); m = split(substr(b, q + 1), y, ",")
  if (n != m) return 0
  for (i = 1; i <= n; i++) if (x[i] != "*" && y[i] != "*" && x[i] != y[i]) return 0
  return 1
}
function save(w, f,   i) {
  printf "reached %d\n", rch[w] > f
  for (i = 1; i <= cnt[w]; i++) printf "%d %s %s\n", i, ip[w, i], (rt[w, i] == "" ? "-" : rt[w, i]) > f
  close(f)
}
function ev(ts, kind, obj, lvl, sum, det,   line, f) {
  while ((getline line < EVF) > 0) { if (line ~ /^#/) continue; split(line, f, "\t"); if (sprintf("%.0f", f[1] + 0) == sprintf("%.0f", ts) && f[2] == kind && f[3] == obj) { ts++; close(EVF); ev(ts, kind, obj, lvl, sum, det); return } }
  close(EVF)
  printf "%.0f\t%s\t%s\t%s\t%s\t%s\n", ts, kind, obj, lvl, sum, det >> EVF
  close(EVF)
}
BEGIN {
  now = NOW + 0; EVF = DATA "/events.tsv"
  if (MODE == "norm") {
    destip = (DEST ~ /^[0-9.]+$/ || DEST ~ /:/) ? DEST : ""
    hmax = 0; tlr = 0; rf = -1
    while ((getline l < RAW) > 0) {
      n = split(l, a, " ")
      if (TOOL == "traceroute") {
        if (a[1] == "traceroute" && match(l, /\([^)]*\)/)) { destip = substr(l, RSTART + 1, RLENGTH - 2); continue }
        if (a[1] !~ /^[0-9]+$/) continue
        ipx = "*"; r = ""
        for (i = 2; i <= n; i++) if (a[i] != "*") { ipx = a[i]; if (a[i + 1] ~ /^[0-9.]+$/) r = a[i + 1]; break }
        setHop(a[1] + 0, ipx, r)
      } else if (TOOL == "tracepath") {
        if (a[1] !~ /^[0-9]+\??:$/) continue
        h = a[1] + 0
        if (l ~ /no reply/) { setHop(h, "*", ""); continue }
        if (a[2] ~ /^\[/ || a[2] == "") continue
        r = a[3]; sub(/ms$/, "", r); if (r !~ /^[0-9.]+$/) r = ""
        setHop(h, a[2], r)
        if (l ~ /reached/) tlr = 1
      } else if (TOOL == "mtr") {
        if (a[1] !~ /^[0-9]+\.\|--$/) continue
        ipx = (a[2] == "???" ? "*" : a[2]); r = a[5]; if (r !~ /^[0-9.]+$/) r = ""
        setHop(a[1] + 0, ipx, r)
      } else {
        if (a[1] == "reached") { rf = a[2] + 0; continue }
        if (a[1] ~ /^[0-9]+$/) setHop(a[1] + 0, a[2], (a[3] == "-" ? "" : a[3]))
      }
    }
    close(RAW)
    last = 0
    for (i = 1; i <= hmax; i++) { if (!(i in hip)) { hip[i] = "*"; hrt[i] = "" } ; if (hip[i] != "*") last = i }
    if (last == 0) exit 0
    if (rf >= 0) reached = rf
    else if (destip != "") reached = (tolower(hip[last]) == tolower(destip)) ? 1 : 0
    else reached = (last == hmax || tlr) ? 1 : 0
    printf "tool %s\nreached %d\n", (TOOL == "plain" ? "ping" : TOOL), reached
    for (i = 1; i <= last; i++) printf "%d %s %s\n", i, hip[i], (hrt[i] == "" ? "-" : hrt[i])
    exit 0
  }
  if (MODE == "cmp") { load(FA, "A"); load(FB, "B"); exit (same("A", "B") ? 0 : 1) }
  if (MODE == "baseline") {
    load(FA, "A")
    save("A", BASE)
    ev(now, "route_baseline", TARGET, "info", "route baseline to " esc(TARGET) ": " cnt["A"] " hops", sprintf("{\"hops\":%s,\"reached\":%s,\"tool\":\"%s\"}", hops("A"), (rch["A"] ? "true" : "false"), esc(TOOL)))
    exit 0
  }
  if (MODE == "change") {
    load(OLD, "O"); load(FA, "A"); load(FB, "B")
    merge("A", "B", "M")
    ch = ""; nc = 0; first = ""
    mx = (cnt["O"] > cnt["M"]) ? cnt["O"] : cnt["M"]
    for (i = 1; i <= mx; i++) {
      o = (i <= cnt["O"]) ? ip["O", i] : "-"; v = (i <= cnt["M"]) ? ip["M", i] : "-"
      if (o != "*" && v != "*" && o != v) {
        ch = ch (nc++ ? "," : "") "{\"hop\":" i ",\"from\":\"" esc(o) "\",\"to\":\"" esc(v) "\"}"
        if (first == "") first = "hop " i " " o " -> " v
      }
    }
    so = sig("O"); sn = sig("M")
    # history of confirmed changes in the last 24 h: ts, from, to, flapped
    nh = 0; pairs = 0; flapped = 0
    while ((getline l < HIST) > 0) {
      n = split(l, a, "\t")
      if (n < 4 || (a[1] + 0) < now - 86400) continue
      nh++; ht[nh] = a[1]; hf[nh] = a[2]; hto[nh] = a[3]; hfl[nh] = a[4]
      if ((ssame(a[2], so) && ssame(a[3], sn)) || (ssame(a[2], sn) && ssame(a[3], so))) { pairs++; if (a[4] == "1") flapped = 1 }
    }
    close(HIST)
    pairs++
    flaps = (pairs >= 3) ? pairs : 0
    nh++; ht[nh] = now; hf[nh] = so; hto[nh] = sn; hfl[nh] = (flaps ? "1" : "0")
    for (i = 1; i <= nh; i++) printf "%s\t%s\t%s\t%s\n", ht[i], hf[i], hto[i], hfl[i] > (HIST ".new")
    close(HIST ".new")
    save("M", OLD)
    if (flaps && flapped) exit 0
    txt = first
    if (cnt["O"] != cnt["M"]) txt = txt (txt == "" ? "" : "; ") "hops " cnt["O"] " -> " cnt["M"]
    txt = txt (txt == "" ? "" : "; ") (rch["M"] ? "destination reachable" : "destination not reached")
    if (flaps) sum = "route to " esc(TARGET) " is flapping between two paths (" flaps " changes in 24h)"
    else sum = "route to " esc(TARGET) " changed: " esc(txt)
    ev(now, "route_change", TARGET, "warn", sum, sprintf("{\"hops\":%s,\"reached\":%s,\"old\":%s,\"old_reached\":%s,\"changes\":[%s],\"old_len\":%d,\"new_len\":%d,\"flaps\":%d,\"tool\":\"%s\"}", hops("M"), (rch["M"] ? "true" : "false"), hops("O"), (rch["O"] ? "true" : "false"), ch, cnt["O"], cnt["M"], flaps, esc(TOOL)))
    exit 0
  }
}
'
rawk() { awk -v NOW="$NOW" -v DATA="$DATA" "$@" "$PROG"; }

# ping with a given TTL: iputils and busybox take "-t TTL", GNU inetutils (Debian minimal images) wants "--ttl=TTL"
# and uses -t for something else (it says "unsupported packet type"), which one loopback ping tells.
ping_ttl() { # ttl target
  if [ "$PING_TTL" = long ]; then ping $pv -n -c1 -W1 --ttl="$1" "$2" 2>&1
  else ping $pv -n -c1 -W1 -t "$1" "$2" 2>&1; fi
}

ping_trace() { # target outfile: hop-by-hop ping, last resort
  pt=$1; po=$2; pi=1; prc=0; plines=
  pv=; case $pt in *:*) pv=-6 ;; esac
  PING_TTL=short
  case $(ping -n -c1 -W1 -t 64 127.0.0.1 2>&1) in *"unsupported packet type"*) PING_TTL=long ;; esac
  while [ "$pi" -le 20 ]; do
    pout=$(ping_ttl "$pi" "$pt")
    case $pout in
      *"ime to live exceeded"*)
        # iputils: "From 10.0.0.1 icmp_seq=1 Time to live exceeded"; inetutils: "36 bytes from 10.0.0.1: Time to live exceeded"
        case $pout in *"bytes from "*) pip=${pout#*bytes from } ;; *) pip=${pout#*From } ;; esac
        pip=${pip%% *}; pip=${pip%%:*}
        plines="$plines$pi $pip -
" ;;
      *"bytes from"*)
        pip=${pout#*bytes from }; pip=${pip%%:*}; pip=${pip%% *}
        prt=-; case $pout in *time=*) prt=${pout#*time=}; prt=${prt%% *} ;; esac
        plines="$plines$pi $pip $prt
"
        prc=1; break ;;
      *"From "*)
        pip=${pout#*From }; pip=${pip%% *}; pip=${pip%%:*}
        plines="$plines$pi $pip -
" ;;
      *) plines="$plines$pi * -
" ;;
    esac
    pi=$((pi + 1))
  done
  { printf 'reached %s\n' "$prc"; printf '%s' "$plines"; } > "$po"
}

measure() { # target outfile -> normalised hops, or an empty file
  # one raw file per measurement: the first pass runs them in parallel subshells, where $$ is the same for all of them
  mt=$1; mo=$2; mraw=$mo.raw
  mv6=; case $mt in *:*) mv6=-6 ;; esac
  : > "$mo"
  for rt in $RTOOLS; do
    case $rt in
      traceroute) traceroute -n -w1 -q1 -m20 $mv6 "$mt" > "$mraw" 2>&1 ;;
      tracepath) tracepath -n $mv6 "$mt" > "$mraw" 2>&1 ;;
      mtr) mtr -r -n -c1 $mv6 "$mt" > "$mraw" 2>&1 ;;
      ping) ping_trace "$mt" "$mraw"; rt=plain ;;
    esac
    rawk -v MODE=norm -v RAW="$mraw" -v TOOL="$rt" -v DEST="$mt" > "$mo"
    [ -s "$mo" ] && break
  done
  rm -f "$mraw"
}

# first pass: all targets at the same time (a trace can take 20 s)
i=0
for t in $RT; do
  i=$((i + 1))
  (measure "$t" "$RUN/route.$i.a") &
done
wait

i=0
for t in $RT; do
  i=$((i + 1))
  A=$RUN/route.$i.a
  B=$RUN/route.$i.b
  [ -s "$A" ] || continue
  base=$DATA/.route-$t
  hist=$DATA/.routehist-$t
  tool=
  read -r _k tool < "$A"
  if [ ! -s "$base" ]; then
    rawk -v MODE=baseline -v FA="$A" -v BASE="$base" -v TOOL="$tool" -v TARGET="$t"
    continue
  fi
  rawk -v MODE=cmp -v FA="$A" -v FB="$base" && continue
  # different: measure again at once, and only believe two agreeing measurements
  measure "$t" "$B"
  [ -s "$B" ] || continue
  rawk -v MODE=cmp -v FA="$A" -v FB="$B" || continue
  rawk -v MODE=cmp -v FA="$B" -v FB="$base" && continue
  read -r _k tool < "$B"
  rawk -v MODE=change -v OLD="$base" -v FA="$A" -v FB="$B" -v HIST="$hist" -v TOOL="$tool" -v TARGET="$t"
  [ -f "$hist.new" ] && mv -f "$hist.new" "$hist"
done
rm -f "$RUN"/route.*.a "$RUN"/route.*.b "$RUN"/route.*.raw
exit 0
