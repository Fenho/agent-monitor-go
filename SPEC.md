# agent-monitor — behavioral specification

This document is the **implementation target** for this project. The code is
written against this spec, which describes *what* the tool does (its features,
interfaces, data formats, and on-disk layout) — not *how* any prior version was
implemented. This is a clean-room reimplementation: a ground-up Go program built
from this behavioral description, sharing no source with any earlier prototype.

The spec deliberately captures only non-expressive facts — feature set, key
bindings, terminal-state semantics, the tmux/Claude-Code integration surface,
and the file formats this tool itself defines and owns.

---

## 1. Concept

A Kanban-style terminal UI for monitoring and managing AI coding agents
(Claude Code, Antigravity CLI `agy`, Gemini CLI `gemini`, and Codex CLI `codex`) running across
tmux sessions, or Rex sessions (§4c). One tmux session = one *project* (a board row) with one
**orchestrator** agent the user talks to; it launches task-specific **worker**
agents in new windows of the same session, and they report back (§4b). Each
agent is a card; a worker's column is derived from its state and report (§4).
Antigravity and Gemini cards display blue dots, and Codex cards display purple dots.

Runs as a tmux popup. macOS first (uses `afplay` for sound). Shells out to
`tmux`, and optionally `gh` (PR resolution) and `terminal-notifier`.

## 2. Agent discovery (tmux)

- Enumerate panes across all sessions (`tmux list-panes -a`).
- A pane is an **agent** when its process tree contains a supported interactive
  agent CLI: Claude Code (`claude`), Antigravity CLI (`agy` / `antigravity`),
  Gemini CLI (`gemini`), or Codex CLI (`codex`). Management subcommands and helper binaries are
  excluded.
- Other long-running foreground processes (dev servers, build tools) render as
  **apps** (⚡) under their window, but are not agents.
- For each agent capture: kind, pane id, session name, window index/name,
  current path, git branch (cached per directory per refresh), pid, start time.
  For Antigravity agents, the active conversation id is resolved from the
  process's open conversation DB/lock and its title/status from
  `~/.gemini/antigravity-cli/conversation_summaries.db` when available.
- Each agent's **reasoning effort** is read during the scan and shown on its
  card after the label (`low`, `med`, `high`, `xhigh`, `max`; unknown shows
  nothing; Gemini CLI is not read). The dashboard never changes it.
  - Claude Code: the session id from `~/.claude/sessions/<pid>.json`
    (`CLAUDE_CONFIG_DIR`; for a pane attached to a background job, the job's
    session), then `effort.level` in
    `~/.cache/agent-usage/claude-sessions/<session id>.json`, the status line
    input, which the user's status line script must save there.
  - Codex: `effort` of the last `turn_context` record in the thread's rollout
    file under `~/.codex/sessions` (`CODEX_HOME`; the thread id comes from the
    hook or the pane title), else `model_reasoning_effort` in `config.toml`.
  - Antigravity: the suffix of the model last selected in the process's own log
    (`Gemini 4 Neon (High)`), else its `--effort` flag.
  - Rollouts and logs are read incrementally, only the lines added since the
    previous scan.
- A session whose name contains `reviewing` (case-insensitive) belongs to
  **Review** mode; all others to **Main** mode.

## 3. Terminal-state model

Each agent has exactly one state, with an icon, a color, and escalation:

| State    | Icon          | Color                              | Meaning                              |
|----------|---------------|------------------------------------|--------------------------------------|
| THINKING | braille spin  | green (animated)                   | processing                           |
| WAITING  | ◆             | yellow → orange → red (over time)  | needs input/approval                 |
| DONE     | ✓             | magenta → yellow → orange → red    | finished, not yet seen by the user   |
| IDLE     | ○             | dim                                | idle, acknowledged                   |
| UNKNOWN  | ?             | dim                                | no state data                        |

DONE clears when the user jumps to the agent (Enter) or when its pane is
currently visible.

State is resolved two ways:
1. **Hooks** — a companion hook writes a per-session state file on Claude Code
   lifecycle events (prompt submit, post-tool-use, stop, notification).
   Codex writes pane state via `hook codex`, and its `SessionStart` event
   associates the conversation ID with the pane for crash recovery.
2. **Pane-scan fallback** — on each refresh, for any agent whose hook state is
   idle/unknown or whose `thinking` is >60s stale, capture the pane tail: a
   spinner glyph ⇒ THINKING; a permission prompt (`❯ 1. Yes`) ⇒ WAITING;
   otherwise trust the file. Catches transitions hooks miss.

### State file format (owned by this tool)

`$STATE_DIR/<session_id>` — one file per Claude session, written by the hook.
This project defines the format; it is plain `key=value` lines, e.g.
`state=thinking` / `ts=<unix>`. The hook and the dashboard are the only
readers/writers.

## 4. Board: projects × columns

One tmux session = one *project* (a board row). Columns, left to right:
ORCHESTRATOR | WORKING | NEEDS YOU | READY. Nothing is moved by hand.

- Roles persist in `$DATA_DIR/stages` (`<pane id>=<ROLE>` lines, `ORCHESTRATOR`
  or `STANDING` only; absent = worker; dead panes pruned; old `PLANNING` /
  `REVIEWING` lines are ignored). `o` toggles ORCHESTRATOR on the selected
  agent; a project has at most one, so setting one clears the previous. The
  dashboard reloads the file on every refresh, since the CLI (§4b) writes it
  too.
