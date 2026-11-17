#!/usr/bin/env python3
"""Reference implementation of the M3/M4 rules, used to generate and verify the shared test vectors:

  shared/testdata/tests/{route,latency,bench}-cases.jsonl
  shared/testdata/billing/cases.jsonl
  shared/testdata/traffic/cases.jsonl

The Go and Rust cores must produce exactly the same results (see the README.md next to each vector).

Usage: python3 -I shared/tools/m34_ref.py           # regenerate in memory and compare with the files on disk (exit 1 on drift)
       python3 -I shared/tools/m34_ref.py --write   # (re)write the vector files
Needs PyYAML for the rules files.

Rounding used everywhere: round1(x) = floor(x*10 + 0.5)/10, round2(x) = floor(x*100 + 0.5)/100 (half up on the
float value, the same IEEE operations in every language). Integers: floor(x + 0.5).
"""
import calendar
import datetime as dt
import json
import math
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
RULES = ROOT / "rules"
TESTS = ROOT / "testdata" / "tests"
BILLING = ROOT / "testdata" / "billing"
TRAFFIC = ROOT / "testdata" / "traffic"


def round1(x):
    return math.floor(x * 10 + 0.5) / 10


def round2(x):
    return math.floor(x * 100 + 0.5) / 100


def rint(x):
    return int(math.floor(x + 0.5))


def load_yaml(p):
    try:
        import yaml  # type: ignore
    except ImportError:
        sys.exit("m34_ref.py needs PyYAML (python3 -m pip install pyyaml)")
    return yaml.safe_load(p.read_text(encoding="utf-8"))


# ------------------------------------------------------------------ route

V4 = re.compile(r"^\d{1,3}(?:\.\d{1,3}){3}$")
NUM = re.compile(r"^\d+(?:\.\d+)?$")
ASN_ANY = re.compile(r"\bAS(\d+)\b", re.ASCII)
MS = re.compile(r"(\d+(?:\.\d+)?)\s*ms\b", re.ASCII)
BRACKET = re.compile(r"\[[^\]]*\]")
ASN_TOK = re.compile(r"^AS\d+$")


def is_private(ip):
    if V4.match(ip):
        a, b = int(ip.split(".")[0]), int(ip.split(".")[1])
        return (a == 10 or a == 127 or (a == 172 and 16 <= b <= 31) or (a == 192 and b == 168)
                or (a == 100 and 64 <= b <= 127) or (a == 169 and b == 254))
    low = ip.lower()
    return low == "::1" or low.startswith("fe8") or low.startswith("fe9") or low.startswith("fea") \
        or low.startswith("feb") or low.startswith("fc") or low.startswith("fd")


def load_tags():
    d = load_yaml(RULES / "asn_tags.yaml")
    return {int(e["asn"]): e for e in d["asns"]}


def mkhop(n, ip, asn, rtt, loss, loc, tags):
    tag = ""
    if ip and is_private(ip):
        asn, tag = 0, "内网"
    elif asn:
        tag = tags[asn]["tag"] if asn in tags else ""
    return {"n": n, "ip": ip, "asn": ("AS%d" % asn) if asn else "", "tag": tag,
            "rtt_ms": round2(rtt), "loss_pct": round1(loss), "loc": loc}


