# q

[![CI](https://github.com/justinrush/q/actions/workflows/ci.yml/badge.svg)](https://github.com/justinrush/q/actions/workflows/ci.yml)
[![Release](https://github.com/justinrush/q/actions/workflows/release.yml/badge.svg)](https://github.com/justinrush/q/actions/workflows/release.yml)

[Install](#install) · [Using it](#using-it) · [Two machines](#two-machines) · [Configuration](#configuration) · [Contributing](#contributing)

`q` is a terminal UI for running coding agents across several git repos at once.

Q runs the mission board. An **operation** is an area of investigation: a high-level
summary plus the repos it spans. A **mission** is one unit of agent work inside an
operation. It inherits the operation's repos and can add repos needed only for that
mission. q gives each mission its own git worktree per repo, starts `claude`, `codex`,
`agy`, `opencode`, or `copilot` in a detached tmux session, and shows every mission on a board
that updates itself as the agents work.

```
q  Board   Operations

 BRIEFING 1                            ACTIVE 0    AWAITING ORDERS 1                      DEBRIEF 1                  CLOSED 1
 ╭──────────────────────────────────╮  —           ╭───────────────────────────────────╮  ╭───────────────────────╮   old-cleanup
 │ ◐ discussions-endpoint           │              │ ⏸ Bash(rm -rf build)              │  │ ○ terraform-wiring    │   z to expand
 │ Add the endpoint.                │              │ Audit the pipeline.               │  │ Wired the module.     │
 │ ◆ claude · opus · plan · 2r · 4m │              │ ◇ codex · gpt-5.4-mini · 3r · 22m │  │ ◆ claude · haiku · 1r │
 ╰──────────────────────────────────╯              ╰───────────────────────────────────╯  ╰───────────────────────╯
 nebula-migration                                  discussions-api                        discussions-api
```

Each card carries a bar in its operation's color, so a glance tells you which
investigation it belongs to.

## Why it exists

Running several agents at once across a multi-repo codebase creates two problems this
solves.

**You lose track of who needs you.** An agent that stops to ask a question looks exactly
like one that is thinking. q watches the agents' own hooks and moves cards to *awaiting
orders* the moment one blocks, and to *debrief* when one finishes.

**Concurrent agents fight over branches.** A checkout can only be on one branch, so two
missions touching the same repo collide. q gives every mission its own worktree per repo,
branched from a freshly fetched default branch. Your own checkouts are never modified.

A mission that is about work already in progress can name a different starting point per
repo, so its worktree contains the branch you want to read. See [Base branches](#base-branches).

## What q can do

- Run independent missions in isolated worktrees, with live agent status and messages.
- Queue briefed missions and launch them as active slots become free.
- Create follow-up missions that inherit the parent mission's agent and repositories.
- Have a second agent review a mission's changes and the decisions behind them.
- Pair two machines over SSH, mirror worktrees, and move agent execution between hosts.
- Discover models from installed agents and estimate Claude/Codex usage costs.

## Requirements

- **git** and **tmux** (git 2.40+ for merging paired-machine work)
- **[claude](https://claude.com/claude-code)** or **[codex](https://developers.openai.com/codex/cli)** or **[agy](https://antigravity.google/docs/cli/getting-started/)** or **[opencode](https://opencode.ai)** or **GitHub Copilot CLI** — at least one
- **Go 1.26+** when building from source
- macOS or Linux. Desktop windows on macOS use [Ghostty](https://ghostty.org) 1.3+;
  remote shells use the current terminal. For other desktop windows, name your own
  terminal command, or let q print the `tmux attach` line for you. See
  [Configuration](#configuration).

## Install

Download a macOS or Linux archive for your architecture (`arm64` or `amd64`) from
[Releases](https://github.com/justinrush/q/releases). Each archive contains `q`, the
README, and the license; `checksums.txt` lists SHA-256 hashes. Extract it, place `q`
on your PATH (for example, in `~/.local/bin`), and run `q --version`.
The binaries include their release version and commit. Agent CLIs, git, and tmux
are installed separately.

To build from source instead:

```sh
git clone https://github.com/justinrush/q
cd q
./install.sh                      # builds and installs to ~/.local/bin/q
./install.sh --prefix /usr/local  # or somewhere else
```

Then:

```sh
q doctor        # check git, tmux, an agent, and your editor are all reachable
q config init   # optional: write ~/.q-config.json with the current effective values
q               # open the board
```

After upgrading, run `q daemon restart` so the daemon uses the new binary.

`q doctor` is worth running first. It reports the resolved path and version of every
external tool, where state lives, and what your configuration actually resolved to.

## Using it

Press `?` for the full keymap. The essentials:

| key | action |
|---|---|
| `tab` | switch between Board and Operations |
| `a` (Operations) | add an operation: a summary plus the repos it spans, named by fragment |
| `n` (Board) | new mission, optionally with a model, effort, and additional repos; `ctrl+g` sets base branches, `ctrl+s` saves, `ctrl+r` launches |
| `H` / `L` | move a card between lanes. Out of briefing launches the agent |
| `enter` | open a debrief: attaches to the live agent (and, with `featureFlags.debriefPanes`, opens an editor pane per changed repo) |
| `l` | open the selected card’s full launch error; scroll with `j`/`k` or Page Up/Down, `c` copies the full log, `t` queues a troubleshooting mission with the source brief and diagnostics, close with `esc` |
| `←` / `→` | focus the previous/next lane |
| `m` | send a message to a running agent |
| `r` | have another agent review the selected mission; pick the agent, model, and effort |
| `a` (Board) | queue a briefed mission so q starts it when a slot is free; press again to unqueue |
| `t` | take a mission from the paired host and run its agent here |
| `T` | take a mission and start a fresh agent for it here, discarding its conversation (asks first) |
| `d` | delete a mission and reclaim its worktrees |
| `/` | filter the board to one operation |
| `v` | draw lanes as rows instead of columns, for a narrow window. In rows, `↑`/`↓` (`k`/`j`) change lane, `←`/`→` (`h`) change card, `K`/`J` move a card between lanes, and `H`/`L` reorder it. Set the starting layout with `tui.lanes` |

Log copying uses the native clipboard on a local Mac and tmux’s `load-buffer -w` over SSH inside tmux. Elsewhere it sends OSC 52 to the viewing terminal. Remote copying requires terminal clipboard support; tmux supports `set-clipboard external` or `on`. Troubleshooting missions inherit the source operation, agent, model, effort, extra repos, and base branches.

Mouse is supported out of the box:
- **Click** a mission card to shift focus to it. Click a lane header or lane column to focus that lane.
- **Double-click** a card to open its debrief session.
- **Click tabs** (`Board` / `Operations`) in the header to switch views.
- **Scroll wheel** steps through cards in the hovered lane.

Everything is also scriptable, which is the quickest way to see what the board is doing:

```sh
op=$(q operation add "Discussions API" --summary "…" --repo ~/dev/weave --repo ~/dev/azure-tf)
q mission add discussions-endpoint --operation "$op" --prompt "Add the endpoint." --plan
q mission add tidy-imports --operation "$op" --prompt "Tidy them." --model haiku
q mission add review-login --operation "$op" --prompt "Review it." --base weave=feat/login
q models                       # what each agent offers, and the default a mission gets
q mission move ms_… active     # launches the agent
q mission queue ms_… ms_…      # or let q launch them as slots free up
q mission review ms_… --tool codex --effort high   # a second agent reviews the work
q mission list                 # the board, as text
q open ms_…                    # open the debrief session
q mission rm ms_… --dry-run    # what deleting would discard
```

### Queuing follow-up work

A mission that designs the next piece of work is usually the one best placed to
queue it, because it already holds the context. `q mission add --from` copies
another mission's operation, agent, model, effort, repositories, and base
branches, so a follow-up can be written without restating any of it:

```sh
parent=$Q_MISSION_ID   # the mission q launched this agent into
q mission add ship-it --from "$parent" --prompt "…"
```

`--from` defaults to `$Q_MISSION_ID`, which q exports into every agent's
session, so inside a mission the flag can be left off entirely. `Q_BIN` is
exported alongside it for the same reason: an agent's own `PATH` is the vendor's
to set, and q is often not on it, so use `"$Q_BIN"` if `q` is not found.

Inheritance is a default, not an override. Anything passed on the command line
wins, and a `--repo` or `--base` you name replaces the parent's list outright
rather than adding to it — so naming one repo narrows the mission's worktrees
instead of quietly widening them.

`--plan` is the exception, with `--plan-tool`, `--plan-model`, and `--plan-effort`: none is inherited.
Whether a mission stops for approval is the launcher's decision, not the parent brief's.

Created missions land in briefing either way. Nothing runs until a mission is
moved to active, or queued.

### Optional agent skills

Install [q-queue-missions](skills/q-queue-missions/SKILL.md) and [q-orchestrate-projects](skills/q-orchestrate-projects/SKILL.md) together from a trusted checkout. The first drafts missions and selects eligible agents. The second coordinates dependencies, wakes the coordinator and can resume explicitly authorized sessions after confirmed usage resets.

For Codex, run from the checkout root. These links follow changes in this checkout. Existing skills are left alone.

```sh
dest="${CODEX_HOME:-$HOME/.codex}/skills"
mkdir -p "$dest"
for skill in q-queue-missions q-orchestrate-projects; do
  if [ ! -e "$dest/$skill" ] && [ ! -L "$dest/$skill" ]; then
    ln -s "$PWD/skills/$skill" "$dest/$skill"
  else
    echo "Already installed, compare before updating: $dest/$skill"
  fi
done
```

Restart the agent to discover the skills. The helpers need Python 3.9+ on macOS or Linux. See [capacity and optional Claude setup](skills/q-orchestrate-projects/references/capacity.md) and [watcher setup](skills/q-orchestrate-projects/references/watcher.md). Installing the skills does not start a watcher or change q's scheduler. Run the offline tests with `python3 -m unittest discover -s skills/q-orchestrate-projects/scripts`.

### Letting q start missions

A briefed mission waits for you by default. Queue it and the daemon starts it
instead:

```sh
q mission add tidy-imports --operation "$op" --prompt "Tidy them." --queue
q mission queue ms_… ms_…      # queue missions that already exist
q mission unqueue ms_…
```

Queued missions start in board order, at most `queue.maxConcurrent` at a time.
A slot is held only while a mission is in the active lane: one that stops to
ask a question or finishes its turn frees it, so a queue keeps moving with
nobody there to answer.

A queued mission is started once. If the launch fails, the card goes back to
briefing with the reason and is no longer queued, rather than being retried
every few seconds.

Queueing says nothing about order between missions beyond their position on
the board. Two missions where the second builds on the first's unmerged work
should not both be queued.

### Reviewing a mission

A finished mission leaves a diff and a closing message. What it does not leave
is an account of what the agent decided along the way, and the agent's own
summary is the least independent place to look for one. Press `r` on a card,
or run `q mission review`, to have a different agent read the work and report:

```sh
q mission review ms_… --tool codex --model gpt-5.4 --effort high
q mission review ms_… --tool claude --focus "Is the migration reversible?"
```

The review is a mission of its own, queued on the board as `Review <name>`, so
it is watched, messaged, opened, and costed like any other. It differs in what
it is given:

- **No worktrees of its own.** It reads the reviewed mission's worktrees where
  they are, so uncommitted changes are part of what it sees.
- **The first agent's transcript.** q copies that agent's conversation log into
  the review's `.q/` directory. That is where the reviewer finds what was
  considered and rejected, what was tried and failed, and what the agent was
  told part-way through.
- **A brief q writes.** It names the operation, quotes the original brief, lists
  each worktree with the commands that show its changes, and asks for a report
  covering what changed, the decisions and trade-offs, departures from the
  brief, risks and defects, claims the first agent made that could not be
  confirmed, and questions for you. `--focus`, or the form's focus field, adds
  what you want looked at in particular.

The report is the reviewer's closing message, and is also written to
`.q/review.md` in the review's mission directory. The first line of the closing
message is a one-sentence verdict, which is what the card shows.

A review can be requested for any launched mission that has not been closed,
including one still running. A mission can be reviewed more than once, by
different agents. A review cannot itself be reviewed.

The reviewer is told not to edit, commit, or push in the worktrees it reads,
but that is an instruction rather than a sandbox: q leaves each agent's own
approval and sandbox settings alone. Closing a review removes only its own
directory. Closing the reviewed mission while a review is still running takes
the worktrees away from under it.

Set `review` in the [configuration](#configuration) to stop choosing the
reviewer each time.

### Merge requests

The **MRs** tab (`M`) is a board of the open GitLab merge requests you wrote or
were asked to review, across every instance in `gitlab.instances`. Press `a` on
it to add an instance. That writes the config and restarts the daemon.

| lane | what is in it |
|---|---|
| DEV: Draft | your MRs that are drafts |
| DEV: Waiting | your MRs with no action due from you, such as MRs awaiting review. A card says `no reviewer` when nobody is assigned |
| DEV: Waiting on me | your MRs that need a reply or changes, or that GitLab reports as fully approved and mergeable |
| PQA: Waiting on me | MRs you review and have yet to approve, with either no unresolved thread you have commented in or one where the author or an assignee other than you commented last. Threads you never wrote in, such as a bot's findings, are ignored |
| PQA: Waiting on Dev | MRs you approved, or MRs with unresolved threads you have commented in where none ends with a comment from the author or an assignee other than you |

Drafts by other people are left off. The DEV lanes use GitLab's review state
to detect requests for changes when the server reports them. Cards move
between lanes and drop off when merged or
closed on their own, because the daemon polls each instance on its own
interval, five minutes unless `refresh` says otherwise. Each lane lists the most
recently updated MR first, and each repo gets its own stripe color.

| key | does |
|---|---|
| `o` / `enter` / double-click | open the MR in the browser |
| `n` | start a mission on it: pick an operation, then a [prompt template](#prompt-templates) (or blank), and the form opens titled `!<number> <repo>` with the MR's repo added if the operation lacks it and checked out on the MR's own source branch, so pushing updates the MR. q never deletes a branch it checked out this way. MRs from forks branch from the target instead |
| `c` | close the MR, after asking |
| `d` | mark it draft, after asking |
| `r` | refresh now |
| `i` | refresh stats: last, average, p50, p95, and max duration over the last fifty refreshes, failures, and the last error |
| `z` | collapse the focused lane to a narrow strip, giving its width to the others; `z` again expands it. Card actions do nothing on a collapsed lane |
| `/` | type to find a repo on the board, then select with Enter. Esc cancels the picker or clears the active filter from the board |

The line above the lanes shows each instance's interval, last refresh time, and
p95, so you can see whether to tighten or loosen `refresh`. q reads GitLab's
GraphQL API directly. The token comes from `tokenEnv` when it is set, otherwise
from glab (`glab auth login --hostname <host>`), so none is stored in q's config.

### Prompt templates

The **Templates** tab (`P`) holds named starting points for a mission: a
prompt, and optionally repos the mission adds to its operation's. Press `a` to
add a template, `e` or `enter` to edit, and `d` to delete; in the editor
`tab` switches fields, `enter` adds a newline in the prompt and completes a path
in the repos (as in the operation form), and `ctrl+s` saves. Templates are
written to `templates` in the config file.

A template may also name the agent, model, and effort a mission started from it
runs on (`tool`, `model`, `effort`). Choosing the template on the new-mission
form switches the form to them, where they can still be changed, and a
[watch](#watches) uses them as they are. Leave `tool` empty for the configured
default agent; a model or effort needs an agent to belong to. In the editor
these are chosen like the new-mission form's: `space` or the arrows cycle the
agent, the model through the agent's catalog, and the effort through the levels
that model takes, and `enter` on the model opens the full list to filter by
typing (a model the list does not have is kept as typed).

The new-mission form (`n` on the board) has a **Template** field once any
exist: `space` cycles through them and `enter` opens a list. Choosing one sets
the prompt and adds the template's repos, skipping any the operation already
has. Switching templates takes back only what the previous one added, and a
prompt you have edited is kept rather than overwritten. `n` on the MRs tab asks
for a template after the operation picker, with `blank` always first.

When the mission is started on an MR, these placeholders are filled in from it;
any other braces are left alone (outside an MR they are left as written):

| placeholder | becomes |
|---|---|
| `{ref}` | the MR's reference, e.g. `group/repo!42` |
| `{iid}` | the MR number |
| `{title}` | the MR title |
| `{url}` | the MR's web URL |
| `{repo}` | the repository name, without its group path |
| `{project}` | the full project path |
| `{source}`, `{target}` | the source and target branches |
| `{author}` | the author's username |

### Watches

A watch starts a mission from a template on its own when something happens on
the MRs tab. After every refresh q compares each MR with the last refresh, and
each watch that matches a change starts a mission on that MR exactly as `n`
would (the MR's repo, checked out on its source branch, plus the template's
repos) and queues it, so it
starts as soon as a slot is free. A notification says which watch fired and
links to the mission; if the watch could not start one (no local checkout, no
such template or operation) the notification says why and links to the MR.

```json
"templates": [
  { "name": "pqa-feedback", "tool": "claude", "model": "opus", "effort": "high",
    "prompt": "PQA left feedback on {ref} ({url}). Read every open thread, fix what is right, and reply to the rest." },
  { "name": "functional-review", "tool": "codex", "effort": "high",
    "prompt": "Review {ref}: {title}\n{url}\n\nDo a functional code review and leave findings as draft notes." }
],
"watches": [
  { "name": "pqa-feedback", "event": "lane", "lane": "respond",
    "template": "pqa-feedback", "operation": "Work" },
  { "name": "review-requests", "event": "reviewerAdded",
    "template": "functional-review", "operation": "Work" }
]
```

| key | what it does |
|---|---|
| `name` | identifies the watch in notifications and logs. Unique |
| `event` | `lane`: an MR enters `lane` (one of `draft`, `waiting`, `respond`, `pqa:waiting`, `pqa:done`; `respond` is *DEV: Waiting on me*, for MRs you wrote or are assigned to). `reviewerAdded`: you become a reviewer of an MR you are not the dev on, including one leaving draft with you already on it |
| `lane` | the lane a `lane` watch waits for |
| `from` | optionally, only fire coming from these lanes; `none` means an MR new to the board |
| `instance`, `projects` | optionally, only MRs on this GitLab instance, or in these projects or groups (`group` matches `group/repo` and `group/sub/repo`) |
| `template` | the [prompt template](#prompt-templates) to start from |
| `operation` | the operation the mission belongs to, by name or id |
| `tool`, `model`, `effort` | override the template's agent. Naming a different agent drops the template's model and effort |
| `brief` | `true` leaves the mission in briefing for you to start instead of queuing it |
| `disabled` | `true` keeps the watch without it firing |

Watches only fire on a change: the first refresh after q starts with nothing
cached is a baseline, and an MR already waiting on you then is left alone. A
watch does not start a second mission on the same MR while the first is still
open; once that one is closed, the next time the MR makes the same move starts
a fresh one. The daemon reads `watches` and `templates` from the config file at
every refresh, so edits take effect without a restart. On a [pair of
machines](#two-machines), configure watches on the one that polls GitLab.

## Two machines

q can share its missions between the machine you sit at and one that is always
on, so a queue keeps moving after a laptop lid closes and the code is still
local when it opens again.

```sh
# on the laptop, once
q remote setup mini.local
q remote status
q remote sync     # request an exchange now
```

The arguments to `setup` are whatever you would give `ssh` to get a shell on
the other machine. That machine needs q installed and its daemon running, and
nothing else: it learns it is half of a pair when the laptop first calls. Its
daemon should run as a service so it survives a reboot, because q will not
start one over ssh. A daemon started that way would hand the bare environment
of a non-interactive session to every agent it launched.

A machine has one peer. `setup` asks the other machine who it is before saving
anything, and refuses if either one is already paired with a third. To pair the
laptop with a different machine:

```sh
q remote forget          # tells the old one too, and removes the saved address
q remote setup vm.work
```

If the old machine cannot be reached when you forget it, the command says so.
Run `q remote forget` there as well: a machine left believing in the pairing
waits out `remote.takeoverAfter` and then starts running the laptop's missions.

To pin a mission to a host at creation, choose it in the new-mission form's
**Runs on** field, or use `q mission add ... --on local` or `--on remote`. A
mission pinned to the other machine starts there however it is started,
including with `ctrl+r` or a move to active; if that machine cannot be reached
it is queued for it instead.

To move an existing mission to the other machine and keep it there, press `S`
on its card or run `q mission send ms_…`. Run `q mission take ms_…` (or press
`t`) to bring a mission to this machine. Taking a mission also removes a pin
that names the other machine, and taking one on the always-on machine pins it
there, so it is not handed straight back to the laptop.

An agent's conversation lives on the machine that ran it. When a mission's
conversation is not on this machine, q starts a fresh agent in the same
worktrees, given the brief, instead of trying to resume it. To start over on
purpose, press `T` or run `q mission take --fresh ms_…`: the mission is taken,
its conversation is discarded, and a new agent starts here.

### Running work on the always-on machine

Sending is for work you want off the laptop: a long run, or anything you want
to keep going while the lid is closed. A sent mission is pinned to the other
machine, so it stays there when the laptop comes back, and its card is marked
`@mini⌖`.

- One that has not started is only pinned, and starts on the other machine.
- One between turns moves now. Its agent here is stopped, its worktrees go
  across in the same exchange, and the other machine starts an agent for it.
  That agent is told it is continuing from the laptop and shown the last thing
  the previous agent said, as one started for a takeover is.
- One in the middle of a turn finishes the turn here, marked `sending`, and
  moves after.

Opening a mission that runs on the other machine (`enter`, or `q open`) opens it
there. That machine arranges any editor panes in the agent's own tmux session,
on its own worktrees, and the laptop connects a terminal to that session over
ssh. Every pane you split is on the machine the agent can see, so files the
mirror does not carry, such as a review's ignored `.review/feedback.json`, are
where the agent will look for them. With `terminal.mode` set to `current`
inside tmux, the other machine's tmux runs nested in your pane: press the
prefix twice to reach it, or use a window instead.

Before it stops anything, the laptop asks the other machine whether it could
run the mission now. If it lacks a checkout of one of the repositories, or is
still mirroring the worktrees, the mission stays here and the `sending` badge
says why. The laptop asks again on every scheduler tick.

`enter` on a sent mission attaches to its agent on the other machine over ssh,
as it does for any mission running there.

### What each machine does

The laptop is the **primary** and the always-on machine the **secondary**. The
roles are not configured; the machine told how to reach the other is the
primary, because dialing is what a primary does.

Every mission is on both machines: its card, and once it has launched, a real
worktree per repository. What moves between them is which one runs the agent.

| situation | where the agent runs |
|---|---|
| the laptop is awake | on the laptop |
| the laptop has been silent for `remote.takeoverAfter` | on the secondary, including a mission whose agent was mid-turn |
| the same, with a [witness](#a-witness-for-split-networks) that says the laptop is still awake | on the laptop |
| the laptop is back, and an agent on the secondary finishes a turn | the next turn runs on the laptop |
| a mission was pinned with **Runs on**, `--on`, or sent with `S` / `q mission send` | where it was pinned, always; a running one moves at its next turn end |

A card for a mission the other machine is running is marked `@mini`. Everything
you can do to a card still works. Messages and lane moves are carried out by
the machine running the agent; `enter` opens the debrief on that machine,
editors and all, and attaches to it over ssh (see above). Press
`t`, or run `q mission take`, to bring a mission here without waiting for a
turn to end.

The agent pane has a persistent banner showing its executor's machine name,
ownership number, and session start time. After a handoff it also names the
previous machine. The banner travels with the live pane when viewed over ssh
and stays visible when the agent redraws its terminal.

### A witness for split networks

Silence is all the secondary can observe, and it has two causes. A closed lid
should be covered for. A laptop that is awake on a network the secondary is not
on, say off the VPN, should not be, and a laptop that wakes there should not
carry on with missions the secondary took while it slept. Without help the
secondary cannot tell these apart, and both machines run the same missions.

A witness is a third place both can reach when they cannot reach each other.
It holds one small record naming which machine is answerable for the pair's
missions:

- The laptop renews its claim every `remote.interval` while it is awake. The
  claim lasts `remote.takeoverAfter`.
- The secondary takes over only once it has gone that long without an exchange
  **and** the laptop's claim has lapsed, at which point it replaces it with its
  own. If it cannot reach the witness, it takes nothing.
- A laptop that finds the secondary's claim there, or that can reach neither
  the witness nor the secondary for long enough that the secondary may have
  acted, **stands by**. It stops the agents of the missions the secondary
  would have taken (mid-turn and not pinned `--on local`), marks them
  `standby`, and starts no queued ones.
- Standing by ends when the laptop completes an exchange with the secondary.
  It accepts whatever was taken over, takes the claim back, and restarts its
  own agent, in the conversation it had, for anything that was not.

Two stores are supported. Both machines consult the witness, naming the same
record. Run the command on the laptop and it runs the same one on the other
machine over ssh, so one command sets up the pair:

```sh
# a Kubernetes Lease, with each machine's own kubeconfig
q remote witness kubernetes --namespace q --lease laptop-and-mini

# or a blob in an Azure storage account, with `az login` or a managed identity
q remote witness azure mystorageaccount --container q

q remote witness status   # who the witness names, read live
q remote witness take     # claim it for this machine regardless
q remote witness clear    # stop consulting it, on both machines
```

Each machine reaches the witness with its own credentials. The other machine
uses its default kubeconfig and context unless `--peer-kubeconfig` or
`--peer-context` name others, and whatever `az login` says there. `--local`
changes this machine only; if the other machine could not be reached or could
not use the witness, the command says so and prints what to run there.

Either command reads the record and writes it back before saving anything, so
missing permissions are found then and not at the first closed lid. For
Kubernetes that is `get`, `create` and `update` on `leases` in the namespace;
for Azure, Storage Blob Data Contributor on a container that already exists.

Until both machines name the same witness nothing is taken over in either
direction, and `q remote status` says which machine is missing it. That is
deliberate: a check only one side makes protects nothing.

`q remote witness take` is the override for when you know better: the other
machine is gone for good, or you are off its network on purpose and want the
work here. The other machine is not told, so if it is running the same missions
both now are, and their work is merged as in
[When both machines changed something](#when-both-machines-changed-something).

The witness has to be reachable from wherever the laptop might be without the
VPN, or the laptop stands by whenever it is away from both. The two machines'
clocks need to agree to well within a tenth of `remote.takeoverAfter`, which
NTP does.

### How the code gets across

q does not push anything, and does not ask the agent to. On every exchange,
each machine records its worktrees as commits under `refs/q/` in your
repository. Those are not branches: they appear in no branch listing, reach no
forge, and are removed with the mission. A recorded state includes uncommitted
and untracked files, and is made without touching the worktree, the index, or
the branch. The laptop then moves those commits between the two repositories
with git, over the same command it reaches the other machine by.

The machine not running the agent lays each state out in its own worktree, on
the same commit, with the same changes still uncommitted. Ignored files are
never carried, so a `.env` or a build directory belongs to each machine
separately.

Repositories are matched by their `origin`, not by path, so
`~/dev/weave` on one machine and `/srv/src/weave` on the other are the same
repository as long as both are clones of the same remote and both sit under
`repos.roots`. A mission is not started, taken over, or resumed on a machine
that is missing one of its repositories; its card says which.

### When both machines changed something

A worktree is only ever overwritten when it has not been edited since the two
machines last agreed. If you fix something in the laptop's copy while the
agent is busy on the other machine, the card shows `local-edits` and the fix
waits until the agent is idle, then goes across.

If both sides changed, the laptop merges them once the agent is idle. Work
that was uncommitted stays uncommitted, and commits made on both sides are
joined by a merge commit. If the two changed the same lines, q does not pick
quietly: the laptop's version stays on the branch, the other machine's is kept
on `<branch>--<host>`, and the card shows `diverged` with that branch's name.

The usual way to get there is a laptop that slept mid-turn. Its agent is frozen
rather than dead, and wakes with it. The laptop then finds its mission was
taken over, stops its own agent, and whatever that agent did in the meantime
is merged like any other edit.

### What does not come across

The agent's conversation. An agent started on a machine the mission has just
arrived at is told that it is continuing from another machine, shown the last
thing the previous agent said, and pointed at `git status` and `git log`. If
the mission ran on this machine before, its earlier session is resumed with
that same note.

A review depends on this. The reviewer is given a copy of the first agent's
transcript, which exists only on the machine that agent ran on,
so a review is pinned to the machine running the mission it reviews. If that
mission ran part of its life on the other machine, the reviewer sees only the
part that happened where it runs.

### Limits

- Without a [witness](#a-witness-for-split-networks), a laptop that is awake
  but cannot reach the other machine keeps running its missions, marked
  `unconfirmed`, and starts no queued ones. If the other machine has taken a
  mission over in the meantime, the work is done twice and merged when they
  next speak.
- With one, a laptop waking after a long sleep has its agents running for the
  few seconds it takes the daemon to notice and stop them.
- A Mac with its lid closed still wakes for a few seconds at a time (a dark
  wake). A macOS primary checks `pmset -g systemstate` and, until the graphics
  subsystem is up again, neither exchanges, renews its claim, nor starts
  anything, so the other machine does not take a dark wake for the laptop's
  return and hand it missions to sleep on. `q remote sync` still runs when asked.
- A takeover loses at most `remote.interval` of the laptop's work until the
  laptop returns with it.
- Both machines must run the same q. A mismatch stops the exchange and says so
  in `q remote status`.
- Merging needs git 2.40 or newer on the laptop.

## Configuration

q works with no configuration. When you want to change something, it reads
`~/.q-config.json`. `q config init` writes a file populated with the values q resolved on
your machine, which is the easiest starting point; `q config show` prints the effective
settings without writing anything.

```json
{
  "repos": {
    "roots": ["~/dev", "~/src", "~/code"],
    "maxDepth": 5,
    "skip": ["node_modules", "vendor", "target", "Library"]
  },
  "git": { "branchPrefix": "jane" },
  "agents": {
    "default": "claude",
    "modelRefresh": "6h",
    "agy": { "bin": "", "args": [], "model": "", "effort": "", "models": [] },
    "opencode": { "bin": "", "args": [], "model": "", "effort": "", "models": [] },
    "copilot": { "bin": "", "args": [], "model": "", "effort": "", "models": [] },
    "claude": { "bin": "", "args": [], "model": "", "effort": "", "models": [] },
    "codex": { "bin": "", "args": [], "model": "", "effort": "", "models": [],
               "configDir": "~/.codex", "profile": "q" }
  },
  "editor": { "command": ["nvim", "+Neotree"] },
  "terminal": { "mode": "ghostty", "command": [] },
  "paths": { "dataDir": "", "stateDir": "" },
  "cost": { "disabled": false, "models": { "gpt-5.6-sol": { "input": 4, "output": 20, "cacheRead": 0.4 } } },
  "tui": { "mouse": true, "lanes": "vertical" },
  "review": { "tool": "codex", "model": "", "effort": "high" },
  "gitlab": { "instances": [{ "name": "work", "url": "https://gitlab.example.com", "refresh": "5m" }] },
  "templates": [{ "name": "review", "prompt": "Review {ref}: {title}\n{url}\n\nLeave findings as draft notes.", "repos": ["/Users/me/dev/shared-lib"] }],
  "tools": { "tmux": "/usr/bin/tmux" },
  "logLevel": "info"
}
```

| key | what it does |
|---|---|
| `repos.roots` | where the repo picker searches for git checkouts |
| `repos.maxDepth` | how many levels below a root to walk; the walk stops at each checkout |
| `repos.skip` | directory names never descended into, on top of hidden ones |
| `git.branchPrefix` | namespace for mission branches, e.g. `jane/add-endpoint`. Defaults to `$USER` |
| `agents.default` | the agent a new mission starts with |
| `agents.<agent>.bin` | absolute path to the agent, when it is not on `PATH` |
| `agents.<agent>.args` | extra arguments, appended after q's own and before the prompt |
| `agents.<agent>.model` | override the default model q discovers by asking the agent |
| `agents.<agent>.effort` | override the default reasoning effort |
| `agents.<agent>.models` | the models to offer when the agent itself cannot be asked |
| `agents.modelRefresh` | how often to re-ask each agent what it offers. Defaults to `6h` |
| `agents.codex.configDir` | where codex keeps its configuration. q writes only its own profile there |
| `agents.codex.profile` | the codex profile name q writes and selects |
| `editor.command` | argv opened on each changed worktree in a debrief when `featureFlags.debriefPanes` is on. Defaults to `$VISUAL`, `$EDITOR`, then `vi` |
| `terminal.mode` | `ghostty`, `current`, `command`, or `none` — see below |
| `terminal.command` | the argv template for `command` mode |
| `paths.dataDir` | overrides where state and mission worktrees live |
| `paths.stateDir` | overrides where the daemon handle, hook spool, and logs live |
| `cost.disabled` | turns metering off: no transcripts are read and no card carries a cost |
| `cost.models` | rates in dollars per million tokens, keyed by model id, layered over the built-in table |
| `queue.maxConcurrent` | how many queued missions run at once on this machine. Defaults to `2` |
| `review.tool` | the agent a review starts on. Unset, the board offers a different agent from the one reviewed, and `q mission review` needs `--tool` |
| `review.model`, `review.effort` | the model and effort for that agent. Unset, its own defaults |
| `remote.ssh` | the command that gets a shell on the paired machine, e.g. `["ssh", "mini.local"]`. Setting it makes this machine the primary |
| `remote.bin` | the q binary on the paired machine. Defaults to `~/.local/bin/q` |
| `remote.name` | what this machine is called on cards. Defaults to its hostname |
| `remote.interval` | how often the primary exchanges state with its pair. Defaults to `15s` |
| `remote.takeoverAfter` | how long the pair waits for a silent primary before running its missions. Defaults to `5m` |
| `remote.witness.kubernetes` | keep the pair's claim in a Lease: `namespace` and `lease` (the same on both machines), and this machine's `kubeconfig` and `context`. Set with `q remote witness kubernetes` |
| `remote.witness.azure` | keep it in a blob instead: `account`, `container`, `blob`, and optionally `endpoint`. Set with `q remote witness azure` |
| `gitlab.instances` | GitLab servers for the [MRs tab](#merge-requests): `name` (the alias on cards), `url`, `refresh` (defaults to `5m`), and optionally `tokenEnv`, an environment variable holding a token to use instead of glab's |
| `templates` | prompt templates offered when creating a mission: `name`, `prompt`, and optionally `repos` (absolute checkout paths added to the operation's), `tool`, `model`, and `effort`. Edited on the [Templates tab](#prompt-templates) |
| `watches` | start missions from templates when an MR changes lane or you are asked to review it. See [Watches](#watches) |
| `tui.mouse` | enable mouse support in the TUI (clicking cards, tabs, and scrolling). Defaults to `true` |
| `tui.lanes` | the board's starting layout: `vertical` (lanes are columns) or `horizontal` (lanes are rows with cards side by side, suited to a narrow window). `v` toggles it while q runs. Defaults to `vertical` |
| `tools` | absolute paths for `git`, `tmux`, `osascript`, … overriding `PATH` |
| `logLevel` | `debug`, `info`, `warn`, or `error` |

### Terminal modes

Opening a debrief joins the mission's existing tmux session. It does not split
any extra panes unless `featureFlags.debriefPanes` is on, in which case q adds an
`editor.command` pane beside the agent for each repo the mission changed. That
flag is off by default because each pane is a long-lived editor process; toggle
it with `F` on the board or in `~/.q-config.json`:

```json
{"featureFlags":{"debriefPanes":true}}
```

`terminal.mode` decides where the session is attached; `current` and `none`
never open a new window:

- **`current`** (the default on Linux and over SSH) attaches in the terminal running q.
  Inside tmux, Enter switches your client to the mission session; q keeps running in its
  original session. Outside tmux, the board pauses until you detach, then resumes.
  `q open <mission-id>` uses the same workflow.
- **`ghostty`** (the local macOS default) uses Ghostty 1.3+'s native AppleScript interface. The
  window is created inside the running Ghostty application, so macOS includes it in the
  normal ⌘-\` window cycle. The first one may prompt for Automation permission.
- **`command`** runs an argv template of your own. `{dir}` is replaced by the working
  directory, `{argv}` splices in the command's arguments, and `{cmd}` is the same command
  as one shell-quoted string. The template is expanded without a shell, so a path
  containing a space cannot change what runs.

  ```json
  { "terminal": { "mode": "command",
                  "command": ["wezterm", "start", "--cwd", "{dir}", "--", "{argv}"] } }
  ```

  Other examples: `["kitty", "--directory", "{dir}", "{argv}"]`,
  `["alacritty", "--working-directory", "{dir}", "-e", "{argv}"]`,
  `["gnome-terminal", "--working-directory={dir}", "--", "{argv}"]`.

- **`none`** opens nothing. q arranges any panes and tells you the
  `tmux attach-session` line to run yourself.

For a persistent remote board, start `tmux new-session -A -s q-board`, then run q.
Enter opens the selected mission. Use your tmux prefix followed by `s` to choose
the board session, or prefix then `L` to return to the previous session.
With the companion mac repo's config, the prefix is Ctrl+A (tmux's stock prefix
is Ctrl+B). Ctrl+S by itself is not the session picker.

You can also run q directly over SSH. Enter attaches; prefix then `d` detaches
and returns to the board without restarting q. Ctrl+D exits the active shell or
agent instead of detaching.

Existing explicit terminal settings still take precedence. To migrate a remote
config that names Ghostty or `none`, set `terminal.mode` to `current`, or run
`Q_TERMINAL=current q`. Restart the daemon after changing saved settings
(`q daemon restart`).

### Where settings come from

Built-in defaults, then the config file, then the environment. The environment wins so a
one-off run can point q somewhere else without editing the file:

| variable | overrides |
|---|---|
| `Q_CONFIG` | the config file location (also `--config`) |
| `Q_REPO_ROOTS` | `repos.roots`, as a `:`-separated list |
| `Q_DATA_DIR`, `Q_STATE_DIR` | `paths.dataDir`, `paths.stateDir` |
| `Q_EDITOR` | `editor.command` |
| `Q_TERMINAL` | `terminal.mode` |
| `Q_BRANCH_PREFIX` | `git.branchPrefix` |
| `Q_DEFAULT_AGENT` | `agents.default` |
| `Q_CLAUDE_MODEL`, `Q_CODEX_MODEL`, `Q_AGY_MODEL` | `agents.<agent>.model` |
| `Q_LOG_LEVEL` | `logLevel` |
| `Q_MOUSE` | `tui.mouse` (enable/disable mouse with `true`/`false`) |
| `Q_LANES` | `tui.lanes` (`vertical` or `horizontal`) |
| `Q_MAX_CONCURRENT` | `queue.maxConcurrent` |
| `Q_REMOTE_SSH` | `remote.ssh`, split on spaces |
| `Q_HOST_NAME` | `remote.name` |
| `Q_<TOOL>_BIN` | one tool's path, e.g. `Q_CODEX_BIN` |

The daemon reads the configuration when it starts, so after editing the file run
`q daemon restart`.

With nothing configured, q keeps state under the XDG directories:
`~/.local/share/q` for state and mission worktrees, `~/.local/state/q` for the daemon
handle, hook spool, and logs.

## Understanding

### The daemon

`q daemon` owns all state and supervises running agents. It starts on demand; you should
not normally need to think about it.

It exists as a separate process because agents outlive the board. A mission keeps running
after you close the TUI, its hooks still need somewhere to report status, and the
reconciler that keeps cards honest has to run when nobody is watching. Being the only
writer is also what makes a plain JSON state file safe.

One thing worth knowing: a running daemon keeps serving with the binary and environment
it started with, and `q daemon run` defers to it rather than replacing it. After
reinstalling, use `q daemon restart`. `q daemon status` reports which binary is running.

### Inside a mission

The launch script q writes exports four variables into every agent's session, so a
mission can identify itself and reach q without being told where either lives:

| | |
|---|---|
| `Q_MISSION_ID` | the mission the agent is running inside; also the default for `q mission add --from` |
| `Q_HOOK_EPOCH` | the launch generation, so events from an abandoned session can be discarded |
| `Q_DAEMON_FILE` | the daemon handle, as a path because a tmux session's environment prints in plaintext |
| `Q_BIN` | the absolute path to the q binary |

An agent's own `PATH` is its vendor's to set, and q is often not on it even though q
started the agent, so prefer `"$Q_BIN"` over a bare `q` when writing commands for the
mission to run.

### Models

A mission carries a model and, where the model takes one, a reasoning effort. Both are
chosen in the briefing form, frozen once the agent starts — they are baked into its
argv — and shown on the card.

q does not keep a list of model names. It asks the agents, because a table compiled into
q would be wrong within weeks and would not know what a given account is entitled to:

- **claude** answers an `initialize` control request over its stream-json protocol with
  its models, their descriptions, and the effort levels each accepts. The probe runs with
  `--no-session-persistence`, so it leaves no session behind for `--resume` or for q's own
  healer to trip over.
- **codex** answers `model/list` on its app-server. q starts a private app-server for the
  question rather than using the managed daemon, so this works on an install that has no
  managed daemon. If codex cannot be reached, q falls back to the models named in
  `~/.codex/config.toml` and offers no effort levels, because which efforts a model takes
  is knowable only from codex.

The daemon asks on startup and every `agents.modelRefresh` after that, caching the answer
so a restarted daemon has something to offer immediately. A refresh that returns no
models retains the last usable catalog rather than emptying the model picker.
`q models` prints the catalog and how long ago it was learned; `q models --refresh`
asks again now. Probing claude
starts it, which fires your own `SessionStart` hooks — that is why it is cached and
infrequent rather than done every time a form opens.

The default a new mission gets is what that agent would have used unprompted. Your own
configuration wins over the account default, in the agent's own precedence order: for
claude, `ANTHROPIC_MODEL`, then managed settings, then `model` in `~/.claude/settings.json`;
for codex, `model` under the profile q launches with, then the top-level one. `q doctor`
reports what each resolves to. Nothing validates a mission's model against the catalog —
a stale probe should not stop you launching a model the agent would have accepted.

Choose `--tool copilot` or select Copilot in the mission form to run GitHub
Copilot CLI. q starts an interactive session and reopens it by UUID on resume.
q asks the signed-in Copilot CLI for your account's models and supported reasoning
effort levels. The mission picker also offers `auto` and any IDs in
`agents.copilot.models`, including when discovery fails. Run `q models --refresh`
to refresh the list and see any discovery error.
Set `agents.copilot.model` or `Q_COPILOT_MODEL` to choose a default, and
`agents.copilot.bin` or `Q_COPILOT_BIN` to select an executable.
Copilot loads q’s status hooks from `.github/hooks/q-status.json` after you
trust the mission folder. These report prompts, tool activity, permission
requests, turn completion, and session lifecycle to the board.

OpenCode discovers models with `opencode models --verbose`, falling back to the plain
list and then configured `agents.opencode.models`. It supports model and effort
selection and plan mode. Choose `--tool opencode` on the CLI or select it in the
mission form; `agents.opencode.bin` and `Q_OPENCODE_BIN` select its executable.
q generates a mission-local status plugin under `.opencode/plugins/q-status.js`.

### Base branches

By default every worktree is cut from a freshly fetched default branch. A mission that
exists to review or build on work already pushed can say otherwise, per repo: `ctrl+g` in
the briefing form lists every repo the mission spans — the ones inherited from its
operation as well as the ones it adds — and picking one opens a type-to-filter box over
that repo's branches.

```sh
q mission add review-login --operation "$op" --prompt "Review it." --base weave=feat/login
```

Only the starting point changes. The worktree still gets the mission's own
`<prefix>/<slug>` branch, so two missions can be based on the same branch and neither can
move the other's working branch by committing. The generated prompt distinguishes
the working branch from the selected existing branch:

```
- weave: ./weave (branch jane/review-login, from origin/feat/login at 1a2b3c4)
  User-selected existing branch: feat/login on origin. jane/review-login is this mission's isolated working branch.
```

Selecting a base does not authorize publishing. For a task that updates the selected
branch, the prompt tells agents to commit on the mission branch and use the selected
branch as the destination when a push is authorized, or as the target of a requested
PR/MR. Before a direct push, agents should fetch, integrate concurrent changes, and
rerun relevant checks, then use an explicit destination such as
`git push origin HEAD:refs/heads/feat/login`. If another mission pushes first, fetch
and integrate again instead of force-pushing. These are agent instructions; q does
not automatically synchronize or publish mission branches.

The picker fills from the remote-tracking refs already on disk, then merges in whatever
origin reports a moment later, so a branch pushed since your last fetch still appears. A
branch it has never heard of can be typed anyway; if it turns out not to exist, the launch
fails saying so. Base branches are fixed once a mission launches, like its repositories.

### Lanes

`briefing → active → awaiting orders → debrief → closed`

Within a lane, cards are ordered by when the agent last finished a turn, newest first;
a mission that has not finished one yet sorts by when it started. *Briefing* is the
exception: it keeps the order you give it, because that is the order queued missions
launch in, so reordering a card only works there (and among a parent's children).

Three moves do more than bookkeeping. Moving an unlaunched mission **into active**
launches the agent. Moving **into active** from awaiting or debrief resumes it, delivering
whatever you type as its next message and restarting the agent first if its session has
died. Moving **into closed** stops the agent and reclaims its worktrees while retaining
the card as history.

`closed` is terminal: no agent event moves a card out of it. Filing refuses uncommitted
changes until you explicitly confirm their loss. Branches with unpushed commits are kept.

**awaiting orders** covers a permission prompt and one more thing: a turn that ended by
asking you a question. Both look like a finished turn at the hook level, so q reads the
closing message, and a turn that ends on an ask — "Should I:" above two options, or
anything ending in a question mark — lands in *awaiting orders* with the ask as the card's
subtitle rather than in *debrief*. Answering in the pane clears it, like any other block.

Alongside the lane, each card shows what its agent is observably doing (`◐` busy, `⏸`
waiting, `○` idle, `✕` gone). These are deliberately separate. An agent can be mid-thought
while its card correctly sits in *debrief* because you have not looked yet, and conflating
the two is what makes a board lie.

For small ad-hoc work, a repo-less operation keeps the organization deliberately loose
while each mission names only what it needs:

```sh
misc=$(q operation add "Misc" --summary "Small ad-hoc work")
q mission add update-readme --operation "$misc" --prompt "Improve the setup docs." \
  --repo ~/dev/q
```

### Cost

Each card carries a running total of what its mission has consumed:

```
◆ claude · $1.23 · 2r · 14m
```

**It is an estimate of equivalent API spend, not a bill.** A session running under a
subscription is not charged per token at all. The number exists so that two missions can
be compared against each other — which one ran away with your afternoon — and so a card
sitting in *debrief* can tell you what it cost to get there.

q reads it from what the agent already writes down. Both agents log their own usage and
hand q the path on their hooks, so metering makes no network call, needs no credentials,
and adds nothing to the bill it reports on. A mission is measured when a turn ends and
again on the reconciler's tick while it is still running, so the total grows during a long
turn rather than appearing when it finishes.

Two things the number tells you about itself:

- A trailing `+` (`$1.23+`) means a model in the mission had no rate in the price table,
  so the figure is a floor rather than a total.
- A token count instead of a figure (`1.2M`) means *nothing* in the mission had a rate.
  Unknown models can be priced under `cost.models`.

A mission splits its cost across its `plan:`, `implement:` and `iterate:` lines:

```
plan: opus/high · $1.05
implement: sonnet · $3.05
iterate: sonnet/high +1 · $1.40
```

`implement:` is the initial implementation only: the first turn run outside plan
mode, including the rest of a turn that approves its plan. For a mission that never
plans, that is the brief. `iterate:` is everything prompted after it, such as test
feedback, fixes and follow-up requests, in whatever mode or model. A return to plan
mode after implementing counts as iterating, so `plan:` stays the cost of the
up-front plan. The iterate line names the model observed doing most of the
iterating, with `+N` for any others, and shows `iterate: —` until you send a
follow-up. A mission that does not plan shows phase costs once it iterates.

A turn starts with a prompt you sent. Claude stamps these with a human origin;
tool results, interrupts, slash-command echoes and task notifications do not start a
turn. Codex turns are its `turn_context` ids on the session's own threads, ordered
across replacement threads, so a model handoff's first turn is still the initial
implementation. A Codex subagent's work falls in whichever phase was under way when
it was recorded.

Plan and implement come from the mode each agent records alongside every request,
not from timing or models, so the split holds when both phases run on the same
model. Claude requests take the transcript's current permission mode (`plan` or
anything else), and a subagent takes the phase of the tool call that started it.
Codex responses take their turn's collaboration mode. If any request cannot be
placed — an older transcript with no mode records, a subagent with no record of its
parent call, a Codex checkpoint from before phases were recorded whose rollout is
gone, or a host running an older q — no line shows a cost, and the total on the top
line stands alone. Missions measured before iterate existed are reclassified when
their transcript or rollout is still on disk; otherwise their follow-ups stay in
implement. Each phase is rounded on its own, so the lines can differ from the total
by a cent.

q ships Claude rates (including Opus/Sonnet 5.5, Fable 5.2, and Mythos 5.1) and OpenAI rates
for GPT-6.3 Astra, GPT-6.2 Astra/Sol, GPT-6.1 Sol/Terra, GPT-6 Astra/Sol/Luna, GPT-5.6 Sol/Terra/Luna, GPT-5.5, GPT-5.4,
and GPT-5/5.1/5.3 Codex.
Codex usage is priced per response using the recorded turn model, including discounted
cached input. Local response checkpoints retain planning spend when Codex replaces a
thread, including after a daemon restart or removal of an already measured rollout.
Repeated responses and inherited parent history are not charged again. When a split-model
response has no recorded model, its tokens remain unpriced instead of using the
implementation model's rate. Runtime metadata can recover paths when hooks omit them.
Checkpoints contain response IDs and token counts, not conversation text; they stay on
the local host, while aggregate usage continues to sync to peers. Rates use [standard short-context API pricing](https://developers.openai.com/api/docs/pricing)
and [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing),
verified October 5, 2026 (Astra and GPT-6.1 Sol rechecked October 19); they exclude service-tier, long-context, regional, and tool
surcharges. This is a comparison estimate, not a subscription charge. Override rates
with `cost.models` as needed; metering does not fetch prices at runtime.
Catalog availability does not imply a published price: `gpt-reserve` and
`codex-auto-review` remain unpriced. OpenCode and Antigravity currently have no
usage meter, so adding a model rate alone does not enable cost display for them.

`q doctor` reports any model your missions used that the table cannot price, which is how
a table that has fallen behind announces itself rather than quietly under-reporting.

### Usage limits

When you start a mission, the agent row warns you if that agent's usage window is
currently used up:

```
  Agent      ◆ claude
             ⚠ 5-hour limit hit · resets 4:20pm
```

It warns; it does not block. q cannot see your account's real quota — it only knows what
the agents write into their own logs, and the two write different things. codex records
how much of each window is gone, so q can say a window is exhausted the moment it is.
claude records nothing until a request is actually refused, so for claude the warning is
retrospective: it appears once something has been turned away, and lasts until the window
it named reopens.

### Naming repos

An operation's repos and a mission's additional repos use the same picker. Repos go in one
per line, but not in full. Type part of a checkout's name and press `enter`: q replaces
the line with the path, so `weave` becomes `/Users/you/dev/weave`, and leaves you on a
fresh line for the next one. Several matches open a picker. An exact name wins outright,
so `bob` means `bob` even though `bob.next` matches too, and a fragment with a slash —
`labs/pipeline` — narrows a nested checkout.

Only git checkouts are offered, because an operation's repos are worktree sources and
anything else could never be one. The search covers `repos.roots` (by default `~/dev`,
`~/src`, and `~/code`) five levels deep and stops inside anything it has already
recognized as a checkout. Pasting a full path still works, and a line that is not a full
path when you save is reported rather than stored.

### Worktrees

Launching a mission creates one worktree for every operation repo plus every additional
mission repo under `~/.local/share/q/missions/<operation>--<mission>/`, all on
`<prefix>/<mission-slug>`, branched from a freshly fetched default branch. That combined
set is frozen at launch, so later edits to the operation cannot change which worktrees the
mission resumes or reclaims.

Worktrees are not clones: they share your repo's object database, so a three-repo mission
costs a few megabytes. They contain **tracked files only** — no `node_modules`, no
`.terraform` — so an agent that needs those runs the install step itself.

Finishing or deleting a mission reclaims them. Finishing keeps the card; deleting removes
it. A branch is deleted only when nothing would be lost with it; one carrying commits that
are not pushed anywhere is kept and reported. A worktree holding uncommitted changes is
refused, because git refuses it and that refusal is the last thing between a keystroke and
lost work. Explicit confirmation overrides it, and even then a branch with commits is
kept.

### Plan mode

A claude, codex, or opencode mission can start in plan mode (`--plan`, or the *Plan mode*
field on the form). When the plan is ready q routes the card to **debrief** rather than to
*awaiting orders*, and opening the debrief drops you into the agent's own approval dialog.

Asking for revisions instead also returns the card to *active*. claude reports nothing
when a plan is turned down in the dialog, so q takes the agent's next tool call as the
sign that it is planning again.

How each agent gets there differs, and q hides the difference:

- **claude** is launched with `--permission-mode plan` and asks permission to leave it.
- **opencode** is launched on its plan agent and raises a `plan_exit` approval.
- **codex** has no flag for plan mode, only its `/plan` command, so q starts it with no
  prompt and types `/plan` once its composer is up. The command names the brief
  (`.q/prompt.md`) rather than containing it, because codex folds a long paste into a
  placeholder and then no longer reads the line as a command. q verifies the recorded
  collaboration mode, model, and effort after launch; it also sets Codex's separate
  `plan_mode_reasoning_effort` override. A completed structured plan goes to debrief.
  Approval is recognized from Codex's implementation prompt or an observed transition
  from Plan Mode to default mode after a proposed plan. Clarifications remain planning.
  Planning requires the managed app-server; q does not silently fall back to an
  unobservable local session.

The toggle is disabled for agy: its CLI has a plan mode, but q has no verified event for a
plan being ready or accepted.

#### Planning on one model, implementing on another

A plan-mode mission can name a second model and effort to plan with:

```sh
q mission add redesign --operation "$op" --prompt "…" \
  --plan --plan-model fable --plan-effort high --model opus --effort low
```

`--model` and `--effort` are what the mission *implements* on; `--plan-model` and
`--plan-effort` are what it plans on. On the form the two extra fields appear under *Plan
mode* once it is on. Leave the plan model unset and the mission plans on its one model, as
before. The pair is taken together: an effort belongs to a model, so a plan effort needs a
plan model, and naming the same model twice is how you vary only the effort.

No agent can be asked to change its own model, so q arranges it, in whichever way the
agent allows:

- **claude and codex** are restarted. When the plan is approved q resumes the same
  conversation out of plan mode on the implementing model and effort. The plan and
  everything said while making it are still there. You can approve from q (`p` on the
  card, or `q mission approve <id>`) or in the agent's own dialog; in the second case q
  sees the approval and restarts the session a moment later. Approving from q does not
  wait for q to have noticed the plan: the events that announce one can be missed, and
  you may be looking at a finished plan in the pane before the card moves.
- **Codex handoffs are verified.** q interrupts server-side generation, reattaches the
  terminal without submitting a prompt, explicitly sets default mode and implementation
  settings, then starts the continuation. User approval and successful verification are
  stored separately. An interrupted daemon resumes pending handoffs; a failed handoff
  stays paused with its error on the card and in the log (`l`). Press `p` or move the card
  to active to retry. An already-approved plan does not need approval again. Native
  in-pane approval can briefly start a turn on the planning model before q observes it;
  q interrupts that turn instead of letting it finish on the wrong settings.
- **opencode** changes by itself. Its plan and build agents each take a model of their
  own, so q writes both into the mission's `.opencode/opencode.json` at launch and
  accepting the plan hands the session from one to the other, with nothing restarted. It
  has to be approved in opencode's own dialog: a resumed opencode session takes its model
  from its last message whatever it is told, so a restart would leave it on the planning
  model, and `p` says so rather than doing it.

A mission that plans and implements on the same settings is never restarted when its
plan is approved in the agent's own dialog: claude and codex leave plan mode themselves
and carry on in the same pane. Approving one from q (`p` or `q mission approve`) still
resumes the session, since that is how q tells the agent the plan was accepted.

#### Planning and implementing with different tools

Claude and Codex can hand a mission to one another after planning:

```sh
q mission add redesign --operation "$op" --prompt "…" \
  --plan --plan-tool claude --plan-model fable --plan-effort medium \
  --tool codex --model gpt-6-astra --effort low
```

Reverse `--plan-tool` and `--tool` to plan in Codex and implement in Claude.
The form offers a **Plan agent** field and a model catalog for that agent.
`--tool`, `--model`, and `--effort` still describe implementation. Omitting
`--plan-tool` preserves the existing same-tool behavior. With different tools,
an omitted plan model uses the planning agent's default; it never inherits the
other tool's model. Follow-up missions inherit implementation settings only.

Approve with `p`, `q mission approve`, or the planning agent's own UI. q stops
the planner and creates a fresh destination session in the same mission and
worktrees. The destination receives the original brief, the approved plan in
`.q/approved-plan.md`, and visible planning messages and tool results in
`.q/planning-conversation.md`. These artifacts also remain available to reviews
and finish-memory capture. Native approval may briefly begin work in the planner
before q observes it; existing changes are preserved for the destination to inspect.

Approval and handoff progress are persisted separately. A missing executable,
unreadable context, or failed launch leaves the mission paused with an error.
Retry with `p` or resume after resolving it. A lost implementation-start response
is verified from the destination session rather than submitting the prompt twice.
If that session or its execution evidence is unavailable, q remains paused.
Planning costs remain included when the implementation tool begins metering.

Cross-tool missions require updated q daemons on both paired hosts. They use a
new exchange protocol so an older peer rejects the exchange before adopting the
mission. Ordinary exchanges remain compatible. Missions cannot change hosts
while their tool handoff is unfinished. Completed handoffs carry their context
when they move; session IDs and transcript paths stay local to each host.
OpenCode and agy do not participate in cross-tool handoffs in this version.

## Operating it

`q doctor` is the first thing to run when something looks wrong. It reports where the
configuration came from and what it resolved to, the resolved path and version of every
external tool, where state lives, mission directories with no mission behind them, and
environment variables that would degrade q.

Logs are in `~/.local/state/q/logs/` and rotate at 8 MB. They are `log/slog` logfmt,
so `grep 'level=WARN'` and `grep mission=ms_...` both work.

Each mission keeps its generated artifacts in `<mission-dir>/.q/`: the composed prompt,
the agent's hook configuration, and `launch.sh`. **`launch.sh` can be run by hand** to
reproduce a launch exactly, which is the fastest way to understand a mission that
misbehaved.

### A card is not updating

Look for a `hooks-silent` badge. It means the agent has never reported, so q cannot track
hook-specific details. Usually the agent is stopped at a startup prompt; q reads the pane
and puts the question on the card, so attach to the session and answer it. For codex,
app-server status still supplies busy, waiting, and idle state and can recover the session
id from the mission directory even when the startup hook was missed. A
`status-unavailable` badge means this observation failed; q logs the outage once
and removes the badge after recovery. A startup question is rechecked rather than
remaining on the card after the dialog disappears.

The first codex mission ever run needs a one-time approval of q's hooks. Attach and choose
*Trust all and continue*. Codex records the approval in `[hooks.state]` within q's
profile, and q preserves that codex-owned section when refreshing its mission-directory
entries.

### Codex specifics

q writes `~/.codex/q.config.toml` and selects it with `--profile q`. That file pre-trusts
mission directories, because codex otherwise stops to ask about them in a detached session
where nobody would see the question. For managed-server launches, q also asks
Codex's `config/value/write` API to
persist the exact mission directory's trust entry in the server's base user config.
The remote terminal checks this before the thread profile is available. This changes
only `projects.<mission-directory>.trust_level`; approval policy, sandbox settings,
and MCP configuration are preserved. q does not read or rewrite the base config itself.
The entry remains after the mission closes, like a directory trusted in Codex's UI.

Codex missions start the managed app-server and connect the ordinary terminal UI to its
local Unix socket. The q daemon upgrades a separate proxy connection to WebSocket and polls
`thread/read`; it never resumes the thread and therefore never receives or answers the
terminal's approval requests. For planning missions, it also reads the newest turn's
structured plan item and explicit implementation prompt to recover missed plan hooks.
Structured runtime states distinguish active work,
approvals, user input, idle turns, and system errors. If app-server is unavailable, the
launch script falls back to the direct codex invocation and existing hooks.

Codex briefly reports some automatically reviewed tool calls as approval requests. q holds
those requests for two seconds before moving the card, so routine tool use stays *active*
while a real unattended approval still reaches *awaiting orders*. A tool starting or codex
returning to active work clears the pending request immediately. The same grace period
applies to the hook fallback when app-server status cannot be read.

## Security

q sends nothing anywhere except what the agents themselves send, unless you
pair it with a second machine of your own.

The daemon listens on an ephemeral loopback port and requires a bearer token compared in
constant time, a loopback peer, and a q-specific header. The token lives only in
`~/.local/state/q/daemon.json` at mode 0600 and is rotated on every start. It is never
placed in an environment variable or argv, because `tmux show-environment` prints session
environments in plaintext and `ps -E` can expose them; children are told the path to the
file and read it themselves.

Everything q writes is owner-only. State holds mission prompts.

Pairing two machines opens no port on either. The primary reaches the secondary
by running a command, ssh by default, whose far end is `q rpc`: it reads one
request, relays it to that machine's own loopback daemon with the token from
that machine's own handle file, and exits. So the access q relies on is the
shell access you already have, and the daemon's promise to accept connections
only from its own host holds on both sides. A machine remembers the first peer
that pairs with it and refuses a different one until told to `q remote forget`.

Worktree states travel between the two repositories as git objects under
`refs/q/`, over the same command. q allows git's `ext` transport for those
invocations only, with a URL it builds from your configuration.

q reads claude's session registry to recover from missed hooks. That directory also holds
credential files, so the scan reads only `*.json`, and a test plants a decoy key file to
prove it stays closed.

No trust check is ever bypassed. codex offers a flag to skip hook trust; q does not use
it, because it would disable the check for every hook in the invocation rather than just
q's.

## Google Antigravity CLI (agy)

Select `agy` in the mission form or pass `--tool agy` when creating a mission.
Set `agents.default` to `agy` to use it by default. Configure `agents.agy.bin`
and `agents.agy.args` like the other agents; `Q_AGY_BIN` overrides the executable.
q searches PATH, `~/.local/bin/agy`, and `/opt/homebrew/bin/agy`. `q doctor`
reports whether it can find the executable. Authenticate with `agy` interactively
before launching your first mission.

q starts the interactive CLI with the mission prompt and adds each repo worktree
with `--add-dir`. It records the conversation ID from hooks and uses
`--conversation` when relaunching. If no ID was reported, relaunch starts a new
conversation instead of risking continuation of a different mission.

q writes a `q-mission` entry in the mission root's `.agents/hooks.json`, preserving
other entries. Malformed existing hook files are left untouched; repair the JSON
and relaunch if hooks are silent. Global agy configuration stays in place.

The [agy hook contract](https://antigravity.google/docs/hooks/) supports activity,
turn completion, errors, and whether background work remains. Permission waits
are not reported, so attach to the mission to answer permission prompts even if
its card still shows active. q's plan mode is unavailable for agy.

Agy participates in `q models`, automatic catalog refresh, and the board's model
and effort pickers. q reads `agy models` and passes mission selections through
`--model` and `--effort`, including on resume. Set `agents.agy.model` (or
`Q_AGY_MODEL`) and `agents.agy.effort` for defaults. `agents.agy.models` supplies
fallback choices when discovery fails. The CLI catalog does not identify its
default, so q leaves the model unset unless configured or selected.

Agy cost and limit metering is unavailable: the local 1.1.27 transcripts contain
no token-usage or quota-reset records. Its missions display no cost, and `q doctor`
reports this limitation. Configuring prices alone cannot supply missing usage.

## Contributing

Pull requests run [CI](.github/workflows/ci.yml) on GitHub-hosted Linux and macOS
runners: formatting, `go vet`, the full test suite with the race detector, a build,
and release-version tests. The same checks gate every release on `main`.
No local runner, agent login, or API credentials are needed: agent/terminal tests
use fakes, and the git integration tests use temporary repositories.

```sh
go build ./... && go vet ./... && go test ./...
python3 -m unittest discover -s scripts -p 'test_*.py'  # release-version tests
go test -race ./...       # the store is shared between concurrent hook processes
golangci-lint run ./...   # optional; .golangci.yml is the project's config
```

[`TESTING.md`](TESTING.md) covers what the automated tests actually pin down and what only
a human can verify. A few expectations worth knowing before opening a pull request:

**Anything that runs a subprocess goes through `internal/runner`.** It is the only place
that calls `os/exec`, which is what keeps the gosec suppression to one justified site. New
external commands should be argv built from validated state, never a shell string.

**External-tool behavior is verified, not assumed.** Several of this tool's hardest bugs
came from a flag that looked applied and was not. If a change relies on how `claude`,
`codex`, `tmux`, `git`, or a terminal emulator behaves, say how that was checked, and add
a test asserting the argv or the generated file.

**Constraints are enforced by construction where possible.** `internal/git` exposes no
general `Fetch`, only an explicit single-refspec one, because a user's global git config
may set `fetch.all` and `fetch.force`. `internal/terminal` targets render their own `=`
prefix, because tmux otherwise prefix-matches session names. The TUI keymap has a
`Forbidden` set for keys tmux intercepts. A change that works around one of these instead
of extending it deserves scrutiny.

**Destructive paths need a refusal, not a warning.** Deleting a mission can discard an
agent's uncommitted work. The rule is that git's own refusal is surfaced rather than
overruled, and forcing is explicit.

**Comments explain why, not what.** The non-obvious constraints are the valuable part of
this codebase; a change that drops one of those explanations loses more than it looks.

### Releases and versioning

[Release](.github/workflows/release.yml) runs on every push to `main`, including
merged pull requests. After Linux and macOS checks pass, it creates a `vMAJOR.MINOR.PATCH`
tag on that exact commit and a GitHub release with generated notes, macOS/Linux
binaries for `amd64` and `arm64`, and SHA-256 checksums. Release runs queue while
another is in progress. The workflow uses GitHub's built-in token; no personal
access token or self-hosted runner is required.

The first release is `v0.1.0`. Later releases examine commit messages since the
highest stable version tag, using [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/):

| commit message | next version from `v1.2.3` |
|---|---|
| `fix: …`, `docs: …`, or an ordinary commit message | `v1.2.4` |
| `feat: …` or `feat(queue): …` | `v1.3.0` |
| `feat!: …`, `fix(api)!: …`, or a `BREAKING CHANGE:` / `BREAKING-CHANGE:` footer | `v2.0.0` |

The largest bump wins. Breaking changes increment the major even before `v1.0.0`.
Use the convention in the squash commit title/body when squash-merging; normal
merges also inspect the branch's commits. Every successful main push releases,
including documentation-only changes. Prerelease and unrelated non-version tags
are ignored. Failed checks publish nothing. Rerunning an interrupted release
reuses its tag and repairs asset uploads; a delayed run whose commit already has
a newer descendant release skips publishing older code as latest.

### Layout

Packages are cut by domain, and every arrow in the import graph points inward toward
`internal/mission`.

| package | what lives there |
|---|---|
| `cmd/q` | the command tree, `~/.q-config.json`, tool resolution, and all wiring |
| `internal/mission` | operations, missions, lanes, the state machine, the store, and the interfaces the rest implement |
| `internal/api` | the daemon protocol: wire types, the handle, and the client |
| `internal/daemon` | the service rules, the HTTP server, hook intake, the reconciler, the scheduler, and the exchange with a paired q |
| `internal/remote` | reaching the q daemon on another machine over ssh |
| `internal/k8s` | the pair's witness as a Kubernetes Lease |
| `internal/azure` | the pair's witness as a blob in an Azure storage account |
| `internal/claude` | running missions with `claude`, and reading its session registry |
| `internal/agy` | running Antigravity missions and discovering its models |
| `internal/opencode` | running OpenCode missions, its status plugin, and model discovery |
| `internal/codex` | running missions with `codex`, and its app-server client |
| `internal/git` | git operations, worktree provisioning and reclaim, checkout discovery |
| `internal/terminal` | tmux, and the window openers one per terminal strategy |
| `internal/launch` | the launch sequence: provision, write, start, relaunch |
| `internal/debrief` | arranging and attaching a debrief session |
| `internal/runner` | the single seam through which q executes external programs |
| `internal/paths` | the on-disk layout |
| `internal/spool` | hook events buffered while the daemon is down |
| `internal/usage` | reading what a session consumed out of the agents' own logs, and pricing it |
| `internal/tui` | the board |

**Adding an agent** is three edits: an entry in the `known` table in
`internal/mission/tool.go`, a package implementing `mission.Agent` — what argv it takes,
what files it needs written, which hook events it reports — and a line in
`cmd/q/assemble.go` that builds it from config. If it can report on its own live sessions
it also implements `mission.Runtime` (authoritative, polled) or `mission.Healer`
(advisory, used only to correct a card a dropped hook left wrong), and if it writes down
what its sessions consume, `mission.Meter`. Nothing else branches on which agent a mission
uses.

## License

MIT. See [LICENSE](LICENSE).

### Cost analytics

Run `q analytics` to explore recorded mission costs in your browser. The command
starts a read-only server on an available loopback port, prints its URL, and opens
it. Stop it with Ctrl-C. Use `q analytics --port 8765 --no-open` for a predictable
port without opening a browser. For a remote machine, run that command there and
forward it with `ssh -L 8765:127.0.0.1:8765 your-host`, then visit
`http://127.0.0.1:8765` locally. There is no LAN listener or public hosting.

The dashboard is a pivot explorer. Choose an **X axis** (mission start by day,
week, or month, or any other dimension), a **series** to split by, and a
**measure**: total cost, cost per mission (mean or median), missions, or tokens.
The dimensions are agent, model, effort, model / effort, phase (plan,
implement, iterate), "planned with", "implemented with", "iterated with",
plan → implement, operation, and status.
Filter chips narrow any dimension to one or more values. The chart and a pivot
table show the same cells with totals and the mission count (n) behind each value.
Click a bar, a column, or a table cell to list its missions. Expand a mission to
see its configured and observed settings and per-slice token categories. The
view lives in the URL hash, so you can bookmark or share any pivot, and the back
button steps through your changes.

Presets start from common questions:
- **Spend by model / agent / phase:** weekly total cost, ongoing missions included.
- **Workflow cost:** median cost per closed mission for each observed plan → implement pairing.
- **Planner × implementer:** the same comparison as a grid, so you can see whether a cheaper or stronger planner pays for itself in implementation.
- **Iteration by model:** weekly cost of the follow-up rounds after the initial implementation, split by the model that ran them.
- **Model × effort:** mean cost per closed mission for each model at each reasoning effort.

Filters apply per usage slice. A slice is one model / effort / phase within a
mission, and the slice is counted when both its own fields and its mission's
fields match. Filtering to the plan phase therefore counts only planning spend.
Per-mission measures first sum each mission's matching slices, then take the mean
or median across missions. "Planned with", "Implemented with" and "Iterated with" name the single
model / effort a phase observed: `none` if the phase never ran, `mixed` if it
ran several, and `unknown` if usage could not be attributed to a phase. Series
beyond the top seven fold into "Other". Unknown attribution is shown in grey and
never takes a series color. Unpriced values are floors and are marked `+`.
Missions without measured usage are left out and counted separately. The default
view covers missions started in the last 30 local calendar days. Undated records
are opt-in. Dates refer to mission starts, **not the dates tokens were used**.
Different tasks and small samples prevent these comparisons from establishing
equal quality or proving savings.

Dollar amounts are the **recorded API-equivalent estimates from the latest
measurement**, not subscription charges. Dashboard queries do not reprice old
usage. Re-metering a mission after changing configured prices can change its
recorded estimate, just as on the board. Codex turn context and Claude assistant
records supply observed effort; configured mission effort is never substituted.
Older measurements retain their original dollar total without guessing its
model/effort distribution. Normal subsequent metering can enrich those records.

Analytics history lives in the daemon-owned state snapshot and its backup. It
retains names, operation identity, lifecycle dates, configured settings, and
aggregate usage, **not prompts, messages, paths, or response IDs**. Deleting a
mission or operation keeps its analytics record indefinitely. Existing missions
are seeded on upgrade; missions deleted before upgrade cannot be recovered.
History syncs between upgraded paired hosts, including deletions made while a
peer was offline. Upgrade both hosts for complete history; older peers cannot
supply attribution or history they never recorded. Retention has no automatic
expiry; snapshot size and sync payload size grow with history.

The browser fetches all retained facts from `/api/facts` and pivots them
locally. It polls every 15 seconds while visible and shows the last successful
result if the daemon is unavailable. The companion reconnects after daemon
restarts. It does not expose daemon credentials or mission mutation APIs.

#### Building and developing the dashboard

Release binaries include the UI and need no Node installation at runtime.
Source installation (`./install.sh`) requires **Node.js 24 or later and npm**,
installs the locked frontend dependencies, and builds the UI before Go. Plain
`go build ./cmd/q` remains available for backend development but its analytics
command explains that UI assets are missing.

```sh
npm --prefix web/analytics ci
npm --prefix web/analytics run build
go build -tags analyticsui -o bin/q ./cmd/q
bin/q analytics --port 8765 --no-open
```

In another terminal, `npm --prefix web/analytics run dev` starts Vite with its API
proxy targeting port 8765. Set `Q_ANALYTICS_URL` to use a different companion URL.
Frontend source, lockfile, tests, and asset embedding all live in `web/analytics`;
Go facts projection and browser-server code live in `internal/analytics`; the
pivot engine is `web/analytics/src/pivot.ts`.

### Shared mission memory

q keeps short mission summaries and reusable lessons shared by agents and paired
machines. This supplements each agent's own memory. Agents receive CLI guidance
in their mission prompt and decide when to search; q does not inject old memories
into every conversation.

Shared memory is off by default. While it is off, agents are not told about it,
finishing a mission does not ask the agent to save anything, and the board shows
no sign of it; records already saved are kept and the `q memory` commands still
work. Turn it on in q's config and restart its daemon:

```json
{"featureFlags":{"memory":true,"nestedMissions":false}}
```

```sh
q memory search "worktree cleanup" --repo q
q memory search --mission ms_… --json
q memory search --operation "local dev env" --kind lesson --limit 20
q memory show mem_… --json
q memory stats
q memory stats --json
```

Keywords are case-insensitive, with all terms required. Title and tag matches
rank above body matches; ties prefer recent records. Filters match exact names
or IDs and combine with the keywords. A repo filter can use its normalized origin
URL to distinguish repositories with the same name. Results include dates and
source missions: they are agent-written historical context, and should be checked
against current code.

To save context during a mission, pass a JSON batch on stdin (or use `--file PATH`):

```sh
q memory save --file - <<'JSON'
{"records":[{"kind":"lesson","title":"A useful discovery","body":"What was learned, supporting evidence, and when it applies.","tags":["git"]}]}
JSON
```

`Q_MISSION_ID` supplies the source automatically; outside a mission, add
`--mission ms_…`. The daemon attaches mission, operation, repository, and agent
metadata. Records are either `summary` or `lesson`, with required `title` and
`body` and optional `tags`. Bodies support Markdown. Limit each complete record
(including provenance) to 16 KiB and each input batch to 128 KiB. Save no credentials
or raw transcripts. Newly saved records are immediately searchable.

`q memory update mem_… --file PATH` replaces kind, title, body, and tags using a
single JSON object; provenance stays attached. `q memory delete mem_…` removes the
record from searches on both paired machines. Every memory command supports
`--json` output. Deleting a mission does not delete its memories.

**Finishing a mission.** Shift+L, or `q mission move ms_… closed`, first asks its
existing agent to save one concise summary and any worthwhile lessons. q waits
for a successful save and a subsequent idle observation before reclaiming the
session and worktrees. A normal end-of-turn event alone is not an acknowledgment.
The command returns while capture is pending, and the card shows its progress.
Unlaunched missions finish immediately.
Finishing a nested mission also removes its card and its own session directory;
the parent workspace and any child report saved there remain available.

A busy agent is allowed to finish its current turn before the prompt is sent.
Unavailable agents, agents still in planning mode, failed delivery, and captures
that take more than five minutes leave resources intact. Press Shift+L again for
retry, skip, and cancel actions, or use:

```sh
q mission move ms_… closed --retry-capture
q mission move ms_… closed --skip-memory
q mission move ms_… closed --cancel-finish
```

Skipping memory does not authorize discarding dirty work. Dirty work or branches
that will be retained require fresh cleanup confirmation after capture; finish
again when the card says memory is saved. `--force` remains the explicit permission
to discard uncommitted changes, and an earlier permission is not carried across
the capture turn. Sending ordinary work to the agent cancels its pending finish.
A changed run or lease invalidates the old capture token. Retries cannot duplicate
a batch already saved under the same token.

Memory capture follows the Memory feature switch. Memory, Nested missions, and
Debrief editor panes all start disabled. Press `F` on the board to toggle them and save; q restarts its
daemon and reconnects. The equivalent configuration is:

```json
{"featureFlags":{"memory":false,"nestedMissions":false,"debriefPanes":false}}
```

Search requests are appended locally to `memory-queries.jsonl` in the same data
directory. Each line records the time, query filters, result count, calling mission,
and agent tool (`unknown` when no mission is available). `q memory stats` shows
daily request counts by tool; `--json` emits the grouped rows. The request log is
local to each machine and begins when this version is installed. It is not synced.

Memory lives in `memory.json` under q's configured data directory, with a previous
snapshot in `memory.json.bak`, both private to the user. The daemon is the sole
writer. Paired machines exchange a paginated revision manifest and bounded record
batches over their existing authenticated connection; the corpus is separate from
board snapshots. Offline writes converge on reconnect. Higher revisions win,
with the primary breaking ties; deletion markers prevent offline edits from
resurrecting deleted records. Deleted text may remain in the previous-file backup.
`q remote status` reports memory-sync availability separately from mission sync.
An older peer can still share missions, but must be upgraded to share memory.

There is no transcript backfill, embedding model, vector service, or external
memory provider. Start by checking whether the first twenty captured missions
help later agents recover decisions and avoid repeating discoveries.

## Nested missions

Enable Nested missions with `F` in the TUI or `featureFlags.nestedMissions` in
`~/.q-config.json` and restart the daemon. Select a launched parent and press
Shift+N to name a child and write its task brief. The child starts immediately;
the parent and children can work concurrently in the same worktrees and branches.
Children have separate agent sessions and a launch-time copy of the parent's
available history in their own `.q` directory. Their first prompt names the shared
repository paths and history file, but does not load that history into context.

From an agent or shell, create a child with:

```sh
q mission child "Update the API" --parent ms_… --prompt "Implement the API change."
```

`--parent` defaults to `$Q_MISSION_ID` inside a mission. `--draft` creates a
briefing card without launching. Tool, model, effort, and planning settings may
be overridden. Children cannot have children of their own.

A child publishes its result with `q mission result --file report.md` (or `--file -`
for stdin). The report is stored under the parent's `.q/children/` directory and
marks its card. Select the parent and press `I` to read child reports. Press `Z`
on a parent or any of its children to fold the children under the parent card,
which then shows how many it holds (`▸3`); press `Z` again to unfold. Finish or
delete every open child before cleaning up the parent. A child cleanup removes
only its own session and artifacts; shared worktrees belong to the parent.
Children remain on the parent's host while open. Parent migration and takeover
are deferred until all children are closed.
