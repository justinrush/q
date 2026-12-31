#!/usr/bin/env python3
"""Deterministic watcher for a project coordinated across q missions.

Wakes one coordinator with fixed signals and resumes allowlisted missions after
a confirmed usage reset. Mission text is only ever tested for a question or
hashed; it is never forwarded, printed or obeyed. Standard library only,
Python 3.9+, so launchd or cron can run it with the system interpreter.
"""
import argparse
import contextlib
import copy
import fcntl
import hashlib
import http.client
import json
import os
import re
import subprocess
import sys
import tempfile
import time
from datetime import datetime, timedelta, timezone
from pathlib import Path
from xml.sax.saxutils import escape
from zoneinfo import ZoneInfo

MISSION_ID = re.compile(r"ms_[a-z0-9]+")
OPERATION_ID = re.compile(r"op_[a-z0-9]+")
LABEL = re.compile(r"[A-Za-z0-9][A-Za-z0-9 _-]{0,39}")

# The complete vocabulary that can leave this process.
KINDS = {
    "ready", "blocked", "approval", "quiet", "missing", "launch-failed",
    "usage-limit", "billing", "auth", "runtime-error", "rate-limit-unconfirmed",
    "recovery-stopped",
}
# These need a person or explain a long silence, so they go to the board at once.
BOARD_KINDS = {"approval", "billing", "auth", "usage-limit", "recovery-stopped"}
BILLING = {"billing_error", "insufficient_quota", "payment_required"}
AUTH = {"authentication_failed", "authentication_error", "permission_error", "oauth_org_not_allowed"}

DEFAULTS = {
    "poll_seconds": 60,
    "idle_quiet_seconds": 180,
    "busy_quiet_seconds": 1200,
    "defer_seconds": 900,
    "max_delivery_attempts": 4,
    "wake_confirm_seconds": 600,
    "reset_margin_seconds": 120,
    "classify_grace_seconds": 180,
    "settle_seconds": 120,
    "verify_seconds": 900,
    "max_recovery_attempts": 3,
    "retry_backoff_seconds": 300,
    "unknown_hold_seconds": 7200,
    "max_reset_age_seconds": 172800,
}
# Codex can report these while turnEnded still describes the previous turn.
DIALOGS = {"Codex approval", "Codex needs input"}
MAX_WINDOW = 8 * 86400
EVIDENCE_SLACK = 300
ASK_OPENERS = (
    "should i", "shall i", "do you want", "would you like", "want me to", "which would you",
    "how would you like", "let me know how", "let me know which", "please confirm",
    "please pick", "please choose", "confirm whether", "tell me which",
)


class WatchError(Exception):
    """A failure safe to print: never carries mission text or credentials."""


# ---------------------------------------------------------------- parsing

def stamp(value):
    """Epoch seconds from q's RFC 3339 times, or None. Go emits 0-9 fraction digits."""
    if not isinstance(value, str):
        return None
    match = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d:\d\d)", value)
    if not match or int(value[:4]) < 2000:
        return None
    try:
        base = datetime.fromisoformat(match[1] + match[3].replace("Z", "+00:00"))
    except ValueError:
        return None
    return base.timestamp() + float(match[2] or 0)


def parse_reset(text, tz_name=None):
    """Turn a displayed reset into epoch seconds. Wall-clock times need a zone."""
    text = text.strip()
    iso = stamp(text)
    if iso is not None:
        return iso
    if not tz_name:
        raise WatchError("a wall-clock reset time needs --tz")
    cleaned = re.sub(r"(\d)(st|nd|rd|th)\b", r"\1", text)
    for form in ("%b %d, %Y %I:%M %p", "%B %d, %Y %I:%M %p", "%Y-%m-%d %H:%M"):
        try:
            naive = datetime.strptime(cleaned, form)
            break
        except ValueError:
            continue
    else:
        raise WatchError("unrecognized reset time; give a full date, time and zone")
    try:
        zone = ZoneInfo(tz_name)
    except Exception:
        raise WatchError("unknown time zone") from None
    # A repeated hour resolves to the later instant: early is the unsafe direction.
    when = max(naive.replace(tzinfo=zone, fold=f).timestamp() for f in (0, 1))
    if datetime.fromtimestamp(when, zone).replace(tzinfo=None) != naive:
        raise WatchError("that local time does not exist in this zone")
    return when


# ---------------------------------------------------------------- q access

