#!/usr/bin/env python3
"""Example program of a ServerMaster process plugin (api 1).

Protocol: read ONE JSON document from stdin, write ONE JSON document to stdout, exit 0.

  request : {"api":1,"plugin":..,"action":..,"profile":..,"params":{..},"settings":{..},"secrets":{..}}
  success : {"ok":true,"result":<any JSON>}
  failure : {"ok":false,"error":"one sentence for the user"}

Rules: print nothing else on stdout (use stderr for logs, never print secrets), keep the result small, finish before
the timeout. The environment is minimal; HOME is the plugin's data directory, the working directory is the plugin.
"""
import json
import sys


def main() -> int:
    try:
        req = json.load(sys.stdin)
    except Exception as e:  # not a request at all
        print(json.dumps({"ok": False, "error": f"bad request: {e}"}))
        return 1

    if req.get("action") != "greet":
        print(json.dumps({"ok": False, "error": "unknown action " + str(req.get("action"))}))
        return 0

    who = str(req.get("params", {}).get("who", "")).strip()
    if not who:
        print(json.dumps({"ok": False, "error": "who must not be empty"}))
        return 0

    greeting = str(req.get("settings", {}).get("greeting") or "Hello")
    print(json.dumps({
        "ok": True,
        "result": {
            "message": f"{greeting}, {who}!",
            "python": sys.version.split()[0],
            "profile": req.get("profile"),
        },
    }))
    return 0


if __name__ == "__main__":
    sys.exit(main())
