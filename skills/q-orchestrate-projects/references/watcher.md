# Watcher

`scripts/q_watch.py` runs one pass at a time with no LLM involved. It needs Python 3.9+ and no packages.

Contents: [Set up](#set-up) · [Schedule](#schedule) · [Shut down](#shut-down) · [Delivery](#delivery) · [Usage recovery](#usage-recovery) · [Settings](#settings) · [q behavior it relies on](#q-behavior-it-relies-on) · [Limitations](#limitations)

## Set up

Put the config and state in the coordinator's mission directory, not in a repository:

```json
{
  "label": "PROJECT",
  "coordinator": "ms_coordinator",
  "operation": "op_project",
  "missions": ["ms_worker1", "ms_worker2"],
  "recover": ["ms_worker1", "ms_coordinator"],
  "state_dir": "/absolute/path/to/watch-state",
  "q_bin": "/absolute/path/to/q"
}
```

- `label` must match the `<LABEL>` in worker briefs. Worker notices count only with the exact title, the coordinator as target, and a listed mission as source.
- `missions` is the whole scope. Nothing else is watched. `operation`, if set, must also match.
- `recover` lists who may be resumed automatically. Include the coordinator so it can recover too. Leave it empty for signals only.

```bash
W=/path/to/skill/scripts/q_watch.py; C=/path/to/config.json
python3 "$W" --config "$C"                                    # dry run: sends and saves nothing
python3 "$W" --config "$C" activate --coordinator <your-id> --hours 72
python3 "$W" --config "$C" allow <mission-id> [--recover]     # as each mission is created
python3 "$W" --config "$C" disallow <mission-id>
python3 "$W" --config "$C" status
```

`tick` does nothing unless activated. Activation expires in at most 336 hours and ends when the coordinator is closed. Check `armed_until`, `coordinator_recovery` and `last_check` after scheduling and at handoff. If the deadline falls before the expected reset plus the verification interval, renew within the user’s authorization. Include the coordinator directly in the config’s `recover` list. The `allow` command is for workers only.

## Schedule

The schedule must not depend on an agent, or a usage limit stops the recovery too.

```bash
python3 "$W" --config "$C" plist > ~/Library/LaunchAgents/local.q-watch.<coordinator-id>.plist
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.q-watch.<coordinator-id>.plist
```

Elsewhere, run `tick` from cron each minute with `HOME` and a `PATH` that finds q and tmux, or leave `run` going in a terminal. State survives restarts. A sleeping machine checks when it wakes.

Installing a scheduled job is a change to the user's machine. Make sure they have agreed to it.

## Shut down

```bash
python3 "$W" --config "$C" deactivate
launchctl bootout gui/$(id -u)/local.q-watch.<coordinator-id>
rm ~/Library/LaunchAgents/local.q-watch.<coordinator-id>.plist
```

A pass already running when you deactivate still finishes.

## Delivery

Messages are fixed text plus mission IDs and a reason from a fixed list. Mission text is tested for a question or hashed, never forwarded, logged, or obeyed.

- **Safe moments only.** The coordinator is messaged only when its turn has provably ended. While it is busy or in a dialog, signals are held; after `defer_seconds` each also goes on the board once.
- **One event, one signal.** A worker's notice and the debrief that follows it count once. Signals that resolve before delivery are dropped.
- **Bounded failure.** After `max_delivery_attempts` failed sends, the signal goes to the board and is not sent again.
- **Confirmed wakeups.** If the coordinator shows no activity within `wake_confirm_seconds` of a delivered message, the signal goes on the board.
- `approval`, `billing`, `auth`, `usage-limit` and `recovery-stopped` always go on the board too.
- A crash between sending and saving can repeat a signal once. Recovery attempts are saved before sending instead, so they are never undercounted.

## Usage recovery

A mission is resumed only when all of this holds:

1. Its **current turn** failed: awaiting, an `api` badge, and a live failure reason.
2. q recorded a structured usage window for that agent that was already exhausted when the turn failed. A limit first seen later proves nothing.
3. The reset plus `reset_margin_seconds` has passed.
4. At that moment, a new read shows the same failed turn, no limit still in force for that agent, no approval, plan or close pending, a live session, and this machine as the runner.

One mission is resumed per pass. Success means **new token use**. A mission that hits a new confirmed window waits for that one on the same attempt budget. It stops and raises `recovery-stopped` when attempts run out, it fails again without a new window, it makes no progress, limits cannot be read for `unknown_hold_seconds`, or the reset is older than `max_reset_age_seconds`.

Never resumed automatically:

| Case | Why |
|---|---|
| Billing, credits, sign-in | Time does not fix it |
| Codex `system error` or Claude `rate_limit` with no recorded window | Could be anything |
| Approval prompts, including when an approval *reviewer* hits its own limit | A message could accept the prompt, and the mission has not failed |

If the watcher was not running before the reset, it has no evidence, because q forgets a limit once its window reopens. If you or the user can **see** the reset time on that session's screen, record it with its zone:

```bash
python3 "$W" --config "$C" record-limit <mission-id> \
  --resets-at "Jan 5th, 2027 2:58 AM" --tz America/Chicago
```

This applies to that failed turn only, and every check at the reset still runs. Repeated clock times at a daylight-saving change resolve to the later one.

## Settings

Any of these can be set in the config, as whole numbers:

| Setting | Default | |
|---|---|---|
| `poll_seconds` | 60 | Schedule interval |
| `idle_quiet_seconds` / `busy_quiet_seconds` | 180 / 1200 | Silence before `quiet`, for an idle agent and for one working or running background jobs |
| `defer_seconds` | 900 | Hold before a board fallback |
| `max_delivery_attempts` | 4 | |
| `wake_confirm_seconds` | 600 | |
| `classify_grace_seconds` | 180 | Wait for q to record a limit before calling a failure unexplained |
| `reset_margin_seconds` | 120 | |
| `settle_seconds` / `verify_seconds` | 120 / 900 | When to start and stop judging a resume |
| `max_recovery_attempts` / `retry_backoff_seconds` | 3 / 300 | Backoff doubles |
| `unknown_hold_seconds` / `max_reset_age_seconds` | 7200 / 172800 | |

## q behavior it relies on

Checked against q v0.12.10. Check again after a major q upgrade.

- `q mission move <id> active --message TEXT` delivers to the mission's live session even if it is already active, by the same path as the daemon's message endpoint. If the session has died, q starts a replacement that resumes the conversation, so the watcher skips dead sessions.
- Delivery pastes the text and presses Enter. q checks that an agent is running, not that a dialog is closed.
- Codex usage limits appear on the card only as `Codex system error`. The reset time is in the daemon's `/v1/state`, not the CLI, so the watcher uses `Q_DAEMON_FILE` when exported and reads q's owner-only `daemon.json` for one loopback request and keeps only the limits and host ID.
- For Claude, q learns of a limit only when a request is refused.

## Limitations

- q cannot tell the watcher about a limit that did not leave a failed turn. If an agent stops at a limit and q shows an ordinary debrief, the signal is `ready`; catch it in review.
- A message can still collide with a dialog that opens in the instant between the check and the paste.
- Questions are recognized from q's shortened last message. One that is missed shows up as `quiet`.
- If q is down, nothing can be sent or posted. Check `status` and `watch.log` in `state_dir`.
- Run it on one machine. With paired machines, use the one that runs the missions.
- A long first response can pass `verify_seconds` and raise `recovery-stopped` while still working. It clears once tokens are recorded.

Run `python3 scripts/test_q_watch.py` after any change to the watcher. The tests are offline.