def parse_route(tool, raw, tags):
    hops = []
    if tool == "mtr":
        for line in raw.splitlines():
            m = re.match(r"^\s*(\d+)\.\|--\s+(.*)$", line)
            if not m:
                continue
            n, tk = int(m.group(1)), m.group(2).split()
            asn = 0
            if tk and re.match(r"^AS(\d+|\?\?\?)$", tk[0]):
                if tk[0][2:].isdigit():
                    asn = int(tk[0][2:])
                tk = tk[1:]
            if len(tk) < 5:
                continue
            ip = "" if tk[0] == "???" else tk[0]
            loss = float(tk[1].rstrip("%"))
            avg = float(tk[4])
            hops.append(mkhop(n, ip, asn, 0 if not ip else avg, loss, "", tags))
    elif tool == "traceroute":
        for line in raw.splitlines():
            m = re.match(r"^\s*(\d+)\s+(.*)$", line)
            if not m:
                continue
            n, tk = int(m.group(1)), m.group(2).split()
            ip, asn, stars, rtts, i = "", 0, 0, [], 0
            while i < len(tk):
                t = tk[i]
                if t == "*":
                    stars += 1
                elif V4.match(t):
                    if not ip:
                        ip = t
                    if i + 1 < len(tk) and tk[i + 1].startswith("[") and tk[i + 1].endswith("]"):
                        a = ASN_ANY.search(tk[i + 1])
                        if a and not asn:
                            asn = int(a.group(1))
                        i += 1
                elif NUM.match(t) and i + 1 < len(tk) and tk[i + 1] == "ms":
                    rtts.append(float(t))
                    i += 1
                i += 1
            sent = stars + len(rtts)
            if sent == 0:
                continue
            mean = (sum(rtts) / len(rtts)) if rtts else 0
            hops.append(mkhop(n, ip, asn, mean, stars * 100 / sent, "", tags))
    elif tool == "tracert":
        for line in raw.splitlines():
            m = re.match(r"^\s*(\d+)\s+(.*)$", line)
            if not m:
                continue
            n, rest = int(m.group(1)), m.group(2)
            tk = rest.split()
            ip = tk[-1] if tk and V4.match(tk[-1]) else ""
            rtts = [1.0 if x == "<1" else float(x) for x in re.findall(r"(<?\d+)\s*ms\b", rest, re.ASCII)]
            stars = sum(1 for t in tk if t == "*")
            sent = stars + len(rtts)
            if sent == 0:
                continue
            mean = (sum(rtts) / len(rtts)) if rtts else 0
            hops.append(mkhop(n, ip, 0, mean, stars * 100 / sent, "", tags))
    elif tool == "tracepath":
        seen = {}
        for line in raw.splitlines():
            m = re.match(r"^\s*(\d+)\??:\s+(.*)$", line)
            if not m:
                continue
            n, rest = int(m.group(1)), m.group(2).strip()
            if rest.startswith("[LOCALHOST]"):
                continue
            if rest.startswith("no reply"):
                if n not in seen:
                    seen[n] = mkhop(n, "", 0, 0, 100, "", tags)
                continue
            tk = rest.split()
            if not tk or not V4.match(tk[0]):
                continue
            mm = re.search(r"(\d+(?:\.\d+)?)ms\b", rest)
            rtt = float(mm.group(1)) if mm else 0
            if n not in seen or seen[n]["ip"] == "":
                seen[n] = mkhop(n, tk[0], 0, rtt, 0, "", tags)
        hops = [seen[k] for k in sorted(seen)]
    elif tool == "nexttrace":
        for line in raw.splitlines():
            m = re.match(r"^\s*(\d+)\s+(.*)$", line)
            if not m:
                continue
            n, rest = int(m.group(1)), m.group(2).strip()
            tk = rest.split()
            ip = next((t for t in tk if V4.match(t)), "")
            if not ip:
                if tk and all(t == "*" for t in tk):
                    hops.append(mkhop(n, "", 0, 0, 100, "", tags))
                continue
            a = ASN_ANY.search(rest)
            asn = int(a.group(1)) if a else 0
            rtts = [float(x) for x in MS.findall(rest)]
            mean = (sum(rtts) / len(rtts)) if rtts else 0
            s = MS.sub(" ", BRACKET.sub(" ", rest))
            parts, dropped = [], False
            for t in s.split():
                if t == ip and not dropped:
                    dropped = True
                    continue
                if t in ("*", "/") or ASN_TOK.match(t):
                    continue
                parts.append(t)
            hops.append(mkhop(n, ip, asn, mean, 0, " ".join(parts), tags))
    else:
        raise ValueError("unknown tool " + tool)
    return hops


def verdict(hops, tags, rules):
    valid = [int(h["asn"][2:]) for h in hops if h["asn"]]
    if not valid:
        return rules["no_asn"]

    def collapse(xs):
        out = []
        for x in xs:
            if not out or out[-1] != x:
                out.append(x)
        return out

    chain = collapse(valid)
    chain = collapse([a for a in chain if not (a in tags and tags[a]["role"] == "access")])
    if len(chain) > 1 and chain[0] not in tags:
        chain = chain[1:]
    if not chain:
        return rules["no_backbone"]
    for p in rules["patterns"]:
        if p["chain"] == chain:
            return p["text"]
    path = " → ".join("AS%d(%s)" % (a, tags[a]["tag"]) if a in tags else "AS%d" % a for a in chain)
    return rules["single" if len(chain) == 1 else "mixed"].replace("{path}", path)


