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
(Claude Code, Antigravity CLI `agy`, and Gemini CLI `gemini`) running across
tmux sessions. One tmux session = one *project* (a board row); each agent is a
card that moves through stage columns as its feature progresses (§4).
Antigravity and Gemini cards display a subtle blue dot (`•`).

Runs as a tmux popup. macOS first (uses `afplay` for sound). Shells out to
`tmux`, and optionally `gh` (PR resolution) and `terminal-notifier`.

## 2. Agent discovery (tmux)

- Enumerate panes across all sessions (`tmux list-panes -a`).
- A pane is an **agent** when its process tree contains a supported interactive
  agent CLI: Claude Code (`claude`), Antigravity CLI (`agy` / `antigravity`),
  or Gemini CLI (`gemini`). Management subcommands and helper binaries are
  excluded.
- Other long-running foreground processes (dev servers, build tools) render as
  **apps** (⚡) under their window, but are not agents.
- For each agent capture: kind, pane id, session name, window index/name,
  current path, git branch (cached per directory per refresh), pid, start time.
  For Antigravity agents, the active conversation id is resolved from the
  process's open conversation DB/lock and its title/status from
  `~/.gemini/antigravity-cli/conversation_summaries.db` when available.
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
2. **Pane-scan fallback** — on each refresh, for any agent whose hook state is
   idle/unknown or whose `thinking` is >60s stale, capture the pane tail: a
   spinner glyph ⇒ THINKING; a permission prompt (`❯ 1. Yes`) ⇒ WAITING;
   otherwise trust the file. Catches transitions hooks miss.

### State file format (owned by this tool)

`$STATE_DIR/<session_id>` — one file per Claude session, written by the hook.
This project defines the format; it is plain `key=value` lines, e.g.
`state=thinking` / `ts=<unix>`. The hook and the dashboard are the only
readers/writers.

## 4. Board: projects × stages

One tmux session = one *project* (a board row); each agent in it works on one
feature or fix (a card). Columns are stages: PLANNING → EXECUTING → REVIEWING.

- New agents start in EXECUTING. `f` advances a card one stage, `b` moves it
  back; both clamp at the ends. Moves persist in `$DATA_DIR/stages`
  (`<pane id>=<STAGE>` lines, only non-EXECUTING agents, dead panes pruned).
- `f` on a REVIEWING card *ships* it after a `y` confirmation: a row is
  appended to `$DATA_DIR/history.md` (date, session, Claude's conversation
  title, branch, time in each stage, total), then the pane is killed. The
  history row is written first; if that fails the pane is left alone.
- Stage time comes from `$DATA_DIR/stage-events`, a journal of
  `<unix> <pane id> <STAGE>` lines written on every move. The clock starts at
  the Claude process's start time, in EXECUTING. Plan-mode time is not
  journaled (it's only seen while the dashboard is open) and counts toward the
  saved stage.
- An agent in plan mode (Claude's `plan mode on`, Antigravity's `plan · `
  status bar, or Gemini's `plan mode` footer) is shown in PLANNING regardless
  of its saved stage, and returns to it on leaving.
- `s` toggles STANDING: an always-on agent (e.g. a trainer) that never
  advances. Standing agents leave their project row and are listed, from every
  session, in a STANDING row under FREE. `f`/`b` are no-ops on them.
- A FREE row on top lists sessions with no agent; `Enter` there jumps to the
  session's first window, top-left pane.
- Rows are FREE, STANDING (each only when non-empty), then every project with a
  non-standing agent. `j/k` move between rows, `h/l` within one.
- Typing a card's address jumps to it: `<row><stage>` (row 0-7 among project
  rows, stage 0-2), plus a third digit for the task when the cell holds several.
  `8<i>` is the i-th STANDING agent, `9<i>` the i-th FREE session. `Esc`
  cancels a half-typed address.

## 4a. Crash recovery (save / restore)

`agent-monitor save` and `agent-monitor restore` run as tmux-resurrect's
`@resurrect-hook-post-save-all` / `@resurrect-hook-post-restore-all` hooks.
Resurrect brings back sessions, windows and panes; these bring back the Claude
conversations in them.

- **save** writes `$DATA_DIR/resume`: per agent, its position (session, window
  index, pane index), old pane id, session/conversation id (from
  `~/.claude/sessions/<pid>.json` for Claude, or open conversation DB for
  Antigravity), cwd, task start, and agent kind. A save that finds no agents
  keeps the previous file (nothing runs yet right after a crash).
- **restore** finds each saved position among the restored panes and, unless an
  agent already runs there, types `cd <cwd> && claude --resume <id>`,
  `agy --resume <id>` (or `agy --continue`), or `gemini --resume [<id>]`. It
  then re-keys `stages` and `stage-events` to the new pane ids (dropping
  unsaved ones) and journals each task's original start, so shipped time still
  counts from before the crash.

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
`f/b` stage · `s` standing · `n` notes (`NOTES_CMD`) · `r` refresh · `q` quit.

Not yet built (keys to be reassigned where they clash): `x` block · `L` link ·
send · `H` history · `t` tracker.

## 10. Configuration

| Variable           | Default                              | Meaning                       |
|--------------------|--------------------------------------|-------------------------------|
| `REFRESH_INTERVAL` | `5`                                  | seconds between auto-refresh  |
| `STATE_DIR`        | `/tmp/claude-agent-states`           | per-session hook state files  |
| `DATA_DIR`         | `$HOME/.local/share/agent-monitor`   | stages, tracker, notes, logs  |
| `MIN_COL_W`        | `22`                                 | min stage column width        |
| `NOTES_CMD`        | (unset)                              | run by `n` via `$SHELL -ic`, so shell aliases work; the dashboard resumes when it exits |

## 11. Build phases

1. **MVP** — discover agents, read states, render the Kanban grouped by lane,
   vim navigation, Enter-to-jump. *(this phase)*
2. Lane state machine + journaling + ship/history.
3. Tracker, Send, Link, notifications.
