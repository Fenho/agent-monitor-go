#!/usr/bin/env python3
"""Tests for skills/tune-up/collect covering Acceptance Checks A, B, C, E, F."""
from __future__ import annotations

import hashlib
import importlib.machinery
import importlib.util
import json
import os
import plistlib
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest
from datetime import date, datetime
from pathlib import Path

HERE = Path(__file__).resolve().parent
COLLECT_PATH = HERE / "collect"
TESTDATA_DIR = HERE / "testdata"
PRIVATE_MARKER = "PRIVATE_MARKER_999"


def load_collect_module():
    loader = importlib.machinery.SourceFileLoader("tune_up_collect", str(COLLECT_PATH))
    spec = importlib.util.spec_from_loader("tune_up_collect", loader)
    assert spec is not None
    mod = importlib.util.module_from_spec(spec)
    loader.exec_module(mod)
    return mod


collect = load_collect_module()


def set_mtime(path: Path, iso_day: str) -> None:
    dt = datetime.fromisoformat(f"{iso_day}T12:00:00")
    ts = dt.timestamp()
    os.utime(path, (ts, ts))


def snapshot_tree(root: Path, exclude: Path | None = None) -> dict[str, tuple[int, str]]:
    """Return {relpath: (size, sha256)} for all files under root outside exclude."""
    snap: dict[str, tuple[int, str]] = {}
    ex_res = exclude.resolve() if exclude else None
    for dirpath, _, filenames in os.walk(root):
        dp = Path(dirpath).resolve()
        if ex_res is not None and (dp == ex_res or ex_res in dp.parents):
            continue
        for fn in filenames:
            fp = Path(dirpath) / fn
            if fp.is_symlink():
                snap[str(fp.relative_to(root))] = (-1, os.readlink(fp))
            else:
                data = fp.read_bytes()
                snap[str(fp.relative_to(root))] = (len(data), hashlib.sha256(data).hexdigest())
    return snap