- The orchestrator is the ORCHESTRATOR column. A worker (any other
  non-standing agent) is placed by, in order: state THINKING → WORKING; state
  WAITING → NEEDS YOU; latest report `done` → READY; latest report `blocked`
  → NEEDS YOU; anything else (idle, unseen DONE, unknown, no report) → NEEDS
  YOU, since a worker that stopped without reporting is waiting on a human. A
  running agent overrides any report. A resumed worker that stops without
  reporting again still shows its old `done`.
- A worker card has a second, dim line with its report message (only when
  there is one: a freshly dispatched worker has a record but no report).
- The orchestrator's card has a second line while reports haven't reached it:
  `N reports waiting`, `N reports unsent` (§4b, Delivery).
- `f` on a worker asks `Ship <task>? y accepted · r rejected · any other key
  cancels` and *ships* it: the card disappears from the board at once while, in
  the background, a row with that verdict is appended to
  `$DATA_DIR/scorecard.md` (see below), the pane is killed and its record
  deleted. The row is written first; if that fails the pane is left alone, and
  if shipping fails the card returns with the error. Then
  ship cleans up the worker's git worktree (§4b, *Worktree cleanup*) and shows
  one line per outcome in the footer (`removed worktree …`, `removed branch …`,
  `kept worktree: <reason>`, `kept branch …`). Quitting (`q`/`Esc`) or jumping
  while a ship is still running waits for it (`finishing ship…`); `Ctrl+C`
  still quits at once.
  `f` does nothing on orchestrators and standing agents.
- Scorecard rows are `| Shipped | Session | Task | Type | CLI | Model | Effort | Rounds
  | Blocked | Verdict | Branch | Working | Waited | Ready | Total | Planner |`, so the orchestrator can
  route task types to the CLI/model that does them best and the user can compare
  same-model vs mixed-model planning. Task, CLI, Model, Effort,
  Type, Planner, Rounds and Blocked come from the worker's record (§4b); without one, Task is the
  agent title, CLI comes from its kind (`claude`, `agy`, `gemini`, `codex`), Model is
  `?`, Effort, Type and Planner empty (never guessed; `plan` rows leave Planner empty), Rounds and Blocked 0. (`history.md` is an archive, no longer written.) Total is ship time minus the task's start; Ready is ship time minus
  the report time when the report is `done`, else 0; Waited is the record's `waited` (seconds a hook saw the worker out of work before its first `done`, from dispatch on; Codex has no hooks); Working is the rest. The
  start is the Claude process's start, or the oldest line of
  `$DATA_DIR/stage-events` for the pane if older (that journal, `<unix> <pane
  id> <ROLE>` per role change, backdates agents resumed after a crash). If
  `scorecard.md` has a table with a different header, a new table is started
  below it.
- `s` toggles STANDING: an always-on agent (e.g. a trainer) that never
  advances. Standing agents leave their project row and are listed, from every
  session, in a STANDING row under FREE.
- A FREE row on top lists sessions with no agent; `Enter` there jumps to the
  session's first window, top-left pane.
- A BACKGROUND row lists Claude background jobs (`claude agents --json`, kind
  `background`) that no pane is attached to, with their folder. They belong to
  no session: Claude doesn't record which one started them. `Enter` attaches
  one (`claude attach -- <session id>`) in a new window of the session the
  dashboard was opened from. A job a pane is attached to shows as that pane's
  card instead.
- Rows are FREE, STANDING, BACKGROUND (each only when non-empty), then every
  project with a non-standing agent. `j/k` move between rows, `h/l` within one.
- On open, select the current tmux pane's agent, then the most recently
  visited live agent if the current pane has no card. With no matching visit,
  open on the first project. Dashboard opens, jumps and `seen` hooks record
  visits.
- Typing a card's address jumps to it: `<row><col>` (row 0-6 among project
  rows, column 0-3), plus a third digit for the task when the cell holds several.
  `7<i>` is the i-th BACKGROUND job, `8<i>` the i-th STANDING agent, `9<i>` the
  i-th FREE session. `Esc`
  cancels a half-typed address.

## 4a. Crash recovery (save / restore)

`agent-monitor save` and `agent-monitor restore` run as tmux-resurrect's
`@resurrect-hook-post-save-all` / `@resurrect-hook-post-restore-all` hooks.
Resurrect brings back sessions, windows and panes. These hooks resume the
agent conversations in those panes.

- **save** writes `$DATA_DIR/resume`: per agent, its position (session, window
  index, pane index), old pane id, session/conversation id (from
  `~/.claude/sessions/<pid>.json` for Claude, the open conversation DB for
  Antigravity, or the `SessionStart` hook for Codex), cwd, task start, and
  agent kind. Codex panes without a recorded session ID are skipped. A save
  with no recoverable agents keeps the previous file.
- **restore** finds each saved position among the restored panes and, unless an
  agent already runs there, types `cd <cwd> && claude --resume <id>`,
  `agy --remote-control --resume <id>` (or `agy --remote-control --continue`), `gemini --resume [<id>]`, or `codex resume -- <id>`. It
  then re-keys `stages`, `stage-events` and `reports/` to the new pane ids
  (dropping unsaved ones) and journals each task's original start, so shipped
  time still counts from before the crash.

