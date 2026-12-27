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
	m := Model{w: 100, h: 60, progress: &progressView{}}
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
			Session:    "blocked",
			SessionKey: "blocked",
			Agents: []agent.Agent{
				{PaneID: "%2a", State: state.Idle, StateSince: now.Add(-2 * time.Minute), Report: &agent.Report{Task: "blk-1", Status: agent.StatusBlocked}},
				{PaneID: "%2b", State: state.Waiting, StateSince: now.Add(-2 * time.Minute)},
			},
		},
		{
			Session:    "stopped-one",
			SessionKey: "stopped-one",
			Agents: []agent.Agent{
				{PaneID: "%5", State: state.Idle, StateSince: now.Add(-2 * time.Minute), Report: &agent.Report{Task: "halfway-1"}},
			},
		},
		{
			Session:    "stopped-two",
			SessionKey: "stopped-two",
			Agents: []agent.Agent{
				{PaneID: "%6", State: state.Idle, StateSince: now.Add(-2 * time.Minute), Report: &agent.Report{Task: "halfway-2"}},
				{PaneID: "%7", State: state.Idle, StateSince: now.Add(-2 * time.Minute), Report: &agent.Report{Task: "halfway-3"}},
			},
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
	// Notes don't set Waiting: "me" (ready even has a stale Next for agent and trailing period on goal).
	notes := map[string]agent.Progress{
		"ready": {Goal: "ship the brochure.", Waiting: "agent", Next: "Keep drafting", Updated: now.Add(-time.Hour)},
	}
	m.fillProgress(qs, notes, nil, now)
	got := ansi.Strip(m.View())

	// All NEEDS YOU projects appear before MOVING WITHOUT YOU (calm).
	iMoving := strings.Index(got, "MOVING WITHOUT YOU")
	for _, name := range []string{"asking", "blocked", "stopped-one", "stopped-two", "ready"} {
		if idx := strings.Index(got, name); idx < 0 || idx > iMoving {
			t.Fatalf("expected %s before MOVING WITHOUT YOU:\n%s", name, got)
		}
	}
	for _, want := range []string{
		"→ An agent has a question",
		"→ 2 agents have questions",
		"→ An agent stopped before finishing",
		"→ 2 agents stopped before finishing",
		"→ 2 finished pieces to check",
		"ship the brochure",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{"secret-code-1", "feat-alpha", "feat-beta", "halfway-1", "blk-1", "Keep drafting", "brochure."} {
		if strings.Contains(got, bad) {
			t.Fatalf("unexpected %q in:\n%s", bad, got)
		}
	}
}

func TestProgressOldIdleAgentSitsUnderQuietOnOneLine(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local)
	old := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	yesterday := time.Date(2026, 12, 26, 18, 0, 0, 0, time.Local)
	today := time.Date(2026, 12, 27, 11, 15, 0, 0, time.Local)
	m := Model{
		w: 120, h: 60,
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
		{
			Session:    "old-me",
			SessionKey: "old-me",
		},
		{
			Session:    "old-other",
			SessionKey: "old-other",
		},
		{
			Session:    "old-done",
			SessionKey: "old-done",
			Agents: []agent.Agent{
				{PaneID: "%4", State: state.Idle, StateSince: old, LastChange: old, Report: &agent.Report{Task: "old-piece", Status: agent.StatusDone, TS: old}},
			},
		},
		{
			Session:    "quiet-today",
			SessionKey: "quiet-today",
			Agents:     []agent.Agent{{PaneID: "%5", State: state.Idle, StateSince: today}},
		},
		{
			Session:    "quiet-yest",
			SessionKey: "quiet-yest",
			Agents:     []agent.Agent{{PaneID: "%6", State: state.Idle, StateSince: yesterday}},
		},
		{
			Session:    "note-edited",
			SessionKey: "note-edited",
			Agents:     []agent.Agent{{PaneID: "%9", State: state.Idle, StateSince: old}},
		},
		{
			Session:    "note-only",
			SessionKey: "note-only",
		},
		{
			Session:    "live-work",
			SessionKey: "live-work",
			Agents:     []agent.Agent{{PaneID: "%7", State: state.Thinking, StateSince: old}},
		},
		{
			Session:    "live-ask",
			SessionKey: "live-ask",
			Agents:     []agent.Agent{{PaneID: "%8", State: state.Waiting, StateSince: old}},
		},
	}
	notes := map[string]agent.Progress{
		"windmill": {
			Goal:       "deciding whether to restore it.",
			Updated:    old,
			Milestones: []agent.Milestone{{Text: "check timber"}},
		},
		"old-me": {
			Goal:    "review the draft.",
			Waiting: "me",
			Next:    "Read it",
			Updated: old,
		},
		"old-other": {
			Goal:    "wait for council.",
			Waiting: "other: council",
			Next:    "Call them",
			Updated: old,
		},
		"old-done": {
			Goal:    "old finished work.",
			Updated: old,
		},
		"quiet-today": {
			Goal:    "board games.",
			Updated: today,
		},
		"quiet-yest": {
			Goal:    "garden shed.",
			Updated: yesterday,
		},
		"note-edited": {
			Goal:    "old barn.",
			Updated: today,
		},
		"note-only": {
			Goal:    "new idea.",
			Updated: today,
		},
		"live-work": {
			Goal:    "active work.",
			Updated: old,
		},
		"live-ask": {
			Goal:    "active question.",
			Updated: old,
		},
	}
	m.fillProgress(qs, notes, nil, now)
	got := ansi.Strip(m.View())

	iNeeds := strings.Index(got, "NEEDS YOU")
	iMoving := strings.Index(got, "MOVING WITHOUT YOU")
	iQuiet := strings.Index(got, "QUIET")
	if !(0 <= iNeeds && iNeeds < iMoving && iMoving < iQuiet) {
		t.Fatalf("unexpected group layout:\n%s", got)
	}
	if strings.Contains(got, "WAITING ON OTHERS") {
		t.Fatalf("old waiting-on-others should move to QUIET:\n%s", got)
	}
	// Working agent and live-asking agent are never quiet.
	if iAsk := strings.Index(got, "live-ask"); !(iAsk > iNeeds && iAsk < iMoving) {
		t.Fatalf("live-ask should be under NEEDS YOU:\n%s", got)
	}
	if iWork := strings.Index(got, "live-work"); !(iWork > iMoving && iWork < iQuiet) {
		t.Fatalf("live-work should be under MOVING WITHOUT YOU:\n%s", got)
	}
	// Old idle, old me, old other, old finished, and recent quiet all sit under QUIET on one line, with final period dropped.
	wantQuiet := map[string]string{
		"windmill":    "deciding whether to restore it, no work since 2 Dec",
		"old-me":      "review the draft, no recent work",
		"old-other":   "wait for council, no recent work",
		"old-done":    "old finished work, no work since 2 Dec",
		"quiet-today": "board games, last worked on today",
		"quiet-yest":  "garden shed, last worked on yesterday",
		"note-edited": "old barn, no work since 2 Dec",
		"note-only":   "new idea, no recent work",
	}
	for name, wantText := range wantQuiet {
		if idx := strings.Index(got, name); idx < iQuiet {
			t.Fatalf("%s should be under QUIET:\n%s", name, got)
		}
		matches := 0
		for _, line := range strings.Split(got, "\n") {
			if strings.Contains(line, name) {
				matches++
				if !strings.Contains(line, wantText) {
					t.Fatalf("%s line = %q, want %q", name, line, wantText)
				}
			}
		}
		if matches != 1 {
			t.Fatalf("%s should take one line, got %d:\n%s", name, matches, got)
		}
	}
	// Note edits don't bump sort order: real activity today comes before old/none even if notes were edited today.
	if !(strings.Index(got, "quiet-today") < strings.Index(got, "note-edited") && strings.Index(got, "note-edited") < strings.Index(got, "note-only")) {
		t.Fatalf("quiet sort order should use real activity only:\n%s", got)
	}
	for _, bad := range []string{"check timber", "stale-task", "old-piece", ".,", "Read it", "Call them"} {
		if strings.Contains(got, bad) {
			t.Fatalf("unexpected %q in:\n%s", bad, got)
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
	// No goal, step, or arrow text is lost when wrapping at 80 columns.
	collapsed := strings.Join(strings.Fields(strings.NewReplacer("▸", " ", "│", " ").Replace(plain)), " ")
	for _, want := range []string{
		"open the orchard to visitors",
		"Listen to the draft tour and approve it",
		"very-long-project-name-for-narrow-terminal-wrapping",
		"a goal that is long enough to wrap cleanly at eighty columns without cutting anything",
		"Follow up with the clerk next Tuesday morning before noon",
	} {
		if !strings.Contains(collapsed, want) {
			t.Fatalf("text lost at 80 columns: missing %q in:\n%s", want, collapsed)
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
	m.fillProgress(qs, map[string]agent.Progress{
		"solo": {
			Goal:       strings.Repeat("界", 220),
			Waiting:    "me",
			Next:       "Check the wrapped arrow text completely",
			Milestones: []agent.Milestone{{Text: "first step"}, {Text: "second step"}},
		},
	}, nil, time.Now())
	if !strings.Contains(ansi.Strip(m.View()), "▸ Empty") {
		t.Fatal(ansi.Strip(m.View()))
	}
	m.progressKey("up")
	m.progressKey("up")
	if !strings.Contains(ansi.Strip(m.View()), "▸ Solo") {
		t.Fatal(ansi.Strip(m.View()))
	}
	var seen strings.Builder
	for range 12 {
		v := m.View()
		seen.WriteString(ansi.Strip(v))
		seen.WriteByte('\n')
		for _, line := range strings.Split(v, "\n") {
			if ansi.StringWidth(line) > 80 {
				t.Fatalf("line wider than 80 (%d): %q", ansi.StringWidth(line), ansi.Strip(line))
			}
		}
		m.progressKey("j")
	}
	// Scrolling reaches the steps and arrow of the tall block.
	for _, want := range []string{"● first step", "○ second step", "Check the wrapped arrow text completely"} {
		if !strings.Contains(seen.String(), want) {
			t.Fatalf("scrolling missed %q", want)
		}
	}
	m.h = 50
	plain := ansi.Strip(m.View())
	for _, q := range qs {
		if strings.Count(plain, q.Session) != 1 {
			t.Fatal(plain)
		}
	}
	if got := strings.Count(plain, "界"); got != 220 {
		t.Fatalf("goal text lost: got %d runes, want 220", got)
	}
	if !strings.Contains(plain, "Check the wrapped arrow text completely") {
		t.Fatalf("arrow text lost:\n%s", plain)
	}
}
