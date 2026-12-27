package ui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
	"github.com/charmbracelet/x/ansi"
)

func TestProgressNoCodesCountsBarsOrFinishedLists(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	path := t.TempDir() + "/scorecard.md"
	for i := range 12 {
		a := agent.Agent{Session: "orchard", Report: &agent.Report{Task: fmt.Sprintf("TASK-%03d", i+1)}}
		at := now.Add(-time.Duration(i+1) * time.Hour)
		if err := agent.AppendScorecard(path, a, agent.Accepted, at, at); err != nil {
			t.Fatal(err)
		}
	}
	m := Model{
		w: 100, h: 40,
		progress: &progressView{},
		stages:   map[string]agent.Role{"%1": agent.Orchestrator},
	}
	qs := []agent.Project{{
		Session:    "orchard",
		SessionKey: "orchard",
		Agents: []agent.Agent{
			{PaneID: "%1", State: state.Idle, StateSince: now.Add(-10 * time.Minute)},
			{PaneID: "%2", Label: "fix-gate-99", State: state.Thinking, StateSince: now.Add(-5 * time.Minute), Report: &agent.Report{Task: "PROJ-404"}},
		},
	}}
	notes := map[string]agent.Progress{
		"orchard": {
			Goal:    "open the orchard to visitors",
			Next:    "Listen to the draft tour and approve it",
			Waiting: "me",
			Milestones: []agent.Milestone{
				{Text: "paths mapped", Done: now.Add(-48 * time.Hour), Evidence: "TASK-001 merged"},
				{Text: "trees labelled", Done: now.Add(-24 * time.Hour), Evidence: "TASK-002 merged"},
				{Text: "print the guide"},
				{Text: "open the gate"},
			},
		},
	}
	m.fillProgress(qs, notes, agent.AcceptedWork(path), now)
	got := ansi.Strip(m.View())

	for _, want := range []string{
		"WHERE THINGS STAND",
		"NEEDS YOU",
		"orchard",
		"open the orchard to visitors",
		"✓ paths mapped",
		"✓ trees labelled",
		"● print the guide",
		"○ open the gate",
		"→ Listen to the draft tour and approve it",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{
		"TASK-001", "TASK-012", "PROJ-404", "fix-gate-99",
		"Finished", "Open:", "Last:", " of ", "%", "█", "░",
	} {
		if strings.Contains(got, bad) {
			t.Fatalf("unexpected %q in:\n%s", bad, got)
		}
	}
}

func TestProgressGroupsOrderAndEmptyGroupsHidden(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	m := Model{w: 120, h: 50, progress: &progressView{}}
	qs := []agent.Project{
		{Session: "windmill", SessionKey: "windmill"},
		{Session: "harbour", SessionKey: "harbour"},
		{Session: "lighthouse", SessionKey: "lighthouse", Agents: []agent.Agent{{PaneID: "%1", State: state.Thinking, StateSince: now.Add(-5 * time.Minute)}}},
		{Session: "orchard", SessionKey: "orchard"},
		{Session: "bakery", SessionKey: "bakery", Agents: []agent.Agent{{PaneID: "%2", State: state.Thinking, StateSince: now.Add(-1 * time.Minute)}}},
	}
	notes := map[string]agent.Progress{
		"orchard": {
			Goal:      "open the orchard to visitors",
			Next:      "Listen to the draft tour and approve it",
			Waiting:   "me",
			Suggested: true,
			Milestones: []agent.Milestone{
				{Text: "paths mapped", Done: now.Add(-48 * time.Hour)},
				{Text: "print the guide"},
			},
		},
		"lighthouse": {
			Goal: "repair the lamp before winter",
			Milestones: []agent.Milestone{
				{Text: "parts ordered", Done: now.Add(-24 * time.Hour)},
				{Text: "fit the lens"},
				{Text: "test at night"},
			},
		},
		"bakery": {
			Goal: "bake sourdough by dawn",
		},
		"harbour": {
			Goal:    "new moorings by 25 January",
			Next:    "Monday: ask the port office about the permit",
			Waiting: "other: port office",
			Milestones: []agent.Milestone{
				{Text: "survey", Done: now.Add(-72 * time.Hour)},
				{Text: "permits"},
				{Text: "build"},
			},
		},
		"windmill": {
			Goal: "deciding whether to restore it",
		},
	}
	rows := map[string][]agent.Finish{
		"windmill": {{At: time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local), What: "inspect"}},
	}
	m.fillProgress(qs, notes, rows, now)
	got := ansi.Strip(m.View())

	// Group order: NEEDS YOU < MOVING WITHOUT YOU < WAITING ON OTHERS < QUIET.
	iNeeds := strings.Index(got, "NEEDS YOU")
	iMoving := strings.Index(got, "MOVING WITHOUT YOU")
	iWaiting := strings.Index(got, "WAITING ON OTHERS")
	iQuiet := strings.Index(got, "QUIET")
	if !(0 <= iNeeds && iNeeds < iMoving && iMoving < iWaiting && iWaiting < iQuiet) {
		t.Fatalf("bad group order (%d, %d, %d, %d) in:\n%s", iNeeds, iMoving, iWaiting, iQuiet, got)
	}
	// Within MOVING WITHOUT YOU, bakery (1m ago) comes before lighthouse (5m ago).
	if strings.Index(got, "bakery") > strings.Index(got, "lighthouse") {
		t.Fatalf("expected bakery before lighthouse:\n%s", got)
	}
	// Suggested shows as a small mark on orchard.
	if !strings.Contains(got, "orchard*") {
		t.Fatalf("expected suggested mark on orchard:\n%s", got)
	}
	// Empty groups are hidden.
	m2 := Model{w: 100, h: 40, progress: &progressView{}}
	m2.fillProgress([]agent.Project{{Session: "orchard", SessionKey: "orchard"}}, map[string]agent.Progress{
		"orchard": {Goal: "open", Waiting: "me", Next: "Approve"},
	}, nil, now)
	got2 := ansi.Strip(m2.View())
	for _, hidden := range []string{"MOVING WITHOUT YOU", "WAITING ON OTHERS", "QUIET"} {
		if strings.Contains(got2, hidden) {
			t.Fatalf("empty group %q should be hidden:\n%s", hidden, got2)
		}
	}
}