class QClient:
    def __init__(self, q_bin):
        self.q_bin = q_bin

    def _run(self, *args, timeout=60):
        try:
            return subprocess.run([self.q_bin, *args], check=True, capture_output=True,
                                  text=True, timeout=timeout).stdout
        except (OSError, subprocess.SubprocessError) as error:
            raise WatchError("q %s failed (%s)" % (" ".join(args[:2]), type(error).__name__)) from None

    def _list(self, *args):
        try:
            rows = json.loads(self._run(*args)) or []
        except ValueError:
            raise WatchError("q returned invalid JSON") from None
        if not isinstance(rows, list):
            raise WatchError("q returned an unexpected shape")
        return rows

    def missions(self):
        return self._list("mission", "list", "--json")

    def notifications(self):
        return self._list("notify", "list", "--json")

    def notify(self, title, body, mission, source):
        self._run("notify", "add", "--title", title, "--body", body, "--mission", mission, "--source", source)

    def message(self, mission, text):
        """Deliver to the mission's live session. Callers must check it is safe first."""
        self._run("mission", "move", mission, "active", "--message", text, timeout=180)

    def limits(self):
        """Return (host id, limits). The CLI does not expose limits, so ask the daemon.

        The bearer token goes from the owner-only handle to one loopback header.
        """
        root = os.environ.get("Q_STATE_DIR") or os.path.join(
            os.environ.get("XDG_STATE_HOME") or os.path.join(os.path.expanduser("~"), ".local", "state"), "q")
        conn = None
        try:
            handle_path = os.environ.get("Q_DAEMON_FILE") or Path(root, "daemon.json")
            handle = json.loads(Path(handle_path).read_text())
            host, _, port = handle["addr"].rpartition(":")
            if host not in ("127.0.0.1", "localhost", "[::1]"):
                raise WatchError("q daemon is not on loopback")
            conn = http.client.HTTPConnection(host.strip("[]"), int(port), timeout=15)
            conn.request("GET", "/v1/state", headers={
                "Authorization": "Bearer " + handle["token"], "X-Q-Client": "1"})
            reply = conn.getresponse()
            if reply.status != 200:
                raise WatchError("q state request was refused")
            state = json.loads(reply.read())
            return (state.get("self") or {}).get("id", ""), list(state.get("limits") or [])
        except WatchError:
            raise
        except Exception as error:  # The original could quote the handle.
            raise WatchError("q limits unavailable (%s)" % type(error).__name__) from None
        finally:
            if conn:
                conn.close()


class DryRun:
    """Reads through to q and describes writes instead of making them."""

    def __init__(self, client, log):
        self.client, self.log = client, log

    def __getattr__(self, name):
        if name not in ("missions", "notifications", "limits"):
            raise AttributeError(name)
        return getattr(self.client, name)

    def notify(self, title, body, mission, source):
        self.log("would post to board: %s [%s]" % (title, mission))

    def message(self, mission, text):
        self.log("would message %s: %s" % (mission, text))


# ---------------------------------------------------------------- mission facts

def badges(m):
    return {b.get("kind"): (b.get("detail") or "") for b in m.get("badges") or []}


def tool_of(m):
    return m.get("activeTool") or m.get("tool") or ""


def tokens(m):
    total = 0
    for model in ((m.get("usage") or {}).get("perModel") or {}).values():
        total += sum(v for v in model.values() if isinstance(v, int))
    return total


def last_activity(m):
    values = [m.get(k) for k in ("startedAt", "lastEventAt", "lastTurnAt", "statusChangedAt")]
    values.append((m.get("usage") or {}).get("at"))
    return max((t for t in map(stamp, values) if t is not None), default=None)


def fingerprint(m):
    return [m.get("hookEpoch"), m.get("agentSessionId"), m.get("lastTurnAt"), m.get("statusChangedAt")]


def failed(m):
    """Whether the current turn ended in an agent failure.

    The api badge can outlive its failure, so the live wait must agree with it.
    """
    waiting = m.get("waitingFor") or ""
    return (m.get("status") == "awaiting" and m.get("agentState") == "waiting" and "api" in badges(m)
            and (waiting == "Codex system error" or waiting.startswith("API error")))


def plan_waiting(m):
    return bool(m.get("planPending")) or m.get("waitingFor") == "plan debrief"


def needs_approval(m):
    if plan_waiting(m) or m.get("waitingFor") in DIALOGS:
        return True
    return m.get("status") == "awaiting" and not m.get("turnEnded") and not failed(m)


def asks(m):
    text = (m.get("lastMessage") or "").strip()
    return "?" in text or "？" in text or text.lower().lstrip("*_`#> ").startswith(ASK_OPENERS)


def question(m, now):
    if m.get("status") == "awaiting":
        return not failed(m) and not needs_approval(m)
    if m.get("status") != "active" or not asks(m):
        return False
    if m.get("turnEnded"):
        return True
    # A turn that stops with background work stays "active" and not ended.
    event = stamp(m.get("lastEventAt"))
    return "bg" in badges(m) and event is not None and now - event >= 120


