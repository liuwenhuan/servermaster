# agent-win test fixtures

Used by `app-mygo/internal/agent/winscripts_test.go` (Windows host agent scripts, run with `pwsh` when available).

- `tracert-*.txt` — samples of `tracert -d -h 20 -w 800` output (English, Chinese, unreachable target with trailing silent hops, IPv6, unresolved host, all silent). Written from the documented output format, **not captured on a real Windows host**.
- `agent-conf-cases.txt` — agent.conf lines that the scripts must ignore.