def route_cases():
    tags, rules = load_tags(), load_yaml(RULES / "route_verdict.yaml")
    out = []
    files = [
        ("nexttrace-ct-cn2gia", "nexttrace", "route-nexttrace-ct-cn2gia.txt"),
        ("nexttrace-cu-detour", "nexttrace", "route-nexttrace-cu-detour.txt"),
        ("mtr-cu-9929", "mtr", "route-mtr-cu-9929.txt"),
        ("mtr-cm-cmi", "mtr", "route-mtr-cm-cmi.txt"),
        ("traceroute-ct163", "traceroute", "route-traceroute-ct163.txt"),
        ("traceroute-busybox-real", "traceroute", "route-traceroute-busybox-real.txt"),
        ("traceroute-busybox-hops", "traceroute", "route-traceroute-busybox-hops.txt"),
        ("tracert-win", "tracert", "route-tracert-win.txt"),
        ("tracepath-real", "tracepath", "route-tracepath-real.txt"),
        ("tracepath-hops", "tracepath", "route-tracepath-hops.txt"),
    ]
    for name, tool, f in files:
        raw = (TESTS / f).read_text(encoding="utf-8")
        hops = parse_route(tool, raw, tags)
        out.append({"kind": "parse", "name": name, "tool": tool, "file": f, "hops": hops,
                    "verdict": verdict(hops, tags, rules)})
    seqs = {
        "cn2-gia": ["", "AS136038", "AS4809", "AS4809", "AS4812"],
        "cn2-gt": ["", "AS64500", "AS4809", "AS4809", "AS4134", "AS4134", "AS4812"],
        "163-only": ["", "AS64500", "AS4134", "AS4134", "AS4812"],
        "163-then-cn2": ["AS64500", "AS4134", "AS4809", "AS4812"],
        "9929": ["AS64500", "AS9929", "", "AS9929", "AS17621"],
        "10099-169": ["AS64500", "AS10099", "AS10099", "AS4837", "AS4808"],
        "9929-169": ["AS9929", "AS4837"],
        "169": ["AS64500", "AS4837", "AS17621"],
        "169-solo-first-known": ["AS4837"],
        "cmin2": ["AS64500", "AS58807", "AS9808"],
        "cmi": ["AS64500", "AS58453", "AS58453", "AS24400"],
        "ctgnet": ["AS64500", "AS23764", "AS4812"],
        "mixed-transit": ["AS64500", "AS3356", "AS4837", "AS17621"],
        "mixed-unknown-middle": ["AS4134", "AS64999", "AS4809"],
        "all-unknown": ["AS64500", "AS64501"],
        "single-unknown": ["AS64500"],
        "only-access": ["AS4812", "AS4812"],
        "no-asn": ["", "", ""],
        "empty": [],
    }
    for name, asns in seqs.items():
        hops = [{"n": i + 1, "ip": "198.51.100.%d" % (i + 1), "asn": a, "tag": "", "rtt_ms": 1, "loss_pct": 0, "loc": ""}
                for i, a in enumerate(asns)]
        out.append({"kind": "verdict", "name": name, "asns": asns, "verdict": verdict(hops, tags, rules)})
    return out


# ------------------------------------------------------------------ latency

def latency(rtts):
    ok = [r for r in rtts if r is not None]
    sent, recv = len(rtts), len(ok)
    if recv == 0:
        return {"sent": sent, "recv": 0, "lost": sent, "min": 0, "avg": 0, "max": 0, "jitter": 0}
    jit = 0.0
    if recv > 1:
        jit = sum(abs(ok[i] - ok[i - 1]) for i in range(1, recv)) / (recv - 1)
    return {"sent": sent, "recv": recv, "lost": sent - recv, "min": round1(min(ok)),
            "avg": round1(sum(ok) / recv), "max": round1(max(ok)), "jitter": round1(jit)}


def latency_cases():
    seqs = {
        "steady": [10.0, 10.0, 10.0, 10.0],
        "varying": [12.34, 15.0, 11.2, 40.5, 13.0],
        "with-loss": [20.1, None, 22.3, None, 21.0, 25.7],
        "all-lost": [None, None, None],
        "single": [33.33],
        "first-last-lost": [None, 5.55, 6.66, 7.77, None],
        "sub-ms": [0.21, 0.35, 0.18, 0.4],
        "rounding": [1.04, 1.06, 1.14, 2.26],
        "loss-gaps-jitter": [10.0, None, None, 20.0, 15.0],
        "twenty": [30.1 + (i % 5) * 0.7 if i not in (3, 11) else None for i in range(20)],
        "empty": [],
    }
    return [{"name": k, "rtts": v, "expect": latency(v)} for k, v in seqs.items()]


