#!/usr/bin/env python3
"""A stand-in for swkit's control API, for developing the Presto UI on a PC.

It mimics what makes the real thing tricky: commands are acknowledged at
once but the device only "reports" the new state after a delay (like Shelly
over MQTT or a Wago poll), one device can't be read, one is offline, and
buttons get pressed now and then.

    python3 sim/mock_swkit.py --port 8080
"""

import argparse
import json
import random
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

LOCK = threading.Lock()
REPORT_DELAY = (0.6, 1.6)
TOGGLE_TIMEOUT = 20   # seconds idle before a scene's next toggle returns to state 0

DEVICES = [
    {"name": "Kitchen", "type": "light", "auto_off_seconds": 600},
    {"name": "Living room", "type": "dimmable_light", "brightness": 60, "is_on": True},
    {"name": "Hallway", "type": "light", "is_on": True},
    {"name": "Bedroom lamp", "type": "dimmable_light", "brightness": 30},
    {"name": "Terrace", "type": "light", "state_error": "shelly: device status stale"},
    {"name": "Bathroom mirror", "type": "light"},
    {"name": "Kids room ceiling", "type": "dimmable_light", "brightness": 80},
    {"name": "Garage", "type": "light", "is_healthy": False},
    {"name": "Office desk", "type": "light"},
    {"name": "Coffee machine", "type": "outlet", "is_on": True},
    {"name": "Fan", "type": "outlet", "auto_off_seconds": 1800},
    {"name": "Evening", "type": "scene", "scene_states": ["Off", "Dim", "Bright"]},
    {"name": "Movie", "type": "scene", "scene_states": ["Off", "On"]},
    {"name": "Hall switch", "type": "button"},
    {"name": "Bedside left", "type": "button"},
    {"name": "Doorbell", "type": "button"},
]


def now():
    """The mock's clock (tests replace it)."""
    return time.time()


def start_timer(seconds, fn):
    """Runs fn after seconds on a timer thread (tests replace it)."""
    t = threading.Timer(seconds, fn)
    t.daemon = True
    t.start()


_token = [0]


def init():
    for i, d in enumerate(DEVICES):
        d.setdefault("is_on", False)
        d.setdefault("is_healthy", True)
        d.setdefault("brightness", 0)
        d["index"] = i
        d["scene_index"] = 0       # selected state (published at toggle time)
        d["changed_at"] = now()
        d["last_event_time"] = None
        # The mock's auto-off: AutoOffSeconds is the period; switching on
        # (or on again) starts it, off clears it.
        d["auto_off_at"] = None
        d["revert"] = None         # pending set_for revert: {"token", "to"}
        if d.get("auto_off_seconds") and d["is_on"]:
            d["auto_off_at"] = now() + d["auto_off_seconds"]


def set_on(d, on):
    """The device reports its new state; any on (also on again) restarts the period.
    Callers hold LOCK."""
    d["is_on"] = on
    d["auto_off_at"] = now() + d["auto_off_seconds"] if on and d.get("auto_off_seconds") else None


def expire_due(d):
    """Applies a due auto-off. Like the real controller, the accepted off also
    removes the device's pending set_for revert, so the revert cannot switch
    the load back on (auto-off is a hard upper bound). Callers hold LOCK."""
    if d["is_on"] and d.get("auto_off_at") and now() >= d["auto_off_at"]:
        d.update(is_on=False, auto_off_at=None, revert=None)


def locked(fn):
    def run():
        with LOCK:
            fn()
    return run


def later(fn):
    """The device reports a command's effect after a delay (under LOCK)."""
    start_timer(random.uniform(*REPORT_DELAY), locked(fn))


def set_for(d, value, seconds):
    """Sets d to value now and reverts after seconds. A replacement keeps the
    original revert target; each registration gets a fresh token, and only
    the registered token's timer reverts. Callers hold LOCK."""
    pending = d.get("revert")
    prev = pending["to"] if pending else d["is_on"]
    _token[0] += 1
    token = _token[0]
    d["revert"] = {"token": token, "to": prev}
    later(lambda: set_on(d, value))
    start_timer(seconds, locked(lambda: fire_revert(d, token)))


def fire_revert(d, token):
    """A set_for revert timer. Callers hold LOCK."""
    expire_due(d)  # an expiry due first removes the revert
    r = d.get("revert")
    if not r or r["token"] != token:
        return
    d["revert"] = None
    set_on(d, r["to"])


