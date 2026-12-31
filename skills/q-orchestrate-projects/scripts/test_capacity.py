"""Offline preflight tests with synthetic limits and a stub Codex executable."""
import json
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

import capacity as c

NOW = 1800000000


def sample(short, week):
    return {k: {"used_percentage": v, "resets_at": NOW + 3600}
            for k, v in zip(c.WINDOWS, (short, week))}


class Capacity(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.samples = {"codex": sample(10, 80), "claude": sample(40, 50)}

    def test_rank_by_tightest_window(self):
        self.assertEqual(c.advise(self.samples, [], NOW)["recommendation"], "claude")
        self.samples["claude"] = sample(90, 10)
        self.assertEqual(c.advise(self.samples, [], NOW)["recommendation"], "codex")
        self.samples["claude"] = sample(80, 10)
        self.assertEqual(c.advise(self.samples, [], NOW)["reason"], "tie")

    def test_daemon_precedence_and_both_blocked(self):
        live = [{"tool": "claude", "resetsAt": c.utc(NOW + 600)}]
        self.assertEqual(c.advise(self.samples, live, NOW)["recommendation"], "codex")
        self.samples["codex"] = sample(100, 0)
        self.assertEqual(c.advise(self.samples, live, NOW)["reason"], "wait")
        self.assertEqual(c.advise(self.samples, live, NOW + 700)["recommendation"], "claude")

    def test_no_fabricated_winner(self):
        self.assertIsNone(c.advise(self.samples, None, NOW)["recommendation"])
        del self.samples["claude"]["seven_day"]
        self.assertIsNone(c.advise(self.samples, [], NOW)["recommendation"])
        self.samples["claude"] = {}
        self.assertIsNone(c.advise(self.samples, [], NOW)["recommendation"])

    def test_status_line_allowlist_and_age(self):
        path = self.root / "state" / "test.json"
        raw = sample(25, 75)
        raw["five_hour"]["extra"] = "secret"
        c.record_claude({"cwd": "secret", "rate_limits": raw}, path, NOW)
        self.assertNotIn("secret", path.read_text())
        self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        self.assertEqual(c.read_claude(path, NOW), sample(25, 75))
        for t in (NOW - 1, NOW + c.MAX_AGE + 1):
            self.assertFalse(c.read_claude(path, t))
        c.record_claude({}, path, NOW)
        self.assertFalse(c.read_claude(path, NOW))

    def test_invalid_and_expired(self):
        for v in (True, -10, 101, "100", None, float("nan")):
            self.assertFalse(c.windows(sample(v, v), NOW))
        self.assertFalse(c.windows(sample(0, 10), NOW + 3600))

    def test_codex_protocol(self):
        exe = self.root / "codex"
        exe.write_text(f"""#!{sys.executable}
import json, sys
assert sys.argv[1:] == ['app-server']
for method in ('initialize', 'initialized', 'account/rateLimits/read'):
    q = json.loads(input())
    assert q['method'] == method
    if method == 'initialize':
        print(json.dumps(dict(id=q['id'], result={{}})), flush=True)
short = dict(windowDurationMins=300, usedPercent=25, resetsAt={NOW + 3600})
week = dict(windowDurationMins=10080, usedPercent=75, resetsAt={NOW + 3600})
print(json.dumps(dict(method='ignored')))
print(json.dumps(dict(id=q['id'], result=dict(rateLimits=dict(primary=short, secondary=week)))), flush=True)
""")
        exe.chmod(0o700)
        with patch.dict(os.environ, PATH=str(self.root)):
            self.assertEqual(c.windows(c.codex_limits(), NOW, codex=True), sample(25, 75))


if __name__ == "__main__":
    unittest.main()