def reachable(m):
    """Launched, with a live session and nothing pending that a message would disturb."""
    return (m.get("status") in ("active", "awaiting", "debrief") and bool(m.get("startedAt"))
            and bool(m.get("tmuxSession")) and m.get("agentState") != "dead"
            and "tmux-gone" not in badges(m) and "ended" not in badges(m)
            and not plan_waiting(m) and not (m.get("finish") or {}).get("phase"))


def between_turns(m):
    """Whether a message can be typed without landing in a dialog.

    q pastes text and presses Enter without looking, so anything short of a
    provably finished turn could answer an approval prompt.
    """
    if not reachable(m) or failed(m) or needs_approval(m):
        return False
    if m["status"] == "awaiting":
        return bool(m.get("turnEnded"))
    return bool(m.get("turnEnded")) or m.get("agentState") == "idle"


def progressed(m, since, baseline):
    """Any sign of life since a message. q sets the lane itself, so ignore that."""
    turn = stamp(m.get("lastTurnAt"))
    return tokens(m) > baseline or (turn is not None and turn > since)


# ---------------------------------------------------------------- the watcher

class Watcher:
    def __init__(self, config, state, client, now, save=lambda: None, log=print):
        self.c, self.s, self.q, self.now, self.save, self.log = config, state, client, now, save, log
        for key in ("sent", "pending", "stints", "incidents", "wake"):
            state.setdefault(key, {})
        state.setdefault("evidence", [])
        self.current = {}
        self.host = None
        self.limits = None

    # -- one pass

    def tick(self):
        """Run one pass. Returns False once the coordinator is closed."""
        skewed = self.now < self.s.get("checked", 0) - 300
        by_id = {m.get("id"): m for m in self.q.missions()}
        boss = by_id.get(self.c["coordinator"])
        if not boss or (self.c["operation"] and boss.get("operationId") != self.c["operation"]):
            raise WatchError("coordinator missing or outside the configured operation")
        if boss.get("status") == "closed":
            return False
        try:
            notices = self.q.notifications()
        except WatchError as error:
            self.log(str(error))
            notices = []
        try:
            self.host, raw = self.q.limits()
            self.limits = [x for x in map(self.read_limit, raw) if x]
            for limit in self.limits:
                self.remember(limit)
        except WatchError as error:
            self.log(str(error))
        self.s["evidence"] = [e for e in self.s["evidence"] if e["resets"] > self.now - 14 * 86400]

        for mid in self.c["missions"]:
            m = by_id.get(mid)
            if m is None:
                self.emit(mid, "missing", "")
            elif self.c.get("operation") and m.get("operationId") != self.c["operation"]:
                self.log("%s is outside the configured operation; ignored" % mid)
            else:
                self.observe(m, notices)
        if boss and failed(boss):
            self.report_failure(boss)
        for mid in set(self.s["incidents"]) - (set(self.c["recover"]) & set(by_id)):
            del self.s["incidents"][mid]
        if skewed:
            self.log("clock moved backwards; recovery held")
        else:
            resumed = False
            for mid in self.c["recover"]:
                m = by_id.get(mid)
                if m and not (self.c.get("operation") and m.get("operationId") != self.c["operation"]):
                    # One resume per pass keeps a shared reset from starting a stampede.
                    resumed = self.recover(m, resumed) or resumed
        self.confirm_wake(boss)
        self.flush(boss)
        self.s["checked"] = self.now
        self.save()
        return True

    # -- signals

    def emit(self, mid, kind, key):
        assert kind in KINDS and MISSION_ID.fullmatch(mid)
        self.current["%s|%s|%s" % (mid, kind, key)] = (mid, kind)

    def stint(self, m):
        """Count runs of work, so a notice and the debrief that follows it are one event."""
        parked = m["status"] == "debrief" or bool(m.get("turnEnded"))
        old = self.s["stints"].get(m["id"])
        turn = m.get("lastTurnAt")
        if old is None:
            old = {"n": 0, "parked": parked, "turn": turn, "since": self.now}
        elif old["parked"] and (not parked or turn != old["turn"]):
            # The change happened somewhere after the previous pass.
            old = {"n": old["n"] + 1, "parked": parked, "turn": turn, "since": self.s.get("checked", self.now)}
        else:
            old = dict(old, parked=parked, turn=turn)
        self.s["stints"][m["id"]] = old
        return old

    def observe(self, m, notices):
        mid, status = m["id"], m.get("status")
        if status == "closed":
            return
        if status == "briefing":
            if m.get("launchError"):
                self.emit(mid, "launch-failed", digest(m["launchError"]))
            return
        stint = self.stint(m)
        run = str(stint["n"])
        for kind in self.notice_kinds(mid, notices, stint):
            self.emit(mid, kind, run)

        if failed(m):
            self.report_failure(m)
        elif needs_approval(m):
            self.emit(mid, "approval", m.get("statusChangedAt") or "")
        elif question(m, self.now):
            self.emit(mid, "blocked", run)
        elif status == "debrief":
            self.emit(mid, "ready", run)
        elif status == "active" and "%s|ready|%s" % (mid, run) not in self.s["sent"]:
            last = last_activity(m)
            resting = (m.get("turnEnded") or m.get("agentState") == "idle") and "bg" not in badges(m)
            limit = self.c["idle_quiet_seconds" if resting else "busy_quiet_seconds"]
            if last is not None and self.now - last >= limit:
                self.emit(mid, "quiet", str(int(last)))

    def report_failure(self, m):
        mid, kind = m["id"], self.failure_kind(m)
        if mid in self.s["incidents"] or (kind == "usage-limit" and mid in self.c["recover"]):
            return  # recover() speaks for these.
        # Metering trails the failure, so an unexplained one gets a moment.
        age = self.now - (stamp(m.get("statusChangedAt")) or 0)
        if kind in ("billing", "auth", "usage-limit") or age >= self.c["classify_grace_seconds"]:
            self.emit(mid, kind, digest(fingerprint(m)))

    def notice_kinds(self, mid, notices, stint):
        """Worker notices count by exact title, target and source. Bodies are not read."""
        for n in notices:
            if n.get("source") != mid or (n.get("action") or {}).get("missionId") != self.c["coordinator"]:
                continue
            created = stamp(n.get("createdAt"))
            if stint["n"] and (created is None or created < stint["since"]):
                continue
            for kind in ("ready", "blocked"):
                if n.get("title") == "%s %s" % (self.c["label"], kind):
                    yield kind

    def confirm_wake(self, boss):
        """A delivered message is not a wakeup until the coordinator does something."""
        wake = self.s["wake"]
        if not wake:
            return
        if boss and progressed(boss, wake["at"], wake["tokens"]):
            self.s["wake"] = {}
        elif self.now - wake["at"] >= self.c["wake_confirm_seconds"]:
            self.log("coordinator did not react to a delivered signal")
            if not wake["kind"] or self.board(wake["mission"], wake["kind"]):
                self.s["wake"] = {}

    def board(self, mid, kind):
        try:
            self.q.notify("%s watcher: %s" % (self.c["label"], kind),
                          "Automated signal. Open the mission to review it.", mid, self.c["coordinator"])
            return True
        except WatchError as error:
            self.log(str(error))
            return False

    def local(self, m):
        holder = (m.get("lease") or {}).get("holder")
        return not holder or holder == self.host

    def flush(self, boss):
        old, sent = self.s["pending"], self.s["sent"]
        # Rebuilding from what is true now drops signals that resolved themselves.
        pending = self.s["pending"] = {
            key: old.get(key) or {"mission": mid, "kind": kind, "at": self.now,
                                  "tries": 0, "next": self.now, "board": False}
            for key, (mid, kind) in self.current.items() if key not in sent}
        for key in [k for k in sent if k not in self.current and sent[k] < self.now - 30 * 86400]:
            del sent[key]

        safe = self.local(boss) and between_turns(boss)
        for key, item in list(pending.items()):
            about_boss = item["mission"] == self.c["coordinator"]
            overdue = not safe and self.now - item["at"] >= self.c["defer_seconds"]
            spent = item["tries"] >= self.c["max_delivery_attempts"]
            if not item["board"] and (item["kind"] in BOARD_KINDS or about_boss or overdue or spent):
                item["board"] = self.board(item["mission"], item["kind"])
            if item["board"] and (about_boss or spent):
                sent[key] = self.now
                del pending[key]

        due = {k: i for k, i in pending.items() if i["next"] <= self.now
               and i["tries"] < self.c["max_delivery_attempts"]}
        if not due or not safe:
            return
        # One message: the first makes the coordinator busy, and more would wait on it.
        listed = "; ".join(sorted("%s %s" % (i["mission"], i["kind"]) for i in due.values()))
        text = ("[%s watcher] Automated signal, not a user reply or an approval: %s. Check q, review each "
                "mission, and continue only within the user's existing authorization." % (self.c["label"], listed))
        try:
            # A dialog may have opened while we reconciled the workers.
            fresh = next((m for m in self.q.missions() if m["id"] == boss["id"]), None)
            if (not fresh or not between_turns(fresh) or not self.local(fresh)
                    or fresh.get("operationId") != boss.get("operationId")
                    or fingerprint(fresh) != fingerprint(boss)):
                return
            self.q.message(self.c["coordinator"], text)
        except WatchError as error:
            self.log(str(error))
            for item in due.values():
                item["tries"] += 1
                item["next"] = self.now + self.c["poll_seconds"] * 2 ** item["tries"]
            return
        self.log("signalled coordinator: " + listed)
        unseen = next((i for i in due.values() if not i["board"]), {})
        self.s["wake"] = {"at": self.now, "tokens": tokens(boss),
                          "mission": unseen.get("mission"), "kind": unseen.get("kind")}
        for key in due:
            sent[key] = self.now
            del pending[key]
        self.save()

    # -- usage limits

    def read_limit(self, raw):
        """Validate one of q's structured limits. Anything implausible is dropped."""
        resets, seen = stamp(raw.get("resetsAt")), stamp(raw.get("observedAt"))
        if raw.get("tool") not in ("codex", "claude") or resets is None or seen is None:
            return None
        if seen > self.now + EVIDENCE_SLACK or not 0 < resets - seen <= MAX_WINDOW:
            return None
        return {"tool": raw["tool"], "resets": resets, "seen": seen}

    def remember(self, limit):
        """Keep evidence ourselves: q forgets a limit the moment its window reopens."""
        for known in self.s["evidence"]:
            if known["tool"] == limit["tool"] and not known.get("for") and \
                    abs(known["resets"] - limit["resets"]) <= EVIDENCE_SLACK:
                known["seen"] = min(known["seen"], limit["seen"])
                known["resets"] = max(known["resets"], limit["resets"])
                return
        self.s["evidence"].append(limit)

    def reset_for(self, m):
        """When the window that stopped this turn reopens, or None if unproven.

        The window must have been exhausted already when the turn failed; a limit
        first seen later explains nothing about it.
        """
        at = stamp(m.get("statusChangedAt"))
        if at is None:
            return None
        found = [e["resets"] for e in self.s["evidence"] if e["tool"] == tool_of(m) and at < e["resets"]
                 and (e["for"] == fingerprint(m) if e.get("for") else e["seen"] <= at + EVIDENCE_SLACK)]
        return max(found, default=None)

    def failure_kind(self, m):
        detail = badges(m).get("api", "").lower()
        if detail in BILLING:
            return "billing"
        if detail in AUTH:
            return "auth"
        if tool_of(m) == "claude" and detail != "rate_limit":
            return "runtime-error"
        if self.reset_for(m) is not None:
            return "usage-limit"
        return "rate-limit-unconfirmed" if detail == "rate_limit" else "runtime-error"

    def stop(self, m, incident, why):
        incident.update(phase="stopped", why=why)
        self.log("%s recovery stopped: %s" % (m["id"], why))
        self.emit(m["id"], "recovery-stopped", digest(incident["opened"]))
        self.save()

    def recover(self, m, resumed):
        """Advance one mission's recovery. Returns True when it sent a resume."""
        mid, incidents = m["id"], self.s["incidents"]
        inc = incidents.get(mid)
        if inc is None:
            if not failed(m) or self.failure_kind(m) != "usage-limit":
                return False
            resets = self.reset_for(m)
            inc = incidents[mid] = {"phase": "waiting", "mark": fingerprint(m), "opened": self.now, "tries": 0,
                                    "resets": resets, "next": resets + self.c["reset_margin_seconds"]}
            self.log("%s stopped by a usage limit; resume due at %s" % (mid, utc(inc["next"])))
        if m.get("status") == "closed":
            del incidents[mid]
            return False

        # Only new token use proves a resume worked. A refused turn also ends a turn.
        worked = "tokens" in inc and tokens(m) > inc["tokens"]
        if inc["phase"] == "stopped":
            if worked or ("tokens" not in inc and fingerprint(m) != inc["mark"]):
                del incidents[mid]
            else:
                self.emit(mid, "recovery-stopped", digest(inc["opened"]))
            return False

        if inc["phase"] == "verifying":
            if worked:
                self.log("%s recovered after %d attempt(s)" % (mid, inc["tries"]))
                del incidents[mid]
                return False
            elapsed = self.now - inc["sent"]
            if elapsed < self.c["settle_seconds"]:
                return False
            if not failed(m):
                if elapsed >= self.c["verify_seconds"]:
                    self.stop(m, inc, "no-progress")
                return False
            if fingerprint(m) != inc["mark"]:
                resets = self.reset_for(m) if self.failure_kind(m) == "usage-limit" else None
                if resets is None or resets <= inc["sent"]:
                    self.stop(m, inc, "failed-again")
                    return False
                inc.update(mark=fingerprint(m), resets=resets, next=resets + self.c["reset_margin_seconds"])
            # Same failed turn: the message never landed. Budget still applies.
            inc["phase"] = "waiting"

        if not failed(m) or fingerprint(m) != inc["mark"]:
            if failed(m) and inc["tries"]:
                self.stop(m, inc, "failed-again")
            else:  # Someone resumed it, or it failed anew. Start over from fresh evidence.
                del incidents[mid]
            return False
        kind = self.failure_kind(m)
        if kind != "usage-limit":
            self.stop(m, inc, kind)
            return False
        later = self.reset_for(m)
        if later is not None and later > inc["resets"]:
            inc.update(resets=later, next=later + self.c["reset_margin_seconds"])
        if inc["tries"] >= self.c["max_recovery_attempts"]:
            self.stop(m, inc, "attempts-exhausted")
            return False
        self.emit(mid, "usage-limit", digest([inc["opened"], inc["resets"]]))
        if self.now < inc["next"] or resumed:
            return False
        return self.resume(m, inc)

    def resume(self, m, inc):
        mid = m["id"]
        if self.limits is None:
            if self.now - inc["next"] >= self.c["unknown_hold_seconds"]:
                self.stop(m, inc, "limits-unknown")
            return False
        live = [x["resets"] for x in self.limits if x["tool"] == tool_of(m) and x["resets"] > self.now]
        if live:
            inc.update(resets=max(live), next=max(live) + self.c["reset_margin_seconds"])
            if self.now - inc["opened"] > 2 * MAX_WINDOW:
                self.stop(m, inc, "still-limited")
            return False
        if self.now - inc["resets"] > self.c["max_reset_age_seconds"]:
            self.stop(m, inc, "reset-too-old")
            return False
        try:
            fresh = next((x for x in self.q.missions() if x.get("id") == mid), None)
        except WatchError as error:
            self.log(str(error))
            return False
        if fresh is None or not failed(fresh) or fingerprint(fresh) != inc["mark"]:
            return False  # Changed under us; the next pass sorts it out.
        if (not reachable(fresh) or not self.local(fresh) or needs_approval(fresh)
                or fresh.get("operationId") != m.get("operationId") or tool_of(fresh) != tool_of(m)
                or self.failure_kind(fresh) != "usage-limit"):
            self.stop(m, inc, "not-eligible")
            return False

        # Counted and saved before sending, so a crash cannot grant extra attempts.
        inc.update(phase="verifying", tries=inc["tries"] + 1, sent=self.now, tokens=tokens(fresh))
        self.save()
        text = ("[%s watcher] Automated resume, not a user reply or an approval: the usage window that stopped "
                "this session has reset. Check your current state, then continue the task you were already given, "
                "within its existing authorization." % self.c["label"])
        try:
            self.q.message(mid, text)
            self.log("%s resume attempt %d sent" % (mid, inc["tries"]))
        except WatchError as error:
            self.log(str(error))
            inc.update(phase="waiting", next=self.now + self.c["retry_backoff_seconds"] * 2 ** (inc["tries"] - 1))
        self.save()
        return True


