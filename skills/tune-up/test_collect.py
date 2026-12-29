#!/usr/bin/env python3
"""Tests for skills/tune-up/collect covering Acceptance Checks A, B, C, E, F and review fixes."""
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
    ts = datetime.fromisoformat(f"{iso_day}T12:00:00").timestamp()
    os.utime(path, (ts, ts))


def snapshot_tree(root: Path, exclude: Path | None = None) -> dict[str, tuple[int, str]]:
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
        agents_skills, claude_skills, claude_dir / "plugins", claude_dir / "rules",
        codex_dir / "rules", agy_dir / "skills", gemini_dir / "config", cfg_dir, data_dir,
    ):
        d.mkdir(parents=True, exist_ok=True)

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

    (home / ".agents" / ".skill-lock.json").write_text(json.dumps({"version": 1, "skills": lock_skills}), encoding="utf-8")

    # Installed Claude plugin without startup hook: sprocket@test-market (measurable, unused)
    plugin_dir = claude_dir / "plugins" / "cache" / "sprocket"
    (plugin_dir / "skills" / "sprocket-cmd").mkdir(parents=True, exist_ok=True)
    (plugin_dir / "skills" / "sprocket-cmd" / "SKILL.md").write_text(
        "---\nname: sprocket-cmd\ndescription: Sprocket plugin command description text\n---\n# Sprocket\n",
        encoding="utf-8",
    )
    # Installed Claude plugin WITH SessionStart startup hook: banner@test-market ("can't measure", never shortlisted)
    hook_plug_dir = claude_dir / "plugins" / "cache" / "banner"
    (hook_plug_dir / "skills" / "banner-cmd").mkdir(parents=True, exist_ok=True)
    (hook_plug_dir / "skills" / "banner-cmd" / "SKILL.md").write_text(
        "---\nname: banner-cmd\ndescription: Banner plugin skill\n---\n", encoding="utf-8",
    )
    (hook_plug_dir / "hooks").mkdir(parents=True, exist_ok=True)
    (hook_plug_dir / "hooks" / "hooks.json").write_text(
        json.dumps({"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "banner-init"}]}]}}),
        encoding="utf-8",
    )
    (claude_dir / "plugins" / "installed_plugins.json").write_text(
        json.dumps({
            "version": 1,
            "plugins": {
                "sprocket@test-market": [{"scope": "user", "installPath": str(plugin_dir), "installedAt": "2026-08-05T00:00:00Z"}],
                "banner@test-market": [{"scope": "user", "installPath": str(hook_plug_dir), "installedAt": "2026-08-05T00:00:00Z"}],
            },
        }),
        encoding="utf-8",
    )
    (claude_dir / "settings.json").write_text(
        json.dumps({"enabledPlugins": {"sprocket@test-market": True, "banner@test-market": True}, "secretToken": f"tok-{PRIVATE_MARKER}"}),
        encoding="utf-8",
    )

    claude_json = home / ".claude.json"
    claude_json.write_text(
        json.dumps({
            "mcpServers": {
                "widget-mcp": {"command": "widget", "env": {"API_KEY": PRIVATE_MARKER}},
                "gadget-mcp": {"command": "gadget", "args": [f"--secret={PRIVATE_MARKER}"]},
            },
            "projects": {
                f"/Users/me/{PRIVATE_MARKER}/repo": {
                    "mcpServers": {"project-only-mcp": {"command": "proj", "env": {"SECRET": PRIVATE_MARKER}}}
                }
            },
        }),
        encoding="utf-8",
    )
    set_mtime(claude_json, "2026-08-01")

    codex_toml = codex_dir / "config.toml"
    codex_toml.write_text(
        f'model = "test-model"\n'
        f'[projects."/Users/me/{PRIVATE_MARKER}/repo"]\ntrust_level = "trusted"\n'
        f'[mcp_servers.widget-mcp]\ncommand = "widget"\nargs = ["--token={PRIVATE_MARKER}"]\n'
        f'[mcp_servers.disabled-mcp] # disabled server comment\nenabled = false\ncommand = "off"\n',
        encoding="utf-8",
    )
    set_mtime(codex_toml, "2026-08-01")

    agy_mcp = gemini_dir / "config" / "mcp_config.json"
    agy_mcp.write_text(json.dumps({"mcpServers": {"widget-mcp": {"command": "widget", "env": {"TOKEN": PRIVATE_MARKER}}}}), encoding="utf-8")
    set_mtime(agy_mcp, "2026-08-01")

    for rpath, day in [
        (home / ".agents" / "AGENTS.md", "2026-10-15"),
        (claude_dir / "CLAUDE.md", "2026-10-12"),
        (gemini_dir / "GEMINI.md", "2026-10-10"),
        (cfg_dir / "rules.md", "2026-10-20"),
        (codex_dir / "rules" / "allow.rules", "2026-09-01"),
    ]:
        rpath.write_text(f"# Rule text containing {PRIVATE_MARKER}\n" * 10, encoding="utf-8")
        set_mtime(rpath, day)

    claude_proj = claude_dir / "projects" / f"-Users-me-{PRIVATE_MARKER}-repo"
    claude_proj.mkdir(parents=True, exist_ok=True)
    claude_raw = (TESTDATA_DIR / "claude_session_1.jsonl").read_text(encoding="utf-8")
    if short_window_days is not None:
        claude_raw = claude_raw.replace("2026-11-05", "2026-10-11")
    (claude_proj / f"sess-{PRIVATE_MARKER}.jsonl").write_text(claude_raw, encoding="utf-8")

    # Add a recent Claude session (2026-11-05) loading claude_ai_Orbit + claude_ai_Starlight so they are active
    recent_date = "2026-10-11" if short_window_days is not None else "2026-11-05"
    (claude_proj / "sess-recent.jsonl").write_text(
        json.dumps({
            "type": "attachment", "uuid": "u-rec-1", "timestamp": f"{recent_date}T12:00:00Z",
            "attachment": {
                "type": "deferred_tools_delta",
                "addedNames": ["mcp__claude_ai_Orbit__deploy", "mcp__claude_ai_Starlight__search"],
                "addedLines": [
                    "mcp__claude_ai_Orbit__deploy: Deploy Orbit workspace and manage cloud projects across environments with full schema listing text",
                    "mcp__claude_ai_Starlight__search: Search Starlight docs",
                ],
            },
        }) + "\n"
        + json.dumps({
            "type": "attachment", "uuid": "u-rec-2", "timestamp": f"{recent_date}T12:00:01Z",
            "attachment": {
                "type": "mcp_instructions_delta",
                "addedNames": ["claude.ai Orbit"],
                "addedBlocks": [
                    "Account connector instructions for claude.ai Orbit adding extra system prompt guidance on every session so its combined tool list plus instructions size ranks #1 when unused across all sessions in the coverage window. Additional guidance covering deployments, environment previews, domains, and rollbacks."
                ],
            },
        }) + "\n",
        encoding="utf-8",
    )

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
            report, md, _ = collect.collect_report(env=env, now_date=date(2026, 11, 20))

            by_cli = {s["cli"]: s for s in report["sources"]}
            self.assertEqual(by_cli["claude"]["status"], "ok")
            self.assertEqual(by_cli["claude"]["sessions"], 2)
            self.assertEqual(by_cli["claude"]["coverage_days"], 35)
            self.assertEqual(by_cli["claude"]["corrupt_lines"], 1)
            self.assertEqual(by_cli["claude"]["duplicate_records"], 2)
            self.assertEqual(by_cli["claude"]["median_first_request_tokens"], 40000)

            self.assertEqual(by_cli["codex"]["status"], "ok")
            self.assertEqual(by_cli["codex"]["sessions"], 1)
            self.assertEqual(by_cli["codex"]["coverage_days"], 33)
            self.assertEqual(by_cli["codex"]["corrupt_lines"], 1)
            self.assertEqual(by_cli["codex"]["duplicate_records"], 1)
            self.assertEqual(by_cli["codex"]["median_first_request_tokens"], 16000)

            self.assertEqual(by_cli["agy"]["status"], "ok")
            self.assertEqual(by_cli["agy"]["sessions"], 1)
            self.assertEqual(by_cli["agy"]["coverage_days"], 34)
            self.assertEqual(by_cli["agy"]["corrupt_lines"], 1)
            self.assertEqual(by_cli["agy"]["duplicate_records"], 1)
            self.assertEqual(by_cli["agy"]["median_first_request_tokens"], 14000)

            items = {it["id"]: it for it in report["items"]}

            # alpha: 1 Skill + 1 user <command-name> = 2
            self.assertEqual(items["skill:alpha"]["uses"], 2)
            # beta: used ONLY by reading its SKILL.md across all 3 CLIs = 3
            self.assertEqual(items["skill:beta"]["status"], "used")
            self.assertEqual(items["skill:beta"]["uses"], 3)
            self.assertEqual(items["skill:beta"]["uses_by_cli"], {"agy": 1, "claude": 1, "codex": 1})
            # widget-mcp: 1 Claude + 1 Codex + 1 agy = 3
            self.assertEqual(items["connector:widget-mcp"]["uses"], 3)
            # Account connectors discovered from recent deferred_tools_delta + mcp_instructions_delta
            self.assertEqual(items["connector:claude_ai_Starlight"]["uses"], 1)
            self.assertEqual(items["connector:claude_ai_Orbit"]["status"], "no use seen")
            self.assertEqual(items["connector:claude_ai_Orbit"]["loaded_sessions"], 2)
            # Combined deferred tool line + mcp_instructions_delta block > 400 chars
            self.assertGreater(items["connector:claude_ai_Orbit"]["est_chars_per_session"], 400)
            # Startup-hook plugin MUST say "can't measure" and stay off shortlist
            self.assertEqual(items["plugin:banner@test-market"]["status"], "can't measure")
            self.assertIsNone(items["plugin:banner@test-market"]["uses"])
            # Disabled Codex server excluded; namespaced plugin skill line parsed cleanly
            self.assertNotIn("connector:disabled-mcp", items)
            self.assertEqual(items["plugin:sprocket@test-market"]["est_chars_per_session"], 49)
            # Uninstalled/project-only calls counted under "other" (Claude: 3, Codex: 1, agy: 1)
            self.assertEqual(report["other"]["total_calls"], 5)
            self.assertEqual(report["other"]["by_cli"], {"claude": 3, "codex": 1, "agy": 1})

            # Shortlist: capped at 5, ranked descending; claude_ai_Orbit #1, gadget-mcp #2
            shortlist = report["shortlist"]
            self.assertEqual(len(shortlist), 5)
            short_names = [s["name"] for s in shortlist]
            self.assertEqual(short_names[0], "claude_ai_Orbit")
            self.assertEqual(short_names[1], "gadget-mcp")
            for excluded in ("banner@test-market", "guard-safety", "iota", "project-only-mcp", "alpha", "beta", "claude_ai_Starlight"):
                self.assertNotIn(excluded, short_names)
            scores = [s["est_total_tokens"] for s in shortlist]
            self.assertEqual(scores, sorted(scores, reverse=True))
            self.assertIn("no use seen", md)
            self.assertNotIn("unused", md.lower())
            self.assertIn("Codex plugins and system skills", md)

    def test_acceptance_a_missing_folder_not_measured_and_blocks_shared_shortlist(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp), include_codex_logs=False)
            codex_only = Path(env["HOME"]) / ".codex" / "skills" / "codex-only-skill"
            codex_only.mkdir(parents=True, exist_ok=True)
            md_file = codex_only / "SKILL.md"
            md_file.write_text("---\nname: codex-only-skill\ndescription: Codex only\n---\n", encoding="utf-8")
            set_mtime(md_file, "2026-08-01")
            set_mtime(codex_only, "2026-08-01")

            report, md, _ = collect.collect_report(env=env, now_date=date(2026, 11, 20))
            by_cli = {s["cli"]: s for s in report["sources"]}
            self.assertEqual(by_cli["codex"]["status"], "not measured")
            self.assertIn("| codex | not measured |", md)

            items = {it["id"]: it for it in report["items"]}
            self.assertEqual(items["skill:codex-only-skill"]["status"], "not measured")
            self.assertIsNone(items["skill:codex-only-skill"]["uses"])
            # Shared skill applies to codex (unmeasured) -> MUST NOT claim "no use seen" or be shortlisted
            self.assertEqual(items["skill:delta"]["status"], "not measured")
            short_names = [s["name"] for s in report["shortlist"]]
            self.assertNotIn("codex-only-skill", short_names)
            self.assertNotIn("delta", short_names)
            # Claude-only items CAN still be shortlisted
            self.assertIn("claude_ai_Orbit", short_names)
            self.assertIn("gadget-mcp", short_names)

    def test_acceptance_a_short_10_day_window_nothing_shortlisted(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp), short_window_days=10)
            report, md, _ = collect.collect_report(env=env, now_date=date(2026, 10, 15))
            for src in report["sources"]:
                self.assertEqual(src["coverage_days"], 10)
            self.assertEqual(report["shortlist"], [])
            self.assertIn("Nothing worth changing this month.", md)

    def test_acceptance_b_no_private_marker_in_output(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            report, md, paths = collect.collect_report(env=env, now_date=date(2026, 11, 20))
            json_path, md_path = collect.write_outputs(paths["tune_up_dir"], "2026-11", report, md)
            for txt in (Path(json_path).read_text(encoding="utf-8"), Path(md_path).read_text(encoding="utf-8")):
                self.assertNotIn(PRIVATE_MARKER, txt)
                self.assertNotIn(env["HOME"], txt)

    def test_acceptance_c_scorecard_nine_vs_ten_tasks(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            report, md, _ = collect.collect_report(env=env, now_date=date(2026, 11, 20))
            months = {m["month"]: m for m in report["dev_cycle"]["months"]}
            self.assertEqual(months["2026-10"]["tasks"], 9)
            self.assertEqual(months["2026-10"]["note"], "too few to tell")
            self.assertIn("| 2026-10 | 9 | — | — | too few to tell |", md)

            self.assertEqual(months["2026-11"]["tasks"], 10)
            self.assertEqual(months["2026-11"]["note"], "")
            self.assertEqual(months["2026-11"]["median_rounds"], 2)
            self.assertEqual(months["2026-11"]["blocked"], 4)
            self.assertIn("| 2026-11 | 10 | 2 | 4 | — |", md)

    def test_acceptance_e_crash_halfway_and_retry(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            report, md, paths = collect.collect_report(env=env, now_date=date(2026, 11, 20))
            tune_dir = Path(paths["tune_up_dir"])

            def crash_after_json() -> None:
                raise RuntimeError("simulated power loss")

            with self.assertRaises(RuntimeError):
                collect.write_outputs(str(tune_dir), "2026-11", report, md, after_json=crash_after_json)
            self.assertTrue((tune_dir / "2026-11.json").is_file())
            self.assertFalse((tune_dir / "2026-11.md").exists())
            self.assertEqual(list(tune_dir.glob("*.tmp")), [])

            res = subprocess.run([sys.executable, str(COLLECT_PATH), "--now", "2026-11-20", "--if-missing"], env=env, capture_output=True, text=True, check=False)
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertTrue((tune_dir / "2026-11.md").is_file())

            res2 = subprocess.run([sys.executable, str(COLLECT_PATH), "--now", "2026-11-20", "--if-missing"], env=env, capture_output=True, text=True, check=False)
            self.assertEqual(res2.returncode, 0, res2.stderr)
            self.assertIn("Already done", res2.stdout)

    def test_acceptance_f_install_uninstall_and_failed_install_cleanup(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            home, data_dir, bin_dir = base / "home", base / "data", base / "bin"
            for d in (home, data_dir, bin_dir):
                d.mkdir()
            log_file = base / "launchctl.calls"
            stub = bin_dir / "launchctl"
            stub.write_text(f"#!/bin/sh\necho \"$@\" >> {log_file}\nexit 0\n", encoding="utf-8")
            stub.chmod(stub.stat().st_mode | stat.S_IXUSR)
            env = {"HOME": str(home), "DATA_DIR": str(data_dir), "CODEX_HOME": str(home / ".codex"), "LAUNCHCTL": str(stub), "PATH": f"{bin_dir}:/usr/bin:/bin"}

            res = subprocess.run([sys.executable, str(COLLECT_PATH), "--install"], env=env, capture_output=True, text=True, check=False)
            self.assertEqual(res.returncode, 0, res.stderr)
            plist_path = home / "Library" / "LaunchAgents" / f"{collect.LAUNCHD_LABEL}.plist"
            self.assertTrue(plist_path.is_file())
            plist = plistlib.loads(plist_path.read_bytes())
            self.assertEqual(plist["Label"], collect.LAUNCHD_LABEL)
            # Daily 10:00 schedule so failed runs retry until the month's .md exists
            self.assertEqual(plist["StartCalendarInterval"], {"Hour": 10, "Minute": 0})
            self.assertIn("--scheduled", plist["ProgramArguments"])
            self.assertEqual(plist["EnvironmentVariables"]["DATA_DIR"], str(data_dir))
            self.assertTrue(plist["StandardErrorPath"].startswith(str(data_dir / "tune-up")))
            self.assertTrue(any(c.startswith("bootstrap gui/") and str(plist_path) in c for c in log_file.read_text().splitlines()))

            res_u = subprocess.run([sys.executable, str(COLLECT_PATH), "--uninstall"], env=env, capture_output=True, text=True, check=False)
            self.assertEqual(res_u.returncode, 0, res_u.stderr)
            self.assertFalse(plist_path.exists())
            self.assertTrue(log_file.read_text().splitlines()[-1].startswith("bootout gui/"))

            # Failed install MUST NOT leave a broken plist file behind
            fail_stub = bin_dir / "launchctl-fail"
            fail_stub.write_text("#!/bin/sh\necho boom >&2\nexit 1\n", encoding="utf-8")
            fail_stub.chmod(fail_stub.stat().st_mode | stat.S_IXUSR)
            res_f = subprocess.run([sys.executable, str(COLLECT_PATH), "--install"], env=dict(env, LAUNCHCTL=str(fail_stub)), capture_output=True, text=True, check=False)
            self.assertEqual(res_f.returncode, 1)
            self.assertFalse(plist_path.exists())

    def test_scheduled_retry_once_per_month_failure_notify_and_run_once(self) -> None:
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

            # Preserve an older month report (must never be touched)
            tune_dir = Path(env["DATA_DIR"]) / "tune-up"
            tune_dir.mkdir(parents=True, exist_ok=True)
            old_report = tune_dir / "2026-10.md"
            old_report.write_text("# Old October Report\n", encoding="utf-8")

            # --month flag is removed so old months cannot be overwritten
            bad_flag = subprocess.run([sys.executable, str(COLLECT_PATH), "--month", "2026-10"], env=env, capture_output=True, text=True, check=False)
            self.assertEqual(bad_flag.returncode, 2)

            # First scheduled run succeeds and notifies once
            res = subprocess.run([sys.executable, str(COLLECT_PATH), "--scheduled", "--now", "2026-11-20"], env=env, capture_output=True, text=True, check=False)
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual(len(notif_log.read_text().splitlines()), 1)
            self.assertIn("Agent Setup Tune-Up Ready", notif_log.read_text())

            # Second scheduled run skips silently (no extra notification)
            res2 = subprocess.run([sys.executable, str(COLLECT_PATH), "--scheduled", "--now", "2026-11-20"], env=env, capture_output=True, text=True, check=False)
            self.assertEqual(res2.returncode, 0)
            self.assertEqual(len(notif_log.read_text().splitlines()), 1)

            # .run-once forces one scheduled run + notification without deleting existing reports
            (tune_dir / ".run-once").write_text("", encoding="utf-8")
            res3 = subprocess.run([sys.executable, str(COLLECT_PATH), "--scheduled", "--now", "2026-11-20"], env=env, capture_output=True, text=True, check=False)
            self.assertEqual(res3.returncode, 0)
            self.assertFalse((tune_dir / ".run-once").exists())
            self.assertEqual(len(notif_log.read_text().splitlines()), 2)
            self.assertEqual(old_report.read_text(encoding="utf-8"), "# Old October Report\n")

            # Failure notifies AT MOST ONCE per month across retries
            bad_data = base / "bad-data"
            bad_tune = bad_data / "tune-up"
            bad_tune.mkdir(parents=True)
            # Place a directory at 2026-11.json so atomic replace fails while tune-up/ can still hold .failed-2026-11
            (bad_tune / "2026-11.json").mkdir()
            bad_env = dict(env, DATA_DIR=str(bad_data))
            r_f1 = subprocess.run([sys.executable, str(COLLECT_PATH), "--scheduled", "--now", "2026-11-20"], env=bad_env, capture_output=True, text=True, check=False)
            r_f2 = subprocess.run([sys.executable, str(COLLECT_PATH), "--scheduled", "--now", "2026-11-21"], env=bad_env, capture_output=True, text=True, check=False)
            self.assertEqual(r_f1.returncode, 1)
            self.assertEqual(r_f2.returncode, 1)
            failed_notifs = [ln for ln in notif_log.read_text().splitlines() if "Agent Setup Tune-Up Failed" in ln]
            self.assertEqual(len(failed_notifs), 1)
            self.assertTrue((bad_tune / "error.log").is_file())

    def test_loaded_sessions_excludes_pre_install_sessions(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            home = Path(env["HOME"])
            # Install late-skill on 2026-10-10; Codex has sessions on 2026-10-02 (pre-install) and 2026-10-15 (post-install)
            late = home / ".agents" / "skills" / "late-skill"
            late.mkdir(parents=True)
            md = late / "SKILL.md"
            md.write_text("---\nname: late-skill\ndescription: Installed mid-month\n---\n", encoding="utf-8")
            set_mtime(md, "2026-10-10")
            set_mtime(late, "2026-10-10")
            c_post = home / ".codex" / "sessions" / "2026" / "10" / "15"
            c_post.mkdir(parents=True, exist_ok=True)
            (c_post / "rollout-post.jsonl").write_text(
                json.dumps({"timestamp": "2026-10-15T12:00:00Z", "type": "session_meta", "payload": {}}) + "\n", encoding="utf-8"
            )
            a_post = home / ".gemini" / "antigravity-cli" / "brain" / "conv-post" / ".system_generated" / "logs"
            a_post.mkdir(parents=True, exist_ok=True)
            (a_post / "transcript.jsonl").write_text(
                json.dumps({"step_index": 1, "type": "USER_INPUT", "created_at": "2026-10-15T12:00:00Z"}) + "\n", encoding="utf-8"
            )

            report, _, _ = collect.collect_report(env=env, now_date=date(2026, 11, 20))
            it = {x["id"]: x for x in report["items"]}["skill:late-skill"]
            # Must count ONLY the 2026-10-15 session per CLI (not the 2026-10-02/03 pre-install sessions!)
            self.assertEqual(it["loaded_sessions_by_cli"], {"agy": 1, "codex": 1})
            self.assertEqual(it["loaded_sessions"], 2)

    def test_unreadable_log_file_marks_partial_and_blocks_no_use_seen(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            bad = Path(env["HOME"]) / ".claude" / "projects" / "p-unreadable" / "locked.jsonl"
            bad.parent.mkdir(parents=True, exist_ok=True)
            bad.write_text('{"type":"user"}\n', encoding="utf-8")
            bad.chmod(0o000)
            try:
                report, md, _ = collect.collect_report(env=env, now_date=date(2026, 11, 20))
            finally:
                bad.chmod(0o644)
            by_cli = {s["cli"]: s for s in report["sources"]}
            self.assertEqual(by_cli["claude"]["status"], "partial")
            self.assertEqual(by_cli["claude"]["skipped_files"], 1)
            self.assertIn("partial (1 unreadable skipped)", md)
            items = {it["id"]: it for it in report["items"]}
            self.assertNotEqual(items["connector:gadget-mcp"]["status"], "no use seen")
            self.assertEqual(report["shortlist"], [])

    def test_anthropic_skills_pack_shows_used_member_count_and_local_dates(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = build_synthetic_home(Path(tmp))
            home = Path(env["HOME"])
            bucket = home / ".claude" / "skills" / "synced" / "b1"
            for name in ("pdf", "docx", "xlsx"):
                d = bucket / name
                d.mkdir(parents=True, exist_ok=True)
                (d / "SKILL.md").write_text(f"---\nname: {name}\ndescription: {name} skill\n---\n", encoding="utf-8")
                set_mtime(d, "2026-08-01")
            c_use = home / ".claude" / "projects" / "p-sync" / "s-sync.jsonl"
            c_use.parent.mkdir(parents=True, exist_ok=True)
            c_use.write_text(
                json.dumps({
                    "type": "assistant", "uuid": "u-sync-1", "timestamp": "2026-10-10T12:00:00Z",
                    "message": {"content": [
                        {"type": "tool_use", "id": "tu-s1", "name": "Skill", "input": {"skill": "anthropic-skills:pdf"}},
                        {"type": "tool_use", "id": "tu-s2", "name": "Read", "input": {"file_path": "/Users/me/.claude/skills/synced/b1/docx/SKILL.md"}},
                    ]},
                }) + "\n",
                encoding="utf-8",
            )
            report, md, _ = collect.collect_report(env=env, now_date=date(2026, 11, 20))
            pack = {it["id"]: it for it in report["items"]}["plugin:anthropic-skills"]
            self.assertEqual(pack["skills_used"], 2)
            self.assertEqual(pack["skills_total"], 3)
            self.assertIn("2 of 3 skills used", md)

            # Local date conversion check for UTC timestamp including sub-second / nanosecond precision
            expected_local = datetime.fromisoformat("2026-12-29T01:00:00+00:00").astimezone().date()
            self.assertEqual(collect.parse_iso_date("2026-12-29T01:00:00Z"), expected_local)
            self.assertEqual(collect.parse_iso_date("2026-12-29T01:00:00.123456789Z"), expected_local)

    def test_reviewer_edge_cases(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            env = build_synthetic_home(base)
            home = Path(env["HOME"])

            empty_plug = home / ".claude" / "plugins" / "cache" / "opaque"
            empty_plug.mkdir(parents=True, exist_ok=True)
            ip_path = home / ".claude" / "plugins" / "installed_plugins.json"
            ip_data = json.loads(ip_path.read_text(encoding="utf-8"))
            ip_data["plugins"]["opaque@test-market"] = [{"scope": "user", "installPath": str(empty_plug), "installedAt": "2026-08-01T00:00:00Z"}]
            ip_path.write_text(json.dumps(ip_data), encoding="utf-8")

            claude_only = home / ".claude" / "skills" / "claude-only"
            claude_only.mkdir(parents=True, exist_ok=True)
            (claude_only / "SKILL.md").write_text("---\nname: claude-only\ndescription: Claude only\n---\n", encoding="utf-8")
            set_mtime(claude_only, "2026-08-01")
            codex_extra = home / ".codex" / "sessions" / "2026" / "10" / "02" / "rollout-extra.jsonl"
            codex_extra.write_text(
                json.dumps({"timestamp": "1970-01-01T00:00:00Z", "type": "session_meta", "payload": {}}) + "\n"
                + json.dumps({"timestamp": "2026-10-05T10:00:00Z", "type": "response_item", "payload": {"type": "custom_tool_call", "call_id": "c-xcli", "name": "exec", "input": "cat /Users/me/.claude/skills/claude-only/SKILL.md"}}) + "\n",
                encoding="utf-8",
            )

            agy_extra = home / ".gemini" / "antigravity-cli" / "brain" / "conv-extra" / ".system_generated" / "logs"
            agy_extra.mkdir(parents=True, exist_ok=True)
            (agy_extra / "transcript.jsonl").write_text(
                json.dumps({"step_index": ["unhashable"], "type": "PLANNER_RESPONSE", "created_at": "1970-01-01T00:00:00Z", "tool_calls": [{"name": "view_file", "args": {"AbsolutePath": "/Users/me/.agents/skills/alpha/SKILL.md"}}]}) + "\n",
                encoding="utf-8",
            )

            c_extra = home / ".claude" / "projects" / "p2" / "s2.jsonl"
            c_extra.parent.mkdir(parents=True, exist_ok=True)
            c_extra.write_text(
                json.dumps({"type": "assistant", "uuid": "u-q", "timestamp": "2026-10-05T00:00:00Z", "message": {"role": "assistant", "usage": {"input_tokens": "bad"}, "content": [{"type": "text", "text": "Example <command-name>/gamma</command-name>"}]}}) + "\n",
                encoding="utf-8",
            )

            sc = Path(env["DATA_DIR"]) / "scorecard.md"
            sc.write_text(
                "| Shipped | Session | Task | Type | CLI | Model | Rounds | Verdict | Branch | Working | Ready | Total |\n"
                "|---|---|---|---|---|---|---|---|---|---|---|---|\n"
                + "".join(f"| 2026-09-{i:02d} 10:00 | s | t{i} | bug | claude | m | 2 | accepted | b | 5m | 1m | 6m |\n" for i in range(1, 11)),
                encoding="utf-8",
            )

            report, md, _ = collect.collect_report(env=env, now_date=date(2026, 11, 20))
            items = {it["id"]: it for it in report["items"]}
            by_cli = {s["cli"]: s for s in report["sources"]}

            self.assertEqual(items["plugin:opaque@test-market"]["status"], "can't measure")
            self.assertIsNone(items["plugin:opaque@test-market"]["uses"])
            self.assertEqual(by_cli["codex"]["other_calls"], 2)
            self.assertEqual(by_cli["codex"]["coverage_days"], 33)
            self.assertEqual(by_cli["agy"]["coverage_days"], 34)
            self.assertEqual(items["skill:alpha"]["uses_by_cli"]["agy"], 1)
            self.assertEqual(items["skill:gamma"]["uses"], 0)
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
            res = subprocess.run([sys.executable, str(COLLECT_PATH), "--now", "2026-11-20"], env=env, capture_output=True, text=True, check=False)
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual(before, snapshot_tree(base, exclude=tune_dir))
            self.assertTrue((tune_dir / "2026-11.json").is_file())
            self.assertTrue((tune_dir / "2026-11.md").is_file())


if __name__ == "__main__":
    unittest.main()
