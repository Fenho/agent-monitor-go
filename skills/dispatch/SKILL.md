---
name: dispatch
description: Plan and delegate approved tasks as a project orchestrator. Use for dispatch, handoff, incoming [report] messages and worker status.
---

# Dispatch

Before planning or launching, run `agent-monitor project` in the working directory.
It resolves the main checkout via `git rev-parse --git-common-dir` and prints the
canonical path and the project notes filename. Read that file if present and check
that its first line matches the path. Also read `models.md` and `rules.md` in
`${XDG_CONFIG_HOME:-~/.config}/agent-monitor/` if present. Apply these preferences
to the workflow. Commented examples are inactive. Never put private notes in the repo.

## Plan and agree

Keep plans and decisions on disk so the orchestrator or worker can restart.
Use the project's convention or plans/<task>.md. Include the goal, decisions,
acceptance checks and proof. Explore open questions with subagents and run the
council skill on the draft. Obtain user approval before launching. For an
already approved plan proceed with the agreed scope.

Use this one-screen brief for approval and completion. Keep it in plain
language. Include at most five checks, each capable of exposing a failure
of the goal. Revise an unclear brief before asking for approval.

```md
**<task id> — <title>**
Goal — <what changes and for whom>
Why — <what goes wrong today>
Out of scope — <deliberate exclusions>
Proof
1. <observable result> (<test, screenshot, video, URL or command>)
Decisions for you — <each with a recommendation, or none>
Risk — <low, medium or high, worst realistic failure and rollback>
Size — <areas, migration, agent time from scorecard or labeled guess,
        user decisions and review time, outside waits>
Council — <sign-offs, strongest dissent and how it was resolved>
Plan — <path>
```

## Choose a worker

Run `agent-monitor usage`. Among installed, available CLIs (claude, agy,
codex), prefer capacity in both the short and weekly windows. Protect your
own capacity. Unknown usage means check availability. With no model preferences
use the CLI default and omit model and effort flags.

Check `${DATA_DIR:-~/.local/share/agent-monitor}/scorecard.md`. Compare
models and effort for the same task type. Rounds count done reports, blocked
counts requests for help, and verdicts include rejections and later bugs.
Treat sparse results as uncertain. Working time excludes measured waits.
Ready time runs from report to ship. Older rows may lack Waited or Effort.
For large read-only questions when quota is tight, write a question file and
run the council helper from the checkout with choices ordered by capacity.

## Launch

Use separate worktrees or serialize overlapping tasks. Write a prompt in a
private temporary file outside the checkout. Name the approved plan as the
contract and paste its proof checks in order. Never paraphrase the plan into
the prompt. Require the worker to give a
location for each result. Use a short unique window name and a one-word type
such as backend, ui, bug, refactor, plan, research, game, infra or other. Run one plain command
from the project, without redirects, pipes or shell wrappers.

```sh
agent-monitor dispatch <name> --type <type> --cli <cli> --dir <worktree> --prompt-file <file>
```

Directory defaults to the current directory. Add `--model <model>` and
`--effort <level>` when configured. Only use `--mcp <server>` for Claude
with explicit user approval. Leave trust prompts to the user.
Dispatch marks you as orchestrator and adds the reporting protocol. Say what
you launched, CLI, model and why, including any quota trade-off.

## Reports and recovery

- On done, review the worker's unmerged work per [review.md](review.md)
  before presenting proof. Skip if council skipped a small obvious plan,
  unless changes touch secrets, other processes or files outside the repo.
  Once settled, read the proof and present the original checks with
  locations and gaps, then the Review summary. Only the user judges whether an unanswered
  check is acceptable and decides whether to ship. Keep your context
  small by relying on plans, records and proof instead of worker transcripts.
- Relay blocked reports. Only answer decisions already recorded in the plan.
  The user answers new questions in the worker window. To forward their fixes
  use `tmux send-keys -t '=<session>:<name>' -l '<text>'`, wait 0.3 seconds,
  then send Enter separately. Under Rex use the recorded IDs with
  `printf %s '<text>' | rex send -s <session> -b <block>`, then wait 0.3
  seconds before `rex send-key -s <session> -b <block> enter`. Expect a new report.
- For status read this session's records in the data directory under reports/
  (rex/reports/ on Rex). Use the session printed at dispatch. Codex's
  shared server can give a different session via tmux display-message.
  Dashboard access is prefix+a in tmux. Rex starts watch on dispatch,
  saves reports to a bare shell without typing them, and needs Remote Control
  enabled for cross-session dashboard jumps.
- Watch flags usage limits. Confirm the pane actually stopped with
  `tmux capture-pane -p -t '=<session>:<name>'` or the corresponding Rex view.
  Check usage again, then run `agent-monitor handoff <name> --cli <cli>`
  with configured model and effort options. This resumes the original task
  from disk and retains rounds and history. Explain the switch. If your own
  quota is running low, warn the user so they can restart you.