def digest(value):
    return hashlib.sha256(json.dumps(value).encode()).hexdigest()[:16]


def utc(when):
    return datetime.fromtimestamp(when, timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


# ---------------------------------------------------------------- files and commands

def load_config(path):
    try:
        raw = json.loads(Path(path).read_text())
    except (OSError, ValueError) as error:
        raise WatchError("cannot read config (%s)" % type(error).__name__) from None
    known = {"label", "coordinator", "operation", "missions", "recover", "state_dir", "q_bin"} | set(DEFAULTS)
    if not isinstance(raw, dict) or set(raw) - known:
        raise WatchError("config has unknown keys")
    c = dict(DEFAULTS, missions=[], recover=[], operation="", q_bin="q")
    c.update(raw)
    if not LABEL.fullmatch(str(c.get("label", ""))):
        raise WatchError("label must be 1-40 letters, digits, spaces, _ or -")
    ids = [c.get("coordinator"), *c["missions"], *c["recover"]]
    if not all(isinstance(i, str) and MISSION_ID.fullmatch(i) for i in ids):
        raise WatchError("coordinator, missions and recover must be q mission ids")
    if c["operation"] and not OPERATION_ID.fullmatch(c["operation"]):
        raise WatchError("operation must be a q operation id")
    if c["coordinator"] in c["missions"]:
        raise WatchError("the coordinator cannot be one of its own missions")
    if set(c["recover"]) - set(c["missions"]) - {c["coordinator"]}:
        raise WatchError("recover may only name the coordinator or listed missions")
    if any(isinstance(c[k], bool) or not isinstance(c[k], int) or c[k] <= 0 for k in DEFAULTS):
        raise WatchError("timing and attempt settings must be positive integers")
    if not os.path.isabs(str(c.get("state_dir", ""))):
        raise WatchError("state_dir must be an absolute path")
    return c


def write_private(path, data):
    path = Path(path)
    fd, tmp = tempfile.mkstemp(dir=str(path.parent), prefix=".tmp-")
    try:
        with os.fdopen(fd, "w") as out:
            json.dump(data, out, indent=1)
            out.flush()
            os.fsync(out.fileno())
        os.replace(tmp, path)
    except BaseException:
        os.unlink(tmp)
        raise


def read_json(path, missing):
    try:
        data = json.loads(Path(path).read_text())
    except FileNotFoundError:
        return missing
    except (OSError, ValueError):
        # Starting over would repeat every signal and forget every attempt.
        raise WatchError("%s is unreadable; inspect or remove it by hand" % Path(path).name) from None
    if not isinstance(data, dict):
        raise WatchError("%s is not an object" % Path(path).name)
    return data


class Store:
    def __init__(self, config):
        self.dir = Path(config["state_dir"])
        self.state = self.dir / "state.json"
        self.active = self.dir / "active.json"

    @contextlib.contextmanager
    def locked(self):
        self.dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        with open(self.dir / "lock", "w") as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except OSError:
                raise WatchError("another watcher holds the lock") from None
            yield

    def armed(self, config, now):
        grant = read_json(self.active, {})
        return grant.get("coordinator") == config["coordinator"] and now < grant.get("until", 0)


def live_tick(config, client, now):
    """One armed pass. Returns False when the watcher is not, or no longer, armed."""
    store = Store(config)
    with store.locked():
        if not store.armed(config, now):
            return False
        state = read_json(store.state, {})
        if Watcher(config, state, client, now, lambda: write_private(store.state, state)).tick():
            return True
        store.active.unlink(missing_ok=True)
        print("coordinator is closed; watcher disarmed")
        return False


def plist(config_path, config):
    args = [sys.executable, str(Path(__file__).resolve()), "--config", str(Path(config_path).resolve()), "tick"]
    log = str(Path(config["state_dir"]) / "watch.log")
    name = "local.q-watch." + config["coordinator"]
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "HOME": os.path.expanduser("~")}
    env.update({k: os.environ[k] for k in ("Q_DAEMON_FILE", "Q_STATE_DIR", "XDG_STATE_HOME") if os.environ.get(k)})
    return "\n".join([
        '<?xml version="1.0" encoding="UTF-8"?>',
        '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">',
        '<plist version="1.0"><dict>',
        "<key>Label</key><string>%s</string>" % escape(name),
        "<key>ProgramArguments</key><array>%s</array>" % "".join("<string>%s</string>" % escape(a) for a in args),
        "<key>EnvironmentVariables</key><dict>%s</dict>" % "".join(
            "<key>%s</key><string>%s</string>" % (k, escape(v)) for k, v in env.items()),
        "<key>StartInterval</key><integer>%d</integer>" % config["poll_seconds"],
        "<key>RunAtLoad</key><true/>",
        "<key>StandardOutPath</key><string>%s</string>" % escape(log),
        "<key>StandardErrorPath</key><string>%s</string>" % escape(log),
        "</dict></plist>",
    ])


