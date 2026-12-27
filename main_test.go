package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

func TestDispatchPlannerFlagToScorecardRow(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeTmux := `#!/bin/sh
case "$1" in
  display-message) echo "proj" ;;
  list-panes) echo "%1" ;;
  list-windows) echo "main" ;;
  new-window) echo "%2" ;;
  kill-pane) ;;
esac
`
	fakePS := `#!/bin/sh
echo "Mon Jan  5 12:00:00 2026"
`
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(fakeTmux), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte(fakePS), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HOME", dir)
	t.Setenv("TMUX_PANE", "%1")
	t.Setenv("CODEX_THREAD_ID", "")

	dataDir := filepath.Join(dir, "data")
	stateDir := filepath.Join(dir, "state")
	card := filepath.Join(dataDir, "scorecard.md")
	promptFile := filepath.Join(dir, "prompt.md")
	if err := os.WriteFile(promptFile, []byte("implement feature"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runWorkflow(func() string { return dataDir }, stateDir, card, "dispatch", []string{
		"feat", "--type", "backend", "--cli", "codex", "--model", "gpt-5", "--planner", "claude-opus-4-6", "--dir", dir, "--prompt-file", promptFile,
	})
	if err != nil {
		t.Fatalf("dispatch failed: %v (out=%q)", err, out)
	}
	rec := agent.ReadReport(agent.ReportsDir(dataDir), "2")
	if rec == nil || rec.Planner != "claude-opus-4-6" {
		t.Fatalf("record = %+v, want Planner=claude-opus-4-6", rec)
	}
	a := agent.Agent{PaneID: "%2", AgentPID: "99", Kind: agent.KindCodex, Session: "proj", Branch: "feat", Report: rec}
	if _, err := tmux.Ship(dataDir, card, a, agent.Accepted); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(card)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	row := lines[len(lines)-1]
	t.Logf("shipped row: %s", row)
	if !strings.HasSuffix(row, "| claude-opus-4-6 |") {
		t.Fatalf("row = %q, want Planner=claude-opus-4-6", row)
	}
}
