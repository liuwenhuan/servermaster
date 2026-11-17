#!/bin/sh
# ServerMaster host agent · reader · format v2 (read protocol: spec/design/host-agent-contract.md section 5)
# 主机监控服务 · 读取脚本：由 ServerMaster 应用经 SSH 以 `sh -s -- SINCE_TRAFFIC=… SINCE_SYS=… SINCE_EVENT=… LIMIT=…` 执行，
# 只读 /var/lib/vpsmaster 下的数据文件（不需要 root），输出一行 __VPSM__ JSON。不修改任何东西。
# Run by the app over SSH; read-only, needs no root, prints one __VPSM__ line.
#
# 返回时间 >= SINCE_* 的行（升序）；每类最多 LIMIT 行，超出则 truncated=true，调用方用新游标再读。
# 测试钩子 / test hooks: VPSM_DATA VPSM_RUN VPSM_NOW
LC_ALL=C
export LC_ALL

DATA=${VPSM_DATA:-/var/lib/vpsmaster}
RUN=${VPSM_RUN:-/run/vpsmaster}
NOW=${VPSM_NOW:-}
[ -n "$NOW" ] || NOW=$(date +%s)
ST=0; SS=0; SE=0; LIMIT=5000
for arg in "$@"; do
  case $arg in
    SINCE_TRAFFIC=*) ST=${arg#*=} ;;
    SINCE_SYS=*) SS=${arg#*=} ;;
    SINCE_EVENT=*) SE=${arg#*=} ;;
    LIMIT=*) LIMIT=${arg#*=} ;;
  esac
done
case $ST in '' | *[!0-9]*) ST=0 ;; esac
case $SS in '' | *[!0-9]*) SS=0 ;; esac
case $SE in '' | *[!0-9]*) SE=0 ;; esac
case $LIMIT in '' | *[!0-9]*) LIMIT=0 ;; esac
[ "$LIMIT" -gt 0 ] || LIMIT=5000
[ "$LIMIT" -le 100000 ] || LIMIT=100000

if [ ! -r "$DATA/meta" ]; then
  printf '__VPSM__{"v":1,"kind":"agent","installed":false}\n'
  exit 0
fi

