#!/usr/bin/env python3
"""Show hook records after the last marker with given label (or after seq N).
usage: hooks.py <label|seq> [--full] [--kinds auth,action,...]"""
import json, sys, os
P = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "captures", "hooks.jsonl")
recs = [dict(json.loads(l), seq=i) for i, l in enumerate(open(P), 1)]  # seq := line number
arg = sys.argv[1]; full = "--full" in sys.argv
kinds = None
if "--kinds" in sys.argv: kinds = sys.argv[sys.argv.index("--kinds") + 1].split(",")
start = 0
if arg.isdigit(): start = int(arg)
else:
    for r in recs:
        if r["kind"] == "mark" and r["query"].get("label", [""])[0] == arg: start = r["seq"]
end = None
for r in recs:
    if r["seq"] > start and r["kind"] == "mark": end = r["seq"]; break
for r in recs:
    if r["seq"] <= start or (end and r["seq"] >= end): continue
    if kinds and r["kind"] not in kinds: continue
    if full: print(json.dumps(r)); continue
    b = r["body"] if isinstance(r["body"], dict) else {}
    if r["kind"] == "action":
        keys = ["action", "protocol", "virtual_path", "virtual_target_path", "file_size", "elapsed", "status", "open_flags", "session_id"]
        s = " ".join(f"{k}={b.get(k)}" for k in keys if k in b)
    elif r["kind"] == "auth":
        s = f"user={b.get('username')} proto={b.get('protocol')} ip={b.get('ip')} has_user={'user' in b}"
    elif r["kind"] == "provider":
        s = " ".join(f"{k}={v[0]}" for k, v in r["query"].items())
    else:
        s = json.dumps(b)
    print(f"#{r['seq']} {r['recv_ts'][11:23]} {r['kind']:10} -> {r['resp_status']} {s} {('NOTE: ' + str(r['note'])) if r['note'] else ''}")