def build_synthetic_home(
    base: Path,
    *,
    include_codex_logs: bool = True,
    short_window_days: int | None = None,
) -> dict[str, str]:
    """Create an isolated fake HOME with installed skills, plugins, connectors, rules, logs, and scorecard."""
    home = base / "home"
    data_dir = base / "data"
    agents_skills = home / ".agents" / "skills"
    claude_dir = home / ".claude"
    claude_skills = claude_dir / "skills"
    codex_dir = home / ".codex"
    gemini_dir = home / ".gemini"
    agy_dir = gemini_dir / "antigravity-cli"
    cfg_dir = home / ".config" / "agent-monitor"

    for d in (
        agents_skills,
        claude_skills,
        claude_dir / "plugins",
        claude_dir / "rules",
        codex_dir / "rules",
        agy_dir / "skills",
        gemini_dir / "config",
        cfg_dir,
        data_dir,
    ):
        d.mkdir(parents=True, exist_ok=True)

    # Installed skills (all invented names; descriptions sized to control ranking)
    skill_specs = [
        ("alpha", "2026-08-01", "Alpha skill description text"),
        ("beta", "2026-08-01", "Beta skill used only by reading its file"),
        ("gamma", "2026-08-01", "Gamma unused skill one"),
        ("delta", "2026-08-01", "Delta unused skill two with a longer description so it ranks higher"),
        ("epsilon", "2026-08-01", "Epsilon unused skill three with medium text"),
        ("zeta", "2026-08-01", "Zeta unused skill four"),
        ("eta", "2026-08-01", "Eta unused skill five"),
        ("theta", "2026-08-01", "Theta unused skill six"),
        ("iota", "2026-11-10", "Iota newly installed skill (under 28 days old)"),
        ("guard-safety", "2026-08-01", "Safety guard skill that must never be shortlisted even if unused"),
    ]
    lock_skills = {}
    for sname, inst_day, desc in skill_specs:
        sdir = agents_skills / sname
        sdir.mkdir(parents=True, exist_ok=True)
        md = sdir / "SKILL.md"
        md.write_text(f"---\nname: {sname}\ndescription: {desc}\n---\n# {sname}\nBody.\n", encoding="utf-8")
        set_mtime(md, inst_day)
        set_mtime(sdir, inst_day)
        os.symlink(sdir, claude_skills / sname)
        lock_skills[sname] = {"installedAt": f"{inst_day}T00:00:00Z"}

    (home / ".agents" / ".skill-lock.json").write_text(
        json.dumps({"version": 1, "skills": lock_skills}), encoding="utf-8"
    )

    # Installed Claude plugin: sprocket@test-market (old, unused)
    plugin_dir = claude_dir / "plugins" / "cache" / "sprocket"
    (plugin_dir / "skills" / "sprocket-cmd").mkdir(parents=True, exist_ok=True)
    (plugin_dir / "skills" / "sprocket-cmd" / "SKILL.md").write_text(
        "---\nname: sprocket-cmd\ndescription: Sprocket plugin command description text\n---\n# Sprocket\n",
        encoding="utf-8",
    )
    (claude_dir / "plugins" / "installed_plugins.json").write_text(
        json.dumps({
            "version": 1,
            "plugins": {
                "sprocket@test-market": [{
                    "scope": "user",
                    "installPath": str(plugin_dir),
                    "installedAt": "2026-08-05T00:00:00Z",
                }]
            },
        }),
        encoding="utf-8",
    )
    (claude_dir / "settings.json").write_text(
        json.dumps({
            "enabledPlugins": {"sprocket@test-market": True},
            "secretToken": f"tok-{PRIVATE_MARKER}",
        }),
        encoding="utf-8",
    )

    # Installed MCP connectors:
    # - widget-mcp (global, used across all 3 CLIs)
    # - gadget-mcp (global Claude, unused, heavy instructions -> top of shortlist)
    # - project-only-mcp (project-scoped, never loaded -> never shortlisted)
    claude_json = home / ".claude.json"
    claude_json.write_text(
        json.dumps({
            "mcpServers": {
                "widget-mcp": {"command": "widget", "env": {"API_KEY": PRIVATE_MARKER}},
                "gadget-mcp": {"command": "gadget", "args": [f"--secret={PRIVATE_MARKER}"]},
            },
            "projects": {
                f"/Users/me/{PRIVATE_MARKER}/repo": {
                    "mcpServers": {
                        "project-only-mcp": {"command": "proj", "env": {"SECRET": PRIVATE_MARKER}},
                    }
                }
            },
        }),
        encoding="utf-8",
    )
    set_mtime(claude_json, "2026-08-01")

    # Codex config.toml (widget-mcp enabled, disabled-mcp disabled, private marker in env/project)
    codex_toml = codex_dir / "config.toml"
    codex_toml.write_text(
        f'model = "test-model"\n'
        f'[projects."/Users/me/{PRIVATE_MARKER}/repo"]\n'
        f'trust_level = "trusted"\n'
        f'[mcp_servers.widget-mcp]\n'
        f'command = "widget"\n'
        f'args = ["--token={PRIVATE_MARKER}"]\n'
        f'[mcp_servers.disabled-mcp]\n'
        f'enabled = false\n'
        f'command = "off"\n',
        encoding="utf-8",
    )
    set_mtime(codex_toml, "2026-08-01")

    # Antigravity mcp_config.json
    agy_mcp = gemini_dir / "config" / "mcp_config.json"
    agy_mcp.write_text(
        json.dumps({
            "mcpServers": {
                "widget-mcp": {"command": "widget", "env": {"TOKEN": PRIVATE_MARKER}},
            }
        }),
        encoding="utf-8",
    )
    set_mtime(agy_mcp, "2026-08-01")

    # Passive rules & protected permission rules (with private marker in body to prove content is never emitted)
    for rpath, day in [
        (home / ".agents" / "AGENTS.md", "2026-10-15"),
        (claude_dir / "CLAUDE.md", "2026-10-12"),
        (gemini_dir / "GEMINI.md", "2026-10-10"),
        (cfg_dir / "rules.md", "2026-10-20"),
        (codex_dir / "rules" / "allow.rules", "2026-09-01"),
    ]:
        rpath.write_text(f"# Rule text containing {PRIVATE_MARKER}\n" * 10, encoding="utf-8")
        set_mtime(rpath, day)

    # Copy session log fixtures
    claude_proj = claude_dir / "projects" / f"-Users-me-{PRIVATE_MARKER}-repo"
    claude_proj.mkdir(parents=True, exist_ok=True)
    claude_raw = (TESTDATA_DIR / "claude_session_1.jsonl").read_text(encoding="utf-8")
    if short_window_days is not None:
        # Collapse end date from 2026-11-05 to 2026-10-11 (10 days after 2026-10-01)
        claude_raw = claude_raw.replace("2026-11-05", "2026-10-11")
    (claude_proj / f"sess-{PRIVATE_MARKER}.jsonl").write_text(claude_raw, encoding="utf-8")

    if include_codex_logs:
        codex_sess = codex_dir / "sessions" / "2026" / "10" / "02"
        codex_sess.mkdir(parents=True, exist_ok=True)
        codex_raw = (TESTDATA_DIR / "codex_rollout_1.jsonl").read_text(encoding="utf-8")
        if short_window_days is not None:
            codex_raw = codex_raw.replace("2026-11-04", "2026-10-12")
        (codex_sess / f"rollout-{PRIVATE_MARKER}.jsonl").write_text(codex_raw, encoding="utf-8")

    agy_logs = agy_dir / "brain" / f"conv-{PRIVATE_MARKER}" / ".system_generated" / "logs"
    agy_logs.mkdir(parents=True, exist_ok=True)
    agy_raw = (TESTDATA_DIR / "agy_transcript_1.jsonl").read_text(encoding="utf-8")
    if short_window_days is not None:
        agy_raw = agy_raw.replace("2026-11-06", "2026-10-13")
    (agy_logs / "transcript.jsonl").write_text(agy_raw, encoding="utf-8")

    # Scorecard fixture
    shutil.copyfile(TESTDATA_DIR / "scorecard.md", data_dir / "scorecard.md")

    return {
        "HOME": str(home),
        "DATA_DIR": str(data_dir),
        "XDG_CONFIG_HOME": str(home / ".config"),
        "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
    }


