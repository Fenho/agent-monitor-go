# codex-resume: save and resurrect Codex panes without hooks

## Goal

`agent-monitor save` writes a line for every open Codex pane that has a conversation, so
`restore` reopens it with `codex resume` after a reboot. Today it saves none (verified
2026-12-17: 8 Codex panes open, 0 in `~/.local/share/agent-monitor/resume`).

## Why it fails today (verified)

- Save takes a Codex pane's conversation id only from the pane option
  `@agent-monitor-codex-session`, which the `SessionStart` hook sets (`internal/tmux/hooks.go`
  `rememberCodexSession`, read in `internal/tmux/tmux.go` around line 408).
- Codex runs every session's hooks in its one shared app-server daemon. Its `$TMUX_PANE` is the
  pane the daemon started in (`%48`, the agent-dashboard orchestrator), so the hook never finds
  the right pane. Installing the hooks was tried live and reverted: they reported to `%48`.
- Codex already puts the thread id first in each pane's title
  (`tui.terminal_title = ["thread-id", ...]` in `~/.codex/config.toml`), shortened to 29
  characters plus `...`, e.g. `01a28071-0988-73f3-b84b-7c1a4... | Take over as orchestrator | agendalo`.
  `paneForThread` in `internal/tmux/dispatch.go` already parses that title.
- `~/.codex/session_index.jsonl` has one JSON line per thread with its full `id`. Each of the
  7 used panes' prefixes matched exactly one id there. A never-used session has no index line,
  and `codex resume` refuses it anyway ("no rollout found"), so skipping it is right.

## Design

1. In Scan, for a Codex pane: take the id prefix from the pane title (same rule as
   `paneForThread`: first ` | ` field, `...`/`…` trimmed, at least 20 characters), and expand it
   to the full id from `$CODEX_HOME/session_index.jsonl` (default `~/.codex`). Use it only when
   exactly one id starts with the prefix; otherwise leave SessionID empty (the pane is skipped,
   as now). Keep the existing pane-option path first if it's set and matches the pid; the title
   is the fallback. Share the title parsing with `paneForThread` rather than copying it.
2. Read the index once per Scan, not once per pane.
3. Restore is unchanged (`codex resume -- <id>` in the saved folder).

## Not doing

- Fixing the Codex hooks (live states for Codex cards). Later, separately: the hook could find
  its pane from the payload's `session_id` the same way. Don't reinstall hooks.
- Any change to the user's `~/.codex` files.

## Safety

- Read-only on the user's tmux and `~/.codex`. Run save with a scratch `DATA_DIR`, so the real
  `resume` file isn't overwritten during testing. Never quit, restart or type into the user's
  Codex panes.
- Don't rebuild the main checkout's binary (the orchestrator does that after merge).

## Acceptance checks

1. A test feeds a pane title and an index with several ids: a unique prefix gives the full id;
   an unknown prefix, an ambiguous one and a title without an id give none.
2. `agent-monitor save` with a scratch `DATA_DIR` against the user's real tmux writes one
   `codex` line per used Codex pane (7 today), each with the full id from the index.
3. Live: a throwaway Codex conversation the worker starts in its own new tmux window (one short
   prompt), saved, window killed, then reopened with the exact command `restore` would run,
   shows the same conversation.
4. `go vet ./...` and `go test ./...` pass; README's crash-recovery section says Codex needs
   `thread-id` first in `tui.terminal_title` and no hooks.

## Progress

- Verified the Scan and restore paths. Implementing shared title parsing and a lazy per-scan index. Next run tests and live checks with scratch data and a separate Codex home in /private/tmp/codex-resume.EHY6cJ.

- Implemented and tested the fallback, shared parsing with dispatch and effort detection, and documented configuration. Vet and all tests passed. Scratch save found eight indexed panes including this worker, plus one unindexed pane skipped. Next verify a throwaway conversation and obtain independent review.

- Completed the live round trip in scratch windows @106 and @107 and closed both. Independent review found no blockers and suggested rejecting partial IDs. Added UUID validation and a regression case so a truncated index record cannot become a restore target.
- Final vet, tests and independent comparison of live pane titles against the saved IDs passed. All acceptance checks are complete. See [proof](codex-resume-proof.md). Ready for orchestrator review.

- Follow-up cleanup complete. Stopped the scratch daemon and update loop that survived closing tmux. Verified no scratch app-server remained and PID 18934 was unchanged.
