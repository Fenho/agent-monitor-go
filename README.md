# agent-monitor

A Kanban-style TUI for monitoring and managing Claude Code agents running across
tmux sessions. Each tmux session is a project row; each agent is a card that moves
through PLANNING → EXECUTING → REVIEWING. Always-on agents can be marked STANDING,
and sessions with no agent are listed as FREE.

A ground-up Go rewrite built on [Bubble Tea](https://github.com/charmbracelet/bubbletea)
and [Lipgloss](https://github.com/charmbracelet/lipgloss), implemented from the
behavioral specification in [`SPEC.md`](SPEC.md).

> **Status:** early — Phase 1 (agent discovery + Kanban render + navigation).
> See the build phases in `SPEC.md`.

## Requirements

- Go 1.25+ (to build)
- tmux
- Claude Code CLI
- macOS for sound notifications (`afplay`); `gh` and `terminal-notifier` optional

## Build & run

```bash
go build -o agent-monitor .
./agent-monitor
```

Run it as a tmux popup (add to `~/.tmux.conf`):

```tmux
bind a display-popup -E -w 90% -h 80% /path/to/agent-monitor
```

Keys: type a card's number to jump to it (`8x` standing, `9x` free sessions),
`h/l` within a row, `j/k` between rows, `f/b` move a card's stage (`f` on
REVIEWING ships it: logs time per stage to `~/.local/share/agent-monitor/history.md`
and closes the pane),
`s` toggle standing, `n` run `NOTES_CMD` (e.g. `-e NOTES_CMD=notes` on the popup
binding; it runs in your interactive shell, so aliases work), `Enter` jump to the agent (or free session), `r` refresh,
`q` quit.

## Crash recovery

With [tmux-resurrect](https://github.com/tmux-plugins/tmux-resurrect) (and
optionally tmux-continuum for automatic saves), add before the plugin manager
line in `~/.tmux.conf`:

```tmux
set -g @resurrect-hook-post-save-all '/path/to/agent-monitor save'
set -g @resurrect-hook-post-restore-all '/path/to/agent-monitor restore'
```

Each save records which Claude conversation runs in each pane; after a restore
every pane picks its conversation back up with `claude --resume`, keeping its
stage and time.

## License

[MIT](LICENSE) © 2026 Fernando Arriagada
