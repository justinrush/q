---
name: q-queue-missions
description: Draft follow-up q missions, check Claude and Codex usage before choosing agents, and queue independent work for automatic launch when authorized. Use q-orchestrate-projects for ongoing supervision.
---

# Queue q Missions

Create self-contained briefs for agreed work. Default to the briefing lane. Use `--queue` only when the user authorized automatic starts, including standing authority to manage the project. Leave dependent work unqueued until prerequisites land. A request to draft missions alone does not authorize starting or closing them.

## Step 1: Find the q binary

An agent's `PATH` is its vendor's to set, and q is often not on it even though
q started this session. Prefer the path q exported:

```bash
Q="${Q_BIN:-q}"
"$Q" mission list
```

If that fails, **stop and ask.** Do not go looking for q elsewhere. If it
succeeds, use `"$Q"` for every call below — re-check it each time rather than
assuming a bare `q` works.

## Step 2: Write the briefs

One mission per unit of work. Each `--prompt` is the **whole** brief, because
the mission that runs it will start with nothing but this text, in a fresh
session, in a fresh worktree, with no memory of this conversation.

A good brief says:

- **What to build and where.** Name the files, packages, or services.
- **Why it matters.** The goal it serves, not just the change.
- **What "done" looks like.** The tests that must pass, the behaviour to verify.
- **What is out of scope.** The neighbouring work someone will otherwise fold in.
- **What you already know that is not in the code.** Findings, dead ends, a
  constraint discovered while working. This is the highest-value part and the
  one most likely to be lost.

Write it for a competent engineer with no other context. Do not write "see
above", do not refer to this session, and do not assume the reader knows the
conventions of a codebase they have never opened — name them if they matter.

## Step 3: Check capacity before each mission

Run the sibling orchestration skill's helper before each `mission add` and again before launching a deferred wave. Resolve the path relative to this skill's directory.

```bash
python3 -B ../q-orchestrate-projects/scripts/capacity.py
"$Q" models
```

Follow [the dispatch rules](../q-orchestrate-projects/references/capacity.md). When both tools are permitted, choose the recommendation with the most remaining capacity. Respect explicit pins, requested ratios and private-data restrictions. Avoid known exhausted providers. When both are exhausted, defer launch. Missing readings or a missing helper mean unknown capacity. Use the existing preference and disclose the gap.

If switching tools, set `--tool`, `--model` and `--effort` together using compatible values from q. The examples below assume inheritance is appropriate.

## Create them in order

`q mission add --from` copies the current mission's operation, agent, model,
effort, extra repos, and base branches. Inside a mission the flag can be left
off entirely, because it defaults to `$Q_MISSION_ID`.

```bash
"$Q" mission add "#1 add the retry budget" --prompt "$(cat <<'EOF'
<the full brief>
EOF
)"
```

Use numbered titles to show dependency waves when useful. The
board orders by creation, so the numbers are a readable map of the sequence.

**Repeat a number when work can run in parallel.** Two missions both titled
`#2` means those two may run at the same time. Distinct numbers mean a
dependency: `#3` should not start until `#2` is done. Use a second digit to
extend past nine (`#10`, `#11`).

Always pass the full brief. `--prompt` is required.

Run them in order, one command at a time, so a failure stops the run rather
than leaving a gap:

```bash
"$Q" mission add "#1 first thing" --prompt '...'
"$Q" mission add "#2 second thing" --prompt '...'
"$Q" mission add "#2 parallel thing" --prompt '...'
"$Q" mission add "#3 after second" --prompt '...'
```

Each command prints a mission id. Keep them; you report them at the end.

## Step 4: Adjust what is inherited

Inheritance is a default, not an override: anything you pass wins over the
current mission.

Pass a flag when a queued mission should **not** look like this one:

| | |
|---|---|
| `--tool claude\|codex\|agy\|opencode` | run on a different agent |
| `--model <name>` / `--effort <name>` | run a different model; see `q models` |
| `--repo <name>=<path>` | a **different** set of repos |
| `--base <repo>=<branch>` | worktrees on different base branches |
| `--operation <id>` | belongs to a different operation |

`--repo` and `--base` **replace** the inherited list rather than adding to it.
Naming one repo narrows the mission to that repo alone, which is rarely what
someone means by "also add a repo" — so pass the full set if you mean to widen
it.

`--plan` is never inherited, and there is no reason to pass it here: the human
decides that at launch.

## Step 4a: Only if asked, let q start them

`--queue` marks a mission for q to start by itself once a slot is free, instead
of waiting for the human. Do not pass it unless the human asked for missions
that start on their own.

```bash
"$Q" mission add "#1 add the retry budget" --queue --prompt '...'
```

q starts queued missions in board order, a few at a time, and **knows nothing
about the numbers in their titles.** A queued `#2` does not wait for `#1` to be
finished, reviewed, or merged; it starts as soon as there is room, from the
same base branch `#1` started from. So:

- Pass `--queue` only to missions that can run **without each other's work**.
- Leave a mission that builds on another's unmerged changes **unqueued**, and
  say in the report that it is waiting on the human.

When two machines are paired, q also decides which one runs a queued mission:
the one the human is at while it is awake, the always-on one otherwise. Leave
that to q. Pass `--on remote` or `--on local` only if the human named a
machine.

## Step 5: Report

Report the queue, including agent choices and any capacity gaps.

- The titles in order, showing the numbers and which share one.
- The mission id for each.
- Anything you had to assume, and anything you deliberately left out.
- If you passed `--queue`: which missions will start on their own, and which
  you left for the human because they depend on another's work.

For ongoing supervision continue with the orchestration skill.

## Troubleshooting

**`unknown mission`** — the id in `$Q_MISSION_ID` is not one q knows. Report
it; do not create missions with a guessed `--operation`.

**`an operation is required`** — you are outside a mission and passed neither
`--from` nor `--operation`. Ask which operation to use.

**`q: command not found`** — `$Q_BIN` is not set and q is not on `PATH`. Stop
and ask.
