package ui

import (
	"errors"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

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

func TestBoardNavigationAndRoles(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	m := New(cfg)
	m.projects = []agent.Project{
		{Session: "p1", Agents: []agent.Agent{{PaneID: "%1"}, {PaneID: "%2", State: state.Thinking}}},
		{Session: "p2", Agents: []agent.Agent{{PaneID: "%3"}}},
	}
	m.free = []agent.Project{{Session: "x"}, {Session: "y"}}
	m.row = 1 // rows: FREE, p1, p2 -> start on p1

	// the running agent shows in WORKING, left of the idle one scanned first
	if a := m.selectedAgent(); a == nil || a.PaneID != "%2" {
		t.Fatalf("start: %+v", a)
	}

	m = press(m, "l", "f") // %1 (NEEDS YOU): f asks to ship, doesn't move it
	if m.shipping != "%1" {
		t.Fatalf("f on a worker: shipping=%q", m.shipping)
	}
	next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m = next.(Model); m.shipping != "" || cmd != nil {
		t.Fatal("any key but y should cancel the ship")
	}
	for _, k := range []string{"y", "r"} {
		next, cmd = press(m, "f").handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		if next.(Model).shipping != "" || cmd == nil || !next.(Model).isShipped("%1") {
			t.Fatalf("%s should ship", k) // cmd is not run: it would kill a real pane
		}
	}

	m = press(m, "o") // %1 becomes p1's orchestrator: first column, cursor follows
	if a := m.selectedAgent(); a == nil || a.PaneID != "%1" || m.roleOf(*a) != agent.Orchestrator || m.col != 0 {
		t.Fatalf("after o: %+v", a)
	}
	if got := agent.LoadStages(stagesPath(cfg))["%1"]; got != agent.Orchestrator {
		t.Fatalf("role not saved: %v", got)
	}
	m = press(m, "f")
	if m.shipping != "" {
		t.Fatal("f on an orchestrator should do nothing")
	}
	m = press(m, "l", "o") // %2 takes over: one orchestrator per session
	if a := m.selectedAgent(); a == nil || a.PaneID != "%2" || m.stages["%1"] != agent.Worker || m.stages["%2"] != agent.Orchestrator {
		t.Fatalf("second orchestrator: %v", m.stages)
	}
	if got := agent.LoadStages(stagesPath(cfg)); len(got) != 1 || got["%2"] != agent.Orchestrator {
		t.Fatalf("saved roles: %v", got)
	}
	m = press(m, "o") // toggles off
	if m.stages["%2"] != agent.Worker {
		t.Fatalf("o again: %v", m.stages)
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
	// the cursor follows the card, and f leaves it alone
	m = press(m, "j", "j", "s")
	if m.cur() != standingRow || m.selectedAgent().PaneID != "%3" {
		t.Fatalf("after s: row=%v rows=%v", m.cur(), m.rows())
	}
	if got := m.rows(); len(got) != 3 || got[2] != 0 {
		t.Fatalf("rows = %v, want [FREE STANDING p1]", got)
	}
	m = press(m, "f")
	if m.shipping != "" || m.roleOf(*m.selectedAgent()) != agent.Standing {
		t.Fatal("f acted on a standing agent")
	}
	m = press(m, "s") // unmark: back to p2 as a worker
	if m.cur() != 1 || m.roleOf(*m.selectedAgent()) != agent.Worker {
		t.Fatalf("after unmark: cur=%d", m.cur())
	}
}

func TestRefreshReloadsRolesFromDisk(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	m := New(cfg)
	_ = agent.WriteStages(stagesPath(cfg), map[string]agent.Role{"%1": agent.Orchestrator}) // as the CLI would
	ps := []agent.Project{{Session: "p", Agents: []agent.Agent{{PaneID: "%1"}, {PaneID: "%2"}}}}
	next, _ := m.Update(refreshedMsg{projects: ps})
	if m = next.(Model); m.stages["%1"] != agent.Orchestrator || m.colOf(ps[0].Agents[0]) != agent.ColOrchestrator {
		t.Fatalf("roles = %v", m.stages)
	}
}

func TestBoardShowsColumnsAndReports(t *testing.T) {
	m := New(Config{DataDir: t.TempDir(), MinColW: 22})
	m.w, m.loaded = 140, true
	m.stages["%1"] = agent.Orchestrator
	m.projects = []agent.Project{{Session: "p", Agents: []agent.Agent{
		{PaneID: "%1", Label: "orch"},
		{PaneID: "%2", Label: "fix", State: state.Idle, Report: &agent.Report{Status: agent.StatusDone, Msg: "tests green"}},
		{PaneID: "%3", Label: "orch-report", Report: &agent.Report{Status: agent.StatusDone, Msg: "hidden"}},
	}}}
	m.stages["%3"] = agent.Orchestrator // second orchestrator in the test only: no report line
	v := m.View()
	for _, want := range []string{"ORCHESTRATOR", "WORKING", "NEEDS YOU", "READY", "tests green"} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "hidden") {
		t.Errorf("orchestrator card shows a report line:\n%s", v)
	}
	if got := truncate("abcdefgh", 5); got != "abcd…" {
		t.Errorf("truncate = %q", got)
	}
}

// The orchestrator's card says when it hasn't got a report yet; a worker's doesn't.
func TestOrchestratorCardShowsHeldReports(t *testing.T) {
	m := New(Config{DataDir: t.TempDir(), MinColW: 22})
	m.w, m.loaded = 160, true
	m.stages["%1"] = agent.Orchestrator
	p := agent.Project{Session: "p", Agents: []agent.Agent{{PaneID: "%1", Label: "orch"}, {PaneID: "%2", Label: "fix"}}}
	for _, c := range []struct {
		waiting, unsent int
		want            string
	}{{1, 0, "1 report waiting"}, {2, 0, "2 reports waiting"}, {0, 1, "1 report unsent"}, {0, 0, ""}} {
		p.ReportsWaiting, p.ReportsUnsent = c.waiting, c.unsent
		m.projects = []agent.Project{p}
		v := m.View()
		if n := strings.Count(v, "waiting") + strings.Count(v, "unsent"); (c.want == "" && n != 0) || (c.want != "" && (n != 1 || !strings.Contains(v, c.want))) {
			t.Errorf("%+v: view:\n%s", c, v)
		}
	}
}

func TestVerticalMoveWalksStackedCards(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	m.projects = []agent.Project{
		{Agents: []agent.Agent{{PaneID: "%1", State: state.Thinking}, {PaneID: "%2"}, {PaneID: "%3"}}}, // PLAN | EXEC EXEC
		{Agents: []agent.Agent{{PaneID: "%4", State: state.Thinking}, {PaneID: "%5"}}},                 // PLAN | EXEC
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
	done := &agent.Report{Status: agent.StatusDone}
	// ORCH: %1, %2, %3 | WORKING: %4 | READY: %5, %6
	m.projects = []agent.Project{{
		Agents: []agent.Agent{
			{PaneID: "%1"},
			{PaneID: "%2"},
			{PaneID: "%3"},
			{PaneID: "%4", State: state.Thinking},
			{PaneID: "%5", Report: done},
			{PaneID: "%6", Report: done},
		},
	}}
	m.stages["%1"], m.stages["%2"], m.stages["%3"] = agent.Orchestrator, agent.Orchestrator, agent.Orchestrator

	at := func(want string) {
		t.Helper()
		if a := m.selectedAgent(); a == nil || a.PaneID != want {
			t.Fatalf("at %+v, want %s", a, want)
		}
	}

	at("%1")
	m = press(m, "h") // already in leftmost column: stays
	at("%1")
	m = press(m, "l") // jumps straight across to WORKING, not down to %2
	at("%4")
	m = press(m, "l") // WORKING -> READY (pos 0)
	at("%5")
	m = press(m, "l") // already in rightmost column: stays, doesn't go down to %6
	at("%5")
	m = press(m, "j", "h") // %6 (pos 1) -> WORKING (clamps to %4)
	at("%4")
	m = press(m, "h") // WORKING (pos 0) -> ORCHESTRATOR (%1)
	at("%1")
	m = press(m, "j", "l") // %2 (pos 1) -> WORKING (%4)
	at("%4")

	// Skipping an empty middle column keeps the vertical offset within stacked cells.
	m.projects[0].Agents = append(m.projects[0].Agents[:3], m.projects[0].Agents[4:]...) // drop %4
	m.col = 1                                                                            // %2 (ORCH, pos 1)
	m = press(m, "l")
	at("%6") // READY, pos 1
	m = press(m, "h")
	at("%2") // ORCH, pos 1
}

func TestGridAddress(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	m.projects = []agent.Project{
		{Agents: []agent.Agent{{PaneID: "%1"}, {PaneID: "%2"}, {PaneID: "%3"}}}, // 00 | 020 021
		{Agents: []agent.Agent{{PaneID: "%4"}}},                                 // 12
	}
	m.stages["%1"] = agent.Orchestrator
	m.free = []agent.Project{{Session: "x"}} // FREE doesn't shift the row digit

	if c := m.cell(0, 2); len(c) != 2 || c[1].PaneID != "%3" {
		t.Fatalf("cell 02 = %+v", c)
	}
	if c := m.cell(1, 2); len(c) != 1 || c[0].PaneID != "%4" {
		t.Fatalf("cell 12 = %+v", c)
	}

	type step struct {
		key    string
		jumps  bool
		digits string
	}
	run := func(name string, steps ...step) {
		t.Helper()
		cur := m
		for _, s := range steps {
			next, cmd := cur.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s.key)})
			cur = next.(Model)
			if (cmd != nil) != s.jumps || cur.digits != s.digits {
				t.Fatalf("%s: after %q jumps=%v digits=%q", name, s.key, cmd != nil, cur.digits)
			}
		}
	}
	run("single-task cell", step{"0", false, "0"}, step{"0", true, ""})
	run("stacked cell waits", step{"0", false, "0"}, step{"2", false, "02"}, step{"1", true, ""})
	run("empty cell drops", step{"0", false, "0"}, step{"1", false, ""})
	run("task out of range drops", step{"0", false, "0"}, step{"2", false, "02"}, step{"5", false, ""})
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