class TestTuneUpCollect(unittest.TestCase):
    def test_acceptance_a_known_counts_and_edge_cases(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            report, md, _ = collect.collect_report(env=env, month="2026-11", now_date=date(2026, 11, 20))

            by_cli = {s["cli"]: s for s in report["sources"]}
            self.assertEqual(by_cli["claude"]["status"], "ok")
            self.assertEqual(by_cli["claude"]["sessions"], 1)
            self.assertEqual(by_cli["claude"]["coverage_days"], 35)  # 2026-10-01 .. 2026-11-05
            self.assertEqual(by_cli["claude"]["corrupt_lines"], 1)
            self.assertEqual(by_cli["claude"]["duplicate_records"], 2)  # dup uuid + dup tool_use.id
            self.assertEqual(by_cli["claude"]["median_first_request_tokens"], 40000)

            self.assertEqual(by_cli["codex"]["status"], "ok")
            self.assertEqual(by_cli["codex"]["sessions"], 1)
            self.assertEqual(by_cli["codex"]["coverage_days"], 33)  # 2026-10-02 .. 2026-11-04
            self.assertEqual(by_cli["codex"]["corrupt_lines"], 1)
            self.assertEqual(by_cli["codex"]["duplicate_records"], 1)  # dup call_id
            self.assertEqual(by_cli["codex"]["median_first_request_tokens"], 16000)

            self.assertEqual(by_cli["agy"]["status"], "ok")
            self.assertEqual(by_cli["agy"]["sessions"], 1)
            self.assertEqual(by_cli["agy"]["coverage_days"], 34)  # 2026-10-03 .. 2026-11-06
            self.assertEqual(by_cli["agy"]["corrupt_lines"], 1)
            self.assertEqual(by_cli["agy"]["duplicate_records"], 1)  # dup step_index
            self.assertEqual(by_cli["agy"]["median_first_request_tokens"], 14000)

            items = {it["id"]: it for it in report["items"]}

            # alpha: 1 Skill tool call + 1 <command-name>/alpha in Claude = 2 (duplicated record ignored!)
            self.assertEqual(items["skill:alpha"]["uses"], 2)
            self.assertEqual(items["skill:alpha"]["uses_by_cli"]["claude"], 2)

            # beta: used ONLY by reading its SKILL.md file (1 Claude Read + 1 Codex exec + 1 agy read_file = 3)
            self.assertEqual(items["skill:beta"]["status"], "used")
            self.assertEqual(items["skill:beta"]["uses"], 3)
            self.assertEqual(items["skill:beta"]["uses_by_cli"], {"agy": 1, "claude": 1, "codex": 1})

            # widget-mcp: 1 Claude + 1 Codex + 1 agy = 3 (duplicate tool_use.id in Claude ignored!)
            self.assertEqual(items["connector:widget-mcp"]["uses"], 3)
            self.assertEqual(items["connector:widget-mcp"]["uses_by_cli"], {"agy": 1, "claude": 1, "codex": 1})

            # gadget-mcp: no use seen, loaded in Claude with deferred tool line + mcp instructions
            self.assertEqual(items["connector:gadget-mcp"]["status"], "no use seen")
            self.assertEqual(items["connector:gadget-mcp"]["uses"], 0)
            self.assertEqual(items["connector:gadget-mcp"]["loaded_sessions"], 1)

            # sprocket plugin: namespaced skill_listing line "- sprocket:sprocket-cmd: Sprocket plugin command"
            # must be matched accurately (49 chars incl. newline, not dropped by naive ":" split)
            self.assertEqual(items["plugin:sprocket@test-market"]["est_chars_per_session"], 49)

            # disabled-mcp from Codex config.toml must not appear as active
            self.assertNotIn("connector:disabled-mcp", items)

            # Uninstalled calls counted under "other":
            # Claude: 1 unknown command + 1 uninstalled Skill + 1 uninstalled MCP = 3
            # Codex: 1 mystery MCP = 1
            # agy: 1 ghost skill read = 1
            self.assertEqual(report["other"]["total_calls"], 5)
            self.assertEqual(report["other"]["by_cli"], {"claude": 3, "codex": 1, "agy": 1})

            # Passive rules say "can't measure", never 0, never shortlisted
            self.assertEqual(items["rule:AGENTS.md"]["status"], "can't measure")
            self.assertIsNone(items["rule:AGENTS.md"]["uses"])
            self.assertTrue(items["rule:codex/rules/allow.rules"]["protected"])

            # Shortlist: capped at 5, ranked by est_tokens_per_session * loaded_sessions
            shortlist = report["shortlist"]
            self.assertEqual(len(shortlist), 5)
            short_names = [s["name"] for s in shortlist]
            # gadget-mcp has the largest total token cost so it ranks #1, followed by delta across all 3 CLIs
            self.assertEqual(short_names[0], "gadget-mcp")
            self.assertEqual(short_names[1], "delta")
            # Protected safety skill, newly installed iota (<28d), and unloaded project-only-mcp are excluded
            self.assertNotIn("guard-safety", short_names)
            self.assertNotIn("iota", short_names)
            self.assertNotIn("project-only-mcp", short_names)
            self.assertNotIn("alpha", short_names)
            self.assertNotIn("beta", short_names)
            # Confirm strict descending rank order
            scores = [s["est_total_tokens"] for s in shortlist]
            self.assertEqual(scores, sorted(scores, reverse=True))
            # Confirm wording is "no use seen", never "unused"
            self.assertIn("no use seen", md)
            self.assertNotIn("unused", md.lower())

    def test_acceptance_a_missing_folder_not_measured(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp), include_codex_logs=False)
            # Add a Codex-only skill so we verify its status is "not measured", never 0
            codex_only = Path(env["HOME"]) / ".codex" / "skills" / "codex-only-skill"
            codex_only.mkdir(parents=True, exist_ok=True)
            md_file = codex_only / "SKILL.md"
            md_file.write_text("---\nname: codex-only-skill\ndescription: Codex only\n---\n", encoding="utf-8")
            set_mtime(md_file, "2026-08-01")
            set_mtime(codex_only, "2026-08-01")

            report, md, _ = collect.collect_report(env=env, month="2026-11", now_date=date(2026, 11, 20))
            by_cli = {s["cli"]: s for s in report["sources"]}
            self.assertEqual(by_cli["codex"]["status"], "not measured")
            self.assertIn("| codex | not measured |", md)

            items = {it["id"]: it for it in report["items"]}
            self.assertEqual(items["skill:codex-only-skill"]["status"], "not measured")
            self.assertIsNone(items["skill:codex-only-skill"]["uses"])
            self.assertNotIn("codex-only-skill", [s["name"] for s in report["shortlist"]])

    def test_acceptance_a_short_10_day_window_nothing_shortlisted(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp), short_window_days=10)
            report, md, _ = collect.collect_report(env=env, month="2026-10", now_date=date(2026, 10, 15))
            for src in report["sources"]:
                self.assertEqual(src["coverage_days"], 10)
            self.assertEqual(report["shortlist"], [])
            self.assertIn("Nothing worth changing this month.", md)

    def test_acceptance_b_no_private_marker_in_output(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            report, md, paths = collect.collect_report(env=env, month="2026-11", now_date=date(2026, 11, 20))
            json_path, md_path = collect.write_outputs(paths["tune_up_dir"], "2026-11", report, md)

            json_text = Path(json_path).read_text(encoding="utf-8")
            md_text = Path(md_path).read_text(encoding="utf-8")
            self.assertNotIn(PRIVATE_MARKER, json_text)
            self.assertNotIn(PRIVATE_MARKER, md_text)
            # Also verify no home path leaked into outputs
            self.assertNotIn(env["HOME"], json_text)
            self.assertNotIn(env["HOME"], md_text)

    def test_acceptance_c_scorecard_nine_vs_ten_tasks(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            report, md, _ = collect.collect_report(env=env, month="2026-11", now_date=date(2026, 11, 20))
            months = {m["month"]: m for m in report["dev_cycle"]["months"]}

            # 2026-10 has 9 tasks -> must say "too few to tell"
            self.assertEqual(months["2026-10"]["tasks"], 9)
            self.assertEqual(months["2026-10"]["note"], "too few to tell")
            self.assertIn("| 2026-10 | 9 | — | — | too few to tell |", md)

            # 2026-11 has 10 tasks -> must NOT say "too few to tell", exact stats with escaped pipe row parsed
            self.assertEqual(months["2026-11"]["tasks"], 10)
            self.assertEqual(months["2026-11"]["note"], "")
            self.assertEqual(months["2026-11"]["median_rounds"], 2)
            self.assertEqual(months["2026-11"]["blocked"], 4)  # 0+1+0+2+0+0+0+1+0+0
            self.assertIn("| 2026-11 | 10 | 2 | 4 | — |", md)
            self.assertNotIn("2026-11 | 10 | — | — | too few to tell", md)

    def test_acceptance_e_crash_halfway_and_retry(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            report, md, paths = collect.collect_report(env=env, month="2026-11", now_date=date(2026, 11, 20))
            tune_dir = Path(paths["tune_up_dir"])

            def crash_after_json() -> None:
                raise RuntimeError("simulated power loss")

            with self.assertRaises(RuntimeError):
                collect.write_outputs(str(tune_dir), "2026-11", report, md, after_json=crash_after_json)

            # Halfway crash: .json exists, .md does NOT exist, no leftover .tmp files
            self.assertTrue((tune_dir / "2026-11.json").is_file())
            self.assertFalse((tune_dir / "2026-11.md").exists())
            self.assertEqual(list(tune_dir.glob("*.tmp")), [])

            # Next run with --if-missing retries and completes because .md is missing
            res = subprocess.run(
                [sys.executable, str(COLLECT_PATH), "--month", "2026-11", "--now", "2026-11-20", "--if-missing"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertTrue((tune_dir / "2026-11.md").is_file())
            self.assertIn("Wrote", res.stdout)

            # Subsequent --if-missing skips since .md now exists
            res2 = subprocess.run(
                [sys.executable, str(COLLECT_PATH), "--month", "2026-11", "--now", "2026-11-20", "--if-missing"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(res2.returncode, 0, res2.stderr)
            self.assertIn("Already done", res2.stdout)

    def test_acceptance_f_install_and_uninstall_launchd_with_stub(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            home = base / "home"
            data_dir = base / "data"
            bin_dir = base / "bin"
            home.mkdir()
            data_dir.mkdir()
            bin_dir.mkdir()
            log_file = base / "launchctl.calls"

            stub = bin_dir / "launchctl"
            stub.write_text(
                f"#!/bin/sh\necho \"$@\" >> {log_file}\nexit 0\n",
                encoding="utf-8",
            )
            stub.chmod(stub.stat().st_mode | stat.S_IXUSR)

            env = {
                "HOME": str(home),
                "DATA_DIR": str(data_dir),
                "CODEX_HOME": str(home / ".codex"),
                "LAUNCHCTL": str(stub),
                "PATH": f"{bin_dir}:/usr/bin:/bin",
            }

            # Install
            res = subprocess.run(
                [sys.executable, str(COLLECT_PATH), "--install"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(res.returncode, 0, res.stderr)

            plist_path = home / "Library" / "LaunchAgents" / f"{collect.LAUNCHD_LABEL}.plist"
            self.assertTrue(plist_path.is_file())
            plist = plistlib.loads(plist_path.read_bytes())
            self.assertEqual(plist["Label"], collect.LAUNCHD_LABEL)
            self.assertEqual(plist["StartCalendarInterval"], {"Day": 1, "Hour": 10, "Minute": 0})
            self.assertIn("--scheduled", plist["ProgramArguments"])
            self.assertEqual(plist["EnvironmentVariables"]["DATA_DIR"], str(data_dir))
            self.assertEqual(plist["EnvironmentVariables"]["CODEX_HOME"], str(home / ".codex"))
            self.assertTrue(plist["StandardErrorPath"].startswith(str(data_dir / "tune-up")))

            calls = log_file.read_text(encoding="utf-8").splitlines()
            self.assertTrue(any(c.startswith("bootstrap gui/") and str(plist_path) in c for c in calls))

            # Uninstall
            res_u = subprocess.run(
                [sys.executable, str(COLLECT_PATH), "--uninstall"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(res_u.returncode, 0, res_u.stderr)
            self.assertFalse(plist_path.exists())
            calls_after = log_file.read_text(encoding="utf-8").splitlines()
            self.assertTrue(calls_after[-1].startswith("bootout gui/"))

    def test_scheduled_notifications_on_success_and_error(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            env = build_synthetic_home(base)
            bin_dir = base / "bin"
            bin_dir.mkdir()
            notif_log = base / "notify.log"
            stub = bin_dir / "terminal-notifier"
            stub.write_text(f"#!/bin/sh\necho \"$@\" >> {notif_log}\nexit 0\n", encoding="utf-8")
            stub.chmod(stub.stat().st_mode | stat.S_IXUSR)
            env["PATH"] = f"{bin_dir}:{env['PATH']}"

            # Success notification
            res = subprocess.run(
                [sys.executable, str(COLLECT_PATH), "--scheduled", "--month", "2026-11", "--now", "2026-11-20"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertIn("Agent Setup Tune-Up Ready", notif_log.read_text(encoding="utf-8"))

            # Failure notification + error.log (make tune-up path unwritable by placing a file where dir goes)
            bad_data = base / "bad-data"
            bad_data.mkdir()
            (bad_data / "tune-up").write_text("not a dir", encoding="utf-8")
            bad_env = dict(env, DATA_DIR=str(bad_data))
            res_err = subprocess.run(
                [sys.executable, str(COLLECT_PATH), "--scheduled", "--month", "2026-11", "--now", "2026-11-20"],
                env=bad_env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(res_err.returncode, 1)
            self.assertIn("Agent Setup Tune-Up Failed", notif_log.read_text(encoding="utf-8"))

    def test_reviewer_edge_cases(self) -> None:
        """Regression tests for fresh-eyes review findings."""
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            env = build_synthetic_home(base)
            home = Path(env["HOME"])

            # 1. Claude plugin with no skills/commands/MCP and no hooks/ dir -> "can't measure" (never 0)
            empty_plug = home / ".claude" / "plugins" / "cache" / "opaque"
            empty_plug.mkdir(parents=True, exist_ok=True)
            ip_path = home / ".claude" / "plugins" / "installed_plugins.json"
            ip_data = json.loads(ip_path.read_text(encoding="utf-8"))
            ip_data["plugins"]["opaque@test-market"] = [{
                "scope": "user",
                "installPath": str(empty_plug),
                "installedAt": "2026-08-01T00:00:00Z",
            }]
            ip_path.write_text(json.dumps(ip_data), encoding="utf-8")

            # 2. Claude-only skill read inside Codex counts as "other" (not silently dropped)
            claude_only = home / ".claude" / "skills" / "claude-only"
            claude_only.mkdir(parents=True, exist_ok=True)
            (claude_only / "SKILL.md").write_text("---\nname: claude-only\ndescription: Claude only\n---\n", encoding="utf-8")
            set_mtime(claude_only, "2026-08-01")
            codex_extra = home / ".codex" / "sessions" / "2026" / "10" / "02" / "rollout-extra.jsonl"
            codex_extra.write_text(
                json.dumps({"timestamp": "1970-01-01T00:00:00Z", "type": "session_meta", "payload": {}}) + "\n"
                + json.dumps({
                    "timestamp": "2026-10-05T10:00:00Z",
                    "type": "response_item",
                    "payload": {
                        "type": "custom_tool_call",
                        "call_id": "c-xcli",
                        "name": "exec",
                        "input": "cat /Users/me/.claude/skills/claude-only/SKILL.md",
                    },
                }) + "\n",
                encoding="utf-8",
            )

            # 3. Antigravity view_file with AbsolutePath + unhashable step_index + implausible epoch-0 date
            agy_extra = home / ".gemini" / "antigravity-cli" / "brain" / "conv-extra" / ".system_generated" / "logs"
            agy_extra.mkdir(parents=True, exist_ok=True)
            (agy_extra / "transcript.jsonl").write_text(
                json.dumps({"step_index": ["unhashable"], "type": "PLANNER_RESPONSE", "created_at": "1970-01-01T00:00:00Z", "tool_calls": [{"name": "view_file", "args": {"AbsolutePath": "/Users/me/.agents/skills/alpha/SKILL.md"}}]}) + "\n",
                encoding="utf-8",
            )

            # 4. Assistant message quoting <command-name>/gamma</command-name> must NOT count as user command
            c_extra = home / ".claude" / "projects" / "p2" / "s2.jsonl"
            c_extra.parent.mkdir(parents=True, exist_ok=True)
            c_extra.write_text(
                json.dumps({"type": "assistant", "uuid": "u-q", "timestamp": "2026-10-05T00:00:00Z", "message": {"role": "assistant", "usage": {"input_tokens": "bad"}, "content": [{"type": "text", "text": "Example <command-name>/gamma</command-name>"}]}}) + "\n",
                encoding="utf-8",
            )

            # 5. Scorecard month with >= 10 tasks under older header without Blocked column -> blocked is None
            sc = Path(env["DATA_DIR"]) / "scorecard.md"
            sc.write_text(
                "| Shipped | Session | Task | Type | CLI | Model | Rounds | Verdict | Branch | Working | Ready | Total |\n"
                "|---|---|---|---|---|---|---|---|---|---|---|---|\n"
                + "".join(f"| 2026-09-{i:02d} 10:00 | s | t{i} | bug | claude | m | 2 | accepted | b | 5m | 1m | 6m |\n" for i in range(1, 11)),
                encoding="utf-8",
            )

            report, md, _ = collect.collect_report(env=env, month="2026-11", now_date=date(2026, 11, 20))
            items = {it["id"]: it for it in report["items"]}
            by_cli = {s["cli"]: s for s in report["sources"]}

            self.assertEqual(items["plugin:opaque@test-market"]["status"], "can't measure")
            self.assertIsNone(items["plugin:opaque@test-market"]["uses"])
            # Cross-CLI read counted in codex other_calls (1 original + 1 claude-only = 2)
            self.assertEqual(by_cli["codex"]["other_calls"], 2)
            # Implausible 1970-01-01 ignored -> coverage stays 33d/34d, not 20000d
            self.assertEqual(by_cli["codex"]["coverage_days"], 33)
            self.assertEqual(by_cli["agy"]["coverage_days"], 34)
            # view_file AbsolutePath counted for alpha on agy
            self.assertEqual(items["skill:alpha"]["uses_by_cli"]["agy"], 1)
            # Assistant quote of <command-name>/gamma</command-name> NOT counted
            self.assertEqual(items["skill:gamma"]["uses"], 0)
            # Older scorecard header without Blocked column renders "—" (None), not 0
            m_sep = {m["month"]: m for m in report["dev_cycle"]["months"]}["2026-09"]
            self.assertEqual(m_sep["tasks"], 10)
            self.assertIsNone(m_sep["blocked"])
            self.assertIn("| 2026-09 | 10 | 2 | — | — |", md)

    def test_never_changes_setup_outside_tune_up_dir(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            env = build_synthetic_home(base)
            tune_dir = Path(env["DATA_DIR"]) / "tune-up"
            before = snapshot_tree(base, exclude=tune_dir)

            res = subprocess.run(
                [sys.executable, str(COLLECT_PATH), "--month", "2026-11", "--now", "2026-11-20"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            after = snapshot_tree(base, exclude=tune_dir)
            self.assertEqual(before, after)
            self.assertTrue((tune_dir / "2026-11.json").is_file())
            self.assertTrue((tune_dir / "2026-11.md").is_file())


if __name__ == "__main__":
    unittest.main()
