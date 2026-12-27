package ui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
	"github.com/charmbracelet/x/ansi"
)

func TestProgressWithoutMilestones(t *testing.T) {
	now := time.Now()
	path := t.TempDir() + "/scorecard.md"
	for i, task := range []string{"ancient", "printed", "approval", "discarded"} {
		a := agent.Agent{Session: "Field|Guide", Report: &agent.Report{Task: task}}
		at := now.Add(-time.Hour)
		verdict := agent.Accepted
		switch i {
		case 0:
			at = now.Add(-16 * 24 * time.Hour)
		case 2:
			a.Report.Type = "plan"
		case 3:
			verdict = agent.Rejected
		}
		if err := agent.AppendScorecard(path, a, verdict, at, at); err != nil {
			t.Fatal(err)
		}
	}
	q := agent.Project{Session: "Field|Guide", Agents: []agent.Agent{{Label: "open-index", State: state.Thinking}}}
	b := Model{}.projectBlock(q, agent.Progress{Updated: now}, agent.AcceptedWork(path)[q.Session], now)
	got := strings.Join(b.lines, "\n")
	for _, want := range []string{"quiet 1h", "Finished (14d): printed", "Open: open-index"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	for _, bad := range []string{"%", " of ", "ancient", "approval", "discarded"} {
		if strings.Contains(got, bad) {
			t.Fatal(got)
		}
	}
}

func TestProgressNeedsYouFirstAndEnter(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("LOG", dir+"/calls")
	if err := os.WriteFile(dir+"/tmux", []byte("#!/bin/sh\necho \"$@\" >> \"$LOG\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	m := Model{cfg: Config{StateDir: dir}, progress: &progressView{}, stages: map[string]agent.Role{"%1": agent.Orchestrator}}
	qs := []agent.Project{
		{SessionKey: "busy", Agents: []agent.Agent{{StateSince: time.Now(), State: state.Thinking}}},
		{SessionKey: "asks", Agents: []agent.Agent{{PaneID: "%1"}, {PaneID: "%2", Report: &agent.Report{Status: agent.StatusDone}}, {PaneID: "%3", State: state.Waiting}}},
	}
	m.fillProgress(qs, nil, nil, time.Now())
	if m.progress.selected != "asks" {
		t.Fatal(m.progress)
	}
	_, cmd := m.progressKey("enter")
	cmd()
	calls, _ := os.ReadFile(dir + "/calls")
	if !strings.Contains(string(calls), "select-pane -t %3") {
		t.Fatal(string(calls))
	}
}

func TestProgressSessionsScrollingAndWidth(t *testing.T) {
	m := Model{w: 80, h: 8, progress: &progressView{selected: "empty"}, stages: map[string]agent.Role{"a": agent.Orchestrator, "b": agent.Standing}}
	qs := []agent.Project{
		{Session: "Solo", SessionKey: "solo", Agents: []agent.Agent{{PaneID: "a", Kind: agent.KindCodex}}},
		{Session: "Standing", SessionKey: "standing", Agents: []agent.Agent{{PaneID: "b", Kind: agent.KindAntigravity}}},
		{Session: "Empty", SessionKey: "empty"},
	}
	m.fillProgress(qs, map[string]agent.Progress{"solo": {Goal: strings.Repeat("界", 220)}}, nil, time.Now())
	if !strings.Contains(m.View(), "▸ Empty  activity unknown") {
		t.Fatal(m.View())
	}
	m.progressKey("up")
	m.progressKey("up")
	if !strings.Contains(m.View(), "▸ Solo") {
		t.Fatal(m.View())
	}
	for range 12 {
		for _, line := range strings.Split(m.View(), "\n") {
			if ansi.StringWidth(line) > 80 {
				t.Fatal(line)
			}
		}
		m.progressKey("j")
	}
	m.h = 50
	for _, q := range qs {
		if strings.Count(m.View(), q.Session) != 1 {
			t.Fatal(m.View())
		}
	}
}
