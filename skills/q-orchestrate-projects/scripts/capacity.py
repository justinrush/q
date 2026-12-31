#!/usr/bin/env python3
"""Read-only dispatch advice. The only write mode receives Claude status-line JSON."""
import argparse
import json
import os
from pathlib import Path
import selectors
import subprocess
import sys
import time

from q_watch import QClient, WatchError, stamp, utc, write_private

TOOLS = ("claude", "codex")
MAX_AGE = 600
WINDOWS = ("five_hour", "seven_day")


def cache_path():
    root = os.environ.get("XDG_STATE_HOME") or Path.home() / ".local/state"
    return Path(root) / "q" / "claude-capacity.json"


def windows(raw, now, codex=False):
    """Keep only percentages and future reset times for comparable windows."""
    out = {}
    if not isinstance(raw, dict):
        return out
    for key in (("primary", "secondary") if codex else WINDOWS):
        item = raw.get(key)
        if not isinstance(item, dict):
            continue
        if codex:
            minutes = item.get("windowDurationMins")
            if minutes not in (300, 10080):
                continue
            key = "five_hour" if minutes == 300 else "seven_day"
        used = item.get("usedPercent" if codex else "used_percentage")
        reset = item.get("resetsAt" if codex else "resets_at")
        if (type(used) in (float, int) and 0 <= used <= 100 and
                type(reset) is int and now < reset <= now + 8 * 86400):
            out[key] = {"used_percentage": used, "resets_at": reset}
    return out


def record_claude(payload, path, now):
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    clean = windows(payload.get("rate_limits"), now) if isinstance(payload, dict) else {}
    write_private(path, {"at": now, "windows": clean})


def read_claude(path, now):
    try:
        data = json.loads(path.read_text())
        if isinstance(data, dict) and 0 <= now - data["at"] <= MAX_AGE:
            return windows(data["windows"], now)
    except (OSError, KeyError, ValueError, TypeError):
        pass
    return {}


def codex_limits(timeout=8):
    """Ask the installed Codex client without starting a thread or a model turn."""
    deadline = time.monotonic() + timeout
    with subprocess.Popen(["codex", "app-server"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL, bufsize=0) as child, selectors.DefaultSelector() as sel:
        try:
            sel.register(child.stdout, selectors.EVENT_READ)

            def send(**fields):
                child.stdin.write(json.dumps({"jsonrpc": "2.0", **fields}).encode() + b"\n")

            send(id=1, method="initialize", params={"clientInfo": {"name": "q_capacity", "version": "1"}})
            pending = b""
            expected = 1
            while time.monotonic() < deadline and sel.select(max(0, deadline - time.monotonic())):
                chunk = os.read(child.stdout.fileno(), 65536)
                if not chunk or len(pending) > 1048576:
                    break
                *lines, pending = (pending + chunk).split(b"\n")
                for line in lines:
                    msg = json.loads(line)
                    if not isinstance(msg, dict) or msg.get("id") != expected or "method" in msg:
                        continue
                    result = msg.get("result")
                    if not isinstance(result, dict):
                        return {}
                    if expected == 2:
                        return result.get("rateLimits", {})
                    send(method="initialized")
                    send(id=2, method="account/rateLimits/read", params={})
                    expected = 2
        finally:
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=1)
                except subprocess.TimeoutExpired:
                    child.kill()
    return {}


def advise(samples, limits, now):
    rows = {}
    for tool in TOOLS:
        sample = samples[tool]
        left = {k: 100 - v["used_percentage"] for k, v in sample.items()}
        blocked = [v["resets_at"] for v in sample.values() if v["used_percentage"] == 100]
        for item in limits or []:
            if isinstance(item, dict) and item.get("tool") == tool:
                reset = stamp(item.get("resetsAt"))
                if reset and reset > now:
                    blocked.append(reset)
        rows[tool] = {"remaining_percent": left, "blocked_until": utc(max(blocked)) if blocked else None}

    eligible = [t for t in TOOLS if not rows[t]["blocked_until"]]
    pick = None
    if limits is None:
        reason = "q-unavailable"
    elif not eligible:
        reason = "wait"
    elif len(eligible) == 1:
        pick, reason = eligible[0], "other-limited"
    elif any(set(samples[t]) != set(WINDOWS) for t in TOOLS):
        reason = "incomplete"
    else:
        scores = {t: min(rows[t]["remaining_percent"].values()) for t in TOOLS}
        if scores["claude"] == scores["codex"]:
            reason = "tie"
        else:
            pick, reason = max(scores, key=scores.get), "most-remaining"
    return {"providers": rows, "recommendation": pick, "reason": reason}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--record-claude", action="store_true", help="consume status-line JSON on stdin")
    args = parser.parse_args()
    if args.record_claude:
        try:
            record_claude(json.load(sys.stdin), cache_path(), time.time())
        except (ValueError, OSError):
            return 1
        return 0
    try:
        raw = codex_limits()
    except (ValueError, OSError, subprocess.SubprocessError):
        raw = {}
    try:
        _, limits = QClient(os.environ.get("Q_BIN") or "q").limits()
    except WatchError:
        limits = None
    now = time.time()
    print(json.dumps(advise({"claude": read_claude(cache_path(), now),
                             "codex": windows(raw, now, codex=True)}, limits, now)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