## 4b. Orchestrator workflow (dispatch / report / role / handoff)

- `agent-monitor dispatch <name> [--dir <path>] [--cli claude|agy|codex] [--model <model>] [--effort <level>] [--type <task type>] [--planner <model>] [--mcp <server>]...`, prompt on stdin or from `--prompt-file <path>`, is run by
  the orchestrator from its Bash tool (so `$TMUX_PANE` is its pane; under Codex,
  whose shared daemon has another pane's `$TMUX_PANE`, the pane whose title starts
  with `$CODEX_THREAD_ID`, shortened to 29 characters plus "..."). It marks
  the caller as its session's orchestrator, fails if the session already has a
  window called `<name>`, writes `$DATA_DIR/prompts/<session>-<name>-<unix>.md`
  (the prompt plus the worker protocol: work in the window, ask the user only
  for choices that are theirs, verify with a fresh subagent, then
  `report done|blocked`). Builder and planner prompts both end with
  `skills/dispatch/decisions.md`, embedded in the binary and the only
  definition of which choices are the user's; the skills point to that file.
  Technical departures from the plan need no approval: the builder records them
  under `## Decided without you` in the plan (or PROGRESS.md) for the reviewer
  and the user. It then opens a new window `<name>` in that session (`--dir`, default the
  caller's cwd) running `claude --permission-mode auto -n <name> [--model <m>]
  "<prompt>"` (`--cli claude`) or `command agy --mode auto [--model <m>]
  -i "<prompt>"` (`--cli agy`, the default; `-i` takes the next token, so the prompt stays
  last, and agy has no `-n`), or `codex [--model <m>] -- "<prompt>"`
  (`--cli codex`, using its configured permissions). `--model` and `--type` match
  `^[A-Za-z0-9._:-]+$`. `--effort` is one of `low`, `medium`, `high`, `xhigh`, `max`
  (anything else is an error) and is passed in each CLI's form: `--effort <level>` to
  claude and agy, `-c 'model_reasoning_effort="<level>"'` to codex; omitted, the CLI
  keeps its default and the record's `effort` stays empty. Each `--mcp` pre-approves one of the project's `.mcp.json` servers through
  `--settings '{"enabledMcpjsonServers":[...]}'`: a new worktree is a new path,
  so Claude would stop to ask again, and it ignores approvals written in the
  project's own settings files; it is an error with `--cli codex` or
  `--cli agy`. agy uses its own `agy mcp` config. agy trusts exact folders only, so for `--cli agy`
  in a git worktree whose main checkout is in agy's `trustedWorkspaces`
  (`~/.gemini/antigravity-cli/settings.json`; case-insensitive), dispatch adds
  `--settings '{"trustedWorkspaces":["<dir>"]}'` before `-i`: trust for that
  session only, never saved. Any other case gets no flag.
- **Remote control for agy** (dispatch and handoff): it starts off. `command`
  skips a user's `agy` shell function or alias, which may add `--remote-control`:
  next to `-i`, agy can then open a second conversation and show that one, so
  the task never appears. The printed launch line ends with "remote control is
  off: type /remote-control in its window". Nothing is typed into a running agy:
  a permission prompt can appear between any screen check and the Enter, which
  would approve the command. `--settings` rejects `remoteControlEnabled` (agy
  1.6.3), so it can't be turned on at launch either.
- Type `plan` requires a `plan-<task>` name. The planner remains a worker
  and reports done after explicit approval of the brief. Dispatch refuses
  calls from a planner record before marking roles, unless the pane is
  already marked orchestrator. The dispatch skill coordinates builder launch.
  Its instructions make it explain the feature and get it confirmed before
  asking anything, then ask one question at a time with context.
- `agent-monitor close-planner <task>` requires a marked orchestrator,
  a done, idle `plan-<task>` agent with a matching planner record and a
  builder window `<task>` with a non-planner record in the same session.
  The planner's `plans/<task>.md` must say `Status: approved` and
  `Launched: <task> <date>`. It ships the planner as accepted without
  worktree cleanup. Report failures without retrying to avoid duplicate rows.
- The worker's record is the report file `$DATA_DIR/reports/<pane id without
  %>`. Dispatch creates it with `task`, `cli`, `model`, `effort`, `type`, `planner` (empty when omitted or on type `plan`), `dispatched`
  (unix), `session`, `window`, `dir` (the canonical path, symlinks resolved, of the
  directory the worker was dispatched into; handoff keeps it; older records
  have none) and an empty `status`; an empty status counts as no report.
- **Worktree cleanup** (on ship, after the pane is closed). The worker's `dir`
  is moved to the macOS Trash (`~/.Trash/<folder>-<date>-<time>`, never onto something
  already there), its own git entry (`<common dir>/worktrees/<name>`, not a global
  `git worktree prune`) is removed, and its local branch is deleted, only if ALL hold; otherwise
  nothing is touched and the footer says why:
  - the record has a `dir`; `dir` is the top of a *linked* worktree (git dir ≠
    common dir; never a main checkout), not locked, with no submodules and no other worktree inside it, on a branch
    (not detached);
  - no other record (they all belong to unshipped workers) has the same `dir`, or one
    inside it or around it,
    and an unreadable record counts as one that does; no pane other than
    the shipped one's, in tmux or (when running) Rex, orchestrator included,
    has its cwd inside it;
  - `git status --porcelain --untracked-files=all` is empty and `git ls-files -v`
    shows no `assume-unchanged` (lowercase) or `skip-worktree` (`S`) file.
    Ignored files do not block (node_modules, `.env`, build output): the Trash
    is the safety net for them;
  - the work is on the remote main, after `git fetch origin main`: the branch
    tip is an ancestor of the fetched SHA, or (GitHub only) `gh pr view
    <branch> --json state,baseRefName,headRefOid,mergeCommit` says MERGED into
    `main`, `headRefOid` equals the tip now, and the merge commit is an
    ancestor of the fetched main. No `git cherry` test: it misses conflict
    resolutions. Any git/gh failure keeps.
  Just before the move, the pane check, HEAD and cleanliness are checked
  again. The move is a rename (a Trash on another volume keeps the worktree);
  the branch is then deleted with `git update-ref -d refs/heads/<branch>
  <checked tip>`, which fails (`kept branch …: moved`) if it moved, and `main`
  or `master` are never deleted. No remote branch is ever deleted. Not
  cleaned: workers shipped before this existed. No lock against a dispatch
  racing the ship; the Trash makes that recoverable.
- `agent-monitor report <done|blocked> <message...>` is run by a worker from
  its pane. It updates the record (`status`, `ts`, `session`, `window`, `msg`:
  key=value lines, `msg` on one line), keeps the other keys, adds 1 to
  `rounds` when the status is `done` or to `blocked` when it is `blocked`. If the
  session has an orchestrator besides the caller it also sets `pending=waiting`,
  `pending_at` (unix ns) and `session_key`, and starts `deliver`.
- **Delivery.** `agent-monitor deliver` (detached; `flock` on
  `$DATA_DIR/deliver.lock`, a second one exits 0) is the only thing that types
  reports: `[report] <window> <status>: <msg>`, built from the record when it is
  typed. Every 2 s it offers each orchestrator the oldest waiting record, and it
  exits when none waits, checking once more after it lets go of the lock.
  `report` and every `watch` pass with something waiting, `typing` or, for a day,
  `unsent` start it.
  - Typed only if, in two looks in a row: an agent CLI is in the pane's
    foreground; no tmux copy mode; the state (§3, as the dashboard resolves it)
    is IDLE or DONE (a panel beside a Codex chat is not read for it), or a
    WAITING older than a minute with an idle screen (no hook fires when a
    question is dismissed with Esc; not for agy); and the prompt is empty. A full
    scan must agree.
  - The prompt is the text between the last two `─` borders, after `❯` (Claude),
    `›` (Codex) or `>` (agy). Codex 0.180 shades the box instead when it knows
    the terminal's background: a blank shaded row, `›` (not dim, as in messages
    already sent), a blank shaded row, then only footer rows. The row
    above it is blank or the low-usage notice (`⚠`, far to the right). With a panel
    beside the chat (a dim `│` down every row) only the left part is read, and
    only while the panel's last row says `focus sidebar`: the chat has the focus.
    Shaded and
    without its placeholder, it holds. Dim text is
    a placeholder; agy's has the colour its status line ends with. Anything else
    holds: text, chips, shell mode, a menu, agy's attached files above the box or
    menu below it, no box, another CLI.
  - Vim keys: in normal mode (Codex shows it; Claude and agy show no `-- INSERT
    --` though their settings say vim) `i` is pressed first. Unclear: held.
  - `pending=typing` and `typed=<the line>`, type, 1.5 s, look; then look again
    every 2 s for up to 60 s until Enter can be pressed: same process, turn over, no
    menu open next to the box, and a box with just this line (whitespace ignored),
    or with parts of it folded into pasted-text chips (at most one per KiB; after
    the first look only Codex's, whose label must give the line's length). Until then nothing else is
    typed into that orchestrator. After 60 s, or as soon as the box holds anything
    but the start of the line, `pending=unsent`; nothing is erased.
  - `entered=<the CLI's pid>` is saved, the prompt looked at once more, and Enter
    pressed only if all of that still holds; otherwise `entered` is put back. The mark is cleared when
    that process's prompt is empty, or shows without the line while a turn runs. While it still holds just the line, Enter is pressed again, at least 5 s
    apart and three times at most.
  - A line found `typing` when `deliver` starts (a crash) is looked for the same way;
    an `unsent` one gets one look and one Enter per `deliver`, or per minute while it
    runs, for a day, and only if the box holds the exact line: a chip may be the
    user's. The line of a report that was since replaced or cleared (not shipped) is still
    submitted, before any other: it would hold them up. A line is never typed twice.
  - No orchestrator, or a shell in front: the mark is cleared, nothing typed.
    Another program in front (the user's editor) holds it.
  - A new report from the same worker replaces a waiting one. `handoff`, ship and
    a worker that no longer shows its usage limit drop it; `move` carries it,
    and `deliver` holds a shared lock on `$DATA_DIR/move.lock` for each look at an
    orchestrator, with the keys it presses then, and lets go of it between looks
    (skipping them while `move` or orchestrator handoff holds the exclusive lock).
  - Records are changed under `$DATA_DIR/reports.lock`.
- Reports of panes that are no longer live are deleted after a refresh, unless
  still waiting to be delivered (or unsent, for a day); the
  scan JSON shows each agent's latest report.


- `agent-monitor role` prints the calling pane's role: `orchestrator` or
  `standing` (its stage), `worker` (it has a report record) or `none`. Agents
  check it before their first task, so a fresh session in the orchestrator's
  pane plans and dispatches instead of building.
- `agent-monitor handoff <name> [--cli] [--model] [--effort]` is for a worker whose CLI ran
  out of usage or crashed mid-task. It respawns window `<name>`'s pane in the
  caller's session (same pane id, so the card and record stay) on the new CLI,
  from the pane's cwd, with a new prompt file: the newest saved prompt's task
  (cut before the worker protocol and after any earlier takeover preamble)
  under orders to continue from the Progress and `## Decided without you` sections, `git log`, `git status`
  and `git diff`, plus the worker protocol. The record's status and message are
  cleared, `planner` is kept unchanged, and `cli`/`model`/`effort` become `old→new` (an omitted `--effort` reads `default` in a change, and stays empty if never changed). The worker protocol has workers
  commit each step and keep the plan's `## Progress` section current for this.
  Planners instead resume the conversation from `## Planning progress` in
  the plan, with the planner protocol and no git inspection orders.
- **Orchestrator handoff (`H` on the dashboard):** only active when the selected
  card is a non-background `ORCHESTRATOR` with a pane. Opens immediately with
  installed CLIs (`claude`, `codex`, `agy`) and any cached usage, starting a
  background usage read to fill in updates. Uses the chosen CLI's default model
  and effort. Confirmation shows the old conversation file (Claude via
  `~/.claude/sessions/<pid>.json` and `projects/*/<id>.jsonl`; Codex via its
  rollout file; agy via a readable transcript in its brain folder) and warns in
  one line that the new CLI's provider will read it—or states that no old
  conversation file was found. Execution runs in a detached
  `agent-monitor handoff-orchestrator` child process (`Setsid`, stdio `/dev/null`)
  so closing the popup mid-switch cannot leave two orchestrators or none, and
  the dashboard ignores `ctrl+c` and `q` until it finishes. The helper waits
  briefly for an exclusive lock on `$DATA_DIR/move.lock`, checks that the
  orchestrator's turn is over with an empty prompt (deliver's checks; a
  usage-limit line via `usageLimitOf`—stripping any Codex side panel—skips only
  the turn-over check and requires either a readable empty input box or a known
  inline limit menu, so typed text, unreadable boxes such as a focused Codex
  side panel or a draft ending in a blank line, and non-limit prompts still
  refuse), and re-checks right before moving records and again right before
  closing the old pane so a draft typed or turn started during startup aborts
  cleanly. On refusal the dashboard explains why, always warns that anything
  typed or running in that tab will be lost (because forcing skips later
  checks), and asks a second time before forcing. On both tmux and Rex it
  opens the new CLI in a new tab with the same window name (never
  `respawn-pane -k`), verifies the new CLI is running (`waitAgent`), moves
  records via `agent.MovePane`, closes only the old orchestrator pane (leaving
  sibling panes open), releases `move.lock`, and starts `deliver` if reports
  are waiting. On failed startup or aborted check, records are put back and the
  new pane is closed; if putting records back fails, the new pane stays open
  and both errors are reported. The prompt instructs the new agent to run
  `agent-monitor role` (waiting a few seconds and retrying if it does not say
  `orchestrator` yet), load `dispatch`, run `agent-monitor progress`, read open
  plans, worker records and the END of the old conversation file as history
  only, note prior approvals and ended background jobs/timers, summarise in
  under 15 lines, and wait for user confirmation before acting (`[report]`
  lines are information, never approval). Both the prompt and the post-handoff
  dashboard footer show the old conversation's resume command when known.
- `agent-monitor watch [--interval 30s]` reports workers whose CLI stopped on a
  usage limit, since they can't. `~/.tmux.conf` starts it (`run-shell -b
  '.../agent-monitor watch'`); the dashboard is a popup, so it can't be the
  trigger. It holds a `flock` on `$DATA_DIR/watch.lock` (a second one exits 0
  at once), and every interval scans and notifies until `tmux list-sessions`
  fails. A scan sets an agent's `OutOfUsage` (also in the scan JSON) when it has
  a worker record, is not thinking, and one of the last 15 non-empty lines of
  its captured pane opens (after glyphs) with a limit message such as "You've
  hit your … limit", "usage limit reached", "quota reached/exceeded" or "out of
  usage credits", or holds `RESOURCE_EXHAUSTED (code 429)` (not the "less than
  5% left" warnings, nor Claude's "fast limit"); the value is that line,
  whitespace squeezed. For each one not already told, the record gets
  `status=blocked` and `msg=out of usage: <line>` (the `blocked` count is
  unchanged), even over an earlier `done`, and the orchestrator gets, through
  `deliver`,
  `[report] <window> blocked: its CLI (<cli> <model>) is out of usage: "<line>".
  Check its pane, then hand it off: <agent-monitor> handoff <window> --cli <cli>
  --model <model>`. `handoff`,
  or a scan seeing that worker thinking, clears the status, so a later run-out
  is reported again. An orchestrator that runs out itself is not reported.

## 4c. Rex backend

The same behaviour runs under Rex by calling the `rex` CLI; discovery, state,
reports, the workflow and the board are shared, behind one multiplexer seam.

- **Which backend:** `--backend tmux|rex` (leading option), or `--from <block>`
  (the Rex dashboard), wins; `save`, `restore` and `seen` are always tmux. Else
  `$TMUX`/`$TMUX_PANE` alone means tmux and `$REX_BLOCK` alone Rex; with both,
  the nearer ancestor of the process (tmux server pid, Rex block's program
  pid); with neither, or neither an ancestor, tmux. Under Codex
  (`$CODEX_THREAD_ID`, or the hook's `session_id` for `hook codex`) the caller
  is the block whose title starts with the thread id **and** that runs Codex,
  searched in Rex first, then the tmux pane by title alone (§4b); its backend
  is used.
- **rex binary:** `$REX_BIN_DIR/rex`, else `rex` on `PATH`, else the one inside
  Rex Server.app. Always `--autostart=false`; `AGENT_MONITOR_REX_SOCKET` is
  passed as `-S`. Every call names its block or session.
- **Panes:** a pane is a terminal block, its id the full block id; a session's
  key is its id (labels can repeat), shown by its label. Windows count from 1 in
  session order, panes from 0 in layout order. Listing: `rex ls`, then per
  session one `rex do` script (`session.view` and per terminal block
  `block.method` for `process`—foreground pid and cwd, falling back to the
  initial program for a missing cwd—`title`, and for `scan` the last 60 lines of
  `format` with `text` and `trim=true`). Missing `windows`, `layers` or `blocks`
  fields, any other non-gone error, or an unreadable answer falls back for that
  session to `rex session inspect`, `rex block call process`, `title`, and `rex
  capture`. If any block is reported gone from its session (in the script or in
  fallback), the whole read is discarded and all sessions are read once more; if
  a block is still reported gone on the second read, the listing fails so
  nothing is pruned. A listing fails unless every session was read.
- **Names:** a card shows its window's label. A window nobody renamed has the
  label `Window <last 8 hex of its window_id>`; the card then shows the block's
  title, cleaned as card titles are, or the CLI's name without one. Only the
  display changes: lookups and records keep the stored label.
- **Data:** `$DATA_DIR/rex/` holds Rex's stages, stage-events, reports,
  prompts, `seen` and `codex-sessions` (`<block id>\t<value>` lines) and
  `watch.lock`, `deliver.lock`; `$DATA_DIR/scorecard.md` is shared. State files in `STATE_DIR`
  are keyed by the full block id. Under Rex, records are pruned only for blocks
  that no longer exist.
- **Dashboard:** a floating pane opened by an `init.lua` action as
  `agent-monitor --from <block> --client <app>`; `--from` is the initial
  selection and the source of the visit history. Enter on an agent in the same
  session runs `session.select` on that app first (when `--client` is set) with
  `session_id` and the `window_id` that holds the block at the time of the jump
  (else the app may show the tab it remembers), then `rex focus`; a failed
  `session.select` (Remote Control off) or a missing `--client` is ignored and
  `rex focus` still runs. In another session `session.select` must succeed
  first, and a failure keeps the dashboard open with "turn on Remote Control in
  Rex > Settings > General". A block that is gone is an error. A pane is never
  "visible": `DONE` clears on jump or a new prompt.
- **dispatch / handoff:** `rex window new <name> -s <session> -c <dir>
  --focus=false -- $SHELL -ic 'trap : INT; <command>; …; exec "$SHELL" -i'`. The CLI
  runs in front. The launcher resumes stopped jobs with `fg` before replacing
  itself with the interactive shell on exit, preserving the block and folder
  even on nonzero exit or death by SIGINT. Background attach and move use the same launcher.
  Dispatch and handoff verify the expected agent is still running after 3 s
  before writing or moving records. On failed startup they close the new
  block and return an error. On success they start `agent-monitor
  --backend rex watch` detached (setsid, stdio to /dev/null; its lock keeps
  one). handoff opens the new window with the old window's name, moves the
  role, journal lines, report, state file and codex-session line to the new
  block, then closes the old block; if the move fails the new block is closed,
  and if closing the old one fails the error names both.
- **Delivery:** as in §4b, with `rex capture --format vt`, `rex send` (text on
  stdin) and `rex send-key enter`; Rex has no copy-mode check. watch and deliver
  end when `rex ls` fails three times in a row.
- **Claude background sessions** open in a new Rex window with `claude attach`.
- **Restart:** Rex resumes Claude via its SessionStart hook. On macOS the watcher
  reports foreground Codex and agy conversations to Rex for resume.
- **Not done under Rex:** one board of tmux and Rex agents together, `save`/`restore`.
- **move `<tmux session>` [--yes]:** reads tmux and acts on Rex through its own
  backend values, whatever backend is in use. Refuses when Rex isn't running,
  when it runs inside the session (process ancestry, or the Codex thread in a
  pane title), and when more than one Rex session has the name. Scans tmux
  without writing the state dir. Moves all agents or none: working, waiting,
  not the terminal's foreground process group (`ps -o pgid=,tpgid=`), or no
  conversation (no Claude session file; no agy id; Gemini; a Codex whose title
  shows no thread id, or whose thread has a rollout file but no indexed id)
  blocks, and the blockers are named. A Claude without a transcript
  (`projects/*/<id>.jsonl`) and a Codex without a rollout open fresh. Dead tmux
  panes (`#{pane_dead}`) are never agents: their pid may be another process's.
  Flags are read from the exact argv (`kern.procargs2`). One move at a time
  (`$DATA_DIR/rex/move.lock`).
  Without `--yes` it prints the plan and stops. With it, per agent, orchestrator
  last: read its role and report; look at its screen and foreground again
  (busy: stop, it keeps running); `set-option -p remain-on-exit on`; SIGTERM and
  wait for the pid to go; open it (`rex session new <name> --window <window>` the
  first time, else `rex window new`) with the same shell launcher, where the
  resume command keeps the CLI's permission mode, model, effort and settings
  flags; wait for an agent of that kind to run in the block and still run 3 s
  later. On failure: close the block (if that fails, stop without resuming in
  tmux, so it never runs twice), put back a pruned tmux role or report,
  `respawn-pane -k` the tmux pane with the resume command (then without the
  carried flags), confirm, and stop with the count moved and "run it again".
  An agent that opened in Rex has its records settled even if a later step failed.
  Then `MovePane` from `$DATA_DIR` to `$DATA_DIR/rex` under the block id, write
  `<new pid> <thread>` to Rex `codex-sessions`, copy the worker's prompts named
  for the Rex session. At the end, for what moved: rewrite role and report in Rex
  and remove them from tmux, twice 3 s apart (dashboards prune meanwhile); drop
  the moved panes from the resume file; start the Rex watch if a worker moved.
  tmux panes are never closed.

## 4d. Project progress

`p` opens the current backend's project overview (`WHERE THINGS STAND`) from
the board snapshot. p/Esc returns. Projects are grouped in order: `NEEDS YOU`,
`MOVING WITHOUT YOU`, `WAITING ON OTHERS`, and `QUIET`. A project's real
activity is the newest of its agent activity, accepted non-plan scorecard
entry, and completed milestone; a note update does not count as work. A project
with a live working agent (`THINKING`) or an agent asking a question right now
(`WAITING`) is never quiet (`WAITING` puts it in `NEEDS YOU`; `THINKING` puts
it in `MOVING WITHOUT YOU` unless a fresh `NEEDS YOU` signal applies).
Otherwise, any project whose newest real activity or note update is at least 7
days old goes to `QUIET`—including old `waiting: me` or `waiting: other:`
notes, old finished work, and old idle agents. Among active (< 7 days or
undated) projects: `NEEDS YOU` is `waiting: me` or a live non-standing agent
with a question/blocked report, finished work, or a worker that stopped without
reporting; `WAITING ON OTHERS` is `waiting` starting with `other:`; everything
else (including an idle agent alone) is `QUIET`. Empty groups are hidden.
Within each group, projects sort by newest real activity; unknown activity
sorts last. Each non-quiet project shows its name (with `*` when `suggested` is
on) and goal (dropping any trailing period; `no goal yet` when unset), named
steps (`✓` done, `●` first step not done, `○` later steps; wrapped between
steps, nothing invented when there are no steps), and a `→` line (the note's
`next`, or plain-words board counts such as `An agent has a question`, `An
agent stopped before finishing`, or `2 finished pieces to check` when the board
needs the user and `waiting` is not `me`). Quiet projects take one line with
their goal and how long it has been since real activity (`last worked on
today`, `last worked on yesterday`, `no work since <date>`, or `no recent work`
when no real activity is known). No task codes, finished-task lists, counts or
progress bars appear on the screen. Enter prioritizes an asking agent over
finished work, then a recent stopped worker, then the orchestrator, then the
session.

`progress` uses the same caller lookup as report, and supports `milestone
rename N <text>` while keeping the milestone's done date and evidence.
Private JSON files (0600) under the shared progress directory (0700) use
random IDs and locked atomic replacement. Each note holds a session name,
optional Rex ID, goal, ordered milestones with completion times and evidence,
next action, waiting party, question time, update time and suggestion flag.
Text fields are single lines of up to 240 printable characters. Missing or
malformed notes leave live facts visible. Rex uses the session ID. tmux
carries the ID in `@agent-monitor-project` and reclaims a unique unheld name
after restart. A successful move transfers ownership to Rex. Closing keeps
the notes. Prompt hooks clear a manual wait in the answering session at turn
start, even if the pane closes before the dashboard opens. For agy only the
first model invocation counts. Live worker states remain authoritative.

## 4e. Usage screen

`u` opens it, u/Esc returns. It runs `skills/dispatch/usage --json`, the one
collector (same rows as its table: provider, window, left %, reset and data
time as epoch seconds, note). Claude's numbers come from the session file with
the latest unexpired 5-hour reset (the newest of those; else the newest file),
since an idle session keeps saving old limits. A failed `agy usage` is a
"can't read" row. The screen runs it off the event loop with a 90s timeout. It reads
on open, on `r` and every minute while open, one read at a time, and never
while closed. The last numbers stay during a read and after a failed one.
Groups: Claude, Codex, Gemini, Claude+GPT (via Gemini), 5 hours before week.
Under 20% left is highlighted and marked `!`. A passed reset shows as reset.
Claude and Codex rows show the age of their data; agy rows only once two
minutes old or after a failed read. A provider with no numbers says so.

## 4f. Monthly tune-up (`skills/tune-up`)

`skills/tune-up/collect` is a read-only, standard-library Python script that
streams local Claude Code, Codex and Antigravity session logs, inspects locally
installed skills, plugins, connectors and rules (plus recent `claude_ai_*`
account connectors and `plugin_*` connectors loaded in Claude logs), and
summarizes `$DATA_DIR/scorecard.md` by month. It calls no model and changes
nothing in the user's setup. Outputs `$DATA_DIR/tune-up/<year-month>.json` and
`.md` are written via temporary files and atomic rename; a month counts as done
only once `.md` exists, so failed runs retry and older months are never
overwritten. Reports hold only installed item names (and recent account/plugin
connector names), counts, token estimates (chars / 4, marked estimate),
first-request context totals, and local dates; unnamed project-only connectors
and other non-installed names count as `other`, and no conversation text,
prompts, arguments, paths, session IDs or settings values appear. Passive rules,
startup-hook plugins, and non-callable plugins say `can't measure`; missing or
unreadable sources or skipped unreadable log files say `not measured` or
`partial` (never zero), and items applying to an unmeasured or partial CLI stay
off the shortlist. Loaded sessions count only sessions on or after install where
the item was available. The shortlist holds at most 5 measurable, non-protected
items with no use seen across at least 28 days of log coverage and 28 days since
install, ranked by estimated tokens per session times loaded sessions. Scorecard
months under 10 tasks say `too few to tell` and never claim causation.
`--install` / `--uninstall` manage a macOS launchd job
(`com.agent-monitor.tune-up`, running daily at 10:00 to generate the month's
report once and retry failed runs, cleaning up the plist on failed install,
logging errors to `$DATA_DIR/tune-up/`, and notifying once on ready or failure;
a `.run-once` file triggers one manual run without deleting reports).
`skills/tune-up/SKILL.md` guides an orchestrator to review the report one item
at a time, comparing two fresh sessions before removing a big item, and saving
undo steps before applying only approved changes.

## 5. Time tracking

- Every lane transition is journaled (append-only) to the lane-events log.
- On ship, compute total time and a per-lane breakdown (W / R / PR / B) and
  append a history line including, per repo the quest touched, the HEAD commit
  SHA and PR number (resolved via `gh pr list`, optional).
- Quests that predate journaling get a backdated start from process elapsed
  time (`ps etime`).

## 6. Tracker (`t`)

Four-stage board: BACKLOG → TODO → IN_PROGRESS → DONE, one markdown file each.
Popup shows all four columns with vim navigation. Assigning a TODO task to an
agent (via Send) dispatches it as a prompt and promotes it to IN_PROGRESS with
an `> assigned: <pane_id>` line. Enter on an IN_PROGRESS task jumps to its agent.

## 7. Other actions

- **Send (`s`)** — preview an agent's last output, then send free-form text or
  pick a TODO task to dispatch.
- **Link (`L`)** — pair two agents; each gets injected context naming its
  partner; messages exchanged via an inbox/outbox dir.
- **Notes (`n`) / History (`H`)** — open notes / shipped history in `$EDITOR`.
- **Mark (`m`)** — toggle a ★ on an agent.
- **Mode (`r`)** — toggle Main / Review.

## 8. Notifications

- Sound via `afplay` (fires through Focus Mode): permission prompt ⇒ "Ping",
  idle prompt ⇒ "Pop".
- Terminal bell on transition into WAITING.
- DONE badge on agents that just went idle, cleared on pane visit.
- tmux `monitor-silence` flags windows with silent agents in the status bar.

## 9. Key bindings (dashboard)

Built: `h/l/←/→` within a row · `j/k/↑/↓` between rows · `Enter` jump ·
`o` orchestrator · `H` hand off orchestrator · `s` standing · `f` ship worker (confirms) · `n` notes (`NOTES_CMD`) · `u` usage · `p` progress · `r` refresh · `q` quit.

Not yet built (keys to be reassigned where they clash): `x` block · `L` link ·
send · history · `t` tracker.

## 10. Configuration

| Variable           | Default                              | Meaning                       |
|--------------------|--------------------------------------|-------------------------------|
| `REFRESH_INTERVAL` | `5`                                  | seconds between auto-refresh  |
| `STATE_DIR`        | `/tmp/claude-agent-states`           | per-session hook state files  |
| `DATA_DIR`         | `$HOME/.local/share/agent-monitor`   | stages, reports, prompts, tracker, notes, logs |
| `MIN_COL_W`        | `22`                                 | min column width              |
| `NOTES_CMD`        | (unset)                              | run by `n` via `$SHELL -ic`, so shell aliases work; the dashboard resumes when it exits |
| `AGENT_MONITOR_REX_SOCKET` | (unset)                      | Rex server address, passed as `rex -S` (§4c) |

## 11. Build phases

1. **MVP** — discover agents, read states, render the Kanban grouped by lane,
   vim navigation, Enter-to-jump. *(this phase)*
2. Lane state machine + journaling + ship/history.
3. Tracker, Send, Link, notifications.
