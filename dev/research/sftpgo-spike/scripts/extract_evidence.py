#!/usr/bin/env python3
"""Build evidence files from captures/hooks.jsonl:
  evidence/hooks-by-step.txt        every hook record, compact, grouped under its test-step marker (with seq numbers)
  evidence/q2-action-examples.jsonl first full action payload per (action, protocol)
  evidence/hook-payload-examples.jsonl first full auth / connect / disconnect / provider record per protocol/type
"""
import json, os
B = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")
recs = [dict(json.loads(l), seq=i) for i, l in enumerate(open(os.path.join(B, "captures", "hooks.jsonl")), 1)]  # seq := line number in hooks.jsonl
ev = os.path.join(B, "evidence")
with open(os.path.join(ev, "hooks-by-step.txt"), "w") as out:
    for r in recs:
        b = r["body"] if isinstance(r["body"], dict) else {}
        if r["kind"] == "mark":
            out.write(f"\n=== [{r['seq']}] {r['recv_ts']} STEP: {r['query'].get('label',[''])[0]}\n"); continue
        if r["kind"] == "action":
            keys = ["action","username","protocol","virtual_path","virtual_target_path","file_size","elapsed","status","open_flags","session_id"]
            s = " ".join(f"{k}={b.get(k)}" for k in keys if k in b)
        elif r["kind"] == "auth":
            s = f"username={b.get('username')} protocol={b.get('protocol')} ip={b.get('ip')} user_obj_sent={'user' in b}"
        elif r["kind"] in ("connect", "disconnect", "provider"):
            s = " ".join(f"{k}={v[0]}" for k, v in r["query"].items())
        else:
            s = json.dumps(r["body"])
        note = f"  NOTE={r['note']}" if r.get("note") else ""
        out.write(f"[{r['seq']}] {r['recv_ts'][11:26]} {r['method']} /{r['kind']} -> {r['resp_status']}  {s}{note}\n")
seen = set()
with open(os.path.join(ev, "q2-action-examples.jsonl"), "w") as out:
    for r in recs:
        if r["kind"] != "action" or not isinstance(r["body"], dict): continue
        k = (r["body"].get("action"), r["body"].get("protocol"))
        if k in seen or r["resp_status"] != 200: continue
        seen.add(k); out.write(json.dumps({"seq": r["seq"], "recv_ts": r["recv_ts"], "method": r["method"], "headers": r["headers"], "body": r["body"]}) + "\n")
seen = set()
with open(os.path.join(ev, "hook-payload-examples.jsonl"), "w") as out:
    for r in recs:
        if r["kind"] not in ("auth", "connect", "disconnect", "provider"): continue
        b = r["body"] if isinstance(r["body"], dict) else {}
        q = r["query"]
        if r["kind"] == "auth": k = ("auth", b.get("protocol"), "user" in b)
        elif r["kind"] == "provider": k = ("provider", q.get("action", [""])[0], q.get("object_type", [""])[0])
        else: k = (r["kind"], q.get("protocol", [""])[0])
        if k in seen: continue
        seen.add(k)
        if r["kind"] == "auth" and "user" in b:  # keep payload readable
            r = json.loads(json.dumps(r)); r["body"]["user"] = {kk: r["body"]["user"].get(kk) for kk in ("id","username","password","has_password","status","home_dir","permissions","virtual_folders","filters","last_login")}
        out.write(json.dumps(r) + "\n")
print("ok", len(recs), "records")
