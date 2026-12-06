package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

func press(m Model, keys ...string) Model {
	for _, k := range keys {
		next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		m = next.(Model)
	}
	return m
}

func TestBoardNavigationAndStages(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	m := New(cfg)
	m.projects = []agent.Project{
		{Session: "p1", Agents: []agent.Agent{{PaneID: "%1"}, {PaneID: "%2", PlanMode: true}}},
		{Session: "p2", Agents: []agent.Agent{{PaneID: "%3"}}},
	}
	m.free = []string{"x", "y"}
	m.row = 1 // rows: FREE, p1, p2 -> start on p1

	// plan mode puts %2 first (PLANNING column) even though it was scanned second
	if a := m.selectedAgent(); a == nil || a.PaneID != "%2" {
		t.Fatalf("start: %+v", a)
	}

	m = press(m, "l", "f") // %1: EXECUTING -> REVIEWING, cursor follows it
	if a := m.selectedAgent(); a == nil || a.PaneID != "%1" || m.stageOf(*a) != agent.Reviewing {
		t.Fatalf("after f: %+v", a)
	}
	if got := agent.LoadStages(stagesPath(cfg))["%1"]; got != agent.Reviewing {
		t.Fatalf("stage not saved: %v", got)
	}

	m = press(m, "f") // past REVIEWING: asks to ship, doesn't move it
	if m.shipping != "%1" || m.stageOf(*m.selectedAgent()) != agent.Reviewing {
		t.Fatalf("f on REVIEWING: shipping=%q", m.shipping)
	}
	next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m = next.(Model); m.shipping != "" || cmd != nil {
		t.Fatal("any key but y should cancel the ship")
	}
	m = press(m, "f")
	next, cmd = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m = next.(Model); m.shipping != "" || cmd == nil {
		t.Fatal("y should ship") // cmd is not run: it would kill a real pane
	}

	m = press(m, "j") // p2 has one agent: col clamps
	if a := m.selectedAgent(); a == nil || a.PaneID != "%3" {
		t.Fatalf("down: %+v", a)
	}

	m = press(m, "k", "k", "l", "l") // up past p1 into FREE, right clamps at the end
	if m.cur() != freeRow || m.col != 1 || m.selectedAgent() != nil {
		t.Fatalf("free row: row=%d col=%d", m.row, m.col)
	}

	// mark %3 (p2's only agent) standing: STANDING row appears, p2's row goes,
	// the cursor follows the card, and f/b leave it alone
	m = press(m, "j", "j", "s")
	if m.cur() != standingRow || m.selectedAgent().PaneID != "%3" {
		t.Fatalf("after s: row=%v rows=%v", m.cur(), m.rows())
	}
	if got := m.rows(); len(got) != 3 || got[2] != 0 {
		t.Fatalf("rows = %v, want [FREE STANDING p1]", got)
	}
	m = press(m, "f")
	if m.stageOf(*m.selectedAgent()) != agent.Standing {
		t.Fatal("f moved a standing agent")
	}
	m = press(m, "s") // unmark: back to EXECUTING in p2
	if m.cur() != 1 || m.stageOf(*m.selectedAgent()) != agent.Executing {
		t.Fatalf("after unmark: cur=%d", m.cur())
	}
}

func TestVerticalMoveWalksStackedCards(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	m.projects = []agent.Project{
		{Agents: []agent.Agent{{PaneID: "%1", PlanMode: true}, {PaneID: "%2"}, {PaneID: "%3"}}}, // PLAN | EXEC EXEC
		{Agents: []agent.Agent{{PaneID: "%4", PlanMode: true}, {PaneID: "%5"}}},                 // PLAN | EXEC
	}
	at := func(want string) {
		t.Helper()
		if a := m.selectedAgent(); a == nil || a.PaneID != want {
			t.Fatalf("at %+v, want %s", a, want)
		}
	}
	m = press(m, "l")
	at("%2")
	m = press(m, "j") // down within the EXECUTING cell
	at("%3")
	m = press(m, "j") // down to next row, same column
	at("%5")
	m = press(m, "j") // bottom row: stays
	at("%5")
	m = press(m, "k") // up lands on the bottom card of the cell above
	at("%3")
	m = press(m, "k", "k") // up within the cell, then top row: stays
	at("%2")
	m = press(m, "h", "j") // PLANNING column follows across rows
	at("%4")
}

