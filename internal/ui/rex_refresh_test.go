package ui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

func setupStatefulRexUI(t *testing.T, psOut, rexBody string) (Config, string) {
	t.Helper()
	bin := t.TempDir()
	dataDir := t.TempDir()
	stateDir := t.TempDir()
	passFile := filepath.Join(bin, "pass")

	rexScript := "#!/bin/sh\n" +
		"PASS_FILE='" + passFile + "'\n" +
		"if [ \"$2\" = \"ls\" ]; then\n" +
		"  p=0; [ -f \"$PASS_FILE\" ] && p=$(cat \"$PASS_FILE\")\n" +
		"  p=$((p + 1)); printf '%s' \"$p\" > \"$PASS_FILE\"\n" +
		"fi\n" +
		"PASS=0; [ -f \"$PASS_FILE\" ] && PASS=$(cat \"$PASS_FILE\")\n" +
		rexBody + "\n"
	psScript := "#!/bin/sh\nprintf '%s' '" + psOut + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "rex"), []byte(rexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte(psScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("REX_BIN_DIR", bin)
	t.Setenv("AGENT_MONITOR_REX_SOCKET", "")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	tmux.Use(tmux.NewRex(dataDir, stateDir, "", ""))
	t.Cleanup(func() { tmux.Use(tmux.NewTmux()) })
	return Config{DataDir: dataDir, StateDir: stateDir, MinColW: 24}, passFile
}

// TestRexRefreshKeepsMovedBlockRoleAndReport verifies through the dashboard's
// real refresh() that when a block moves from session A to session B during a
// scan (A reports it gone on pass 1 while B was read before the move), the
// retry reads all sessions again, keeps the moved block on the board, and
// preserves its role and report on disk.
func TestRexRefreshKeepsMovedBlockRoleAndReport(t *testing.T) {
	const (
		sessA   = "session:11111111-2222-7333-8444-555555555555"
		sessB   = "session:22222222-2222-7333-8444-555555555555"
		blkA    = "block:aaaaaaaa-2222-7333-8444-555555555555"
		blkMove = "block:bbbbbbbb-2222-7333-8444-555555555555"
		blkB    = "block:cccccccc-2222-7333-8444-555555555555"
	)

	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	lsFile := write("ls.json", `{"sessions":[{"session_id":"`+sessA+`","label":"alpha"},{"session_id":"`+sessB+`","label":"beta"}]}`)
	a1 := write("a1.json", `{"ok":true,"session_id":"`+sessA+`","label":"alpha","block_count":2,"blocks":[`+
		`{"block_id":"`+blkA+`","window_index":1,"window_id":"window:wa1","window_label":"orch","pane_index":0,"process":{"ok":true,"foreground":{"pid":101,"name":"claude","cwd":"/tmp/a"}},"title":"orch","screen":""},`+
		`{"block_id":"`+blkMove+`","window_index":2,"window_id":"window:wa2","window_label":"worker","pane_index":0,"process_err":"stream response \"control-3\" failed: block not found: `+blkMove+` (status=404 code=not_found)"}`+
		`]}`)
	b1 := write("b1.json", `{"ok":true,"session_id":"`+sessB+`","label":"beta","block_count":1,"blocks":[`+
		`{"block_id":"`+blkB+`","window_index":1,"window_id":"window:wb1","window_label":"orch-b","pane_index":0,"process":{"ok":true,"foreground":{"pid":103,"name":"claude","cwd":"/tmp/b"}},"title":"orch-b","screen":""}`+
		`]}`)
	a2 := write("a2.json", `{"ok":true,"session_id":"`+sessA+`","label":"alpha","block_count":1,"blocks":[`+
		`{"block_id":"`+blkA+`","window_index":1,"window_id":"window:wa1","window_label":"orch","pane_index":0,"process":{"ok":true,"foreground":{"pid":101,"name":"claude","cwd":"/tmp/a"}},"title":"orch","screen":""}`+
		`]}`)
	b2 := write("b2.json", `{"ok":true,"session_id":"`+sessB+`","label":"beta","block_count":2,"blocks":[`+
		`{"block_id":"`+blkB+`","window_index":1,"window_id":"window:wb1","window_label":"orch-b","pane_index":0,"process":{"ok":true,"foreground":{"pid":103,"name":"claude","cwd":"/tmp/b"}},"title":"orch-b","screen":""},`+
		`{"block_id":"`+blkMove+`","window_index":2,"window_id":"window:wb2","window_label":"worker","pane_index":0,"process":{"ok":true,"foreground":{"pid":102,"name":"codex","cwd":"/tmp/work"}},"title":"worker","screen":""}`+
		`]}`)

	cfg, passFile := setupStatefulRexUI(t, "101 1 claude\n102 1 codex\n103 1 claude\n", `
case "$2" in
  ls) cat '`+lsFile+`' ;;
  do)
    case "$4:$PASS" in
      "`+sessA+`:1") cat '`+a1+`' ;;
      "`+sessB+`:1") cat '`+b1+`' ;;
      "`+sessA+`:2") cat '`+a2+`' ;;
      "`+sessB+`:2") cat '`+b2+`' ;;
      *) exit 1 ;;
    esac ;;
  *) exit 1 ;;
esac`)

	if err := agent.WriteStages(stagesPath(cfg), map[string]agent.Role{
		blkA:    agent.Orchestrator,
		blkB:    agent.Orchestrator,
		blkMove: agent.Standing,
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.WriteReport(agent.ReportsDir(cfg.DataDir), blkMove, agent.Report{
		Task: "moved-task", Status: agent.StatusDone, Msg: "all good",
	}); err != nil {
		t.Fatal(err)
	}

	m := New(cfg)
	msg := m.refresh()().(refreshedMsg)
	if msg.err != nil {
		t.Fatalf("refresh failed on moved block: %v", msg.err)
	}
	next, _ := m.Update(msg)
	m = next.(Model)

	if !slices.Equal(msg.live, []string{blkA, blkB, blkMove}) {
		t.Fatalf("live = %v, want [%s %s %s]", msg.live, blkA, blkB, blkMove)
	}
	foundOnBoard := false
	for _, p := range m.projects {
		if p.SessionKey != sessB {
			continue
		}
		for _, a := range p.Agents {
			if a.PaneID == blkMove {
				foundOnBoard = true
			}
		}
	}
	if !foundOnBoard {
		t.Fatalf("moved block %s missing from board projects: %+v", blkMove, m.projects)
	}
	if got := agent.LoadStages(stagesPath(cfg))[blkMove]; got != agent.Standing {
		t.Fatalf("moved block role after refresh = %v, want STANDING", got)
	}
	if rec := agent.ReadReport(agent.ReportsDir(cfg.DataDir), blkMove); rec == nil || rec.Task != "moved-task" || rec.Msg != "all good" {
		t.Fatalf("moved block report after refresh = %+v", rec)
	}
	if passes, _ := os.ReadFile(passFile); strings.TrimSpace(string(passes)) != "2" {
		t.Errorf("scan passes = %q, want 2", passes)
	}
}

// TestRexRefreshStillGoneOnSecondReadPrunesNothing verifies through the
// dashboard's real refresh() that if a block is still reported gone on the
// second read, the scan fails and neither stages nor reports are pruned.
func TestRexRefreshStillGoneOnSecondReadPrunesNothing(t *testing.T) {
	const (
		sessA   = "session:11111111-2222-7333-8444-555555555555"
		blkLive = "block:aaaaaaaa-2222-7333-8444-555555555555"
		blkGone = "block:bbbbbbbb-2222-7333-8444-555555555555"
	)

	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	lsFile := write("ls.json", `{"sessions":[{"session_id":"`+sessA+`","label":"alpha"}]}`)
	doFile := write("do.json", `{"ok":true,"session_id":"`+sessA+`","label":"alpha","block_count":2,"blocks":[`+
		`{"block_id":"`+blkLive+`","window_index":1,"window_id":"window:wa1","window_label":"orch","pane_index":0,"process":{"ok":true,"foreground":{"pid":101,"name":"claude","cwd":"/tmp/a"}},"title":"orch","screen":""},`+
		`{"block_id":"`+blkGone+`","window_index":2,"window_id":"window:wa2","window_label":"worker","pane_index":0,"process_err":"stream response \"control-3\" failed: block not found: `+blkGone+` (status=404 code=not_found)"}`+
		`]}`)

	cfg, passFile := setupStatefulRexUI(t, "101 1 claude\n102 1 codex\n", `
case "$2" in
  ls) cat '`+lsFile+`' ;;
  do) cat '`+doFile+`' ;;
  *) exit 1 ;;
esac`)

	if err := agent.WriteStages(stagesPath(cfg), map[string]agent.Role{
		blkLive: agent.Orchestrator,
		blkGone: agent.Standing,
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.WriteReport(agent.ReportsDir(cfg.DataDir), blkGone, agent.Report{
		Task: "keep-task", Status: agent.StatusDone, Msg: "still here",
	}); err != nil {
		t.Fatal(err)
	}

	m := New(cfg)
	msg := m.refresh()().(refreshedMsg)
	if msg.err == nil {
		t.Fatalf("expected refresh error when block is still gone on second read, got live=%v", msg.live)
	}
	_, _ = m.Update(msg)

	stages := agent.LoadStages(stagesPath(cfg))
	if stages[blkLive] != agent.Orchestrator || stages[blkGone] != agent.Standing {
		t.Fatalf("stages pruned on failed refresh: %v", stages)
	}
	if rec := agent.ReadReport(agent.ReportsDir(cfg.DataDir), blkGone); rec == nil || rec.Task != "keep-task" {
		t.Fatalf("report pruned on failed refresh: %+v", rec)
	}
	if passes, _ := os.ReadFile(passFile); strings.TrimSpace(string(passes)) != "2" {
		t.Errorf("scan passes = %q, want 2 (initial read + 1 retry)", passes)
	}
}