func TestProgressNeedsYouWithoutNoteReasonInPlainWords(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	m := Model{w: 100, h: 40, progress: &progressView{}}
	qs := []agent.Project{
		{
			Session:    "calm",
			SessionKey: "calm",
			Agents:     []agent.Agent{{PaneID: "%1", State: state.Thinking, StateSince: now.Add(-1 * time.Minute)}},
		},
		{
			Session:    "asking",
			SessionKey: "asking",
			Agents:     []agent.Agent{{PaneID: "%2", Label: "secret-code-1", State: state.Waiting, StateSince: now.Add(-2 * time.Minute)}},
		},
		{
			Session:    "ready",
			SessionKey: "ready",
			Agents: []agent.Agent{
				{PaneID: "%3", State: state.Idle, StateSince: now.Add(-3 * time.Minute), Report: &agent.Report{Task: "feat-alpha", Status: agent.StatusDone}},
				{PaneID: "%4", State: state.Idle, StateSince: now.Add(-4 * time.Minute), Report: &agent.Report{Task: "feat-beta", Status: agent.StatusDone}},
			},
		},
	}
	// Notes don't set Waiting: "me" (ready even has a stale Next for agent).
	notes := map[string]agent.Progress{
		"ready": {Goal: "ship the brochure", Waiting: "agent", Next: "Keep drafting"},
	}
	m.fillProgress(qs, notes, nil, now)
	got := ansi.Strip(m.View())

	// Both asking and ready are under NEEDS YOU, before MOVING WITHOUT YOU (calm).
	iAsking := strings.Index(got, "asking")
	iReady := strings.Index(got, "ready")
	iMoving := strings.Index(got, "MOVING WITHOUT YOU")
	if !(iAsking >= 0 && iReady >= 0 && iAsking < iMoving && iReady < iMoving) {
		t.Fatalf("expected asking and ready before MOVING WITHOUT YOU:\n%s", got)
	}
	for _, want := range []string{"→ An agent has a question", "→ 2 finished pieces to check"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{"secret-code-1", "feat-alpha", "feat-beta", "Keep drafting"} {
		if strings.Contains(got, bad) {
			t.Fatalf("unexpected %q in:\n%s", bad, got)
		}
	}
}

func TestProgressOldIdleAgentSitsUnderQuietOnOneLine(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local)
	old := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	m := Model{
		w: 100, h: 40,
		progress: &progressView{},
		stages:   map[string]agent.Role{"%1": agent.Orchestrator},
	}
	qs := []agent.Project{
		{
			Session:    "windmill",
			SessionKey: "windmill",
			Agents: []agent.Agent{
				// Un-roled old idle agent + old unreported worker + old idle orchestrator.
				{PaneID: "%1", State: state.Idle, StateSince: old, LastChange: old},
				{PaneID: "%2", State: state.Idle, StateSince: old, LastChange: old},
				{PaneID: "%3", State: state.Idle, StateSince: old, LastChange: old, Report: &agent.Report{Task: "stale-task"}},
			},
		},
	}
	notes := map[string]agent.Progress{
		"windmill": {
			Goal: "deciding whether to restore it",
			Milestones: []agent.Milestone{
				{Text: "check timber"},
			},
		},
	}
	m.fillProgress(qs, notes, nil, now)
	got := ansi.Strip(m.View())

	if strings.Contains(got, "NEEDS YOU") {
		t.Fatalf("old idle agent should not put project in NEEDS YOU:\n%s", got)
	}
	if !strings.Contains(got, "QUIET") {
		t.Fatalf("expected QUIET group:\n%s", got)
	}
	// Sits on one line with goal and date, no steps or arrow.
	foundLine := false
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "windmill") {
			if foundLine {
				t.Fatalf("windmill should take one line:\n%s", got)
			}
			foundLine = true
			if !strings.Contains(line, "deciding whether to restore it, no work since 2 Dec") {
				t.Fatalf("unexpected quiet line %q", line)
			}
		}
	}
	if !foundLine {
		t.Fatalf("missing windmill line:\n%s", got)
	}
	for _, bad := range []string{"check timber", "stale-task", "●", "→"} {
		if strings.Contains(got, bad) {
			t.Fatalf("quiet project should not show %q:\n%s", bad, got)
		}
	}
}