# ------------------------------------------------------------------ bench

def fmt_rate(v):
    if v >= 1000:
        return "%.1f GB/s" % (v / 1000)
    if v >= 10:
        return "%.0f MB/s" % v
    return "%.1f MB/s" % v


def bench_map(d):
    w, r = d.get("disk_seq_write_mbps"), d.get("disk_seq_read_mbps")
    seq = ""
    if w is not None and r is not None:
        seq = fmt_rate(min(w, r))
    elif w is not None or r is not None:
        seq = fmt_rate(w if w is not None else r)
    d4 = d.get("disk_4k_mbps")
    return {"cpu_single": rint(d["cpu_single"]) if d.get("cpu_single") is not None else 0,
            "cpu_multi": rint(d["cpu_multi"]) if d.get("cpu_multi") is not None else 0,
            "disk_4k": fmt_rate(d4) if d4 is not None else "",
            "disk_seq": seq}


def bench_cases():
    base = {"v": 1, "kind": "bench", "ncpu": 4, "cpu_algo": "sha256", "cpu_single": 1182.3, "cpu_multi": 4213.7,
            "disk_path": "/var/tmp", "disk_seq_write_mbps": 1230.4, "disk_seq_read_mbps": 2210.9,
            "disk_4k_mbps": 186.3, "disk_4k_iops": 45900, "mem_mbps": 10311.2}
    variants = {
        "fast-nvme": {},
        "slow-hdd": {"cpu_single": 310.6, "cpu_multi": 310.4, "disk_seq_write_mbps": 96.2, "disk_seq_read_mbps": 130.7,
                     "disk_4k_mbps": 1.72, "disk_4k_iops": 420},
        "mid": {"cpu_single": 702.5, "cpu_multi": 2049.6, "disk_seq_write_mbps": 445.0, "disk_seq_read_mbps": 512.3,
                "disk_4k_mbps": 12.4, "disk_4k_iops": 3000},
        "no-disk-space": {"disk_path": "", "disk_seq_write_mbps": None, "disk_seq_read_mbps": None,
                          "disk_4k_mbps": None, "disk_4k_iops": None},
        "no-hash-tool": {"cpu_algo": "", "cpu_single": None, "cpu_multi": None},
        "read-only-known": {"disk_seq_write_mbps": None},
    }
    out = []
    for name, over in variants.items():
        d = dict(base)
        d.update(over)
        stages = ["cpu_single", "cpu_multi", "disk_seq_write", "disk_seq_read", "disk_4k", "mem"]
        text = "".join('__VPSM_PROG__{"stage":"%s"}\n' % s for s in stages)
        text += "__VPSM__" + json.dumps(d, separators=(",", ":")) + "\n"
        out.append({"name": name, "output": text, "expect": bench_map(d)})
    return out


# ------------------------------------------------------------------ billing

def parse_date(s):
    return dt.date.fromisoformat(s)


def add_months(d, k):
    y, m = divmod(d.year * 12 + (d.month - 1) + k, 12)
    m += 1
    return dt.date(y, m, min(d.day, calendar.monthrange(y, m)[1]))


def monthly_summary(base, rates, items):
    rate = dict(rates)
    rate[base] = 1.0
    res, total, one_off, missing = {}, 0.0, 0.0, set()
    for it in items:
        r = rate.get(it["currency"])
        if r is None:
            missing.add(it["currency"])
            res[it["id"]] = None
            continue
        if it["cycle_months"] == 0:
            one_off += it["price"] * r
            res[it["id"]] = None
            continue
        m = it["price"] * r / it["cycle_months"]
        total += m
        res[it["id"]] = round2(m)
    return {"monthly": res, "monthly_total": round2(total), "yearly": round2(total * 12),
            "one_off_total": round2(one_off), "missing": sorted(missing)}