func TestRenderCodexBadgeColor(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.ANSI256)

	m := New(Config{DataDir: t.TempDir()})
	for _, tc := range []struct {
		kind     agent.Kind
		selected bool
		color    string
	}{
		{agent.KindCodex, false, "38;5;177"},
		{agent.KindCodex, true, "48;5;177"},
		{agent.KindGemini, false, "38;5;39"},
		{agent.KindGemini, true, "48;5;39"},
	} {
		card := m.renderAgent(agent.Agent{Kind: tc.kind, Label: "work"}, tc.selected, 22)
		if !strings.Contains(card, tc.color) || !strings.Contains(card, "•") {
			t.Errorf("%s card (selected=%t) missing colored dot: %q", tc.kind, tc.selected, card)
		}
	}
}

func TestCountsLineAndDoneEscalation(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	m.stages["%4"] = agent.Orchestrator
	m.projects = []agent.Project{{
		Session: "p1",
		Agents: []agent.Agent{
			{PaneID: "%1", State: state.Done, Report: &agent.Report{Status: agent.StatusDone}},
			{PaneID: "%2", State: state.Waiting, StateSince: time.Now().Add(-1 * time.Minute)},
			{PaneID: "%3", State: state.Thinking},
			{PaneID: "%4", State: state.Waiting}, // orchestrator: not counted as needing you
		},
	}}
	got := m.countsLine()
	for _, want := range []string{"4 agents", "1 working", "1 need you", "1 ready"} {
		if !strings.Contains(got, want) {
			t.Errorf("countsLine missing %q: %q", want, got)
		}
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

func TestLoadingStateBeforeFirstScan(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	if v := m.View(); !strings.Contains(v, "Loading agents") || strings.Contains(v, "No agents found") {
		t.Errorf("before first scan expected loading message, got:\n%s", v)
	}
	next, _ := m.Update(refreshedMsg{projects: []agent.Project{}, free: nil})
	m = next.(Model)
	if v := m.View(); !strings.Contains(v, "No agents found") || strings.Contains(v, "Loading agents") {
		t.Errorf("after empty scan expected empty message, got:\n%s", v)
	}
}

func TestInitialSelectionUsesPaneFocus(t *testing.T) {
	projects := []agent.Project{
		{Session: "alpha", Agents: []agent.Agent{{PaneID: "%1"}, {PaneID: "%2"}}},
		{Session: "beta", Agents: []agent.Agent{{PaneID: "%3"}}},
	}
	for _, tc := range []struct {
		name  string
		focus []string
		want  string
	}{
		{"current agent", []string{"%2", "%3"}, "%2"},
		{"recent standing agent", []string{"%90", "%91", "%3", "%2"}, "%3"},
		{"no live match", []string{"%90", "%91"}, "%1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(Config{DataDir: t.TempDir()})
			if err := agent.WriteStages(stagesPath(m.cfg), map[string]agent.Role{"%3": agent.Standing}); err != nil {
				t.Fatal(err)
			}
			msg := refreshedMsg{projects: projects, free: []agent.Project{{Session: "free"}}, focus: tc.focus}
			next, _ := m.Update(msg)
			if a := next.(Model).selectedAgent(); a == nil || a.PaneID != tc.want {
				t.Fatalf("selected %v, want %s", a, tc.want)
			}
			msg.focus = []string{"%1", "%2", "%3"}
			next, _ = next.Update(msg)
			if a := next.(Model).selectedAgent(); a == nil || a.PaneID != tc.want {
				t.Fatalf("refresh selected %v, want %s", a, tc.want)
			}
		})
	}
}

func TestVerticalStickyColumn(t *testing.T) {
	m := New(Config{DataDir: t.TempDir()})
	// Mirrors the board layout: FREE, STANDING (3 items), p0 (EXEC only),
	// p1 (PLAN only), p2 (PLAN + EXEC).
	m.free = []agent.Project{{Session: "free0"}}
	m.projects = []agent.Project{
		{Session: "standing-src", Agents: []agent.Agent{{PaneID: "%s0"}, {PaneID: "%s1"}, {PaneID: "%s2"}}},
		{Session: "p0", Agents: []agent.Agent{{PaneID: "%1"}}},                                        // EXEC
		{Session: "p1", Agents: []agent.Agent{{PaneID: "%2", State: state.Thinking}}},                 // PLAN
		{Session: "p2", Agents: []agent.Agent{{PaneID: "%3", State: state.Thinking}, {PaneID: "%4"}}}, // PLAN | EXEC
	}
	m.stages["%s0"] = agent.Standing
	m.stages["%s1"] = agent.Standing
	m.stages["%s2"] = agent.Standing

	at := func(want string) {
		t.Helper()
		if a := m.selectedAgent(); a == nil || a.PaneID != want {
			t.Fatalf("at %+v (row=%d col=%d), want %s", a, m.row, m.col, want)
		}
	}

	// Start on STANDING item 0 (%s0): j -> p0 -> j -> p1 -> k -> p0 -> k -> back to %s0 (not %s2!)
	m.row, m.col = 1, 0 // rows: FREE(0), STANDING(1), p0(2), p1(3), p2(4)
	at("%s0")
	m = press(m, "j", "j", "k", "k")
	at("%s0")

	// Start on STANDING item 1 (%s1): j -> j -> k -> k returns to %s1
	m = press(m, "l")
	at("%s1")
	m = press(m, "j", "j", "k", "k")
	at("%s1")

	// Sticky stage column: from p0 (EXEC) -> j across p1 (PLAN only) -> j lands on p2 EXEC (%4)
	m = press(m, "j") // p0 (%1, EXEC)
	at("%1")
	m = press(m, "j") // p1 (%2, PLAN)
	at("%2")
	m = press(m, "j") // p2: restores EXEC (%4) instead of drifting to PLAN (%3)
	at("%4")

	// Moving horizontally to PLAN (%3) resets sticky column; k -> p1 (%2) -> j returns to %3
	m = press(m, "h")
	at("%3")
	m = press(m, "k", "j")
	at("%3")
}

// Claude background jobs no pane is attached to get their own BACKGROUND row
// (addresses 7x), not a project's, and are selected one at a time.
func TestBackgroundRow(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.ANSI256)

	m := New(Config{DataDir: t.TempDir()})
	m.w, m.h = 160, 40
	m.loaded = true
	m.projects = []agent.Project{
		{Session: "", Agents: []agent.Agent{ // as Scan returns them: no session
			{Background: true, SessionID: "s1", Label: "bg one", Path: "/docs"},
			{Background: true, SessionID: "s2", Label: "bg two", Path: "/docs"},
		}},
		{Session: "p", Agents: []agent.Agent{{PaneID: "%1", Label: "main"}}},
	}
	if got := m.rows(); !slices.Equal(got, []int{backgroundRow, 1}) {
		t.Fatalf("rows = %v, want BACKGROUND then p only", got)
	}
	v := m.view()
	if !strings.Contains(v, "BACKGROUND · 2") || !strings.Contains(v, "70") || !strings.Contains(v, "71") || !strings.Contains(v, "(docs)") {
		t.Errorf("no BACKGROUND row:\n%s", v)
	}
	for _, tc := range []struct {
		row, col int
		want     string
	}{{0, 0, "bg one"}, {0, 1, "bg two"}, {1, 0, "main"}} {
		m.row, m.col = tc.row, tc.col
		var sel []string
		for _, l := range strings.Split(m.view(), "\n") {
			for _, name := range []string{"main", "bg one", "bg two"} {
				if i := strings.Index(l, name); i >= 0 && strings.Contains(l[max(0, i-12):i], "\x1b[7m") {
					sel = append(sel, name)
				}
			}
		}
		if len(sel) != 1 || sel[0] != tc.want {
			t.Errorf("row %d col %d: highlighted %q, want only %q", tc.row, tc.col, sel, tc.want)
		}
	}
	m.row, m.col = 0, 0
	if m = press(m, "f"); m.shipping != "" {
		t.Error("f must not ship a background job")
	}
}

