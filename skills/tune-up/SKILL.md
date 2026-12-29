---
name: tune-up
description: Review the monthly agent setup tune-up report, explain each shortlisted item's trade-offs in plain words, and apply only the changes the user approves.
---

# Tune-Up

Once a month, `skills/tune-up/collect` reads local session logs, installed skills,
plugins, connectors, rules, and the scorecard, then writes a one-page report to
`${DATA_DIR:-~/.local/share/agent-monitor}/tune-up/<YYYY-MM>.md` (plus `.json`).
It uses standard-library Python only, calls no model, and changes nothing in your
setup on its own.

## Privacy rules

- Never open raw session logs or print message text, prompts, tool arguments,
  tool results, project/folder names, session IDs, or settings values.
- Work from the generated report in `$DATA_DIR/tune-up/<YYYY-MM>.md` (and `.json`).

## What each CLI measures

| CLI | Log files | Events that count as use | Deduplication | Context (1st request) |
|---|---|---|---|---|
| **Claude Code** | `$CLAUDE_CONFIG_DIR/projects/*/*.jsonl` (default `~/.claude`) | `tool_use` `Skill` (`input.skill`); `Read`/`read_file` of an installed skill file; `<command-name>` slash commands; `tool_use` `mcp__<server>__*` | Record `uuid` and `tool_use.id` | First `message.usage` (`input_tokens + cache_creation_input_tokens + cache_read_input_tokens`) |
| **Codex** | `$CODEX_HOME/sessions/*/*/*/rollout-*.jsonl` and `archived_sessions/*.jsonl` (default `~/.codex`) | `custom_tool_call`/`function_call` reading an installed `SKILL.md`; `mcp_tool_call` or `mcp__<server>__*` | Tool `call_id` | First `token_count` `input_tokens` |
| **Antigravity (`agy`)** | `$ANTIGRAVITY_CLI_DIR/brain/*/.system_generated/logs/transcript.jsonl` (default `~/.gemini/antigravity-cli`) | `read_file`/`view_file`/`run_command` reading an installed `SKILL.md`; `mcp__<server>__*` or `mcp_<server>_*` | `step_index` | First `PLANNER_RESPONSE` (`input_tokens + cache_read_tokens`) |

- **Loaded & size estimates**: In Claude, `skill_listing`, `deferred_tools_delta`,
  `mcp_instructions_delta`, and `SessionStart:startup` `hook_success` attachments
  record which installed items loaded and their character length. Account
  connectors (`claude_ai_*`) and plugin connectors (`plugin_*`) loaded in recent
  Claude sessions are treated as installed connectors with both their deferred
  tool lines and `mcp_instructions_delta` blocks counted in the estimate.
  Elsewhere, skill frontmatter and rule file sizes are used; Codex-only or
  Antigravity-only MCP connectors without logged tool schemas show `—` for size
  and stay out of the shortlist. Loaded sessions count only sessions on or after
  an item's install date where it was available. All token sizes are **estimates**
  at 4 characters per token; the median first-request total is shown beside them
  as context, not as the saving. All dates are converted to local time.
- **`can't measure`**: Passive instruction/rule files (`AGENTS.md`, `CLAUDE.md`,
  `GEMINI.md`, `.claude/rules/*`, `.codex/rules/*`), plugins with startup hooks
  (`SessionStart`), and plugins with no callable skills, commands, or MCP tools.
  Never reported as zero and never shortlisted.
- **`not measured` / `partial`**: Missing or unreadable log folders, unreadable
  log files skipped during a scan, or missing scorecard. Any item that applies to
  an unmeasured or partial CLI never claims `no use seen` and is never shortlisted.
- **`other` / not covered**: Project-only connectors not in user config and any
  other non-installed name seen in logs are counted only under `other` and never
  printed. Codex plugins and system skills and Antigravity built-in skills are
  noted as not covered. Multi-skill packs (such as `anthropic-skills`) also report
  how many of their individual skills were used.

## Shortlist rules

An item enters the shortlist (at most 5, ranked by `est_tokens_per_session × loaded_sessions`)
only when all of these hold:
1. Its use can be measured (`no use seen` across all CLIs where it applies, with
   no startup hook and no unmeasured or partial CLI).
2. At least one CLI where it loaded has logs covering at least 28 days.
3. It was installed at least 28 days ago.
4. It actually loaded in sessions where it was available.
5. It is not a safety, privacy, or permission rule.

"Nothing worth changing this month." is a valid result.

## How to walk the user through a report

1. Find the latest report in `${DATA_DIR:-~/.local/share/agent-monitor}/tune-up/`.
   If none exists for the current month, run `skills/tune-up/collect` first.
2. Give a brief plain-language overview:
   - Log coverage dates and session counts per CLI (flag any CLI under 28 days or
     `not measured`).
   - Median first-request context tokens per CLI.
   - Dev-cycle scorecard trend (note months under 10 tasks as `too few to tell`,
     and never claim that a workflow rule change caused a change).
   - How many items made the shortlist (or that nothing looks worth changing).
3. Go through the shortlist **one item at a time**, waiting for the user's answer
   before moving on:
   - State the evidence: `"no use seen in N sessions"`, date range, install date,
     and estimated tokens per session (plus any passive hook note).
   - Explain in plain words **what the user would lose** by removing or disabling it.
   - Give the exact **how to undo it** step.
   - **Before removing a big item** (for example, >= 500 estimated tokens/session,
     a plugin with hooks, or a connector with many tools), compare **two fresh
     identical sessions**, one with the item enabled and one with it disabled, and
     show the actual first-request token difference before making it permanent.
   - Ask clearly whether to remove/disable it, keep it, or defer it.
4. Apply **only** what the user explicitly approves:
   - Before modifying anything, record the exact undo instructions (backup file
     path, original symlink target, or reinstall command) for the user.
   - Never touch safety, privacy, or permission rules.
   - Never apply changes automatically or batch unapproved removals.

## Monthly schedule (macOS)

Install from the permanent main checkout (not a temporary worktree). The launchd
job checks daily at 10:00 (or at wake if asleep), runs once per month when the
current month's `.md` report does not exist yet (retrying automatically on later
days if a run fails, notifying failure at most once per month), logs errors to
`$DATA_DIR/tune-up/`, and sends a Mac notification when ready:

```sh
skills/tune-up/collect --install
skills/tune-up/collect --uninstall
```

Trigger the installed job once by hand (even if this month's report already
exists, without deleting old reports):

```sh
touch "${DATA_DIR:-$HOME/.local/share/agent-monitor}/tune-up/.run-once"
launchctl kickstart -k "gui/$(id -u)/com.agent-monitor.tune-up"
```

Run once directly without launchd:

```sh
skills/tune-up/collect
```
