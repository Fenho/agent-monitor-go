package ui

import (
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
		m = press(m, "f")
		next, cmd = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		if m = next.(Model); m.shipping != "" || cmd == nil {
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
		for _, s := range steps {
			next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s.key)})
			m = next.(Model)
			if (cmd != nil) != s.jumps || m.digits != s.digits {
				t.Fatalf("%s: after %q jumps=%v digits=%q", name, s.key, cmd != nil, m.digits)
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
