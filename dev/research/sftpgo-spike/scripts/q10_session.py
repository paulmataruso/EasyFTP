#!/usr/bin/env python3
"""Hold one SFTP session open (paramiko) and exercise it every second; print what happens.
usage: q10_session.py <label> <seconds> [user] [password]"""
import sys, time, io, paramiko
label, secs = sys.argv[1], int(sys.argv[2])
user = sys.argv[3] if len(sys.argv) > 3 else "alice"
pw = sys.argv[4] if len(sys.argv) > 4 else "alicepw"
def log(m): print(f"{time.strftime('%H:%M:%S', time.gmtime())} [{label}] {m}", flush=True)
t = paramiko.Transport(("127.0.0.1", 32022)); t.connect(username=user, password=pw)
s = paramiko.SFTPClient.from_transport(t)
log("connected")
for i in range(secs):
    try:
        names = s.listdir("/Project A")
        with s.open(f"/Project A/q10-{label}.txt", "w") as f: f.write(f"tick {i}\n")
        log(f"tick {i}: list ok ({len(names)} entries), write ok, transport active={t.is_active()}")
    except Exception as e:
        log(f"tick {i}: ERROR {type(e).__name__}: {e} (transport active={t.is_active()})")
        if not t.is_active(): log("session dropped"); break
    time.sleep(1)
t.close(); log("done")
