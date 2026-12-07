#!/usr/bin/env python3
"""Edit control/control.json: ctl.py reset | set a.b.c <json> | del a.b.c | show"""
import json, sys, os
P = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "control", "control.json")
BASE = {
    "auth": {
        "mode": "allow",
        "folder": "proj-a",
        "mapped_path": "/srv/data/projects/a/files",
        "users": {
            "alice": {"password": "alicepw"},
            "bob": {"password": "bobpw", "folder": "proj-b", "mapped_path": "/srv/data/projects/b/files"},
            "carol": {"password": "carolpw"},
            "dave": {"password": "davepw"},
            "wd1": {"password": "wd1pw"},
            "wd2": {"password": "wd2pw", "cache_time": 60},
            "sc1": {"password": "sc1pw"},
            "sc2": {"password": "sc2pw", "cache_time": 60},
        },
    },
    "actions": {},
    "connect_status": 200,
    "disconnect_status": 200,
}
def load():
    try: return json.load(open(P))
    except Exception: return json.loads(json.dumps(BASE))
def save(d):
    tmp = P + ".tmp"; json.dump(d, open(tmp, "w"), indent=1); os.replace(tmp, P)
cmd = sys.argv[1]
if cmd == "reset": save(BASE)
elif cmd in ("set", "del"):
    d = load(); keys = sys.argv[2].split("."); cur = d
    for k in keys[:-1]: cur = cur.setdefault(k, {})
    if cmd == "set": cur[keys[-1]] = json.loads(sys.argv[3])
    else: cur.pop(keys[-1], None)
    save(d)
elif cmd == "show": print(json.dumps(load(), indent=1))