func TestHorizontalMoveJumpsColumns(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	// PLAN: %1, %2, %3 | EXEC: %4 | REV: %5, %6
	m.projects = []agent.Project{{
		Agents: []agent.Agent{
			{PaneID: "%1", PlanMode: true},
			{PaneID: "%2", PlanMode: true},
			{PaneID: "%3", PlanMode: true},
			{PaneID: "%4"},
			{PaneID: "%5"},
			{PaneID: "%6"},
		},
	}}
	m.stages["%5"] = agent.Reviewing
	m.stages["%6"] = agent.Reviewing

	at := func(want string) {
		t.Helper()
		if a := m.selectedAgent(); a == nil || a.PaneID != want {
			t.Fatalf("at %+v, want %s", a, want)
		}
	}

	at("%1")
	m = press(m, "h") // already in leftmost column: stays
	at("%1")
	m = press(m, "l") // jumps straight across to EXECUTING, not down to %2
	at("%4")
	m = press(m, "l") // EXECUTING -> REVIEWING (pos 0)
	at("%5")
	m = press(m, "l") // already in rightmost column: stays, doesn't go down to %6
	at("%5")
	m = press(m, "j", "h") // %6 (pos 1) -> EXECUTING (clamps to %4)
	at("%4")
	m = press(m, "h") // EXECUTING (pos 0) -> PLANNING (%1)
	at("%1")
	m = press(m, "j", "l") // %2 (pos 1) -> EXECUTING (%4)
	at("%4")

	// Skipping an empty middle column keeps the vertical offset within stacked cells.
	m.projects[0].Agents = append(m.projects[0].Agents[:3], m.projects[0].Agents[4:]...) // drop %4
	m.col = 1                                                                            // %2 (PLAN, pos 1)
	m = press(m, "l")
	at("%6") // REV, pos 1
	m = press(m, "h")
	at("%2") // PLAN, pos 1
}

func TestGridAddress(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	m.projects = []agent.Project{
		{Agents: []agent.Agent{{PaneID: "%1", PlanMode: true}, {PaneID: "%2"}, {PaneID: "%3"}}}, // 00 | 010 011
		{Agents: []agent.Agent{{PaneID: "%4"}}},                                                 // 11
	}
	m.free = []string{"x"} // FREE doesn't shift the row digit

	if c := m.cell(0, 1); len(c) != 2 || c[1].PaneID != "%3" {
		t.Fatalf("cell 01 = %+v", c)
	}
	if c := m.cell(1, 1); len(c) != 1 || c[0].PaneID != "%4" {
		t.Fatalf("cell 11 = %+v", c)
	}

	type step struct {
		key    string
		jumps  bool
		digits string
	}
	run := func(name string, steps ...step) {
		t.Helper()
		for _, s := range steps {
			next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s.key)})
			m = next.(Model)
			if (cmd != nil) != s.jumps || m.digits != s.digits {
				t.Fatalf("%s: after %q jumps=%v digits=%q", name, s.key, cmd != nil, m.digits)
			}
		}
	}
	run("single-task cell", step{"0", false, "0"}, step{"0", true, ""})
	run("stacked cell waits", step{"0", false, "0"}, step{"1", false, "01"}, step{"1", true, ""})
	run("empty cell drops", step{"0", false, "0"}, step{"2", false, ""})
	run("task out of range drops", step{"0", false, "0"}, step{"1", false, "01"}, step{"5", false, ""})
	run("row out of range drops", step{"5", false, "5"}, step{"0", false, ""})
	run("free session", step{"9", false, "9"}, step{"0", true, ""})
	run("free out of range drops", step{"9", false, "9"}, step{"1", false, ""})
	run("no standing agents drops", step{"8", false, "8"}, step{"0", false, ""})

	m.stages["%4"] = agent.Standing
	run("standing agent", step{"8", false, "8"}, step{"0", true, ""})

	m = press(m, "1")
	next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if m = next.(Model); m.digits != "" || cmd != nil {
		t.Fatal("esc should cancel the address, not quit")
	}
}

func TestRenderAgentBadges(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	claude := m.renderAgent(agent.Agent{Kind: agent.KindClaude, Label: "work"}, false, 22)
	agy := m.renderAgent(agent.Agent{Kind: agent.KindAntigravity, Label: "work"}, false, 22)
	gem := m.renderAgent(agent.Agent{Kind: agent.KindGemini, Label: "work"}, true, 22)

	if strings.Contains(claude, "•") {
		t.Errorf("claude card should not show a badge: %q", claude)
	}
	if !strings.Contains(agy, "•") {
		t.Errorf("antigravity card missing dot badge: %q", agy)
	}
	if !strings.Contains(gem, "•") {
		t.Errorf("gemini card missing dot badge: %q", gem)
	}
}

func TestCountsLineAndDoneEscalation(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	m.projects = []agent.Project{{
		Session: "p1",
		Agents: []agent.Agent{
			{PaneID: "%1", State: state.Done, StateSince: time.Now().Add(-2 * time.Minute)},
			{PaneID: "%2", State: state.Waiting, StateSince: time.Now().Add(-1 * time.Minute)},
			{PaneID: "%3", State: state.Idle},
		},
	}}
	got := m.countsLine()
	if !strings.Contains(got, "1 done") || !strings.Contains(got, "1 waiting") {
		t.Errorf("countsLine missing done/waiting counts: %q", got)
	}
	if c := stateColor(state.Done, time.Now().Add(-1*time.Minute)); c != "201" {
		t.Errorf("fresh Done color = %q, want 201", c)
	}
	if c := stateColor(state.Done, time.Now().Add(-10*time.Minute)); c != "220" {
		t.Errorf("10m Done color = %q, want 220", c)
	}
	if c := stateColor(state.Done, time.Now().Add(-20*time.Minute)); c != "208" {
		t.Errorf("20m Done color = %q, want 208", c)
	}
	if c := stateColor(state.Done, time.Now().Add(-40*time.Minute)); c != "196" {
		t.Errorf("40m Done color = %q, want 196", c)
	}
}
