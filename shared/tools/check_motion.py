#!/usr/bin/env python3
"""Keeps the motion constants of the nsh build equal to shared/design/tokens.json.

The Go build reads the tokens at run time; the TSX build mirrors the parts it uses in a generated block of
app-nsh/app/ui/motion.ts. `check_motion.py` fails when the block differs from the tokens; `--write` rewrites it."""
import json, os, re, sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
TOKENS = os.path.join(ROOT, "shared/design/tokens.json")
TS = os.path.join(ROOT, "app-nsh/app/ui/motion.ts")
BEGIN, END = "// BEGIN tokens-mirror\n", "// END tokens-mirror"

def mirror():
    m = json.load(open(TOKENS))["motion"]
    keep = {k: m[k] for k in ("ease", "duration", "from", "calm", "themeRevealAlpha")}
    body = json.dumps(keep, ensure_ascii=False, indent=2)
    return f"{BEGIN}export const MOTION = {body} as const;\n{END}"

def main():
    s = open(TS).read()
    a, b = s.index(BEGIN), s.index(END) + len(END)
    want = mirror()
    if "--write" in sys.argv:
        open(TS, "w").write(s[:a] + want + s[b:])
        print("wrote", TS)
        return 0
    if s[a:b] != want:
        print("motion.ts is out of date with shared/design/tokens.json: run shared/tools/check_motion.py --write")
        return 1
    print("ok  nsh motion mirror matches tokens.json")
    return 0

sys.exit(main())