def advance(next_due, cycle, auto, today):
    """next_due after auto-renew advancing; unchanged when not auto-renew, one-off or still in the future."""
    d, t = parse_date(next_due), parse_date(today)
    if not auto or cycle <= 0 or d > t:
        return next_due
    k = 1
    while add_months(d, k * cycle) <= t:
        k += 1
    return add_months(d, k * cycle).isoformat()


def reminder(today, next_due, auto, remind_days, notified):
    if auto:
        return {"fire": None, "mark": []}
    left = (parse_date(next_due) - parse_date(today)).days
    sat = sorted(n for n in set(remind_days) if left <= n and ("%s:%d" % (next_due, n)) not in notified)
    if not sat:
        return {"fire": None, "mark": []}
    return {"fire": sat[0], "mark": sat}


def billing_cases():
    out = []
    items = [
        {"id": "a", "price": 36.0, "currency": "CNY", "cycle_months": 12},
        {"id": "b", "price": 5.0, "currency": "USD", "cycle_months": 1},
        {"id": "c", "price": 20.0, "currency": "USD", "cycle_months": 3},
        {"id": "d", "price": 15.0, "currency": "EUR", "cycle_months": 6},
        {"id": "e", "price": 99.0, "currency": "USD", "cycle_months": 0},
        {"id": "f", "price": 100.0, "currency": "CNY", "cycle_months": 0},
        {"id": "g", "price": 3.99, "currency": "GBP", "cycle_months": 1},
    ]
    sets = {
        "base-cny": ("CNY", {"USD": 7.12, "EUR": 7.74}, items[:6]),
        "missing-rate": ("CNY", {"USD": 7.12}, items),
        "base-usd": ("USD", {"CNY": 0.14, "EUR": 1.087}, items[:6]),
        "rounding": ("CNY", {"USD": 7.125}, [{"id": "x", "price": 1.0, "currency": "USD", "cycle_months": 3},
                                            {"id": "y", "price": 10.01, "currency": "CNY", "cycle_months": 12}]),
        "empty": ("CNY", {}, []),
        "all-one-off": ("CNY", {}, [items[5]]),
    }
    for name, (base, rates, its) in sets.items():
        out.append({"kind": "convert", "name": name, "base": base, "rates": rates, "items": its,
                    "expect": monthly_summary(base, rates, its)})
    adv = [
        ("future-unchanged", "2026-12-01", 1, True, "2026-11-12"),
        ("due-today-auto", "2026-11-12", 1, True, "2026-11-12"),
        ("yesterday-auto", "2026-11-11", 1, True, "2026-11-12"),
        ("long-lapsed-quarterly", "2026-01-15", 3, True, "2026-11-12"),
        ("clamp-month-end", "2026-01-31", 1, True, "2026-03-01"),
        ("no-drift-from-31", "2026-01-31", 1, True, "2026-05-31"),
        ("leap-year", "2024-02-29", 12, True, "2025-03-01"),
        ("yearly", "2025-11-12", 12, True, "2026-11-12"),
        ("not-auto-expired", "2026-11-01", 1, False, "2026-11-12"),
        ("one-off-auto", "2026-11-01", 0, True, "2026-11-12"),
        ("half-year", "2026-05-12", 6, True, "2026-11-12"),
    ]
    for name, nd, cyc, auto, today in adv:
        left = (parse_date(nd) - parse_date(today)).days
        out.append({"kind": "due", "name": name, "next_due": nd, "cycle_months": cyc, "auto_renew": auto,
                    "today": today, "expect": {"days_left": left, "next_due_after": advance(nd, cyc, auto, today)}})
    rem = [
        ("far", "2026-12-12", False, [7, 3, 1], [], "2026-11-12"),
        ("at-7", "2026-11-19", False, [7, 3, 1], [], "2026-11-12"),
        ("at-7-already", "2026-11-19", False, [7, 3, 1], ["2026-11-19:7"], "2026-11-12"),
        ("jump-to-2-days", "2026-11-14", False, [7, 3, 1], [], "2026-11-12"),
        ("jump-to-2-days-7-done", "2026-11-14", False, [7, 3, 1], ["2026-11-14:7"], "2026-11-12"),
        ("at-1", "2026-11-13", False, [7, 3, 1], ["2026-11-13:7", "2026-11-13:3"], "2026-11-12"),
        ("due-today", "2026-11-12", False, [7, 3, 1], ["2026-11-12:7", "2026-11-12:3"], "2026-11-12"),
        ("expired-never-reminded", "2026-11-09", False, [7, 3, 1], [], "2026-11-12"),
        ("expired-all-done", "2026-11-09", False, [7, 3, 1], ["2026-11-09:7", "2026-11-09:3", "2026-11-09:1"], "2026-11-12"),
        ("auto-renew-silent", "2026-11-13", True, [7, 3, 1], [], "2026-11-12"),
        ("renewed-new-due-date", "2026-12-12", False, [7, 3, 1], ["2026-11-19:7", "2026-11-19:3", "2026-11-19:1"], "2026-11-12"),
        ("custom-days", "2026-11-22", False, [30, 14], [], "2026-11-12"),
        ("custom-unsorted-dupes", "2026-11-14", False, [3, 7, 3], [], "2026-11-12"),
        ("no-remind-days", "2026-11-14", False, [], [], "2026-11-12"),
    ]
    for name, nd, auto, days, notified, today in rem:
        out.append({"kind": "remind", "name": name, "today": today, "next_due": nd, "auto_renew": auto,
                    "remind_days": days, "notified": notified, "expect": reminder(today, nd, auto, days, notified)})
    return out


