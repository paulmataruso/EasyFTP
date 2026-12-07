#!/usr/bin/env python3
"""Throwaway SFTPGo hook receiver for the verification spike (stdlib only).

Endpoints (all POST unless noted):
  /auth        external auth hook
  /action      common.actions hook (fs actions)
  /connect     post_connect_hook
  /disconnect  post_disconnect_hook
  /provider    data_provider.actions hook
  /mark?label= (GET) writes a marker record so test steps can be located in the log

Every request is appended to $HOOK_LOG as one JSON line. Behaviour is driven by
$HOOK_CONTROL (JSON), re-read on every request.
"""
import json
import os
import threading
import time
import urllib.parse
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

LOG = os.environ.get("HOOK_LOG", "/captures/hooks.jsonl")
CONTROL = os.environ.get("HOOK_CONTROL", "/control/control.json")
TRASH = os.environ.get("HOOK_TRASH", "/srv/data/trash")
VERSIONS = os.environ.get("HOOK_VERSIONS", "/srv/data/versions")
PROJECT_PERMS = ["list", "download", "upload", "overwrite", "delete", "rename", "create_dirs", "copy"]

_lock = threading.Lock()
_seq = 0


def load_control():
    try:
        with open(CONTROL) as f:
            return json.load(f)
    except Exception as e:  # noqa: BLE001
        return {"_control_error": str(e)}


def write_log(rec):
    global _seq
    with _lock:
        _seq += 1
        rec["seq"] = _seq
        with open(LOG, "a") as f:
            f.write(json.dumps(rec) + "\n")


def user_json(username, ucfg, acfg):
    folder = ucfg.get("folder", acfg.get("folder", "proj-a"))
    mapped = ucfg.get("mapped_path", acfg.get("mapped_path", "/srv/data/projects/a/files"))
    u = {
        "status": 1,
        "username": username,
        "home_dir": f"/srv/data/homes/{username}",
        "permissions": {"/": ["list"], "/Project A": PROJECT_PERMS},
        "virtual_folders": [
            {"name": folder, "mapped_path": mapped, "virtual_path": "/Project A"}
        ],
    }
    cache = ucfg.get("cache_time", acfg.get("cache_time"))
    if cache is not None:
        u["filters"] = {"external_auth_cache_time": cache}
    return u


def do_auth(body, ctl):
    acfg = ctl.get("auth", {})
    username = (body or {}).get("username", "")
    password = (body or {}).get("password", "")
    ucfg = acfg.get("users", {}).get(username)
    if ucfg is None:
        return 403, b"", "unknown user"
    mode = ucfg.get("mode", acfg.get("mode", "allow"))
    if mode == "allow":
        if password != ucfg.get("password"):
            return 403, b"", "bad password"
        return 200, json.dumps(user_json(username, ucfg, acfg)).encode(), "allow"
    if mode == "allow_nopwcheck":
        return 200, json.dumps(user_json(username, ucfg, acfg)).encode(), "allow (no password check)"
    if mode.startswith("http"):
        return int(mode[4:]), b"", f"deny {mode}"
    if mode == "empty_username":
        u = user_json(username, ucfg, acfg)
        u["username"] = ""
        return 200, json.dumps(u).encode(), "deny empty username"
    if mode == "empty_body":
        return 200, b"", "200 with empty body"
    return 500, b"", f"unknown mode {mode}"


def do_action(body, ctl):
    action = (body or {}).get("action", "")
    acfg = ctl.get("actions", {}).get(action, {})
    if acfg.get("delay_ms"):
        time.sleep(acfg["delay_ms"] / 1000.0)
    mode = acfg.get("mode")
    note = None
    path = (body or {}).get("path", "")
    if mode == "trash" and action == "pre-delete":
        os.makedirs(TRASH, exist_ok=True)
        dst = os.path.join(TRASH, f"{time.time_ns()}__{os.path.basename(path)}")
        try:
            os.rename(path, dst)
            note = f"moved {path} -> {dst}"
        except Exception as e:  # noqa: BLE001
            note = f"trash move failed: {e}"
    elif mode == "version" and action == "pre-upload":
        os.makedirs(VERSIONS, exist_ok=True)
        if os.path.exists(path):
            dst = os.path.join(VERSIONS, f"{os.path.basename(path)}.{time.time_ns()}")
            try:
                os.link(path, dst)
                note = f"hardlinked {path} -> {dst} (inode {os.stat(path).st_ino})"
            except Exception as e:  # noqa: BLE001
                note = f"hardlink failed: {e}"
        else:
            note = "target does not exist, nothing to version"
    elif mode in ("version_move", "version_copy") and action == "pre-upload":
        os.makedirs(VERSIONS, exist_ok=True)
        if os.path.exists(path):
            dst = os.path.join(VERSIONS, f"{os.path.basename(path)}.{time.time_ns()}")
            try:
                if mode == "version_move":
                    os.rename(path, dst)
                else:
                    import shutil
                    shutil.copy2(path, dst)
                note = f"{mode}: {path} -> {dst}"
            except Exception as e:  # noqa: BLE001
                note = f"{mode} failed: {e}"
        else:
            note = "target does not exist, nothing to version"
    elif mode == "snapshot_dir":
        # record directory listing of the parent dir at hook time (for temp-file observation)
        d = os.path.dirname(path)
        try:
            note = {"parent_listing": sorted(os.listdir(d))}
        except Exception as e:  # noqa: BLE001
            note = f"listdir failed: {e}"
    return int(acfg.get("status", 200)), b"", note


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):  # silence default stderr logging
        pass

    def do_GET(self):
        self._handle()

    def do_POST(self):
        self._handle()

    def _handle(self):
        recv = time.time()
        u = urllib.parse.urlsplit(self.path)
        n = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(n) if n else b""
        try:
            body = json.loads(raw) if raw else None
        except Exception:  # noqa: BLE001
            body = raw.decode(errors="replace")
        ctl = load_control()
        kind = u.path.strip("/")
        status, resp, note = 200, b"", None
        if kind == "auth":
            status, resp, note = do_auth(body, ctl)
        elif kind == "action":
            status, resp, note = do_action(body, ctl)
        elif kind == "connect":
            status = int(ctl.get("connect_status", 200))
        elif kind == "disconnect":
            status = int(ctl.get("disconnect_status", 200))
        elif kind == "provider":
            status = int(ctl.get("provider_status", 200))
        elif kind == "mark":
            pass
        rec = {
            "recv_ts": datetime.fromtimestamp(recv, timezone.utc).isoformat(timespec="microseconds"),
            "kind": kind,
            "method": self.command,
            "path": u.path,
            "query": urllib.parse.parse_qs(u.query),
            "headers": dict(self.headers.items()),
            "body": body,
            "resp_status": status,
            "resp_body": resp.decode(errors="replace") if resp else "",
            "note": note,
        }
        write_log(rec)
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(resp)))
        self.end_headers()
        if resp:
            self.wfile.write(resp)


if __name__ == "__main__":
    try:  # continue numbering after a restart so seq == line number in the JSONL
        with open(LOG) as f:
            _seq = sum(1 for _ in f)
    except FileNotFoundError:
        pass
    port = int(os.environ.get("HOOK_PORT", "8000"))
    print(f"hook receiver listening on :{port}, log={LOG}, control={CONTROL}", flush=True)
    ThreadingHTTPServer(("0.0.0.0", port), Handler).serve_forever()
