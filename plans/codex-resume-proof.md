# Codex recovery proof, 2026-12-17

## 1. Live save

I compared the saved pane-to-ID map with unique matches from `tmux list-panes -a` titles and the real session index. All seven existing indexed panes plus worker %150 matched. Pane %138 had zero matches and was skipped.

```text
$ env DATA_DIR=/private/tmp/codex-resume.EHY6cJ/final /private/tmp/codex-resume.EHY6cJ/agent-monitor save
agent-monitor save: 26 agents
$ grep codex /private/tmp/codex-resume.EHY6cJ/final/resume
agendalo	2	1	%96	01a28071-0988-73f3-b84b-7c1a48ac24cf	/Users/fenho/Documents/agendalo	1797451220	codex
agendalo	4	0	%140	01a28011-25af-70c0-a17a-b9766a7e2344	/Users/fenho/Documents/agendalo-worktrees/rep-12	1797444936	codex
agent-dashboard	2	0	%150	01a284c1-74db-7d62-bc18-2bf8b47b3e3a	/Users/fenho/Documents/agent-monitor-go-worktrees/codex-resume	1797523599	codex
nfc-present	0	0	%149	01a2847a-ffb4-7212-9ffe-e745c7500c10	/Users/fenho/Documents/nfc-present	1797522853	codex
privanza	0	0	%12	01a28073-cdf5-7202-bb83-bc77555e2749	/Users/fenho/Documents/privanza	1797451402	codex
privanza	2	0	%135	01a27ef0-c54d-74b3-b1d2-02dd6c337552	/Users/fenho/Documents/privanza-worktrees/kas-01	1797426037	codex
privanza	3	0	%139	01a27fe8-a16e-7e23-b94e-7446b50da8e9	/Users/fenho/Documents/privanza-worktrees/kas-01-drive	1797442281	codex
privanza	4	0	%146	01a28077-0f0a-7513-a347-36c9a1fe0a62	/Users/fenho/Documents/privanza-worktrees/kas-02	1797451615	codex
```

## 2. Skipping uncertain IDs

`go test ./internal/tmux -run TestCodexTitleResolution -v` covers unknown, ambiguous, missing and short prefixes, a truncated index ID and a missing file. Each returns an empty ID, which `Save` skips for Codex. The positive cases cover repeated records, both ellipses and full IDs. Independent review prompted the truncated-ID check. `go vet ./...` and `go test ./...` passed.

## 3. Live restore

I started Codex in detached window @106 with a separate CODEX_HOME under the scratch folder. Excerpt from `tmux capture-pane -p -t %151` before closing it:

```text
› Reply only with ORCHID-5937. Do not run any tools.
• ORCHID-5937
  Worked for 2s • 1:08 PM
```

I saved using that same home and the scratch test directory.

```text
$ env CODEX_HOME=/private/tmp/codex-resume.EHY6cJ/home DATA_DIR=/private/tmp/codex-resume.EHY6cJ/test /private/tmp/codex-resume.EHY6cJ/agent-monitor save
agent-monitor save: 19 agents
$ grep codex /private/tmp/codex-resume.EHY6cJ/test/resume
agent-dashboard	3	0	%151	01a284c3-28e9-7362-8878-c05db396609a	/private/tmp/codex-resume.EHY6cJ/demo	1797523707	codex
```

I killed @106 and opened detached window @107 with the same scratch home and the exact command from the Codex branch of `resumeCommand` in `internal/tmux/resume.go`.

```sh
cd '/private/tmp/codex-resume.EHY6cJ/demo' && codex resume -- '01a284c3-28e9-7362-8878-c05db396609a'
```

Excerpt from `tmux capture-pane -p -t %152` after reopening, with no new prompt sent:

```text
› Reply only with ORCHID-5937. Do not run any tools.
• ORCHID-5937
  Worked for 2s • 1:08 PM
```

Both pane titles began with `01a284c3-28e9-7362-8878-c05db...`.

## 4. Isolation

All saves used scratch DATA_DIR directories (`real`, `test`, `final`) under `/private/tmp/codex-resume.EHY6cJ`. I built the test binary there. I never typed into, closed or restarted any existing Codex pane. I closed only @106 and @107. I used a private temporary copy of auth.json for the demo and removed it afterward. I made no edits to ~/.codex, installed no hooks and left the real resume file and main checkout binary alone.

The scratch daemon survived window closure. I verified its executable paths and CODEX_HOME, then sent SIGTERM to PIDs 97371 and 97352 with the scratch CODEX_HOME set. Both exited, no scratch app-server remained, and real daemon PID 18934 retained its original start time.
