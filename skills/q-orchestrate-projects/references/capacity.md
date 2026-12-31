# Choosing an agent for a new mission

Run `python3 -B scripts/capacity.py` from the orchestration skill directory before each add. It prints JSON, creates no mission and makes no model request. It reads the local q daemon, asks the installed Codex app server for [account rate limits](https://developers.openai.com/codex/app-server/), and checks a local Claude snapshot. The Codex account read can contact its provider. The process exits after the read or a short timeout.

## How to use the answer

1. Honor the user's provider, model, effort, spend and data restrictions first. Compare only interchangeable agents. Never infer authorization to send private data to another provider. Apply a requested split across the wave, using availability to choose the next eligible slot. Leave a pinned mission in briefing when its provider is exhausted.
2. If q reports an active refusal or a current window is fully used, exclude that provider until the reported reset and check again. When both are blocked (`wait`), keep the brief in the project file and revisit at the earlier reset. A queued card can launch immediately. The recovery watcher handles **existing failed turns** only.
3. `most-remaining` picks the higher of the two providers' **lowest** remaining percentages across five hours and seven days. For example, 75% and 8% loses to 40% and 30%. These are relative windows, not dollars or comparable token counts. `other-limited` identifies the only provider without a known block. Its capacity may still be unknown.
4. On `tie`, `incomplete` or `q-unavailable`, never interpret an absent percentage as free credit. Exclude known blocks, prefer the requested mix or inherited provider, and stagger new work if budget is tight. Report the uncertainty. Account limits can be shared across machines, and recently queued work may take time to register. Check the execution host if it uses a different account.
5. Use `"$Q" models` to select an available model and effort. When changing providers pass **all three** of `--tool`, `--model` and `--effort` explicitly because q inherits them independently. Inspect the new card before queuing if compatibility is uncertain. Record the choice and reason. The helper never changes existing missions, account settings or watcher evidence.

## Claude setup

q sees Claude refusals. For percentages, opt in to capturing [Claude Code status-line input](https://code.claude.com/docs/en/statusline) on the same machine and account. The fields may be absent until after a response, or on unsupported plans. Do not read credential files, send test prompts or scrape the terminal.

With the user's permission, add the following to a Bash status-line script. If a script already reads stdin into a variable, reuse that variable and keep the existing rendering. Do not replace a user's settings automatically.

```bash
input=$(cat)
helper="$HOME/.codex/skills/q-orchestrate-projects/scripts/capacity.py"
printf '%s' "$input" | python3 -B "$helper" --record-claude || :
# Continue rendering the existing status line from "$input".
```

For a new status line, add `printf 'Claude'` as a minimal renderer and configure Claude Code to run the script. Adjust the path for a different installation. Avoid shell tracing. The recorder stores only numeric window usage, reset times and capture time in `$XDG_STATE_HOME/q/claude-capacity.json` (default `~/.local/state/q/`, file mode 0600). It never saves the full input. A missing window, expired reset or capture older than ten minutes cannot win a percentage comparison. Capture time reflects the last status-line update, which may repeat an earlier reading. Remove the capture line and snapshot to disable or before changing accounts.
