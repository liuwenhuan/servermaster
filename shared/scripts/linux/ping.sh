#!/bin/sh
# ServerMaster ping v1 — packet loss and reply time from this host to TARGET. Parsing happens in the client core.
# Run as: sh -s -- TARGET [COUNT=10]   (script on stdin)
# Sends COUNT (1..50) echo requests, 0.25 s apart; a ping that cannot space them (busybox) sends at most 3, one a second.
# The summary lines of ping are returned as is.
# No ping found: {"tool":"none"}.
# Prints exactly one line:  __VPSM__{"v":1,"kind":"ping","tool":"...","target":"...","raw":"<ping summary, JSON-escaped>"}
LC_ALL=C
export LC_ALL

esc() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'; }

# jraw reads stdin and prints it as the body of a JSON string (no surrounding quotes).
jraw() {
  ESC=$(printf '\033')
  sed "s/${ESC}\[[0-9;]*[A-Za-z]//g" | tr -d '\000-\010\013\014\016-\037' |
    awk 'BEGIN{ORS=""} {gsub(/\\/,"\\\\"); gsub(/"/,"\\\""); gsub(/\t/,"\\t"); print (NR>1 ? "\\n" : "") $0}'
}

TARGET=$1
COUNT=${2:-10}

emit() { # tool, raw
  printf '__VPSM__{"v":1,"kind":"ping","tool":"%s","target":"%s","raw":"' "$1" "$(esc "$TARGET")"
  if [ -n "$2" ]; then printf '%s\n' "$2" | jraw; fi
  printf '"}\n'
}

[ -n "$TARGET" ] || { emit error ""; exit 0; }
case "$TARGET" in
  *[!A-Za-z0-9.:_-]*) emit error ""; exit 0 ;;
esac
case "$COUNT" in
  '' | *[!0-9]*) COUNT=10 ;;
esac
[ "$COUNT" -ge 1 ] 2>/dev/null || COUNT=10
[ "$COUNT" -le 50 ] || COUNT=50

command -v ping >/dev/null 2>&1 || { emit none ""; exit 0; }

out=$(ping -n -q -c "$COUNT" -i 0.25 -W 2 "$TARGET" 2>&1)
case "$out" in
  *"nvalid option"* | *"nrecognized"* | *Usage* | *"not permitted"*)
    [ "$COUNT" -le 3 ] || COUNT=3
    out=$(ping -n -q -c "$COUNT" -W 2 "$TARGET" 2>&1) ;;
esac
emit ping "$(printf '%s\n' "$out" | tail -n 3)"