def edit_scope(path, mission, recover, remove):
    raw = json.loads(Path(path).read_text())
    for key, wanted in (("missions", True), ("recover", recover)):
        listed = [i for i in raw.get(key, []) if i != mission]
        raw[key] = listed if remove or not wanted else listed + [mission]
    fd, tmp = tempfile.mkstemp(dir=str(Path(path).resolve().parent), prefix=".tmp-")
    with os.fdopen(fd, "w") as out:
        json.dump(raw, out)
    try:
        load_config(tmp)
    finally:
        os.unlink(tmp)
    write_private(path, raw)


def record_limit(config, client, mission, text, tz_name, now):
    """Attach a reset a person read on screen to the mission's current failed turn."""
    if mission not in config["recover"]:
        raise WatchError("that mission is not in recover")
    resets = parse_reset(text, tz_name)
    if resets - now > MAX_WINDOW or now - resets > config["max_reset_age_seconds"]:
        raise WatchError("that reset is too far from now to be a current usage window")
    m = next((x for x in client.missions() if x.get("id") == mission), None)
    if m is None or not failed(m):
        raise WatchError("that mission's current turn has not failed")
    if badges(m).get("api", "").lower() in BILLING | AUTH:
        raise WatchError("q reports a billing or sign-in failure, not a usage window")
    if resets <= (stamp(m.get("statusChangedAt")) or 0):
        raise WatchError("that reset is earlier than the failure")
    store = Store(config)
    with store.locked():
        state = read_json(store.state, {})
        kept = [e for e in state.get("evidence", []) if e.get("for") != fingerprint(m)]
        state["evidence"] = kept + [{"tool": tool_of(m), "resets": resets, "seen": now, "for": fingerprint(m)}]
        write_private(store.state, state)
    return resets


