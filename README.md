<div align="center">

# agent-monitor

**A Kanban-style tmux (or Rex) dashboard for AI coding agents running across your projects.**  
Monitor, navigate, track workers, and resume **Claude Code**, **Antigravity CLI (`agy`)**, **Gemini CLI (`gemini`)**, and **OpenAI Codex CLI (`codex`)** from a single popup.

![Go 1.25+](https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white)
![tmux](https://img.shields.io/badge/tmux-popup-1BB91F?logo=tmux&logoColor=white)
![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)

<br/>

![agent-monitor demo](docs/demo.svg)

</div>

---

## Why

When you have 5–15 coding agents scattered across tmux sessions, it's easy to lose track of which one is still thinking, which one is blocked waiting for your answer, and which one quietly finished 20 minutes ago.

`agent-monitor` pops up over tmux (`prefix + a`), lays out every tmux session as a **project row** and every agent as a **card** across `ORCHESTRATOR | WORKING | NEEDS YOU | READY`, and lets you jump straight to any pane in two keystrokes.

## Features

- **Multi-agent discovery** — Automatically finds Claude Code (`claude`), Antigravity CLI (`agy`), Gemini CLI (`gemini`), and Codex CLI (`codex`) across all tmux sessions. Antigravity and Gemini cards have blue dots, and Codex cards have purple dots. `agy` cards pull conversation titles from Antigravity's local summary DB.
- **Reasoning effort** — Each card shows the effort its agent runs at (`low`, `med`, `high`, `xhigh`, `max`). Codex and `agy` need no setup; Claude Code needs [a status line line](#optional-claude-codes-effort).
- **Live state tracking** — Shows `THINKING`, `WAITING` (questions & permission prompts), unseen `DONE`, and `IDLE` states with time-based color escalation. Works out of the box via pane-scan fallback, or instantaneously with lifecycle hooks.
- **Orchestrator workflow** — Each project has one orchestrator agent (`o`); it launches workers in new windows with `agent-monitor dispatch`, and they report back with `agent-monitor report`. Columns are derived from agent state and reports, never moved by hand. `f` ships a worker: you answer `y` (accepted) or `r` (rejected), it appends a row (task, type, CLI, model, effort, rounds, verdict, working/ready/total times, planner) to `~/.local/share/agent-monitor/scorecard.md` and closes the pane, then moves the worker's git worktree to the Trash and deletes its local branch when that is safe (see below). Always-on agents go in `STANDING` (`s`). Claude background jobs no pane is attached to (`claude agents`) are listed in `BACKGROUND`: they belong to no session, and `Enter` attaches one in a new window.
- **Two-keystroke jumping** — Navigate with `h/j/k/l` or type a card's grid address (`01`, `12`, `70` for background, `80` for standing, `90` for free sessions) to switch tmux client, window, and pane immediately.
- **Crash recovery** — Integrates with `tmux-resurrect` so `claude --resume`, `agy --resume`, `gemini --resume`, and `codex resume` restore your conversations, roles, reports, and tracked times after a reboot.

---

## Getting started

### Requirements

- **Go 1.25+** (to build)
- **tmux**, or **[Rex](https://www.superlogical.com/rex)** (see [Run under Rex](#run-under-rex))
- At least one of: **Claude Code** (`claude`), **Antigravity CLI** (`agy`), **Gemini CLI** (`gemini`), or **Codex CLI** (`codex`)

Claude Code sessions from Agent View have a `bg` label. Attached sessions
appear in their current tmux session. Detached sessions appear when their
working directory matches a single tmux session. Press **Enter** on a
detached card to attach in a new window.

### Build

```bash
git clone https://github.com/Fenho/agent-monitor-go.git
cd agent-monitor-go
go build -o agent-monitor .
```

For the tmux workflow, install Python 3, jq (for Claude), Git and at least
one signed-in worker CLI (claude, codex or agy). Keep the binary next to
the checkout's skills directory. Add the export below to your shell startup
file as well. Run setup from the checkout.

```bash
export PATH="$HOME/.local/bin:$PATH"
./agent-monitor setup --yes
agent-monitor setup --yes
```

The second run should print `0 files changed`. Omit `--yes` to review each
change or use `--dry-run` to preview. Setup saves the first original as
`.bak`. Check the output for conflicts, existing status-line instructions
and the tmux reload command. With `--yes` it only prints runtime commands.
A new tmux server loads the config and starts watch automatically. If you
use Codex, trust the hooks in `/hooks` and restart the CLI.

1. In a sample project with a README, start a tmux session and open your
   agent CLI. Press prefix+a, select the agent and press `o`, then quit
   the dashboard with `q`. If prefix+a was taken, run `agent-monitor`
   in a second window. Start a fresh conversation so the agent checks its role.
2. Ask it to use dispatch and council for a one-seat Skeptic review of a
   read-only task to identify the README heading. Approve the brief and
   have it dispatch a worker called `heading`. For example, with Claude
   and the task saved in task.txt the orchestrator runs
   `agent-monitor dispatch heading --cli claude --prompt-file task.txt`.
3. Check the worker's `[report]` against the README. Open the dashboard,
   select the worker, press `f` then `y` to accept. Check the scorecard
   in `~/.local/share/agent-monitor/scorecard.md`.

Setup links the executable and skills into your home directory. Rebuild
after pulling Go changes. Skill edits take effect through the links.
Optional preferences live under `${XDG_CONFIG_HOME:-~/.config}/agent-monitor`.
Edit models.md and rules.md or leave the comments alone. Run
`agent-monitor project` and put the first line of output at the top of
the file named on the second line, followed by project notes and a council
seat. Linked worktrees share those notes. Check quotas with `agent-monitor usage`.

## Manual setup reference

### Bind as a tmux popup

Add to `~/.tmux.conf` (replace `/path/to/agent-monitor` with your binary path):

```tmux
bind a display-popup -E -w 90% -h 80% /path/to/agent-monitor
```

Optional: pass `-e NOTES_CMD=notes` to open your notes app/alias with `n`:

```tmux
bind a display-popup -E -w 90% -h 80% -e NOTES_CMD=notes /path/to/agent-monitor
```

Reload tmux (`tmux source-file ~/.tmux.conf`) and press `prefix + a`.

The dashboard opens on the agent in your current pane, or the most recently
visited agent that is still running. Opening the dashboard and jumping to an
agent both record visits. The optional `seen` hooks below also record visits
when you navigate directly in tmux.

### Run under Rex

Everything also works when the agents run in [Rex](https://www.superlogical.com/rex):
agent-monitor picks Rex when it runs in a Rex terminal (`$REX_BLOCK`) and tmux
when it runs in tmux (`$TMUX`); with both, the nearer one. Add to
`~/.config/rex/init.lua` (replace `/path/to/agent-monitor`), then `rex config reload`:

```lua
rex.set("resume.trust.agy", {
  command = { "agy", "--remote-control", "--resume", rex.match.uuid },
})
rex.exec.start({ "/path/to/agent-monitor", "--backend", "rex", "watch" },
               { detach = true })

-- agent-monitor dashboard: ctrl+a a opens it floating, with the agent you were in selected.
rex.action{
  name = "agent_monitor",
  title = "Agent Monitor",
  run = function(ctx, args)
    local _, err = rex.session.new_layer{
      bounds = { 0.03, 0.03, 0.94, 0.94 },
      focus = true,
      layout = rex.layout.block{
        flavor = "com.superlogical.terminal.shell",
        options = {
          interactive = true, -- ~/.zshrc, for the agent CLIs and NOTES_CMD
          env = { NOTES_CMD = "notes" },
          command = { "/path/to/agent-monitor", "--from", ctx.block_id or "", "--client", ctx.client_id or "" },
        },
      },
    }
    if err ~= nil then error(err, 0) end
  end,
}
rex.bind("ctrl+a>a", "agent_monitor")
```

**Enter** on an agent in another Rex session asks the Rex app to show that
session on the agent's tab, which needs **Remote Control** on (Rex > Settings >
General); without it the dashboard stays open and says so. A card shows its
tab's name; for a tab you never renamed, that is the title the program set, or
the CLI's name. Differences from tmux:

- Rex records live in `$DATA_DIR/rex/` (roles, journal, reports, prompts, `seen`,
  `codex-sessions`, `watch.lock`, `deliver.lock`); `scorecard.md` is shared. Each backend prunes
  only its own records, so neither deletes the other's.
- A record is dropped only when its block is closed, not when the agent in it
  stops. Quit an agent launched by dispatch, handoff, move or background
  attach and you get an interactive shell in the same folder. Start another
  agent there to keep the role and record. During the original launch,
  Ctrl+Z in zsh brings the stopped job back to the foreground. Shipping
  still closes the block. Existing tabs keep their original launch behavior.
- `DONE` clears when you jump to the agent from the dashboard or give it a new
  prompt, not when you look at its pane: Rex doesn't say which block is on screen.
- `dispatch` opens the worker's window without focusing it, through
  `$SHELL -ic` so it gets your shell's environment, and starts `watch` itself.
  Under Rex, agent-monitor needs `$SHELL` to be a POSIX-style shell such as zsh
  or bash. Fish is unsupported because it cannot parse the launch command.
  A `[report]` is typed into the orchestrator only while an agent CLI runs
  there; into a shell it would run as a command, so it is only saved for the
  dashboard. tmux does the same.
- `handoff` opens the new CLI in a new window of the same name (Rex can't
  respawn a block) and moves the worker's role, record and journal to it.
- Rex handles Claude directly. On macOS, the Rex watcher reports foreground
  Codex and agy conversations every time the ID changes. Rex uses its built-in
  Codex rule and the agy rule above to resume them after a restart. Launch
  flags and prompts are dropped. agy resumes with remote control enabled.
  A pane without a known conversation can return as a shell. The watcher needs
  access to the same Codex session index as the CLI. Allow one scan (normally
  30 seconds) after starting or switching threads. Check with
  `rex block call -b <block> program_resume_records` for `chosen` and `trusted`.
  `save` and `restore` remain tmux-only.
- Config reloads share a single watcher per Rex data directory. After upgrading,
  use `ps -axo pid,command` to identify the old `agent-monitor --backend rex watch`
  process, stop only that PID with `kill <pid>`, then run `rex config reload`.
  Leave the tmux watcher running. Use the same `DATA_DIR` for dispatch and
  the config-launched watcher.

#### Moving a tmux session to Rex

`agent-monitor move <tmux session>` shows what would move to the Rex session of
the same name and changes nothing; `agent-monitor move <tmux session> --yes` moves it:

```
$ agent-monitor move proj
tmux session proj → a new Rex session named proj:
  w1 (claude, worker) in ~/src/proj-w1, conversation 1b2c3d4e-…: moves
  cx (codex, no role) in ~/src/proj, conversation 5f6a7b8c-…: moves
  orch (claude, orchestrator) in ~/src/proj, conversation 9d0e1f2a-…: moves
  sh.0 (zsh): stays in tmux
dry run: nothing changed. Run again with --yes to move.
```

- It moves every agent of the session or none: an agent that is working, waiting
  on a question, not its pane's foreground program, or whose conversation can't be
  found (Gemini never can) blocks it, and the output says which. Shells, dev servers
  and background Claude sessions stay in tmux. A Claude or Codex never typed into
  has nothing to resume and opens fresh. Each agent is looked at again just before
  it ends: one that got busy meanwhile stops the move, still running.
- Workers go first and the orchestrator last. Each agent ends by `SIGTERM`
  (nothing is typed into it) in a pane set to `remain-on-exit`, so the pane, the
  session and the tmux server stay, and resumes in a new Rex window of the same
  name, folder, permission mode, model and effort. tmux panes are never closed:
  close the session yourself when you're happy.
- Roles, worker records, the journal, worker prompts (for `handoff`) and the Codex
  binding move to `$DATA_DIR/rex/`; nothing else in either backend changes, and the
  moved panes leave tmux-resurrect's resume file. A Rex dashboard can stay open.
- If an agent doesn't start in Rex, it is resumed back in its tmux pane (without
  the carried-over flags if they fail too) with its role and record, and the move
  stops; run it again to move the rest. Two moves can't run at once. It refuses to move the session it runs
  from, and a name that more than one Rex session has. Rex must be running.

---

## Keybindings

| Key | Action |
|---|---|
| `h` / `l` or `←` / `→` | Jump between columns (or step across `FREE` / `STANDING`) |
| `j` / `k` or `↑` / `↓` | Move through stacked cards in a cell, then between project rows |
| `00`–`69` (+ 3rd digit if stacked) | Jump straight to a card by its grid address (`<row><col>[<idx>]`) |
| `70`–`79` / `80`–`89` / `90`–`99` | Jump to a `BACKGROUND` job (`7x`, attaches it in a new window), a `STANDING` agent (`8x`) or a `FREE` session (`9x`) |
| `Enter` | Jump to the selected agent pane (or free session) |
| `o` | Toggle the selected agent as its project's `ORCHESTRATOR` (one per project) |
| `H` | Hand off the selected `ORCHESTRATOR` to another CLI (picks installed CLIs with usage left, confirms, opens a new tab, moves role and waiting reports) |
| `f` | Ship the selected worker: `y` accepted, `r` rejected, other key cancels (no-op on orchestrator / standing) |
| `s` | Toggle `STANDING` (moves always-on agents to the `STANDING` row) |
| `n` | Run `NOTES_CMD` in your interactive shell, resuming the dashboard on exit |
| `r` | Refresh immediately |
| `u` | What is left of each subscription (see below) |
| `Esc` | Cancel a half-typed grid address, or quit |
| `q` | Quit |

---

## Subscription usage

Press `u` on the dashboard for one group per subscription (Claude, Codex,
Gemini and agy's Claude+GPT) with a row per limit: what is left, when it
resets and, for Claude Code and Codex, how old the number is, since theirs
come from their latest session. Under 20% is highlighted and marked `!`, and
a limit whose reset time has passed shows as reset. It reads when opened, then
every minute while open, without blocking keys; `r` reads again, j/k scroll,
and u or Esc go back. It shows what `agent-monitor usage` prints, so it needs
the same checkout and `python3`.

---

## Monthly tune-up

`skills/tune-up/collect` is a standard-library Python script that checks what
your installed skills, plugins, connectors and rules add to sessions and which
ones saw use in Claude Code, Codex and Antigravity logs, plus a monthly
dev-cycle summary from `scorecard.md`. It calls no model, touches nothing
outside `$DATA_DIR/tune-up/`, and writes a one-page report
(`$DATA_DIR/tune-up/<year-month>.md` and `.json`) with at most 5 shortlisted
items worth looking at (never safety, privacy or permission rules, and only
when installed and logged for at least 28 days).

```sh
# Run once now
skills/tune-up/collect

# Schedule on macOS from the main checkout (checks daily at 10:00, runs once per month and retries on failure)
skills/tune-up/collect --install
skills/tune-up/collect --uninstall
```

When a report is ready, ask an orchestrator to review it using
[skills/tune-up/SKILL.md](skills/tune-up/SKILL.md): it explains trade-offs one
item at a time and changes nothing until you approve.

---

## Project progress

Press `p` on the dashboard to see where things stand across every open session
on this backend, grouped in order: **NEEDS YOU**, **MOVING WITHOUT YOU**,
**WAITING ON OTHERS**, and **QUIET** (empty groups are hidden). Each active
project shows its goal, named steps (`✓` done, `●` where you are now, `○` to
come), and a `→` line for what comes next (or, in plain words, why a board
agent needs you if the note doesn't say). Quiet projects take one line with
their goal and how long it's been. No task codes, finished-task lists, counts
or progress bars appear. Scroll with j/k or the arrows, press Enter to visit
the agent asking (else the orchestrator or session), and use p or Esc to
return to the board.

Tell the project's agent to correct its notes, or run these in that session.

```sh
agent-monitor progress
agent-monitor progress goal "open the orchard to visitors"
agent-monitor progress milestone add "print the guide"
agent-monitor progress milestone rename 1 "paths mapped"
agent-monitor progress milestone done 1 "Guide proofs approved"
agent-monitor progress next "Listen to the draft tour and approve it"
agent-monitor progress waiting me
```

Keep 3 to 6 steps, each 1 to 4 plain words a person who forgot everything
would understand; write the goal as one short phrase and `next` as one action
starting with a verb, with no task codes in any of them, and set `waiting me`
whenever `next` is the user's. Use `milestone rename N "text"` to shorten a
step without losing its done date or evidence, `milestone undo N` to reopen a
step, or `milestone remove N` to delete it. Numbers start at 1. Use
`suggested on` for a proposed outline (shown as `*` on the project's name)
and `suggested off` once reviewed. Waiting accepts `me`, `agent`, `other: who`
or `none`. Install the lifecycle hooks for automatic clearing of `waiting me`
at the next prompt. Notes stay in `$DATA_DIR/progress` on this machine.

For a session without an orchestrator, add this rule to your agent instructions.

> On every turn, even an unrelated one, run `agent-monitor progress` and check
> accepted work against open milestones. When work ships, run
> `agent-monitor progress milestone done N "what shipped"` for each milestone
> it completes. Keep goal (one short phrase), 3 to 6 steps (1 to 4 plain words
> each), next (one verb-led action) and waiting (`me` whenever next is mine)
> current with `agent-monitor progress`, with no task codes. Ask me to review
> proposed steps once.

## Orchestrator workflow

For a separate planning conversation, run
`agent-monitor dispatch plan-login --type plan --cli codex --prompt-file idea.md`
from the main checkout. Name the plan file in the prompt. The planner first
explains the feature and checks you mean the same, then asks one question at
a time, with its context and a recommendation. Approve the brief
in the planner window to authorize the orchestrator to launch builder `login`
in a sibling worktree. After launch the orchestrator runs
`agent-monitor close-planner login` to record acceptance and close the planner.
If the agreed technical approach doesn't work, the builder changes it, lists it
under `## Decided without you` in the plan and keeps going; a reviewer checks
that list and you see it with the finished work. You are asked only about
choices that are yours, defined in
[skills/dispatch/decisions.md](skills/dispatch/decisions.md).
For changes you want later, open a new planner on the same plan file.

Talk to one agent per project (press `o` on it, or just run `dispatch` from it). It hands each planned task to a worker in its own tmux window of the same session:

```bash
# orchestrator, from its Bash tool: prompt on stdin or --prompt-file <path> (a plain
# one-line command that Codex's and agy's allow rules can match), optional --dir (default: its cwd),
# --cli claude|agy|codex (default agy), --model, --effort low|medium|high|xhigh|max (the CLI's
# reasoning effort; omitted: its default), --type (task type for the scorecard),
# --planner (model that wrote the plan, for the scorecard)
# and --mcp <server> to pre-approve a project MCP server (claude only)
agent-monitor dispatch fix-login --dir ~/code/app --cli codex --type bugfix <<'EOF'
Fix the login redirect loop. Acceptance: ...
EOF

# worker, when done or blocked (the dispatched prompt tells it to)
agent-monitor report done "redirect fixed; proof in tests/login_test.go"
agent-monitor report blocked "which auth provider should win?"

# any agent: am I this project's orchestrator? (orchestrator | standing | worker | none)
agent-monitor role

# orchestrator, when a worker's CLI runs out of usage mid-task: restart its pane on
# another CLI/model with the original task and orders to continue from the disk
agent-monitor handoff fix-login --cli codex --model gpt-6.3-astra --effort high
```

A CLI stopped on a usage limit can't report, so `agent-monitor watch` does it: every 30s (`--interval` to change) it looks at the bottom of each dispatched worker's pane, and on a usage-limit message from Claude Code, Codex or agy it marks the worker `blocked` (`out of usage: …`, not counted in the scorecard's Blocked) and leaves one `[report]` line for the orchestrator (see below for when it is typed). Only one runs at a time (per data dir, watching one tmux server), and it exits with the tmux server; after rebuilding, stop the old one (`pkill -f 'agent-monitor watch'`) and start it again. Start it from `~/.tmux.conf`:

```tmux
run-shell -b '/path/to/agent-monitor watch'
```

**Handing off an orchestrator.** When an orchestrator runs low on usage or hits a usage limit, select its card on the dashboard and press `H`. A picker opens immediately with the installed CLIs (`claude`, `codex`, `agy`) and any usage already known, filling in fresh numbers as they arrive. Pick a CLI (using its default model and effort) and confirm: the confirmation notes that the new CLI's provider will read the old conversation (or says if no old conversation file was found). On both tmux and Rex, `agent-monitor` opens the new CLI in a new tab with the same window name, confirms it is running, moves the orchestrator's role and records to it, and closes only the old orchestrator pane (other panes in the old tab stay open). If the orchestrator is busy, waiting on a question, or has typed text in its prompt (and isn't stopped on a usage limit), nothing changes and the dashboard explains why and asks a second time before forcing. If the new CLI fails to start, it is closed and the old orchestrator keeps its pane and role. The new agent is prompted to check its role, progress, plans, worker records, and the end of the old conversation file (as history only), summarise in under 15 lines, and wait for your confirmation before acting (`[report]` lines are information, never approval). Afterwards the dashboard footer and the new prompt both show the old conversation's resume command.

The report is saved for the dashboard and typed into the orchestrator pane as `[report] <window> <status>: <message>`, as its own message.

**A report never interrupts you.** It is typed only when the orchestrator's turn is over and its prompt is empty (grey placeholder text counts as empty). While it works, asks something, or holds a half-written message, the report waits, and the orchestrator's card says `1 report waiting`. Reports go in oldest first, one at a time; if a worker reports again before the first got in, only the latest does. If you type in the 1.5 s between the report's text and its Enter, Enter is not pressed: the text stays in your prompt, the card says `1 report unsent`, and it is not typed again. With vim keys on, normal mode is left with `i` first. This works for Claude Code, Codex and Antigravity; another CLI, or a new version with a prompt agent-monitor doesn't recognise, keeps reports waiting. A detached `agent-monitor deliver`, started by `report` and `watch`, does the typing and exits when nothing is left.

A worker is `WORKING` while it runs, `READY` once it reports `done`, and `NEEDS YOU` when it waits, reports `blocked`, or stops without reporting. Its report message shows under its card. For `--cli agy` in a git worktree of a repo you already trust in agy, dispatch trusts the worktree for that session only (agy otherwise asks again for every new folder; nothing is saved to its settings). Codex runs every session's commands in its shared background server, whose `$TMUX_PANE` is wherever that server started, so under Codex `dispatch` and `report` find their pane by the thread id in its title instead. Put it first in `~/.codex/config.toml`: `[tui] terminal_title = ["thread-id", "thread-name", "project-name"]`. Prompts are kept in `$DATA_DIR/prompts/`. Each worker's record (how it was dispatched, its latest report, and how many times it reported `done`) is in `$DATA_DIR/reports/`; on ship it becomes a `scorecard.md` row the orchestrator can use to route task types to the CLI and model that do them best.

**Worktree cleanup on ship.** Dispatch records the worker's directory (`dir=`, symlinks resolved; handoff keeps it). When you ship, that directory is moved to `~/.Trash/<folder>-<date>-<time>`, its git entry is removed and its local branch is deleted, but only if all of this holds, else the footer says `kept worktree: <reason>` and nothing is touched: it is a linked git worktree (never a main checkout), not locked, with no submodules and no other worktree inside it, on a branch; its record has a `dir` and no other unshipped worker's record has the same one (or one inside or around it); no other tmux or Rex pane (the orchestrator included) is inside it; there are no modified, staged or untracked files and none marked `assume-unchanged` / `skip-worktree`; and the work is on the remote main, after a fresh `git fetch origin main`: the branch tip is an ancestor of it, or (GitHub with `gh`) its pull request is merged into `main` at exactly that tip. Ignored files (`node_modules`, a copied `.env`, build output) don't block it; they go to the Trash with the folder, so anything missed is recoverable there. The branch goes with `git update-ref -d` against the checked tip, so it stays if it moved meanwhile; `main`/`master` and remote branches are never deleted. Workers shipped before this are not cleaned up.

---

## Agent states

| State | Icon | Color | Meaning |
|---|---|---|---|
| **THINKING** | `⠋` (spinning) | Green | Agent is actively running |
| **WAITING** | `◆` | Yellow → Orange → Red | Needs your answer (question or permission prompt) |
| **DONE** | `✓` | Magenta → Yellow → Orange → Red | Finished in a background window — unseen by you |
| **IDLE** | `○` | Dim | Idle / already seen |

---

## Optional: Claude Code's effort

Claude Code only tells its status line the effort, so have your [status line script](https://code.claude.com/docs/en/statusline) save its input per session, and show the effort while it's at it:

```bash
input=$(cat)
sid=$(echo "$input" | jq -r '.session_id // empty')
mkdir -p ~/.cache/agent-usage/claude-sessions
[ -n "$sid" ] && printf '%s' "$input" > ~/.cache/agent-usage/claude-sessions/"$sid".json
echo "$input" | jq -r '.model.display_name + (if .effort.level then " · " + .effort.level else "" end)'
```

Codex and `agy` already show the effort in their own status lines.

---

## Optional: Live hooks (`DONE` & `WAITING` badges)

Without hooks, `agent-monitor` still detects `THINKING`, `WAITING`, and `IDLE` by scanning pane tails. Adding hooks gives you instant `✓ DONE` badges for tasks that finish while you're in another window, instant `◆ WAITING` alerts when an agent asks you a question, and automatic clearing when you switch to the pane.

<details>
<summary><strong>Claude Code</strong> — <code>~/.claude/settings.json</code></summary>

```json
{
  "hooks": {
    "UserPromptSubmit": [
      {
        "hooks": [{ "type": "command", "command": "/path/to/agent-monitor hook" }]
      }
    ],
    "PreToolUse": [
      {
        "matcher": "AskUserQuestion",
        "hooks": [{ "type": "command", "command": "/path/to/agent-monitor hook" }]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "*",
        "hooks": [{ "type": "command", "command": "/path/to/agent-monitor hook" }]
      }
    ],
    "Notification": [
      {
        "matcher": "permission_prompt|elicitation_dialog",
        "hooks": [{ "type": "command", "command": "/path/to/agent-monitor hook" }]
      }
    ],
    "Stop": [
      {
        "hooks": [{ "type": "command", "command": "/path/to/agent-monitor hook" }]
      }
    ]
  }
}
```

</details>

<details>
<summary><strong>Antigravity CLI (<code>agy</code>)</strong> — <code>~/.gemini/config/hooks.json</code></summary>

```json
{
  "agent-monitor": {
    "PreInvocation": [
      { "type": "command", "command": "/path/to/agent-monitor hook", "timeout": 5 }
    ],
    "PreToolUse": [
      {
        "matcher": "ask_question|ask_user_question",
        "hooks": [
          { "type": "command", "command": "/path/to/agent-monitor hook", "timeout": 5 }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "ask_question|ask_user_question",
        "hooks": [
          { "type": "command", "command": "/path/to/agent-monitor hook", "timeout": 5 }
        ]
      }
    ],
    "Stop": [
      { "type": "command", "command": "/path/to/agent-monitor hook", "timeout": 5 }
    ]
  }
}
```

</details>

<details>
<summary><strong>OpenAI Codex CLI</strong> (<code>~/.codex/hooks.json</code>)</summary>

Merge these entries into your user-level `hooks.json` under
`${CODEX_HOME:-~/.codex}`. Replace `/path/to/agent-monitor` with the absolute
path to the installed binary. Open `/hooks` in Codex to review and trust the
hooks, then start or resume a session in tmux. The `SessionStart` hook
can supply a session ID when it runs in the correct pane.

```json
{
  "hooks": {
    "SessionStart":     [{"hooks": [{"type": "command", "command": "/path/to/agent-monitor hook codex"}]}],
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "/path/to/agent-monitor hook codex"}]}],
    "PreToolUse":       [{"hooks": [{"type": "command", "command": "/path/to/agent-monitor hook codex"}]}],
    "PermissionRequest":[{"hooks": [{"type": "command", "command": "/path/to/agent-monitor hook codex"}]}],
    "PostToolUse":      [{"hooks": [{"type": "command", "command": "/path/to/agent-monitor hook codex"}]}],
    "Stop":             [{"hooks": [{"type": "command", "command": "/path/to/agent-monitor hook codex"}]}],
    "Interrupt":        [{"hooks": [{"type": "command", "command": "/path/to/agent-monitor hook codex"}]}],
    "SessionEnd":       [{"hooks": [{"type": "command", "command": "/path/to/agent-monitor hook codex"}]}]
  }
}
```

See the [Codex hooks reference](https://learn.chatgpt.com/docs/hooks).

</details>

<details>
<summary><strong>tmux</strong> — remember the last agent and clear <code>DONE</code> when switching panes directly (<code>~/.tmux.conf</code>)</summary>

```tmux
set-hook -g after-select-pane 'run-shell -b "/path/to/agent-monitor seen #{pane_id}"'
set-hook -g after-select-window 'run-shell -b "/path/to/agent-monitor seen #{pane_id}"'
set-hook -g client-session-changed 'run-shell -b "/path/to/agent-monitor seen #{pane_id}"'
```

</details>

---

## Optional: Crash recovery (`tmux-resurrect`)

With [tmux-resurrect](https://github.com/tmux-plugins/tmux-resurrect) (and optionally [tmux-continuum](https://github.com/tmux-plugins/tmux-continuum)), add these lines **before** `run '~/.tmux/plugins/tpm/tpm'` in `~/.tmux.conf`:

```tmux
set -g @resurrect-hook-post-save-all '/path/to/agent-monitor save'
set -g @resurrect-hook-post-restore-all '/path/to/agent-monitor restore'
```

Codex recovery needs `"thread-id"` first in `tui.terminal_title` in your Codex config. No Codex hooks are required. Save looks up the title prefix in `$CODEX_HOME/session_index.jsonl` (default `~/.codex/session_index.jsonl`) and skips missing or ambiguous matches unless a matching process already supplied the ID through a hook.

Each save records the running conversation ID, working directory, agent kind, and start time for every agent pane. After a restore, each pane resumes automatically (`claude --resume`, `agy --resume`, `gemini --resume`, or `codex resume`) while keeping its saved role, report and start time.

---

## Configuration & CLI subcommands

| Env variable | Default | Description |
|---|---|---|
| `REFRESH_INTERVAL` | `5` | Seconds between automatic refreshes |
| `STATE_DIR` | `/tmp/claude-agent-states` | Directory for hook state files |
| `DATA_DIR` | `~/.local/share/agent-monitor` | Roles, journal, worker records, prompts, resume data, and `scorecard.md` |
| `MIN_COL_W` | `22` | Minimum column width |
| `NOTES_CMD` | *(unset)* | Command run by `n` via `$SHELL -ic` |
| `AGENT_MONITOR_REX_SOCKET` | *(unset)* | Rex server address passed as `rex -S` (for tests); agent-monitor never starts a Rex server |

Subcommands:
- `agent-monitor` — Launch the TUI dashboard (`--from <block> --client <app>` under Rex, from the key binding above)
- `agent-monitor --backend tmux|rex <subcommand>` — Pick the backend instead of detecting it
- `agent-monitor scan` — Print discovered agents as JSON (handy for debugging/scripting)
- `agent-monitor dispatch <name> [--dir <path>] [--cli claude|agy|codex] [--model <m>] [--effort <level>] [--type <t>] [--planner <m>] [--mcp <server>]... [--prompt-file <path>]` / `report <done|blocked> <message>` / `role` / `handoff <name> [--cli] [--model] [--effort]` — Orchestrator workflow (see above)
- `agent-monitor watch [--interval 30s]` — Report workers that ran out of usage to their orchestrator (see above)
- `agent-monitor deliver` — Type waiting reports into their orchestrators, then exit; `report` and `watch` start it (see above)
- `agent-monitor move <tmux session> [--yes]` — Reopen a tmux session's agents in Rex (see above)
- `agent-monitor save` / `restore` — `tmux-resurrect` crash recovery hooks
- `agent-monitor hook` / `seen [pane_id]` — Lifecycle hook receiver and `DONE` acknowledger

Built in Go with [Bubble Tea](https://github.com/charmbracelet/bubbletea) and [Lipgloss](https://github.com/charmbracelet/lipgloss). See [`SPEC.md`](SPEC.md) for the behavioral specification.

## License

[MIT](LICENSE) © 2026 Fernando Arriagada
