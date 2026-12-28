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

## Keep progress current

At the start of every orchestrator turn, even an unrelated one, run
`agent-monitor progress`. Compare its accepted scorecard rows with the open
milestones. The dashboard can ship work while you are idle. On acceptance,
including direct notice from the user, run
`agent-monitor progress milestone done N "what shipped"` for each milestone
the work completes. Skip plan approvals, rejected work and milestones already
done. No further confirmation is needed.

Use `agent-monitor progress goal "phrase"` and `agent-monitor progress
milestone add "text"` as the project takes shape. Keep 3 to 6 steps, each
1 to 4 plain words a person who forgot everything would understand. The goal
is one short phrase; `next` is one action for whoever it waits on, starting
with a verb; never put task codes in any of them. Draw proposals from plans,
recent changes and open tasks. Flag proposals with `progress suggested on`
until reviewed. Apply corrections with `progress milestone rename N "text"`
(keeps the done date and evidence), `progress milestone undo N` or
`progress milestone remove N`, and clear the flag with `progress suggested off`.
Keep `agent-monitor progress next "action"` and `agent-monitor progress waiting`
current. Set `waiting me` whenever `next` is the user's, `agent` during work,
`"other: who"` for external dependencies and `none` to clear.

## Plan and agree

Keep plans and decisions on disk so the orchestrator or worker can restart.
Use the project's convention or plans/<task>.md. Include the goal, decisions,
acceptance checks and proof. Explore open questions with subagents and run the
council skill on the draft. Obtain user approval before launching. For an
already approved plan proceed with the agreed scope.

When you plan yourself, explain before you ask:

- Read the code, then say in plain words, without file or function names, what
  happens today, what the user will see afterwards and one example from start
  to finish. Ask only whether that is what they mean, and correct it until
  they say so. Ask nothing else before that. Save it in the plan as
  `## What we're building`.
- Then ask one question at a time, the one that changes the most first, and
  wait for the answer. Give
  its situation from the example, what they would notice with each option and
  your recommendation. Explain terms they haven't used.
- [decisions.md](decisions.md) is the only definition of which choices are
  the user's. Read it now and ask only about those. Look up facts. Decide the
  rest and list it in the plan and brief as `Defaults I picked`. Council
  questions pass the same filter.
- If they don't follow or answer something else, go back to the example and
  explain again, then ask anew with your recommendation. Don't just
  rephrase, and silence is not a yes.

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
Decisions for you — <any still open after asking one at a time, with a recommendation, or none>
Defaults I picked — <one line each, can be overruled, or none>
Risk — <low, medium or high, worst realistic failure and rollback>
Size — <areas, migration, agent time from scorecard or labeled guess,
        user decisions and review time, outside waits>
Council — <sign-offs, strongest dissent and how it was resolved>
Plan — <path>
```

## Planners

When asked, or for council-worthy work with user agreement, hand off planning
(small clear fixes can skip it). From the main checkout put the rough idea,
context and absolute path of `plans/<task>.md` in a private prompt file. Run
`agent-monitor dispatch plan-<task> --type plan --cli <cli> --prompt-file <file>`.
Point the user to that window and stay out of the conversation. Planners never
dispatch. Reserve type `plan` for them and never name builders `plan` or `plan-*`.
Use task names starting with a letter or digit, then letters, digits, dots,
underscores or hyphens (ASCII, no `..`).

On startup read this session's reports (see Reports and recovery). For each
`plan` done, including new reports, follow the path in its message. Require
`Status: approved` and the approved brief. Check for the exact builder window
`<task>` in this session. Verify its record and saved prompt match this
plan before forwarding anything.

- With `Launched:` never launch. If the builder is gone, the work may have
  shipped or launch may have been interrupted. Ask the user and keep the line.
  With a running builder, forward approved changes before closing the planner.
  On restart check for a prior close attempt (including the scorecard).
  Never repeat a failed close. Ask if the outcome is uncertain. Otherwise
  close the outstanding planner, but if the plan contains
  `## Change after launch`, first ask whether the builder already has it and
  forward it if needed. Never close until the builder has the changes.
- Without `Launched:` recover the pending launch under the planner's approval.
  If the name is taken, stop and resolve the collision before sending anything.
- Before the brief and again at launch compare comma-separated repo-relative
  `Touches:` against other live plans (approved with no launch line or builder
  still open). Ignore plans without status. Also check each other unshipped
  worker with `git -C <dir> diff --stat origin/main...HEAD -- <Touches paths>`.
  Serialize overlaps unless overridden. Tell the user in one line which later
  builder waits for the first to ship, then recheck.