def next_state(d):
    """What a toggle would select now: state 0 after TOGGLE_TIMEOUT idle seconds."""
    n = len(d["scene_states"])
    if d["scene_index"] != 0 and now() - d["changed_at"] >= TOGGLE_TIMEOUT:
        return 0
    return (d["scene_index"] + 1) % n


def snapshot():
    """The /api/devices body. Callers hold LOCK."""
    out = []
    t_now = now()
    for d in DEVICES:
        t = d["type"]
        r = {
            "index": d["index"], "name": d["name"], "type": t,
            "is_on": d["is_on"] and not d.get("state_error"),
            "is_healthy": d["is_healthy"], "is_faulty": False,
            "controllable": t != "button", "has_brightness": t == "dimmable_light",
            "brightness": d["brightness"],
        }
        if d.get("auto_off_seconds"):
            r["auto_off_seconds"] = d["auto_off_seconds"]
            expire_due(d)
            r["is_on"] = d["is_on"] and not d.get("state_error")
            if d["is_on"] and d["auto_off_at"]:
                r["auto_off_in_ms"] = max(1, int((d["auto_off_at"] - t_now) * 1000))
        if d.get("state_error"):
            r["state_error"] = d["state_error"]
        if t == "scene":
            r["scene_index"] = d["scene_index"]
            r["scene_count"] = len(d["scene_states"])
            r["scene_state"] = d["scene_states"][d["scene_index"]]
            r["scene_next"] = next_state(d)
        if t == "button" and d["last_event_time"]:
            r["last_event_type"] = d["last_event_type"]
            r["last_event_age_ms"] = max(1, int((t_now - d["last_event_time"]) * 1000))
        out.append(r)
    return out


def press_buttons():
    while True:
        time.sleep(random.uniform(6, 20))
        with LOCK:
            b = random.choice([d for d in DEVICES if d["type"] == "button"])
            b["last_event_type"] = random.choice(["single_press", "single_press", "double_press", "long_press"])
            b["last_event_time"] = now()


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        if not self.path.endswith("/api/devices"):
            super().log_message(fmt, *args)

    def reply(self, code, obj=None, text=None):
        body = (json.dumps(obj) if obj is not None else (text or "")).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json" if obj is not None else "text/plain")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/control/api/info":
            return self.reply(200, {"name": "Mock home", "api": 1})
        if self.path == "/control/api/devices":
            with LOCK:
                return self.reply(200, snapshot())
        self.reply(404, text="not found")

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(n) or b"{}")
        parts = self.path.split("/")
        if len(parts) != 6 or parts[1:4] != ["control", "api", "devices"]:
            return self.reply(404, text="not found")
        try:
            d = DEVICES[int(parts[4])]
        except (ValueError, IndexError):
            return self.reply(500, text="device index out of range")
        action = parts[5]
        time.sleep(random.uniform(0.05, 0.25))
        if not d["is_healthy"]:
            return self.reply(500, text="device not healthy")
        with LOCK:
            res = command(d, action, body)
        if res is None:
            return self.reply(404, text="not found")
        self.reply(200, res)


def command(d, action, body):
    """Applies a control command to d; returns the reply body, or None for an
    unknown action. Callers hold LOCK."""
    if action == "toggle":
        if d["type"] == "scene":
            # Selected (and published) now; the lights follow after the delay.
            nxt = next_state(d)
            d.update(scene_index=nxt, changed_at=now())
            later(lambda: set_on(d, nxt != 0))
            return {"device_name": d["name"], "action": action, "is_on": nxt != 0, "scene_index": nxt}
        v = not d["is_on"]
        later(lambda: set_on(d, v))
    elif action == "set":
        v = bool(body.get("value"))
        later(lambda: set_on(d, v))
    elif action == "set_for":
        set_for(d, bool(body.get("value")), int(body.get("seconds", 0)))
    elif action == "set_brightness":
        v = max(0, min(100, int(body.get("value", 0))))
        later(lambda: (d.update(brightness=v), set_on(d, v > 0)))
    else:
        return None
    return {"device_name": d["name"], "action": action, "is_on": d["is_on"]}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, default=8080)
    ap.add_argument("--no-buttons", action="store_true", help="don't simulate button presses")
    args = ap.parse_args()
    init()
    if not args.no_buttons:
        threading.Thread(target=press_buttons, daemon=True).start()
    print("mock swkit on http://127.0.0.1:%d/control" % args.port)
    ThreadingHTTPServer(("0.0.0.0", args.port), Handler).serve_forever()


if __name__ == "__main__":
    main()
