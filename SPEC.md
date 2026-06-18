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

A Kanban-style terminal UI for monitoring and managing Claude Code agents
running across tmux sessions. One tmux session = one *quest*. Agents are grouped
by quest and move through swim lanes as work progresses.

Runs as a tmux popup. macOS first (uses `afplay` for sound). Shells out to
`tmux`, and optionally `gh` (PR resolution) and `terminal-notifier`.

## 2. Agent discovery (tmux)

- Enumerate panes across all sessions (`tmux list-panes -a`).
- A pane is an **agent** when its foreground process is the Claude Code CLI.
- Other long-running foreground processes (dev servers, build tools) render as
  **apps** (⚡) under their window, but are not agents.
- For each agent capture: pane id, session name, window index/name, current
  path, git branch (cached per directory per refresh), pid, start time.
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

## 4. Lanes & quest workflow

A quest = all agents in one tmux session; they move together.

- **Main mode lanes:** WORKING → MY REVIEW → PR REVIEW → ship; plus a BLOCKED
  side-lane (only shown when occupied).
- **Review mode lanes:** AI REVIEWING → HUMAN CHECK → WAITING FOR CHANGES → ship;
  no BLOCKED column.
- `f` advance one lane; `b` retreat (no-op past the first lane); shipping past
  the last review lane logs the quest and hides its agents.
- `x` toggles BLOCKED with an optional reason rendered under the card; `f`/`b`
  are no-ops while blocked; unblocking restores the prior lane.
- A new agent in a quest already past the first lane auto-syncs to that lane on
  the next refresh.
- Lane state, time journal, and shipped history are stored **separately per
  mode** so Main and Review never collide.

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

`h/l/←/→` cards · `j/k/↑/↓` agents · `Enter` jump · `[S][R]` jump to session/row ·
`gg/G` first/last in column · `m` mark · `f/b` lane/ship · `x` block · `L` link ·
`s` send · `n` notes · `H` history · `t` tracker · `r` mode · `q` quit.

## 10. Configuration

| Variable           | Default                              | Meaning                       |
|--------------------|--------------------------------------|-------------------------------|
| `REFRESH_INTERVAL` | `5`                                  | seconds between auto-refresh  |
| `STATE_DIR`        | `/tmp/claude-agent-states`           | per-session hook state files  |
| `DATA_DIR`         | `$HOME/.local/share/agent-monitor`   | tracker, notes, history, logs |
| `MIN_COL_W`        | `22`                                 | min card column width         |
| `MAX_COLS`         | `8`                                  | max cards per row             |

## 11. Build phases

1. **MVP** — discover agents, read states, render the Kanban grouped by lane,
   vim navigation, Enter-to-jump. *(this phase)*
2. Lane state machine + journaling + ship/history.
3. Tracker, Send, Link, notifications.