NL='
'
# meta + the running hour (from the state in /run, or the on-disk copy after a reboot)
STATEF=$RUN/state
[ -r "$STATEF" ] || STATEF=$DATA/.state
head=$(awk -v NOW="$NOW" -v META="$DATA/meta" -v STATE="$STATEF" '
function esc(s) { gsub(/[\\"]/, "", s); gsub(/[\t\r\n]/, " ", s); return s }
BEGIN {
  while ((getline l < META) > 0) {
    if (l ~ /^#/) continue
    i = index(l, "="); if (i == 0) continue
    m[substr(l, 1, i - 1)] = substr(l, i + 1)
  }
  close(META)
  fmt = m["fmt"] + 0; ver = m["version"] + 0; ia = m["installed_at"] + 0
  while ((getline l < STATE) > 0) {
    n = split(l, f, " ")
    if (f[1] == "k" && f[2] == "last_ts") last = f[3] + 0
    else if (f[1] == "k" && f[2] == "acc_hour") ah = f[3] + 0
    else if (f[1] == "a") { nc++; cn[nc] = f[2]; crx[nc] = f[3]; ctx[nc] = f[4] }
  }
  close(STATE)
  s = ""
  for (i = 1; i <= nc; i++) s = s (i > 1 ? "," : "") sprintf("[%.0f,\"%s\",%.0f,%.0f]", ah, esc(cn[i]), crx[i], ctx[i])
  printf "\"installed\":true,\"fmt\":%d,\"version\":%d,\"install_id\":\"%s\",\"installed_at\":%.0f,\"scheduler\":\"%s\",\"now\":%.0f,\"last_sample\":%.0f,\"traffic_cur\":[%s]", fmt, ver, esc(m["install_id"]), ia, esc(m["scheduler"]), NOW, last, s
}')

# traffic: a later row for the same (hour, iface) replaces the earlier one
tr=$(awk -v F="$DATA/traffic.tsv" -v S="$ST" -v L="$LIMIT" '
function esc(s) { gsub(/[\\"]/, "", s); gsub(/[\t\r\n]/, " ", s); return s }
BEGIN {
  while ((getline l < F) > 0) {
    if (l ~ /^#/) continue
    n = split(l, f, "\t")
    if (n < 4 || f[1] !~ /^[0-9]+$/ || f[3] !~ /^[0-9]+$/ || f[4] !~ /^[0-9]+$/) continue
    k = f[1] SUBSEP f[2]
    if (!(k in seen)) { seen[k] = 1; ord[++no] = k }
    rx[k] = f[3]; tx[k] = f[4]
  }
  for (i = 1; i <= no; i++) { split(ord[i], p, SUBSEP); if (p[1] + 0 >= S + 0) print p[1] "\t" p[2] "\t" rx[ord[i]] "\t" tx[ord[i]] }
}' | sort -s -n -k1,1 | awk -F '\t' -v L="$LIMIT" '
function esc(s) { gsub(/[\\"]/, "", s); gsub(/[\t\r\n]/, " ", s); return s }
{ if (n >= L) { t = 1; exit } printf "%s[%s,\"%s\",%s,%s]", (n++ ? "," : ""), $1, esc($2), $3, $4 }
END { printf "%s", (t ? "\n1" : "\n0") }')

# sys
sy=$(awk -F '\t' -v F="$DATA/sys.tsv" -v S="$SS" -v L="$LIMIT" '
BEGIN {
  while ((getline l < F) > 0) {
    if (l ~ /^#/) continue
    n = split(l, f, "\t")
    if (n < 5 || f[1] !~ /^[0-9]+$/ || f[2] !~ /^[0-9.]+$/ || f[3] !~ /^[0-9.]+$/ || f[4] !~ /^[0-9.]+$/ || f[5] !~ /^[0-9.]+$/) continue
    if (f[1] + 0 >= S + 0) print f[1] "\t" f[2] "\t" f[3] "\t" f[4] "\t" f[5]
  }
}' | sort -s -n -k1,1 | awk -F '\t' -v L="$LIMIT" '
{ if (n >= L) { t = 1; exit } printf "%s[%s,%s,%s,%s,%s]", (n++ ? "," : ""), $1, $2, $3, $4, $5 }
END { printf "%s", (t ? "\n1" : "\n0") }')

# events
ev=$(awk -F '\t' -v F="$DATA/events.tsv" -v S="$SE" '
BEGIN {
  while ((getline l < F) > 0) {
    if (l ~ /^#/) continue
    n = split(l, f, "\t")
    if (n < 6 || f[1] !~ /^[0-9]+$/) continue
    if (f[1] + 0 >= S + 0) print l
  }
}' | sort -s -n -k1,1 | awk -F '\t' -v L="$LIMIT" '
function esc(s) { gsub(/[\\"]/, "", s); gsub(/[\t\r\n]/, " ", s); return s }
{
  if (n >= L) { t = 1; exit }
  d = $6
  if (d !~ /^\{.*\}$/) d = "{}"
  printf "%s[%s,\"%s\",\"%s\",\"%s\",\"%s\",%s]", (n++ ? "," : ""), $1, esc($2), esc($3), esc($4), esc($5), d
}
END { printf "%s", (t ? "\n1" : "\n0") }')

# split "<rows>\n<flag>"
tr_flag=${tr##*"$NL"}; tr=${tr%"$NL"*}
sy_flag=${sy##*"$NL"}; sy=${sy%"$NL"*}
ev_flag=${ev##*"$NL"}; ev=${ev%"$NL"*}
trunc=false
[ "$sy_flag" = 1 ] && trunc=true
[ "$ev_flag" = 1 ] && trunc=true
[ "$tr_flag" = 1 ] && trunc=true

printf '__VPSM__{"v":1,"kind":"agent",%s,"traffic":[%s],"sys":[%s],"events":[%s],"truncated":%s}\n' "$head" "$tr" "$sy" "$ev" "$trunc"
