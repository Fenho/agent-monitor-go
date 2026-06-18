# agent-monitor

A Kanban-style TUI for monitoring and managing Claude Code agents running across
tmux sessions. One tmux session = one quest; the dashboard groups agents by quest
and moves them through swim lanes (WORKING → MY REVIEW → PR REVIEW → ship).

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

## License

[MIT](LICENSE) © 2026 Fernando Arriagada
