#!/bin/sh
# ServerMaster vnstat v1 — traffic of the current billing period according to vnstat (2.x JSON), if installed.
# Run as: sh -s -- [BILLING_DAY=1]   (script on stdin). Read it about once an hour, not on every sample.
# Not installed: {"v":1,"kind":"vnstat","installed":false}
# Installed:     {"v":1,"kind":"vnstat","installed":true,"period_start":"YYYY-MM-DD","rx":N,"tx":N,"ifaces":["eth0"]}
# The period starts on BILLING_DAY at 00:00 of the server's local date (clamped to the month's last day);
# vnstat keeps per-day totals, so the sum covers whole days from period_start through today.
LC_ALL=C
export LC_ALL

BD=${1:-1}
case "$BD" in ''|*[!0-9]*) BD=1 ;; esac
[ "$BD" -ge 1 ] && [ "$BD" -le 31 ] || BD=1

if ! command -v vnstat >/dev/null 2>&1; then
  printf '__VPSM__{"v":1,"kind":"vnstat","installed":false}\n'
  exit 0
fi

js=$(vnstat --json d 70 2>/dev/null)
case "$js" in
  '{'*) ;;
  *) printf '__VPSM__{"v":1,"kind":"vnstat","installed":true,"error":"vnstat has no usable --json output (needs 2.x)"}\n'; exit 0 ;;
esac

today=$(date +%Y-%m-%d)

printf '%s' "$js" | tr -d ' \n\t\r' | awk -v today="$today" -v bd="$BD" '
function dim(y, m) {
  if (m == 2) return ((y % 4 == 0 && y % 100 != 0) || y % 400 == 0) ? 29 : 28
  if (m == 4 || m == 6 || m == 9 || m == 11) return 30
  return 31
}
function clamp(y, m) { return bd > dim(y, m) ? dim(y, m) : bd }
function key(y, m, d) { return y * 10000 + m * 100 + d }
BEGIN {
  RS = "\001"
  split(today, t, "-"); ty = t[1] + 0; tm = t[2] + 0; td = t[3] + 0
  if (td >= clamp(ty, tm)) { sy = ty; sm = tm } else { sm = tm - 1; sy = ty; if (sm == 0) { sm = 12; sy-- } }
  sd = clamp(sy, sm)
  start = key(sy, sm, sd)
}
{
  s = $0
  # walk interfaces: {"name":"eth0", ... "day":[ {...},{...} ]}
  while (match(s, /"name":"[^"]*"/)) {
    nm = substr(s, RSTART + 8, RLENGTH - 9)
    s = substr(s, RSTART + RLENGTH)
    nxt = index(s, "\"name\":\"")
    seg = nxt ? substr(s, 1, nxt - 1) : s
    p = index(seg, "\"day\":[")
    if (!p) continue
    days = substr(seg, p)
    used = 0
    while (match(days, /"date":\{"year":[0-9]+,"month":[0-9]+,"day":[0-9]+\},"rx":[0-9]+,"tx":[0-9]+/)) {
      e = substr(days, RSTART, RLENGTH)
      days = substr(days, RSTART + RLENGTH)
      gsub(/[^0-9,]/, "", e)       # year,month,day,rx,tx
      split(e, f, ",")
      if (key(f[1], f[2], f[3]) >= start) { rx += f[4]; tx += f[5]; used = 1 }
    }
    if (used) names = names (names == "" ? "" : ",") "\"" nm "\""
  }
}
END {
  printf "__VPSM__{\"v\":1,\"kind\":\"vnstat\",\"installed\":true,\"period_start\":\"%04d-%02d-%02d\",\"rx\":%.0f,\"tx\":%.0f,\"ifaces\":[%s]}\n", sy, sm, sd, rx, tx, names
}'
