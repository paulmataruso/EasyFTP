#!/usr/bin/env python3
"""Per-step hook call counts for the Q1 cache steps (first occurrence of each marker), from captures/hooks.jsonl."""
import json, os
B = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")
cur = None; counts = {}; first = {}
for i, l in enumerate(open(os.path.join(B, "captures", "hooks.jsonl")), 1):
    r = json.loads(l)
    if r["kind"] == "mark":
        lab = r["query"]["label"][0]
        cur = lab if (lab.startswith("Q1 cache") and lab not in counts) else None
        if cur: counts[cur] = {}; first[cur] = i
        continue
    if cur:
        k = r["kind"] if r["kind"] != "auth" else f"auth(->{r['resp_status']})"
        counts[cur][k] = counts[cur].get(k, 0) + 1
for k, v in counts.items(): print(f"hooks.jsonl L{first[k]:<5} {k:58} {v}")
