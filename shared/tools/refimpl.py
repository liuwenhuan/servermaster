#!/usr/bin/env python3
"""Reference implementation of shared/rules/{redact,risk}.yaml, used only to validate the shared
test vectors. The Go and Rust clients must produce the same results.

Usage: python3 -I shared/tools/refimpl.py          # checks every vector, exit 1 on mismatch
       python3 -I shared/tools/refimpl.py --print  # also prints actual outputs
"""
import ipaddress
import json
import math
import re
import sys
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load_yaml(path):
    # Tiny YAML subset loader is not worth it; PyYAML is usually present. Fall back to a clear error.
    try:
        import yaml  # type: ignore
    except ImportError:
        sys.exit("refimpl.py needs PyYAML (python3 -m pip install pyyaml)")
    return yaml.safe_load(path.read_text(encoding="utf-8"))


def compile_pat(p):
    return re.compile(p, re.ASCII)


# ---------------- redaction ----------------
class Redactor:
    def __init__(self, cfg, servers):
        self.cfg = cfg
        self.rules = [dict(r, rx=compile_pat(r["pattern"])) for r in cfg["rules"]]
        self.private = [ipaddress.ip_network(c) for c in cfg["private_cidrs"]]
        self.map = {}       # value -> placeholder
        self.counter = Counter()
        known = []
        common = set(cfg["common_users"])
        for s in servers:
            for field in ("ip", "hostname", "user", "password", "passphrase"):
                v = s.get(field)
                if not v or len(v) < cfg["min_known_len"]:
                    continue
                if field == "user" and v in common:
                    continue
                known.append((v, f"‹{s['alias']}.{field}›"))
        known.sort(key=lambda kv: -len(kv[0]))
        self.known = known

    def is_private(self, value):
        try:
            ip = ipaddress.ip_address(value)
        except ValueError:
            return False
        return any(ip.version == n.version and ip in n for n in self.private)

    def placeholder(self, kind, value):
        if value not in self.map:
            self.counter[kind] += 1
            self.map[value] = f"‹{kind}_{self.counter[kind]}›"
        return self.map[value]

    def redact(self, text):
        count = 0
        for value, ph in self.known:
            n = text.count(value)
            if n:
                count += n
                text = text.replace(value, ph)
        for r in self.rules:
            out, pos = [], 0
            for m in r["rx"].finditer(text):
                g = r.get("group", 0)
                s, e = m.span(g)
                if s < 0:
                    continue
                value = m.group(g)
                if r["kind"] == "IP" and not self.cfg["redact_private"] and self.is_private(value):
                    continue
                if "min_entropy" in r and entropy(value) < r["min_entropy"]:
                    continue
                out.append(text[pos:s])
                out.append(self.placeholder(r["kind"], value))
                pos = e
                count += 1
            out.append(text[pos:])
            text = "".join(out)
        return text, count


def entropy(s):
    c = Counter(s)
    n = len(s)
    return -sum(v / n * math.log2(v / n) for v in c.values())


# ---------------- risk ----------------
LEVELS = {"low": 0, "medium": 1, "high": 2}
NAMES = {v: k for k, v in LEVELS.items()}
PREFIX = re.compile(
    r"^(?:sudo(?:\s+-\S+)*\s+|env\s+(?:\S+=\S*\s+)+|[A-Za-z_][A-Za-z0-9_]*=\S*\s+|nohup\s+|time\s+|timeout\s+\S+\s+|(?:if|then|else|elif|do|while|until|!)\s+|&\s*)",
    re.ASCII,
)
SPLIT = re.compile(r"\n|;|&&|\|\||\|")
REDIRECT = re.compile(r"(?:^|[^0-9&>])>>?\s*(\S+)")


class Risk:
    def __init__(self, cfg):
        self.cfg = cfg
        self.whole = [(w["level"], compile_pat(w["pattern"])) for w in cfg["whole"]]
        self.lv = {k: [compile_pat(p) for p in cfg[k]] for k in ("high", "medium", "low")}

    def segment(self, seg):
        seg = seg.strip()
        while True:
            m = PREFIX.match(seg)
            if not m:
                break
            seg = seg[m.end():].lstrip()
        if seg in ("", "fi", "done", "esac", "{", "}", "then", "else", "do"):
            return 0
        lvl = None
        for name in ("high", "medium", "low"):
            if any(rx.search(seg) for rx in self.lv[name]):
                lvl = LEVELS[name]
                break
        if lvl is None:
            lvl = LEVELS[self.cfg["default"]]
        for m in REDIRECT.finditer(seg):
            target = m.group(1)
            if target != "/dev/null" and not target.startswith("&"):
                lvl = max(lvl, 1)
        return lvl

    def classify(self, cmd):
        lvl = 0
        for level, rx in self.whole:
            if rx.search(cmd):
                lvl = max(lvl, LEVELS[level])
        for seg in SPLIT.split(cmd):
            lvl = max(lvl, self.segment(seg))
        return NAMES[lvl]


def main():
    show = "--print" in sys.argv
    bad = 0
    rcfg = load_yaml(ROOT / "rules/redact.yaml")
    for line in (ROOT / "testdata/redact/cases.jsonl").read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        case = json.loads(line)
        red = Redactor(rcfg, case.get("servers", []))
        outs, total = [], 0
        for text in case["inputs"]:
            o, c = red.redact(text)
            outs.append(o)
            total += c
        ok = outs == case["outputs"] and total == case["count"]
        bad += not ok
        if show or not ok:
            print(("ok  " if ok else "BAD ") + case["name"])
            if not ok:
                print("   want", case["outputs"], case["count"])
                print("   got ", outs, total)
    kcfg = load_yaml(ROOT / "rules/risk.yaml")
    risk = Risk(kcfg)
    for line in (ROOT / "testdata/risk/cases.jsonl").read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        case = json.loads(line)
        got = risk.classify(case["cmd"])
        ok = got == case["level"]
        bad += not ok
        if show or not ok:
            print(f"{'ok ' if ok else 'BAD'} {case['level']:<6} {got:<6} {case['cmd']}")
    print("mismatches:", bad)
    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    main()