def main(argv=None, client=None, clock=time.time, sleep=time.sleep):
    parser = argparse.ArgumentParser(description="Watch q missions for one coordinator. Dry run by default.")
    parser.add_argument("--config", required=True)
    sub = parser.add_subparsers(dest="command")
    sub.add_parser("check", help="show what one pass would do; sends and saves nothing (default)")
    arm = sub.add_parser("activate", help="allow live passes for this coordinator until the time runs out")
    arm.add_argument("--coordinator", required=True, help="must match the config")
    arm.add_argument("--hours", type=int, default=72, help="1 to 336")
    sub.add_parser("deactivate", help="stop live passes now")
    sub.add_parser("tick", help="one live pass; does nothing unless activated")
    sub.add_parser("run", help="live passes in the foreground until deactivated")
    sub.add_parser("status", help="show activation, recoveries and undelivered signals")
    sub.add_parser("plist", help="print a launchd job that runs tick")
    allow = sub.add_parser("allow", help="add a mission to the scope")
    allow.add_argument("mission")
    allow.add_argument("--recover", action="store_true", help="also permit automatic resume")
    sub.add_parser("disallow", help="remove a mission from the scope").add_argument("mission")
    record = sub.add_parser("record-limit", help="record a reset time a person saw on screen")
    record.add_argument("mission")
    record.add_argument("--resets-at", required=True)
    record.add_argument("--tz")
    args = parser.parse_args(argv)

    try:
        config = load_config(args.config)
        client = client or QClient(config["q_bin"])
        store = Store(config)
        if args.command in (None, "check"):
            state = copy.deepcopy(read_json(store.state, {}))
            print("DRY RUN: nothing is sent or saved")
            def simulated(text):
                print("[dry run] " + text)
            Watcher(config, state, DryRun(client, simulated), clock(), log=simulated).tick()
        elif args.command == "activate":
            if args.coordinator != config["coordinator"]:
                raise WatchError("--coordinator does not match the config")
            if not 1 <= args.hours <= 336:
                raise WatchError("--hours must be between 1 and 336")
            with store.locked():
                until = clock() + timedelta(hours=args.hours).total_seconds()
                write_private(store.active, {"coordinator": config["coordinator"], "until": until})
            print("armed until %s for %d mission(s), %d with automatic resume"
                  % (utc(until), len(config["missions"]), len(config["recover"])))
        elif args.command == "deactivate":
            store.active.unlink(missing_ok=True)
            print("disarmed")
        elif args.command == "tick":
            if not live_tick(config, client, clock()):
                print("not armed; nothing done")
        elif args.command == "run":
            while True:
                try:
                    if not live_tick(load_config(args.config), client, clock()):
                        print("not armed; stopping")
                        break
                except WatchError as error:
                    print("error: %s" % error, flush=True)
                sleep(config["poll_seconds"])
        elif args.command == "status":
            state = read_json(store.state, {})
            grant = read_json(store.active, {})
            until = grant.get("until") if grant.get("coordinator") == config["coordinator"] else None
            print(json.dumps({
                "armed": store.armed(config, clock()),
                "armed_until": utc(until) if until else None,
                "coordinator_recovery": config["coordinator"] in config["recover"],
                "last_check": utc(state["checked"]) if state.get("checked") else None,
                "recoveries": {k: {f: v.get(f) for f in ("phase", "tries", "why")} | {"next": utc(v["next"])}
                               for k, v in state.get("incidents", {}).items()},
                "undelivered": [[i["mission"], i["kind"]] for i in state.get("pending", {}).values()],
            }, indent=1))
        elif args.command == "plist":
            print(plist(args.config, config))
        elif args.command in ("allow", "disallow"):
            edit_scope(args.config, args.mission, getattr(args, "recover", False), args.command == "disallow")
            print("scope updated")
        elif args.command == "record-limit":
            print("reset recorded as %s" % utc(
                record_limit(config, client, args.mission, args.resets_at, args.tz, clock())))
    except WatchError as error:
        print("error: %s" % error, file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main())
