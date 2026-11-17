# M3 test vectors (network and performance tests)

Generated and verified by `python3 -I shared/tools/m34_ref.py` (`--write` regenerates, no flag checks for drift).
Both cores must reproduce every expectation. Numbers are compared with an absolute tolerance of 1e-9.

Rounding: `round1(x) = floor(x*10 + 0.5)/10`, `round2(x) = floor(x*100 + 0.5)/100`, integers `floor(x + 0.5)`.
Means are `sum/len` with the sum taken in input order.

## Raw route samples (`route-*.txt`)
Raw output of the route tool, as the remote script puts it into the `raw` field.
`route-traceroute-busybox-real.txt` (Alpine busybox) and `route-tracepath-real.txt` (Rocky `tracepath`) were captured from the dev
fleet; the others are synthetic but follow the real formats (nexttrace `-C -q 3`, `mtr -z -n -r -c 3`, `traceroute -A -n`).

## `route-cases.jsonl`
Two kinds of rows.

`{"kind":"parse","name","tool","file","hops":[Hop...],"verdict"}` : `ParseRoute(tool, contents of file)` must equal `hops` and
`Verdict(hops)` must equal `verdict`. `Hop` = `{"n","ip","asn","tag","rtt_ms","loss_pct","loc"}`:

| field | meaning |
|---|---|
| n | hop number as printed by the tool |
| ip | first address of the hop, `""` for a timeout |
| asn | `"AS4809"`, or `""` (none, timeout, or private) |
| tag | from `rules/asn_tags.yaml` (`"CN2"`); `"内网"` for private addresses (10/8, 172.16/12, 192.168/16, 100.64/10, 127/8, 169.254/16, IPv6 fc00::/7, fe80::/10, ::1; their asn is forced to `""`); `""` otherwise |
| rtt_ms | round2 of the mean reply time; 0 for a timeout |
| loss_pct | round1; 100 for a timeout |
| loc | free text location, only nexttrace provides it |

Per-tool parsing (lines that do not match the hop pattern are skipped):
* **mtr**: `^\s*(\d+)\.\|--\s+(.*)$`. Tokens: optional `AS<digits>|AS???`, then ip or `???`, then Loss%, Snt, Last, Avg, ... Loss may lack the `%` sign. rtt = Avg (0 for `???`). Continuation lines (` |-- ip`) are ignored.
* **traceroute -A -n**: `^\s*(\d+)\s+(.*)$`, tokens: `*` = lost probe; an IPv4 token sets the hop ip (first one wins) and an immediately following `[...]` token supplies the ASN (first `AS<digits>` inside; `[*]` = none); `<number> ms` = a reply. loss = stars/(stars+replies)*100. A line with neither stars nor replies is skipped. Works for busybox traceroute (no `[..]`).
* **tracepath -n**: `^\s*(\d+)\??:\s+(.*)$`. `[LOCALHOST]...` skipped; `no reply` = timeout; otherwise first token is the ip and `<number>ms` the rtt, loss 0. The same hop number may repeat: the first line with an ip wins (a timeout is replaced by a later line that has an ip).
* **tracert** (Windows `tracert -d`): `^\s*(\d+)\s+(.*)$`. Replies are `<number> ms` (`<1 ms` counts as 1), `*` = lost probe; ip = the last token when it is an IPv4 address, else `""` ("Request timed out."). loss = stars/(stars+replies)*100. No ASN information.
* **nexttrace**: `^\s*(\d+)\s+(.*)$`. All tokens `*` = timeout. Else ip = first IPv4 token, asn = first `\bAS(\d+)\b`, rtt = mean of every `<number> ms`, loc = the rest with `[...]` groups, `<number> ms`, the ip token (first occurrence), `AS<digits>` tokens, `*` and `/` removed, whitespace-joined by one space.

`{"kind":"verdict","name","asns":["","AS136038",...],"verdict"}` : hops built from the ASN strings only; see `rules/route_verdict.yaml` for the algorithm.

## `latency-cases.jsonl`
`{"name","rtts":[12.3,null,...],"expect":{"sent","recv","lost","min","avg","max","jitter"}}` : `null` = failed attempt. min/avg/max/jitter are round1;
jitter = mean absolute difference of consecutive *successful* RTTs (0 with fewer than two); all 0 when nothing succeeded.

## `bench-cases.jsonl`
`{"name","output":"<script stdout>","expect":{"cpu_single","cpu_multi","disk_4k","disk_seq"}}` : take the last `__VPSM__` line of `output`
(progress lines `__VPSM_PROG__{"stage":...}` precede it) and map it to the `share.TestReport.Bench` fields:
`cpu_single`/`cpu_multi` = integer rounding of the MB/s hash score (0 when null); `disk_4k` = `fmtRate(disk_4k_mbps)` (`""` when null);
`disk_seq` = `fmtRate(min(write, read))` (the one that exists if only one does, `""` if neither). `fmtRate(v)`: `v >= 1000` -> `"%.1f GB/s"` of `v/1000`;
`v >= 10` -> `"%.0f MB/s"`; else `"%.1f MB/s"`.

## Result JSON of the scripts (not vector-tested, produced by `shared/scripts/linux/*.sh`)
* route: `{"v":1,"kind":"route","tool":"nexttrace|mtr|traceroute|tracepath|none|error","target","raw"}`
* speed: progress `__VPSM_PROG__{"t":1,"mbps":412.3}` per second; result `{"v":1,"kind":"speed","url","bytes","seconds","mbps","samples":[...]}` or `{"v":1,"kind":"speed","url","error"}`
* bench: see above; keys `ncpu,cpu_algo,cpu_single,cpu_multi,disk_path,disk_seq_write_mbps,disk_seq_read_mbps,disk_4k_mbps,disk_4k_iops,mem_mbps` (number or null)
* `test_result.json` rows: latency = the latency object (`sent,recv,lost,min,avg,max,jitter`); route = `{"target","name","tool","verdict","hops":[Hop...]}` (parsed, raw is not stored); speed = the script result plus `"name"`; bench = the script result.