func TestProgressAllStepsDoneNoStepsAndNoGoal(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	m := Model{w: 100, h: 40, progress: &progressView{}}
	qs := []agent.Project{
		{Session: "all-done", SessionKey: "all-done"},
		{Session: "no-steps", SessionKey: "no-steps"},
		{Session: "no-goal", SessionKey: "no-goal"},
	}
	notes := map[string]agent.Progress{
		"all-done": {
			Goal:    "launch the ferry",
			Waiting: "me",
			Next:    "Cut the ribbon",
			Milestones: []agent.Milestone{
				{Text: "hull painted", Done: now.Add(-48 * time.Hour)},
				{Text: "crew trained", Done: now.Add(-24 * time.Hour)},
			},
		},
		"no-steps": {
			Goal:    "pick a new name",
			Waiting: "me",
			Next:    "Choose from the shortlist",
		},
		"no-goal": {
			Waiting: "me",
			Next:    "Write a one-line goal",
		},
	}
	m.fillProgress(qs, notes, nil, now)
	got := ansi.Strip(m.View())

	for _, want := range []string{
		"✓ hull painted   ✓ crew trained",
		"→ Cut the ribbon",
		"pick a new name",
		"→ Choose from the shortlist",
		"no goal yet",
		"→ Write a one-line goal",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	// All done has no current (●) or future (○) step markers.
	for _, bad := range []string{"●", "○"} {
		if strings.Contains(got, bad) {
			t.Fatalf("unexpected %q in:\n%s", bad, got)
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
		{SessionKey: "busy", Session: "busy", Agents: []agent.Agent{{StateSince: time.Now(), State: state.Thinking}}},
		{SessionKey: "asks", Session: "asks", Agents: []agent.Agent{{PaneID: "%1"}, {PaneID: "%2", Report: &agent.Report{Status: agent.StatusDone}}, {PaneID: "%3", State: state.Waiting}}},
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
	// When no worker is asking or finished, Enter goes to the orchestrator.
	if err := os.WriteFile(dir+"/calls", nil, 0600); err != nil {
		t.Fatal(err)
	}
	m2 := Model{cfg: Config{StateDir: dir}, progress: &progressView{}, stages: map[string]agent.Role{"%9": agent.Orchestrator}}
	m2.fillProgress(
		[]agent.Project{{SessionKey: "orchard", Session: "orchard", Agents: []agent.Agent{{PaneID: "%9", State: state.Idle}}}},
		map[string]agent.Progress{"orchard": {Goal: "open", Waiting: "me", Next: "Approve"}},
		nil, time.Now(),
	)
	_, cmd2 := m2.progressKey("enter")
	cmd2()
	calls2, _ := os.ReadFile(dir + "/calls")
	if !strings.Contains(string(calls2), "select-pane -t %9") {
		t.Fatal(string(calls2))
	}
}

func TestProgressStepsWrapBetweenStepsAnd80Columns(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	m := Model{w: 80, h: 40, progress: &progressView{}}
	qs := []agent.Project{
		{Session: "orchard", SessionKey: "orchard"},
		{Session: "very-long-project-name-for-narrow-terminal-wrapping", SessionKey: "long"},
	}
	notes := map[string]agent.Progress{
		"orchard": {
			Goal:    "open the orchard to visitors",
			Waiting: "me",
			Next:    "Listen to the draft tour and approve it",
			Milestones: []agent.Milestone{
				{Text: "paths mapped", Done: now.Add(-48 * time.Hour)},
				{Text: "trees labelled", Done: now.Add(-24 * time.Hour)},
				{Text: "print the guide"},
				{Text: "open the gate"},
				{Text: "welcome guests"},
			},
		},
		"long": {
			Goal:    "a goal that is long enough to wrap cleanly at eighty columns without cutting anything",
			Waiting: "other: town council",
			Next:    "Follow up with the clerk next Tuesday morning before noon",
		},
	}
	m.fillProgress(qs, notes, nil, now)
	got := m.View()
	plain := ansi.Strip(got)

	// Every line fits within 80 columns.
	for _, line := range strings.Split(got, "\n") {
		if ansi.StringWidth(line) > 80 {
			t.Fatalf("line wider than 80 (%d): %q", ansi.StringWidth(line), ansi.Strip(line))
		}
	}
	// Every step appears intact on a single line (never split inside a step).
	for _, step := range []string{"✓ paths mapped", "✓ trees labelled", "● print the guide", "○ open the gate", "○ welcome guests"} {
		if !strings.Contains(plain, step) {
			t.Fatalf("step %q was split or missing:\n%s", step, plain)
		}
	}
}

func TestProgressSessionsScrollingAndWidth(t *testing.T) {
	m := Model{w: 80, h: 8, progress: &progressView{selected: "empty"}, stages: map[string]agent.Role{"a": agent.Orchestrator, "b": agent.Standing}}
	qs := []agent.Project{
		{Session: "Solo", SessionKey: "solo", Agents: []agent.Agent{{PaneID: "a", Kind: agent.KindCodex}}},
		{Session: "Standing", SessionKey: "standing", Agents: []agent.Agent{{PaneID: "b", Kind: agent.KindAntigravity}}},
		{Session: "Empty", SessionKey: "empty"},
	}
	m.fillProgress(qs, map[string]agent.Progress{"solo": {Goal: strings.Repeat("界", 220), Waiting: "me", Next: "Check"}}, nil, time.Now())
	if !strings.Contains(ansi.Strip(m.View()), "▸ Empty") {
		t.Fatal(ansi.Strip(m.View()))
	}
	m.progressKey("up")
	m.progressKey("up")
	if !strings.Contains(ansi.Strip(m.View()), "▸ Solo") {
		t.Fatal(ansi.Strip(m.View()))
	}
	for range 12 {
		for _, line := range strings.Split(m.View(), "\n") {
			if ansi.StringWidth(line) > 80 {
				t.Fatalf("line wider than 80 (%d): %q", ansi.StringWidth(line), ansi.Strip(line))
			}
		}
		m.progressKey("j")
	}
	m.h = 50
	plain := ansi.Strip(m.View())
	for _, q := range qs {
		if strings.Count(plain, q.Session) != 1 {
			t.Fatal(plain)
		}
	}
}