func TestShipClosesRexBlock(t *testing.T) {
	d := t.TempDir()
	t.Setenv("REX_BIN_DIR", d)
	t.Setenv("AGENT_MONITOR_REX_SOCKET", "")
	script := `#!/bin/sh
case "$2 $3" in
 "ls --json") echo '{"sessions":[{"session_id":"session:test"}]}' ;;
 "block ls") echo '{"blocks":[{"block_id":"block:worker"}]}' ;;
 "block close") echo "$*" > "$REX_BIN_DIR/closed" ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(d, "rex"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	tmux.Use(tmux.NewRex(d, d, "", ""))
	t.Cleanup(func() { tmux.Use(tmux.NewTmux()) })
	m := New(Config{DataDir: d})
	msg := m.ship(agent.Agent{PaneID: "block:worker", AgentPID: strconv.Itoa(os.Getpid())}, "ok")().(shippedMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	got, err := os.ReadFile(filepath.Join(d, "closed"))
	if err != nil || strings.TrimSpace(string(got)) != "--autostart=false block close -s session:test block:worker" {
		t.Fatalf("close = %q, %v", got, err)
	}
}

// Digits 7-9 are reserved addresses, not a limit on the board: projects past
// the seventh still show their cards, only without a number.
func TestRowsPastReservedDigitsShowCards(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.Ascii)

	m := New(Config{DataDir: t.TempDir()})
	m.w, m.h = 160, 60
	m.loaded = true
	for i := range 11 {
		n := strconv.Itoa(i)
		m.projects = append(m.projects, agent.Project{Session: "proj" + n, Agents: []agent.Agent{{PaneID: "%" + n, Label: "card-" + n + "."}}})
	}
	v := m.view()
	for i := range m.projects {
		card := "card-" + strconv.Itoa(i) + "."
		at := strings.Index(v, card)
		if at < 0 {
			t.Errorf("%s is not on the board", card)
			continue
		}
		line := v[strings.LastIndex(v[:at], "\n")+1 : at]
		if addr := strconv.Itoa(i) + "2"; strings.Contains(line, " "+addr+" ") != (i < backgroundDigit) {
			t.Errorf("%s: address %s shown wrongly in %q", card, addr, line)
		}
	}
	for _, d := range []string{"7", "8", "9"} { // still BACKGROUND, STANDING and FREE
		next, cmd := press(m, d).handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
		if cmd != nil || next.(Model).digits != "" {
			t.Errorf("%s2 must not jump to a project", d)
		}
	}
}

func useFakeTmux(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	logPath := filepath.Join(bin, "tmux.log")
	script := "#!/bin/sh\necho \"$*\" >> " + strconv.Quote(logPath) + "\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("TMUX_PANE", "")
	tmux.Use(tmux.NewTmux())
	return logPath
}

func TestShipHidesCardBeforeFinish(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.Ascii)

	for _, verdictKey := range []string{"y", "r"} {
		t.Run(verdictKey, func(t *testing.T) {
			m := New(Config{DataDir: t.TempDir(), StateDir: t.TempDir(), MinColW: 24})
			m.w, m.h, m.loaded = 140, 40, true
			m.stages["%1"] = agent.Orchestrator
			m.projects = []agent.Project{
				{
					Session: "alpha",
					Agents: []agent.Agent{
						{PaneID: "%1", Label: "orch-card"},
						{PaneID: "%2", Label: "gone-worker", State: state.Done, Report: &agent.Report{Status: agent.StatusDone, Msg: "ship report line"}},
						{PaneID: "%3", Label: "stay-worker", State: state.Done, Report: &agent.Report{Status: agent.StatusDone, Msg: "stay report line"}},
					},
				},
				{
					Session: "solo",
					Agents: []agent.Agent{
						{PaneID: "%4", Label: "solo-worker", State: state.Thinking},
					},
				},
			}
			before := m.View()
			for _, want := range []string{"4 agents", "2 ready", "gone-worker", "ship report line", "030", "031", "solo-worker"} {
				if !strings.Contains(before, want) {
					t.Fatalf("before ship missing %q:\n%s", want, before)
				}
			}

			// Select %2 (row 0, col 1) and confirm ship with y or r without running shipCmd.
			m = press(m, "l", "f")
			if m.shipping != "%2" {
				t.Fatalf("shipping = %q, want %%2", m.shipping)
			}
			next, shipCmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(verdictKey)})
			m = next.(Model)
			if shipCmd == nil {
				t.Fatalf("%s returned nil shipCmd", verdictKey)
			}
			if len(m.projects[0].Agents) != 3 {
				t.Fatalf("projects slice mutated: got %d agents, want 3", len(m.projects[0].Agents))
			}

			after := m.View()
			for _, gone := range []string{"gone-worker", "ship report line", "030", "031"} {
				if strings.Contains(after, gone) {
					t.Fatalf("after %s (before ship finished) still shows %q:\n%s", verdictKey, gone, after)
				}
			}
			for _, want := range []string{"3 agents", "1 working", "1 ready", "stay-worker", "stay report line", "03"} {
				if !strings.Contains(after, want) {
					t.Fatalf("after %s missing %q:\n%s", verdictKey, want, after)
				}
			}
			if a := m.selectedAgent(); a == nil || a.PaneID != "%3" {
				t.Fatalf("selection = %+v, want %%3", a)
			}
			if cell := m.cell(0, 3); len(cell) != 1 || cell[0].PaneID != "%3" {
				t.Fatalf("address cell 03 = %+v, want only %%3", cell)
			}

			// Shipping a project's only worker hides that project row immediately too.
			m = press(m, "j", "f")
			next, shipCmd2 := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(verdictKey)})
			m = next.(Model)
			if shipCmd2 == nil {
				t.Fatalf("second %s returned nil shipCmd", verdictKey)
			}
			afterSolo := m.View()
			for _, gone := range []string{"solo", "solo-worker"} {
				if strings.Contains(afterSolo, gone) {
					t.Fatalf("after shipping solo row still shows %q:\n%s", gone, afterSolo)
				}
			}
			if !strings.Contains(afterSolo, "2 agents") {
				t.Fatalf("counts not updated after second ship:\n%s", afterSolo)
			}
			t.Logf("verdict=%s: card gone from next screen before ship finished; counts=%q selected=%s", verdictKey, "3 agents -> 2 agents", m.selectedAgent().PaneID)
		})
	}
}

func TestShipFailureRestoresCardWithError(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.Ascii)

	m := New(Config{DataDir: t.TempDir(), StateDir: t.TempDir(), MinColW: 24})
	m.w, m.h, m.loaded = 120, 30, true
	m.projects = []agent.Project{{
		Session: "alpha",
		Agents: []agent.Agent{
			{PaneID: "%1", Label: "failing-worker", State: state.Done, Report: &agent.Report{Status: agent.StatusDone, Msg: "done work"}},
		},
	}}

	m = press(m, "f", "y")
	mid := m.View()
	if strings.Contains(mid, "failing-worker") || !strings.Contains(mid, "0 agents") || !strings.Contains(mid, "No agents found") {
		t.Fatalf("card should be hidden while shipping:\n%s", mid)
	}

	shipErr := errors.New("ship failing-worker: writing scorecard: permission denied")
	next, refreshCmd := m.Update(shippedMsg{pane: "%1", err: shipErr})
	m = next.(Model)
	if refreshCmd == nil {
		t.Fatal("failed ship should trigger a refresh")
	}
	restored := m.View()
	for _, want := range []string{"1 agents", "1 ready", "failing-worker", "done work", shipErr.Error()} {
		if !strings.Contains(restored, want) {
			t.Fatalf("after failed ship missing %q:\n%s", want, restored)
		}
	}
	if a := m.selectedAgent(); a == nil || a.PaneID != "%1" {
		t.Fatalf("selected = %+v, want restored %%1", a)
	}
	t.Logf("failed ship restored card %%1 (%q) with footer error %q", m.selectedAgent().Label, m.saveErr)
}

func TestShipStaleRefreshDoesNotRestoreCard(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.Ascii)

	useFakeTmux(t)
	m := New(Config{DataDir: t.TempDir(), StateDir: t.TempDir(), MinColW: 24})
	m.w, m.h, m.loaded = 120, 30, true
	withBoth := []agent.Project{{
		Session: "alpha",
		Agents: []agent.Agent{
			{PaneID: "%1", Label: "orch"},
			{PaneID: "%2", Label: "shipped-worker", State: state.Done, Report: &agent.Report{Status: agent.StatusDone}},
		},
	}}
	withoutShipped := []agent.Project{{
		Session: "alpha",
		Agents:  []agent.Agent{{PaneID: "%1", Label: "orch"}},
	}}
	m.stages["%1"] = agent.Orchestrator
	m.projects = withBoth

	// A refresh already in flight when the ship started has an older seq (1).
	staleSeq := max(1, m.seq)
	m = press(m, "l", "f", "y") // starts ship on %2 (seq advances to 2)
	midShipSeq := m.seq         // a refresh started while ship is still running

	// Stale refresh arrives while ship is still running: %2 must stay hidden.
	next, _ := m.Update(refreshedMsg{projects: withBoth, seq: staleSeq})
	m = next.(Model)
	if strings.Contains(m.View(), "shipped-worker") || !m.isShipped("%2") {
		t.Fatalf("stale refresh mid-ship brought card back:\n%s", m.View())
	}

	// Ship succeeds with a worktree cleanup note.
	next, postCmd := m.Update(shippedMsg{pane: "%2", note: "removed worktree alpha-task; removed branch task"})
	m = next.(Model)
	if postCmd == nil {
		t.Fatal("shippedMsg should start post-ship refresh")
	}
	if !strings.Contains(m.View(), "removed worktree alpha-task; removed branch task") {
		t.Fatalf("missing cleanup note in footer:\n%s", m.View())
	}

	// Even after shippedMsg, neither a pre-ship refresh nor a mid-ship refresh may drop %2 from shipped.
	next, _ = m.Update(refreshedMsg{projects: withoutShipped, seq: midShipSeq})
	m = next.(Model)
	if !m.isShipped("%2") {
		t.Fatalf("mid-ship refresh started before shippedMsg must not drop %%2 from shipped")
	}
	next, _ = m.Update(refreshedMsg{projects: withBoth, seq: staleSeq})
	m = next.(Model)
	if strings.Contains(m.View(), "shipped-worker") || !m.isShipped("%2") {
		t.Fatalf("stale refresh after shippedMsg brought card back:\n%s", m.View())
	}

	// A refresh started after the ship that still lists %2 also keeps it hidden.
	afterSeq := m.seq
	next, _ = m.Update(refreshedMsg{projects: withBoth, seq: afterSeq})
	m = next.(Model)
	if strings.Contains(m.View(), "shipped-worker") || !m.isShipped("%2") {
		t.Fatalf("post-ship refresh still listing %%2 should keep it hidden:\n%s", m.View())
	}

	// Once a refresh started after the ship no longer lists %2, %2 is dropped from shipped.
	next, _ = m.Update(refreshedMsg{projects: withoutShipped, seq: afterSeq})
	m = next.(Model)
	if m.isShipped("%2") || strings.Contains(m.View(), "shipped-worker") {
		t.Fatalf("post-ship refresh omitting %%2 should drop it from shipped: shipped=%v", m.shipped)
	}
	// Worktree cleanup note remains until the next key press, as before.
	if !strings.Contains(m.View(), "removed worktree alpha-task; removed branch task") {
		t.Fatalf("cleanup note lost on post-ship refresh:\n%s", m.View())
	}

	// And an out-of-order late stale refresh after %2 was dropped is ignored and cannot resurrect %2.
	next, _ = m.Update(refreshedMsg{projects: withBoth, seq: staleSeq})
	m = next.(Model)
	if strings.Contains(m.View(), "shipped-worker") {
		t.Fatalf("out-of-order stale refresh resurrected card:\n%s", m.View())
	}
}

func TestCloseMidShipWaitsForFinish(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.Ascii)

	newShippingModel := func(t *testing.T) (Model, string) {
		t.Helper()
		logPath := useFakeTmux(t)
		m := New(Config{DataDir: t.TempDir(), StateDir: t.TempDir(), MinColW: 24})
		m.w, m.h, m.loaded = 120, 30, true
		m.stages["%1"] = agent.Orchestrator
		m.free = []agent.Project{{Session: "idle", SessionKey: "idle"}}
		m.projects = []agent.Project{{
			Session:    "alpha",
			SessionKey: "alpha",
			Agents: []agent.Agent{
				{PaneID: "%1", SessionKey: "alpha", Label: "orch"},
				{PaneID: "%2", SessionKey: "alpha", Label: "worker", State: state.Done, Report: &agent.Report{Status: agent.StatusDone}},
			},
		}}
		m.row = 1 // alpha row (row 0 is FREE)
		m = press(m, "l", "f", "y")
		if !m.shippingInFlight() {
			t.Fatal("expected ship in flight")
		}
		return m, logPath
	}

	t.Run("q waits until ship finishes", func(t *testing.T) {
		m, _ := newShippingModel(t)
		next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
		m = next.(Model)
		if cmd != nil {
			t.Fatalf("q during ship must wait, got immediate cmd")
		}
		if v := m.View(); !strings.Contains(v, "finishing ship…") {
			t.Fatalf("view missing finishing ship…:\n%s", v)
		}
		next, finishCmd := m.Update(shippedMsg{pane: "%2", note: "removed worktree wt"})
		m = next.(Model)
		if finishCmd == nil {
			t.Fatal("expected deferred quit cmd after ship finished")
		}
		if _, ok := finishCmd().(tea.QuitMsg); !ok {
			t.Fatalf("finishCmd() did not produce tea.QuitMsg")
		}
		t.Log("q mid-ship showed \"finishing ship…\" with nil cmd, then emitted tea.QuitMsg on shippedMsg")
	})

	t.Run("esc waits until ship finishes", func(t *testing.T) {
		m, _ := newShippingModel(t)
		next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
		m = next.(Model)
		if cmd != nil || !strings.Contains(m.View(), "finishing ship…") {
			t.Fatalf("esc during ship must wait: cmd=%v view=\n%s", cmd != nil, m.View())
		}
		_, finishCmd := m.Update(shippedMsg{pane: "%2"})
		if finishCmd == nil {
			t.Fatal("expected deferred quit cmd after ship finished")
		}
		if _, ok := finishCmd().(tea.QuitMsg); !ok {
			t.Fatalf("finishCmd() did not produce tea.QuitMsg")
		}
	})

	t.Run("enter jump and digit jump wait until ship finishes", func(t *testing.T) {
		for _, tc := range []struct {
			how  string
			want string
		}{
			{"enter", "%1"},
			{"digits-agent", "%1"},
			{"digits-free", "idle"},
		} {
			m, logPath := newShippingModel(t)
			var next tea.Model
			var cmd tea.Cmd
			switch tc.how {
			case "enter":
				next, cmd = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
			case "digits-agent":
				m = press(m, "0")
				next, cmd = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("0")})
			case "digits-free":
				m = press(m, "9")
				next, cmd = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("0")})
			}
			m = next.(Model)
			if cmd != nil {
				t.Fatalf("%s jump during ship must wait, got immediate cmd", tc.how)
			}
			if !strings.Contains(m.View(), "finishing ship…") {
				t.Fatalf("%s jump missing finishing ship…:\n%s", tc.how, m.View())
			}
			if data, _ := os.ReadFile(logPath); len(data) != 0 {
				t.Fatalf("%s jump ran tmux before ship finished: %s", tc.how, data)
			}

			_, finishCmd := m.Update(shippedMsg{pane: "%2"})
			if finishCmd == nil {
				t.Fatalf("%s: expected deferred jump cmd on shippedMsg", tc.how)
			}
			if _, ok := finishCmd().(tea.QuitMsg); !ok {
				t.Fatalf("%s: deferred jump cmd did not end with tea.QuitMsg", tc.how)
			}
			data, err := os.ReadFile(logPath)
			if err != nil || !strings.Contains(string(data), tc.want) {
				t.Fatalf("%s: deferred jump did not focus %s: %q (%v)", tc.how, tc.want, data, err)
			}
			t.Logf("%s jump mid-ship waited with \"finishing ship…\", then focused %s and quit on shippedMsg", tc.how, tc.want)
		}
	})

	t.Run("ctrl+c quits at once", func(t *testing.T) {
		m, _ := newShippingModel(t)
		_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
		if cmd == nil {
			t.Fatal("ctrl+c during ship returned nil cmd")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatal("ctrl+c did not return tea.QuitMsg")
		}

		// Also quits at once after q has already entered "finishing ship…".
		m = press(m, "q")
		if !strings.Contains(m.View(), "finishing ship…") {
			t.Fatal("expected finishing ship…")
		}
		_, cmd = m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
		if cmd == nil {
			t.Fatal("ctrl+c while finishing ship returned nil cmd")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatal("ctrl+c while finishing ship did not return tea.QuitMsg")
		}
		t.Log("ctrl+c mid-ship returned tea.QuitMsg immediately without waiting")
	})

	t.Run("failed ship cancels pending close so error is shown", func(t *testing.T) {
		m, _ := newShippingModel(t)
		m = press(m, "q")
		if !strings.Contains(m.View(), "finishing ship…") {
			t.Fatal("expected finishing ship…")
		}
		boom := errors.New("ship worker: closing pane: failed")
		next, cmd := m.Update(shippedMsg{pane: "%2", err: boom})
		m = next.(Model)
		if cmd == nil {
			t.Fatal("expected refresh cmd after failed ship")
		}
		v := m.View()
		if strings.Contains(v, "finishing ship…") || !strings.Contains(v, "worker") || !strings.Contains(v, boom.Error()) {
			t.Fatalf("failed ship after q should cancel quit and show restored card + error:\n%s", v)
		}
	})
}

func TestTwoShipsAtOnceSelection(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.Ascii)

	m := New(Config{DataDir: t.TempDir(), StateDir: t.TempDir(), MinColW: 24})
	m.w, m.h, m.loaded = 120, 30, true
	m.stages["%1"] = agent.Orchestrator
	done := &agent.Report{Status: agent.StatusDone}
	m.projects = []agent.Project{{
		Session: "alpha",
		Agents: []agent.Agent{
			{PaneID: "%1", Label: "orch"},
			{PaneID: "%2", Label: "first-ship", State: state.Done, Report: done},
			{PaneID: "%3", Label: "second-ship", State: state.Done, Report: done},
		},
	}}

	// Ship %2, then immediately ship %3 before %2 finishes.
	m = press(m, "l", "f")
	next, cmd1 := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = next.(Model)
	if cmd1 == nil {
		t.Fatal("first ship cmd is nil")
	}
	if a := m.selectedAgent(); a == nil || a.PaneID != "%3" {
		t.Fatalf("after first ship selected = %+v, want %%3", a)
	}

	m = press(m, "f")
	next, cmd2 := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	m = next.(Model)
	if cmd2 == nil {
		t.Fatal("second ship cmd is nil")
	}
	if a := m.selectedAgent(); a == nil || a.PaneID != "%1" {
		t.Fatalf("after second ship selected = %+v, want visible %%1", a)
	}
	v := m.View()
	for _, gone := range []string{"first-ship", "second-ship"} {
		if strings.Contains(v, gone) {
			t.Fatalf("view still shows %q:\n%s", gone, v)
		}
	}
	if !strings.Contains(v, "1 agents") || !strings.Contains(v, "orch") {
		t.Fatalf("unexpected counts/cards:\n%s", v)
	}

	// Pressing q waits until BOTH ships finish.
	next, qCmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	m = next.(Model)
	if qCmd != nil || !strings.Contains(m.View(), "finishing ship…") {
		t.Fatal("q should wait while two ships are in flight")
	}
	next, midCmd := m.Update(shippedMsg{pane: "%2"})
	m = next.(Model)
	if !m.shippingInFlight() || !strings.Contains(m.View(), "finishing ship…") {
		t.Fatalf("after first of two ships finished, should still wait for second:\n%s", m.View())
	}
	if midCmd == nil {
		t.Fatal("expected refresh cmd after first ship finished")
	}
	_, finalCmd := m.Update(shippedMsg{pane: "%3"})
	if finalCmd == nil {
		t.Fatal("expected quit cmd after second ship finished")
	}
	if _, ok := finalCmd().(tea.QuitMsg); !ok {
		t.Fatal("expected tea.QuitMsg after second ship finished")
	}
}

func TestJumpLocksInputUntilDone(t *testing.T) {
	profile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	lipgloss.SetColorProfile(termenv.Ascii)

	setupRex := func(t *testing.T, failFocus bool) Model {
		t.Helper()
		d := t.TempDir()
		t.Setenv("REX_BIN_DIR", d)
		t.Setenv("AGENT_MONITOR_REX_SOCKET", "")
		focusLine := ` "focus -s") exit 0 ;;`
		if failFocus {
			focusLine = ` "focus -s") echo "focus denied" >&2; exit 1 ;;`
		}
		script := "#!/bin/sh\ncase \"$2 $3\" in\n" +
			` "ls --json") echo '{"sessions":[{"session_id":"session:test"}]}' ;;` + "\n" +
			` "block ls") echo '{"blocks":[{"block_id":"block:orch"},{"block_id":"block:w1"},{"block_id":"block:w2"}]}' ;;` + "\n" +
			focusLine + "\n" +
			" *) exit 1 ;;\nesac\n"
		if err := os.WriteFile(filepath.Join(d, "rex"), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		tmux.Use(tmux.NewRex(d, d, "block:orch", ""))
		t.Cleanup(func() { tmux.Use(tmux.NewTmux()) })

		m := New(Config{DataDir: d, StateDir: t.TempDir(), MinColW: 24})
		m.w, m.h, m.loaded = 120, 30, true
		m.stages["block:orch"] = agent.Orchestrator
		done := &agent.Report{Status: agent.StatusDone}
		m.projects = []agent.Project{{
			Session:    "alpha",
			SessionKey: "session:test",
			Agents: []agent.Agent{
				{PaneID: "block:orch", SessionKey: "session:test", Label: "orch"},
				{PaneID: "block:w1", SessionKey: "session:test", Label: "worker-one", State: state.Done, Report: done},
				{PaneID: "block:w2", SessionKey: "session:test", Label: "worker-two", State: state.Done, Report: done},
			},
		}}
		return m
	}

	assertInputLockedExceptCtrlC := func(t *testing.T, m Model, phase string) {
		t.Helper()
		// Navigate to worker-two and try f then y while the jump cmd is still running.
		for _, k := range []string{"l", "f", "y"} {
			next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
			m = next.(Model)
			if cmd != nil {
				t.Fatalf("%s: key %q produced unexpected cmd while jump running", phase, k)
			}
		}
		if m.shipping != "" || m.shippingInFlight() || m.isShipped("block:w2") {
			t.Fatalf("%s: input was not locked while jump ran (shipping=%q shipped=%v)", phase, m.shipping, m.shipped)
		}
		_, ctrlCmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
		if ctrlCmd == nil {
			t.Fatalf("%s: ctrl+c must still quit while jump runs", phase)
		}
		if _, ok := ctrlCmd().(tea.QuitMsg); !ok {
			t.Fatalf("%s: ctrl+c did not emit tea.QuitMsg", phase)
		}
	}

	t.Run("deferred jump after ship locks input and unlocks on failure", func(t *testing.T) {
		for _, failFocus := range []bool{false, true} {
			m := setupRex(t, failFocus)
			// Ship block:w1, then jump to block:orch (00) while block:w1 is shipping.
			m = press(m, "l", "f", "y", "0")
			next, waitCmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("0")})
			m = next.(Model)
			if waitCmd != nil || !strings.Contains(m.View(), "finishing ship…") {
				t.Fatal("expected jump to wait for unfinished ship")
			}

			// Ship finishes and launches the deferred jump cmd.
			next, jumpCmd := m.Update(shippedMsg{pane: "block:w1"})
			m = next.(Model)
			if jumpCmd == nil {
				t.Fatal("expected deferred jumpCmd after ship finished")
			}
			// Input must stay locked (except ctrl+c) while jumpCmd is still running.
			assertInputLockedExceptCtrlC(t, m, "deferred jump in flight")

			msg := jumpCmd()
			if !failFocus {
				if _, ok := msg.(tea.QuitMsg); !ok {
					t.Fatalf("expected tea.QuitMsg on successful deferred jump, got %T", msg)
				}
				t.Log("deferred jump locked input (f then y ignored; ctrl+c allowed) until jump emitted tea.QuitMsg")
				continue
			}

			// Jump failed: feeding jumpFailedMsg must unlock input and display the error.
			next, refreshCmd := m.Update(msg)
			m = next.(Model)
			if refreshCmd == nil {
				t.Fatal("expected refreshCmd after failed jump")
			}
			v := m.View()
			if !strings.Contains(v, "going to orch") {
				t.Fatalf("missing jump failure error in view:\n%s", v)
			}
			// Input is unlocked again: f on block:w2 opens the ship prompt.
			m = press(m, "f")
			if m.shipping != "block:w2" {
				t.Fatalf("input stayed locked after failed deferred jump: shipping=%q", m.shipping)
			}
			t.Logf("failed deferred jump unlocked input and showed error %q", m.saveErr)
		}
	})

	t.Run("ordinary jump with no ship running locks input and unlocks on failure", func(t *testing.T) {
		for _, failFocus := range []bool{false, true} {
			m := setupRex(t, failFocus)
			// Jump to block:orch (selected at 0,0) with no ship running.
			next, jumpCmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
			m = next.(Model)
			if jumpCmd == nil {
				t.Fatal("expected immediate jumpCmd when no ship is running")
			}
			if strings.Contains(m.View(), "finishing ship…") {
				t.Fatalf("ordinary jump with no ship running must not show finishing ship…:\n%s", m.View())
			}

			// While jumpCmd is running, f then y must not start a ship.
			assertInputLockedExceptCtrlC(t, m, "ordinary jump in flight")

			msg := jumpCmd()
			if !failFocus {
				if _, ok := msg.(tea.QuitMsg); !ok {
					t.Fatalf("expected tea.QuitMsg on successful ordinary jump, got %T", msg)
				}
				t.Log("ordinary jump locked input (f then y ignored; ctrl+c allowed) until jump emitted tea.QuitMsg")
				continue
			}

			next, refreshCmd := m.Update(msg)
			m = next.(Model)
			if refreshCmd == nil {
				t.Fatal("expected refreshCmd after failed ordinary jump")
			}
			if !strings.Contains(m.View(), "going to orch") {
				t.Fatalf("missing ordinary jump failure error in view:\n%s", m.View())
			}
			m = press(m, "l", "f")
			if m.shipping != "block:w1" {
				t.Fatalf("input stayed locked after failed ordinary jump: shipping=%q", m.shipping)
			}
			t.Logf("failed ordinary jump unlocked input and showed error %q", m.saveErr)
		}
	})
}