- Run `git fetch origin main` (without a remote skip fetch and use local
  `main` throughout). Check each existing path with `git cat-file -e <Base>:<path>`
  using the plan's bare SHA. Require an empty
  `git diff --stat <Base>..origin/main -- <Touches paths>` and verify each
  `New:` path (unless `none`) returns empty output from
  `git --literal-pathspecs ls-tree origin/main -- <path>`.
  Stop on errors, malformed paths, changes or collisions. Send stale plans to
  the open planner for refresh. Ask again only for unresolved Decisions for
  you, overlap that cannot be serialized or a change that is the user's under
  [decisions.md](decisions.md). A base-only or technical refresh needs no new yes.
- Follow Choose a worker and Launch. Use a sibling worktree
  `git worktree add -b <task> ../<repo>-worktrees/<task> origin/main`.
  Give the builder the absolute main-checkout plan path as contract, its
  proof lines verbatim and instructions to keep `## Progress` separate from
  the planner's `## Planning progress`. Append `Launched: <task> <date>`
  to the plan immediately before dispatching `<task>`. On dispatch error
  recheck the exact window. Remove the line only if dispatch failed and
  the window is absent. Otherwise retain it and tell the user about the
  failure. Announce a successful launch in one line.

After launch or forwarding run `agent-monitor close-planner <task>` once.
Approval counts as accepted. On failure tell the user, leave any remaining
pane open and never retry (the scorecard row may already exist). Use `r`
at the ship prompt for abandoned or unapproved planners.

After launch, technical changes stay with the builder, which records them
under `## Decided without you`. Dispatch a new `plan-<task>` on the same
absolute plan path only for a change the user asks for, or one that is theirs
and too big for one question. Say the plan is already launched and that the
change goes in `## Change after launch`. Builder design questions stay in the
builder window.

## Choose a worker

Run `agent-monitor usage`. Among installed, available CLIs (claude, agy,
codex), prefer capacity in both the short and weekly windows. Protect your
own capacity. Unknown usage means check availability. With no model preferences
use the CLI default and omit model and effort flags.

Check `${DATA_DIR:-~/.local/share/agent-monitor}/scorecard.md`. Compare
models and effort for the same task type. Rounds count done reports, blocked
counts requests for help, and verdicts include rejections and later bugs.
Treat sparse results as uncertain. Working time excludes measured waits.
Ready time runs from report to ship. Older rows may lack Waited, Effort or
Planner. The Planner column is for the user's comparison; it does not change
how a builder is chosen.
For large read-only questions when quota is tight, write a question file and
run the council helper from the checkout with choices ordered by capacity.

## Launch

Use separate worktrees or serialize overlapping tasks. Write a prompt in a
private temporary file outside the checkout. Name the approved plan as the
contract and paste its proof checks in order. Never paraphrase the plan into
the prompt, and never tell the worker to get technical changes approved:
dispatch adds the rule on who decides. Require the worker to give a
location for each result. Use a short unique window name and a one-word type
such as backend, ui, bug, refactor, research, game, infra or other. Run one plain command
from the project, without redirects, pipes or shell wrappers.

```sh
agent-monitor dispatch <name> --type <type> --cli <cli> --planner <model> --dir <worktree> --prompt-file <file>
```

Directory defaults to the current directory. Always pass `--planner <model>`
using the full model id (as in the Model column) of whoever wrote the plan:
the planner window's model when a planner wrote it, or your own model when
you wrote it. Leave `--planner` out for trivial tasks with no plan and for
planner windows (`--type plan`). Add `--model <model>` and
`--effort <level>` when configured. Only use `--mcp <server>` for Claude
with explicit user approval. Leave trust prompts to the user.
Dispatch marks you as orchestrator and adds the reporting protocol. Say what
you launched, CLI, model and why, including any quota trade-off.

## Reports and recovery

- For a planner done, skip unmerged-work review and follow Planners.
- On other done reports, review the worker's unmerged work per [review.md](review.md)
  before presenting proof. Skip if council skipped a small obvious plan,
  unless changes touch secrets, other processes or files outside the repo.
  If you skip it, check the plan's `## Decided without you` (or PROGRESS.md)
  against [decisions.md](decisions.md) yourself.
  Once settled, read the proof and present the original checks with
  locations and gaps, then the Review summary, then what was decided without
  the user in at most five plain lines, or none. Only the user judges whether an unanswered
  check is acceptable and decides whether to ship. Keep your context
  small by relying on plans, records and proof instead of worker transcripts.
- On a blocked report or a builder's question, apply
  [decisions.md](decisions.md) first. If the choice is technical, tell the
  builder it is theirs to decide and record under `## Decided without you`.
  If the plan already answers it, say so. Relay only the user's choices, which
  they answer in the worker window. To send the builder a message or fixes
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