# ------------------------------------------------------------------ traffic

def dim(y, m):
    return calendar.monthrange(y, m)[1]


def period_start(at, bd):
    """at: datetime (local wall clock); returns date of the period start."""
    y, m = at.year, at.month
    if at.day >= min(bd, dim(y, m)):
        return dt.date(y, m, min(bd, dim(y, m)))
    y, m = (y, m - 1) if m > 1 else (y - 1, 12)
    return dt.date(y, m, min(bd, dim(y, m)))


def period_end(start, bd):
    y, m = (start.year, start.month + 1) if start.month < 12 else (start.year + 1, 1)
    return dt.date(y, m, min(bd, dim(y, m)))


def used_bytes(mode, rx, tx):
    if mode == "out":
        return tx
    if mode == "max":
        return max(rx, tx)
    return rx + tx


def accumulate(samples, bd):
    state, months = {}, {}
    for s in samples:
        at = dt.datetime.fromisoformat(s["at"])
        st = period_start(at, bd).isoformat()
        cur = months.setdefault(st, [0, 0])
        key = s["iface"]
        prev = state.get(key)
        if prev is not None:
            for i, field in enumerate(("rx", "tx")):
                if s["boot"] != prev["boot"] or s[field] < prev[field]:
                    inc = s[field]
                else:
                    inc = s[field] - prev[field]
                cur[i] += inc
        state[key] = {"boot": s["boot"], "rx": s["rx"], "tx": s["tx"]}
    return {"periods": {k: {"rx": v[0], "tx": v[1]} for k, v in sorted(months.items())},
            "state": {k: v for k, v in sorted(state.items())}}


def predict(used, bd, now):
    start = period_start(now, bd)
    end = period_end(start, bd)
    s = dt.datetime.combine(start, dt.time())
    e = dt.datetime.combine(end, dt.time())
    total = (e - s).total_seconds()
    elapsed = (now - s).total_seconds()
    if used <= 0 or elapsed <= 0 or (e - now).total_seconds() < 3600:
        return None
    return rint(used / (elapsed / total))


def threshold(quota, used, tiers, notified):
    if not quota or quota <= 0:
        return {"fire": None, "mark": []}
    sat = sorted(t for t in set(tiers) if used * 100 >= quota * t and t not in notified)
    if not sat:
        return {"fire": None, "mark": []}
    return {"fire": sat[-1], "mark": sat}


def calibrate(mode, rx, tx, used):
    if mode == "out":
        return {"rx": rx, "tx": used}
    if mode == "max":
        m = max(rx, tx)
        if m == 0:
            return {"rx": 0, "tx": used}
        f = float(used)
        return {"rx": rint(float(rx) * f / float(m)), "tx": rint(float(tx) * f / float(m))}
    s = rx + tx
    if s == 0:
        return {"rx": 0, "tx": used}
    r = rint(float(rx) * float(used) / float(s))
    return {"rx": r, "tx": used - r}


GB = 1000 ** 3


