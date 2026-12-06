<div align="center">

# agent-monitor

**A Kanban-style tmux dashboard for AI coding agents running across your projects.**  
Monitor, navigate, track stages, and resume **Claude Code**, **Antigravity CLI (`agy`)**, and **Gemini CLI (`gemini`)** from a single popup.

![Go 1.25+](https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white)
![tmux](https://img.shields.io/badge/tmux-popup-1BB91F?logo=tmux&logoColor=white)
![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)

<br/>

![agent-monitor demo](docs/demo.svg)

</div>

---

## Why

When you have 5–15 coding agents scattered across tmux sessions, it's easy to lose track of which one is still thinking, which one is blocked waiting for your answer, and which one quietly finished 20 minutes ago.

`agent-monitor` pops up over tmux (`prefix + a`), lays out every tmux session as a **project row** and every agent as a **card** across `PLANNING → EXECUTING → REVIEWING`, and lets you jump straight to any pane in two keystrokes.

## Features

- **Multi-agent discovery** — Automatically finds Claude Code (`claude`), Antigravity CLI (`agy`), and Gemini CLI (`gemini`) across all tmux sessions. Antigravity and Gemini cards show a subtle blue dot (`•`), and `agy` cards automatically pull real conversation titles from Antigravity's local summary DB.
- **Live state tracking** — Shows `THINKING`, `WAITING` (questions & permission prompts), unseen `DONE`, and `IDLE` states with time-based color escalation. Works out of the box via pane-scan fallback, or instantaneously with lifecycle hooks.
- **Kanban stages & time tracking** — Advance cards with `f` / `b`, auto-detect CLI plan mode into `PLANNING`, park always-on agents in `STANDING`, and ship (`f` on `REVIEWING`) to append per-stage durations to `~/.local/share/agent-monitor/history.md` and close the pane.
- **Two-keystroke jumping** — Navigate with `h/j/k/l` or type a card's grid address (`01`, `12`, `80` for standing, `90` for free sessions) to switch tmux client, window, and pane immediately.
- **Crash recovery** — Integrates with `tmux-resurrect` so `claude --resume`, `agy --resume`, and `gemini --resume` restore your conversations, Kanban stages, and tracked times after a reboot.

---

## Quick start

### Requirements

- **Go 1.25+** (to build)
- **tmux**
- At least one of: **Claude Code** (`claude`), **Antigravity CLI** (`agy`), or **Gemini CLI** (`gemini`)

### Build

```bash
git clone https://github.com/Fenho/agent-monitor-go.git
cd agent-monitor-go
go build -o agent-monitor .
```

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

---

## Keybindings

| Key | Action |
|---|---|
| `h` / `l` or `←` / `→` | Jump between stage columns (or step across `FREE` / `STANDING`) |
| `j` / `k` or `↑` / `↓` | Move through stacked cards in a cell, then between project rows |
| `00`–`79` (+ 3rd digit if stacked) | Jump straight to a card by its grid address (`<row><stage>[<idx>]`) |
| `80`–`89` / `90`–`99` | Jump to a `STANDING` agent (`8x`) or `FREE` session (`9x`) |
| `Enter` | Jump to the selected agent pane (or free session) |
| `f` / `b` | Move card forward / backward a stage (`f` on `REVIEWING` confirms & ships) |
| `s` | Toggle `STANDING` (moves always-on agents to the `STANDING` row) |
| `n` | Run `NOTES_CMD` in your interactive shell, resuming the dashboard on exit |
| `r` | Refresh immediately |
| `Esc` | Cancel a half-typed grid address, or quit |
| `q` | Quit |

---

## Agent states

| State | Icon | Color | Meaning |
|---|---|---|---|
| **THINKING** | `⠋` (spinning) | Green | Agent is actively running |
| **WAITING** | `◆` | Yellow → Orange → Red | Needs your answer (question or permission prompt) |
| **DONE** | `✓` | Magenta → Yellow → Orange → Red | Finished in a background window — unseen by you |
| **IDLE** | `○` | Dim | Idle / already seen |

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
<summary><strong>tmux</strong> — auto-clear <code>DONE</code> when switching panes directly (<code>~/.tmux.conf</code>)</summary>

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

Each save records the running conversation ID, working directory, agent kind, and start time for every agent pane. After a restore, each pane resumes automatically (`claude --resume`, `agy --resume`, or `gemini --resume`) while keeping its saved Kanban stage and elapsed stage time.

---

## Configuration & CLI subcommands

| Env variable | Default | Description |
|---|---|---|
| `REFRESH_INTERVAL` | `5` | Seconds between automatic refreshes |
| `STATE_DIR` | `/tmp/claude-agent-states` | Directory for hook state files |
| `DATA_DIR` | `~/.local/share/agent-monitor` | Stages, stage journal, resume data, and `history.md` |
| `MIN_COL_W` | `22` | Minimum stage column width |
| `NOTES_CMD` | *(unset)* | Command run by `n` via `$SHELL -ic` |

Subcommands:
- `agent-monitor` — Launch the TUI dashboard
- `agent-monitor scan` — Print discovered agents as JSON (handy for debugging/scripting)
- `agent-monitor save` / `restore` — `tmux-resurrect` crash recovery hooks
- `agent-monitor hook` / `seen [pane_id]` — Lifecycle hook receiver and `DONE` acknowledger

Built in Go with [Bubble Tea](https://github.com/charmbracelet/bubbletea) and [Lipgloss](https://github.com/charmbracelet/lipgloss). See [`SPEC.md`](SPEC.md) for the behavioral specification.

## License

[MIT](LICENSE) © 2026 Fernando Arriagada
