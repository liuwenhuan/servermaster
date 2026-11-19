#!/bin/sh
# ServerMaster route v1 — return route from this host to TARGET. Parsing happens in the client core.
# Run as: sh -s -- TARGET [ALLOW_DOWNLOAD=0]   (script on stdin; 2 = also keep the verified download in ~/.vpsmaster/bin)
# Tool priority (a nexttrace that crashes or cannot run is skipped, not reported): nexttrace (present) -> nexttrace (downloaded, only when ALLOW_DOWNLOAD=1, into mktemp -d,
# deleted afterwards) -> mtr -z -n -r -c 3 -> traceroute -A -n -> tracepath -n. None found: {"tool":"none"}.
# Prints exactly one line:  __VPSM__{"v":1,"kind":"route","tool":"...","target":"...","raw":"<tool output, JSON-escaped>"}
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
ALLOW=${2:-0}

emit() { # tool, raw-file
  printf '__VPSM__{"v":1,"kind":"route","tool":"%s","target":"%s","raw":"' "$1" "$(esc "$TARGET")"
  if [ -n "$2" ] && [ -f "$2" ]; then jraw <"$2"; fi
  printf '"}\n'
}

[ -n "$TARGET" ] || { emit error ""; exit 0; }
case "$TARGET" in
  *[!A-Za-z0-9.:_-]*) emit error ""; exit 0 ;;
  -*) emit error ""; exit 0 ;;
esac

dir=$(mktemp -d 2>/dev/null) || { emit error ""; exit 0; }
trap 'rm -rf "$dir"' EXIT
trap 'rm -rf "$dir"; exit 143' TERM INT HUP
out=$dir/out

# limit runs a command for at most N seconds when timeout(1) exists.
limit() {
  n=$1; shift
  if command -v timeout >/dev/null 2>&1; then timeout "$n" "$@"; else "$@"; fi
}

# run_nexttrace traces with the given binary and exits; it returns to try the next tool when nexttrace cannot
# open raw sockets or cannot run successfully (including a crash).
run_nexttrace() {
  limit 120 "$1" -C -q 3 "$TARGET" >"$out" 2>&1
  rc=$?
  if grep -qiE 'operation not permitted|permission denied' "$out"; then return 1; fi
  # A nexttrace that cannot run or dies from a signal (126/127, 128+n: "Bus error", "Segmentation fault") traced
  # nothing: its message is not a route, so the next tool gets its turn. 124, a timeout, keeps the partial output.
  if [ "$rc" -ge 125 ]; then return 1; fi
  emit nexttrace "$out"
  exit 0
}

if command -v nexttrace >/dev/null 2>&1; then
  run_nexttrace "$(command -v nexttrace)"
fi

# A copy kept by an earlier ALLOW_DOWNLOAD=2 run.
KEEP=${HOME:+$HOME/.vpsmaster/bin}
keep_writable=1
if [ -n "$KEEP" ] && [ -x "$KEEP/nexttrace" ]; then
  # Probe only: leave a broken copy in place for the user to inspect. Do not delete it or overwrite it with a new
  # download; a verified temporary download may still run when allowed, otherwise the other tools answer.
  limit 10 "$KEEP/nexttrace" -V >/dev/null 2>&1
  probe_rc=$?
  if [ "$probe_rc" -eq 0 ]; then
    run_nexttrace "$KEEP/nexttrace"
  fi
  # Reaching here means either the probe or the trace failed; preserve the existing file in both cases.
  keep_writable=0
fi

if [ "$ALLOW" = "1" ] || [ "$ALLOW" = "2" ]; then
  case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) arch= ;;
  esac
  if [ -n "$arch" ]; then
    bin=$dir/nexttrace
    url="https://github.com/nxtrace/NTrace-core/releases/latest/download/nexttrace_linux_$arch"
    # fetch URL FILE: https only, curl or wget
    fetch() {
      if command -v curl >/dev/null 2>&1; then
        curl -sSfL --proto '=https' --connect-timeout 8 --max-time 60 -o "$2" "$1" 2>/dev/null
      elif command -v wget >/dev/null 2>&1; then
        wget -q -T 15 -O "$2" "$1" 2>/dev/null
      else
        return 1
      fi
    }
    # The binary is only kept when its SHA-256 equals the digest GitHub lists for that release asset (a truncated or
    # corrupted download is rejected; the digest comes from the same GitHub origin, so it is not a signature).
    # No digest or no sha256 tool: do not run it, fall through to the next tool.
    sum=
    if fetch "$url" "$bin" && [ -s "$bin" ]; then
      want=
      if fetch "https://api.github.com/repos/nxtrace/NTrace-core/releases/latest" "$dir/rel.json"; then
        want=$(awk -v n="nexttrace_linux_$arch" '/"name":/ {cur=($0 ~ "\"" n "\"")} cur && /"digest":/ {gsub(/.*"sha256:|".*/,""); print; exit}' "$dir/rel.json")
      fi
      if command -v sha256sum >/dev/null 2>&1; then
        sum=$(sha256sum "$bin" | awk '{print $1}')
      elif command -v openssl >/dev/null 2>&1; then
        sum=$(openssl dgst -sha256 "$bin" | awk '{print $NF}')
      fi
      case "$want" in
        [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]*) [ "$sum" = "$want" ] || rm -f "$bin" ;;
        *) rm -f "$bin" ;;
      esac
    fi
    if [ -s "$bin" ]; then
      chmod +x "$bin"
      # ALLOW_DOWNLOAD=2 keeps the verified binary for this user, so the next runs do not download it again.
      if [ "$ALLOW" = "2" ] && [ "$keep_writable" = "1" ] && [ -n "$KEEP" ] && mkdir -p "$KEEP" 2>/dev/null && cp "$bin" "$KEEP/nexttrace" 2>/dev/null; then
        chmod 755 "$KEEP/nexttrace" 2>/dev/null
      fi
      run_nexttrace "$bin"
    fi
  fi
fi

if command -v mtr >/dev/null 2>&1; then
  limit 120 mtr -z -n -r -c 3 "$TARGET" >"$out" 2>&1
  emit mtr "$out"
  exit 0
fi

if command -v traceroute >/dev/null 2>&1; then
  limit 150 traceroute -A -n -w 1 -q 3 -m 30 "$TARGET" >"$out" 2>&1
  # busybox traceroute has no -A: run again without it
  if grep -qiE 'invalid option|unrecognized option|^usage' "$out"; then
    limit 150 traceroute -n -w 1 -q 3 -m 30 "$TARGET" >"$out" 2>&1
  fi
  emit traceroute "$out"
  exit 0
fi

if command -v tracepath >/dev/null 2>&1; then
  limit 120 tracepath -n "$TARGET" >"$out" 2>&1
  emit tracepath "$out"
  exit 0
fi

# No tool at all: say the CPU architecture, so the client can bring its own nexttrace and run again.
printf '__VPSM__{"v":1,"kind":"route","tool":"none","target":"%s","arch":"%s","raw":""}\n' "$(esc "$TARGET")" "$(uname -m)"