def traffic_cases():
    out = []
    for name, at, bd in [
        ("first-of-month", "2026-11-01T00:00:00", 1), ("mid-month-bd1", "2026-11-20T08:00:00", 1),
        ("bd15-before", "2026-11-14T23:59:59", 15), ("bd15-on", "2026-11-15T00:00:00", 15),
        ("bd15-after", "2026-11-30T12:00:00", 15), ("bd15-jan-rolls-year", "2027-01-10T12:00:00", 15),
        ("bd31-in-feb", "2026-02-28T12:00:00", 31), ("bd31-feb-before", "2026-02-27T12:00:00", 31),
        ("bd31-in-apr", "2026-04-30T00:00:00", 31), ("bd31-leap-feb", "2028-02-29T00:00:00", 31),
        ("bd31-in-march", "2026-03-31T10:00:00", 31), ("bd30-march-1st", "2026-03-01T10:00:00", 30),
        ("bd1-dec31", "2026-12-31T23:00:00", 1),
    ]:
        st = period_start(dt.datetime.fromisoformat(at), bd)
        out.append({"kind": "period", "name": name, "billing_day": bd, "at": at, "expect":
                    {"start": st.isoformat(), "end": period_end(st, bd).isoformat()}})
    for mode, rx, tx in [("both", 10, 20), ("out", 10, 20), ("max", 10, 20), ("max", 30, 20), ("both", 0, 0), ("out", 5, 0)]:
        out.append({"kind": "used", "name": "%s-%d-%d" % (mode, rx, tx), "mode": mode, "rx": rx, "tx": tx,
                    "expect": {"used": used_bytes(mode, rx, tx)}})

    def smp(at, iface, boot, rx, tx):
        return {"at": at, "iface": iface, "boot": boot, "rx": rx, "tx": tx}

    seqs = {
        "first-sample-zero": [smp("2026-11-12T10:00:00", "eth0", "b1", 5000, 7000)],
        "normal-increments": [smp("2026-11-12T10:00:00", "eth0", "b1", 1000, 2000), smp("2026-11-12T10:01:00", "eth0", "b1", 1500, 2600),
                              smp("2026-11-12T10:02:00", "eth0", "b1", 1500, 2600), smp("2026-11-12T10:03:00", "eth0", "b1", 4000, 2700)],
        "reboot-new-boot-id": [smp("2026-11-12T10:00:00", "eth0", "b1", 9000, 9000), smp("2026-11-12T10:01:00", "eth0", "b1", 9500, 9100),
                               smp("2026-11-12T10:02:00", "eth0", "b2", 300, 200), smp("2026-11-12T10:03:00", "eth0", "b2", 400, 260)],
        "reboot-counter-bigger-than-before": [smp("2026-11-12T10:00:00", "eth0", "b1", 100, 100), smp("2026-11-12T10:01:00", "eth0", "b2", 5000, 6000)],
        "same-boot-counter-reset": [smp("2026-11-12T10:00:00", "eth0", "b1", 8000, 8000), smp("2026-11-12T10:01:00", "eth0", "b1", 50, 9000)],
        "same-boot-wrap-both": [smp("2026-11-12T10:00:00", "eth0", "b1", 8000, 8000), smp("2026-11-12T10:01:00", "eth0", "b1", 70, 90)],
        "two-ifaces": [smp("2026-11-12T10:00:00", "eth0", "b1", 100, 100), smp("2026-11-12T10:00:00", "eth1", "b1", 1000, 1000),
                       smp("2026-11-12T10:01:00", "eth0", "b1", 150, 180), smp("2026-11-12T10:01:00", "eth1", "b1", 1200, 1900)],
        "new-iface-appears-later": [smp("2026-11-12T10:00:00", "eth0", "b1", 100, 100), smp("2026-11-12T10:01:00", "eth0", "b1", 200, 200),
                                    smp("2026-11-12T10:01:00", "eth1", "b1", 7777, 8888), smp("2026-11-12T10:02:00", "eth1", "b1", 7877, 8988)],
        "cross-period-bd15": [smp("2026-11-14T23:59:00", "eth0", "b1", 1000, 1000), smp("2026-11-15T00:01:00", "eth0", "b1", 1600, 1900),
                              smp("2026-11-15T00:02:00", "eth0", "b1", 1700, 2000)],
        "cross-period-bd1-year": [smp("2026-12-31T23:59:00", "eth0", "b1", 0, 0), smp("2027-01-01T00:00:30", "eth0", "b1", 500, 700)],
        "bd31-feb": [smp("2026-02-27T12:00:00", "eth0", "b1", 100, 100), smp("2026-02-28T00:00:00", "eth0", "b1", 400, 300),
                     smp("2026-03-15T00:00:00", "eth0", "b1", 900, 900)],
        "reboot-across-period": [smp("2026-11-14T23:00:00", "eth0", "b1", 5000, 5000), smp("2026-11-15T01:00:00", "eth0", "b2", 123, 456)],
    }
    bds = {"cross-period-bd15": 15, "bd31-feb": 31, "reboot-across-period": 15}
    for name, ss in seqs.items():
        bd = bds.get(name, 1)
        out.append({"kind": "accumulate", "name": name, "billing_day": bd, "samples": ss, "expect": accumulate(ss, bd)})
    for name, used, bd, now in [
        ("half-way", 100 * GB, 1, "2026-11-16T00:00:00"), ("early", 5 * GB, 1, "2026-11-02T12:00:00"),
        ("last-hour", 900 * GB, 1, "2026-11-30T23:30:00"), ("just-over-1h-left", 900 * GB, 1, "2026-11-30T22:59:59"),
        ("used-zero", 0, 1, "2026-11-10T00:00:00"), ("bd15", 40 * GB, 15, "2026-11-25T00:00:00"),
        ("period-start-instant", 0, 1, "2026-11-01T00:00:00"), ("small", 12345, 1, "2026-11-08T08:00:00"),
        ("feb-bd31", 20 * GB, 31, "2026-03-10T00:00:00"),
    ]:
        out.append({"kind": "predict", "name": name, "used": used, "billing_day": bd, "now": now,
                    "expect": {"projected": predict(used, bd, dt.datetime.fromisoformat(now))}})
    for name, quota, used, tiers, notified in [
        ("below", 1000, 700, [80, 95], []), ("at-80", 1000, 800, [80, 95], []), ("at-80-done", 1000, 850, [80, 95], [80]),
        ("jump-to-96", 1000, 960, [80, 95], []), ("jump-to-96-80-done", 1000, 960, [80, 95], [80]),
        ("all-done", 1000, 1500, [80, 95], [80, 95]), ("over-100", 1000, 1500, [80, 95], []),
        ("no-quota", 0, 999, [80, 95], []), ("custom-tiers", 1000, 600, [50, 75, 90], []), ("exact-edge", 1000, 799, [80, 95], []),
        ("big-bytes", 1000 * GB, 951 * GB, [80, 95], [80]),
    ]:
        out.append({"kind": "threshold", "name": name, "quota": quota, "used": used, "tiers": tiers, "notified": notified,
                    "expect": threshold(quota, used, tiers, notified)})
    for mode, rx, tx, used in [
        ("both", 300, 700, 2000), ("both", 0, 0, 500), ("both", 1, 2, 10), ("out", 300, 700, 5000), ("out", 300, 700, 100),
        ("max", 300, 700, 1400), ("max", 900, 100, 450), ("max", 0, 0, 77), ("both", 12345, 678, 99999),
    ]:
        out.append({"kind": "calibrate", "name": "%s-%d-%d-%d" % (mode, rx, tx, used), "mode": mode, "rx": rx, "tx": tx,
                    "used": used, "expect": calibrate(mode, rx, tx, used)})
    return out


# ------------------------------------------------------------------ driver

def dump(rows):
    return "".join(json.dumps(r, ensure_ascii=False, separators=(",", ":")) + "\n" for r in rows)


def outputs():
    return {
        TESTS / "route-cases.jsonl": dump(route_cases()),
        TESTS / "latency-cases.jsonl": dump(latency_cases()),
        TESTS / "bench-cases.jsonl": dump(bench_cases()),
        BILLING / "cases.jsonl": dump(billing_cases()),
        TRAFFIC / "cases.jsonl": dump(traffic_cases()),
    }


def main():
    want = outputs()
    if "--write" in sys.argv:
        for p, s in want.items():
            p.write_text(s, encoding="utf-8")
            print("wrote", p.relative_to(ROOT.parent), len(s.splitlines()), "cases")
        return 0
    bad = 0
    for p, s in want.items():
        have = p.read_text(encoding="utf-8") if p.exists() else None
        if have != s:
            print("DRIFT", p.relative_to(ROOT.parent))
            bad += 1
        else:
            print("ok   ", p.relative_to(ROOT.parent), len(s.splitlines()), "cases")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
