// Package ui is the Bubble Tea layer: the key->update->view loop, periodic
// refresh, spinner animation, and navigation over the board.
//
// The board is one row per project (tmux session) and one column per stage;
// each agent is a card in its stage's column. A FREE row on top lists the
// sessions with no agent.
package ui

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

// Config holds the tunables from SPEC.md §10.
type Config struct {
	StateDir        string
	DataDir         string
	RefreshInterval time.Duration
	MinColW         int
	NotesCmd        string // run by n through an interactive Shell, so aliases work
	Shell           string
}

// Model is the dashboard state.
type Model struct {
	cfg      Config
	projects []agent.Project
	free     []string // sessions with no agent
	stages   map[string]agent.Stage
	row      int // cursor: index into rows()
	col      int // selected agent within the row (left-to-right), or free session
	frame    int // spinner animation frame
	w, h     int
	err      error  // scan failure
	saveErr  error  // last failure writing stages/journal/history, shown in the footer
	digits   string // grid address typed so far, e.g. "1" or "12"
	shipping string // pane id awaiting y/n to ship
}

type (
	spinnerTickMsg struct{}
	refreshTickMsg struct{}
	notesDoneMsg   struct{ err error }
	shippedMsg     struct {
		pane string
		err  error
	}
	refreshedMsg struct {
		projects []agent.Project
		free     []string
		err      error
	}
)

// New builds the initial model.
func New(cfg Config) Model {
	return Model{cfg: cfg, stages: agent.LoadStages(stagesPath(cfg))}
}

func stagesPath(cfg Config) string  { return filepath.Join(cfg.DataDir, "stages") }
func journalPath(cfg Config) string { return filepath.Join(cfg.DataDir, "stage-events") }
func historyPath(cfg Config) string { return filepath.Join(cfg.DataDir, "history.md") }

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.refresh(), spinnerTick(), refreshTick(m.cfg.RefreshInterval))
}

func (m Model) refresh() tea.Cmd {
	dir := m.cfg.StateDir
	return func() tea.Msg {
		p, free, err := tmux.Scan(dir)
		return refreshedMsg{projects: p, free: free, err: err}
	}
}

func spinnerTick() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

func refreshTick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return refreshTickMsg{} })
}

// jumpSession goes to a session's first window, top-left pane; "=" forces an
// exact session-name match.
func jumpSession(name string) tea.Cmd { return jump("=" + name + ":^.{top-left}") }

func (m Model) jumpAgent(a agent.Agent) tea.Cmd {
	stateDir := m.cfg.StateDir
	paneKey := strings.TrimPrefix(a.PaneID, "%")
	sessionID := a.SessionID
	paneID := a.PaneID
	return func() tea.Msg {
		_ = state.ClearDone(stateDir, paneKey, sessionID)
		_ = tmux.Jump(paneID)
		return tea.Quit()
	}
}

func jump(target string) tea.Cmd {
	return func() tea.Msg {
		_ = tmux.Jump(target)
		return tea.Quit()
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil

	case spinnerTickMsg:
		m.frame++
		return m, spinnerTick()

	case refreshTickMsg:
		return m, tea.Batch(m.refresh(), refreshTick(m.cfg.RefreshInterval))

	case refreshedMsg:
		m.err = msg.err
		if msg.err == nil {
			first := m.projects == nil
			m.projects = msg.projects
			m.free = msg.free
			if first { // open on the first project, not FREE/STANDING
				m.row = slices.IndexFunc(m.rows(), func(id int) bool { return id >= 0 })
			}
			m.clamp()
		}
		return m, nil

	case notesDoneMsg:
		m.saveErr = nil
		if msg.err != nil {
			m.saveErr = fmt.Errorf("notes: %w", msg.err)
		}
		return m, m.refresh()

	case shippedMsg:
		m.saveErr = msg.err
		if msg.err == nil {
			delete(m.stages, msg.pane)
			if err := agent.SaveStages(stagesPath(m.cfg), m.stages, m.projects); err != nil {
				m.saveErr = fmt.Errorf("saving stages: %w", err)
			}
		}
		return m, m.refresh()

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

// ship records a finished task in the history and closes its pane. The
// history row is written first: if that fails, the agent is left running.
func (m Model) ship(a agent.Agent) tea.Cmd {
	cfg := m.cfg
	return func() tea.Msg {
		fail := func(what string, err error) tea.Msg {
			return shippedMsg{pane: a.PaneID, err: fmt.Errorf("ship %s: %s: %w", a.Title, what, err)}
		}
		start, err := tmux.ProcessStart(a.AgentPID)
		if err != nil {
			return fail("agent start time", err)
		}
		now := time.Now()
		times := agent.StageTimes(journalPath(cfg), a.PaneID, start, now)
		if err := agent.AppendHistory(historyPath(cfg), a, now, times); err != nil {
			return fail("writing history", err)
		}
		if err := tmux.KillPane(a.PaneID); err != nil {
			return fail("closing pane", err)
		}
		if err := agent.ForgetPane(journalPath(cfg), a.PaneID); err != nil {
			return fail("pruning journal", err)
		}
		return shippedMsg{pane: a.PaneID}
	}
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if m.shipping != "" { // y ships, any other key cancels
		pane := m.shipping
		m.shipping = ""
		if a := m.agentByPane(pane); k == "y" && a != nil {
			return m, m.ship(*a)
		}
		return m, nil
	}
	if len(k) == 1 && k[0] >= '0' && k[0] <= '9' {
		return m.typeDigit(k)
	}
	if m.digits != "" && k == "esc" {
		m.digits = "" // cancel a half-typed address instead of quitting
		return m, nil
	}
	m.digits = ""
	switch k {
	case "q", "ctrl+c", "esc":
		return m, tea.Quit
	case "r":
		return m, m.refresh()
	case "n":
		if m.cfg.NotesCmd == "" {
			m.saveErr = fmt.Errorf("n opens notes: set NOTES_CMD (e.g. -e NOTES_CMD=notes on the popup binding)")
			return m, nil
		}
		// hands the terminal to the command (e.g. nvim) and comes back when it exits
		c := exec.Command(m.cfg.Shell, "-ic", m.cfg.NotesCmd)
		return m, tea.ExecProcess(c, func(err error) tea.Msg { return notesDoneMsg{err} })
	case "left", "h":
		m.hmove(-1)
	case "right", "l":
		m.hmove(1)
	case "up", "k":
		m.vmove(-1)
	case "down", "j":
		m.vmove(1)
	case "f", "b":
		if a := m.selectedAgent(); a != nil && m.stageOf(*a) != agent.Standing {
			d := 1
			if msg.String() == "b" {
				d = -1
			}
			if d == 1 && m.stageOf(*a) == agent.Reviewing {
				m.shipping = a.PaneID // forward past REVIEWING ships: confirm first
				break
			}
			m.setStage(a.PaneID, m.stageOf(*a).Step(d))
		}
	case "s":
		if a := m.selectedAgent(); a != nil {
			next := agent.Standing
			if m.stageOf(*a) == agent.Standing {
				next = agent.Executing
			}
			m.setStage(a.PaneID, next)
		}
	case "enter":
		if a := m.selectedAgent(); a != nil {
			return m, m.jumpAgent(*a)
		}
		if m.cur() == freeRow && m.col < len(m.free) {
			return m, jumpSession(m.free[m.col])
		}
	}
	m.clamp()
	return m, nil
}

// Row ids: a project index, or one of these.
const (
	noRow       = -3
	freeRow     = -2
	standingRow = -1
)

// rows lists the visible rows top to bottom: FREE and STANDING when non-empty,
// then each project that still has a non-standing agent.
func (m Model) rows() []int {
	var r []int
	if len(m.free) > 0 {
		r = append(r, freeRow)
	}
	if len(m.rowAgents(standingRow)) > 0 {
		r = append(r, standingRow)
	}
	for i := range m.projects {
		if len(m.rowAgents(i)) > 0 {
			r = append(r, i)
		}
	}
	return r
}

// cur is the row id under the cursor.
func (m Model) cur() int {
	if r := m.rows(); m.row >= 0 && m.row < len(r) {
		return r[m.row]
	}
	return noRow
}

func (m *Model) clamp() {
	m.row = max(0, min(m.row, len(m.rows())-1))
	n := len(m.rowAgents(m.cur()))
	if m.cur() == freeRow {
		n = len(m.free)
	}
	m.col = max(0, min(m.col, n-1))
}

// Reserved first address digits for the flat rows: 8<i> is the i-th STANDING
// agent, 9<i> the i-th FREE session. Board rows therefore stop at 7.
const (
	standingDigit = 8
	freeDigit     = 9
)

// typeDigit extends the grid address. <row><stage> names a cell; when the cell
// holds several tasks a third digit picks one. 8<i>/9<i> name STANDING/FREE
// items. A complete address jumps; one that names nothing is dropped.
// ponytail: one digit per part, so only board rows 0-7 and 10 items per cell
// are addressable; switch to a typed-then-Enter number if that's ever too few.
func (m Model) typeDigit(k string) (tea.Model, tea.Cmd) {
	m.digits += k
	if len(m.digits) < 2 {
		return m, nil
	}
	r, c := int(m.digits[0]-'0'), int(m.digits[1]-'0')
	switch r {
	case freeDigit:
		m.digits = ""
		if c < len(m.free) {
			return m, jumpSession(m.free[c])
		}
		return m, nil
	case standingDigit:
		m.digits = ""
		if as := m.rowAgents(standingRow); c < len(as) {
			return m, m.jumpAgent(as[c])
		}
		return m, nil
	}
	cell := m.cell(r, c)
	i := 0
	switch {
	case len(cell) > 1 && len(m.digits) == 2:
		return m, nil // wait for the task digit
	case len(m.digits) == 3:
		i = int(m.digits[2] - '0')
	}
	m.digits = ""
	if i >= len(cell) {
		return m, nil
	}
	return m, m.jumpAgent(cell[i])
}

// projectRows is the row ids of the visible project rows, top to bottom: the
// first digit of a grid address indexes it.
func (m Model) projectRows() []int {
	return slices.DeleteFunc(m.rows(), func(id int) bool { return id < 0 })
}

// cell is the agents in project row r (0-based among projectRows), stage column c.
func (m Model) cell(r, c int) []agent.Agent {
	pr := m.projectRows()
	if r >= len(pr) || r >= standingDigit {
		return nil
	}
	return slices.DeleteFunc(m.rowAgents(pr[r]), func(a agent.Agent) bool { return m.stageOf(a).Col() != c })
}

// hmove moves the cursor left (d=-1) or right (d=1): on FREE/STANDING it steps
// through the flat list; on project rows it jumps to the next non-empty stage
// column, keeping the vertical offset within stacked cells when possible.
func (m *Model) hmove(d int) {
	as := m.rowAgents(m.cur())
	if m.cur() < 0 || m.col < 0 || m.col >= len(as) {
		m.col += d
		return
	}
	st := m.stageOf(as[m.col]).Col()
	pos := 0
	for i := m.col - 1; i >= 0 && m.stageOf(as[i]).Col() == st; i-- {
		pos++
	}
	target := -1
	for _, a := range as {
		c := m.stageOf(a).Col()
		if (d > 0 && c > st && (target < 0 || c < target)) ||
			(d < 0 && c < st && (target < 0 || c > target)) {
			target = c
		}
	}
	if target < 0 {
		return
	}
	var idxs []int
	for i, a := range as {
		if m.stageOf(a).Col() == target {
			idxs = append(idxs, i)
		}
	}
	m.col = idxs[min(pos, len(idxs)-1)]
}

// vmove moves the cursor up (d=-1) or down (d=1): first through the cards
// stacked in the same cell, then to the next row, landing in the same stage
// column when that row has a card there, else the nearest column.
func (m *Model) vmove(d int) {
	as := m.rowAgents(m.cur())
	if m.cur() < 0 || m.col >= len(as) { // FREE/STANDING are flat lists
		m.row += d
		return
	}
	st := m.stageOf(as[m.col]).Col()
	if n := m.col + d; n >= 0 && n < len(as) && m.stageOf(as[n]).Col() == st {
		m.col = n
		return
	}
	oldRow, oldCol := m.row, m.col
	m.row += d
	m.clamp()
	if m.row == oldRow { // already at the top/bottom row
		m.col = oldCol
		return
	}
	best, bestDist := m.col, 99
	for i, a := range m.rowAgents(m.cur()) {
		dist := abs(m.stageOf(a).Col() - st)
		// going down lands on a cell's top card, going up on its bottom one
		if dist < bestDist || (d < 0 && dist == bestDist) {
			best, bestDist = i, dist
		}
	}
	m.col = best
}

func abs(x int) int { return max(x, -x) }

// setStage saves an agent's stage and keeps the cursor on its card, which may
// have moved column or row.
func (m *Model) setStage(pane string, s agent.Stage) {
	if s == agent.Executing {
		delete(m.stages, pane)
	} else {
		m.stages[pane] = s
	}
	m.saveErr = nil
	if err := agent.LogStage(journalPath(m.cfg), pane, s, time.Now()); err != nil {
		m.saveErr = fmt.Errorf("journaling stage: %w", err)
	}
	if err := agent.SaveStages(stagesPath(m.cfg), m.stages, m.projects); err != nil {
		m.saveErr = fmt.Errorf("saving stages: %w", err)
	}
	for ri, id := range m.rows() {
		if ci := slices.IndexFunc(m.rowAgents(id), func(a agent.Agent) bool { return a.PaneID == pane }); ci >= 0 {
			m.row, m.col = ri, ci
		}
	}
}

// stageOf is where an agent shows: standing, then plan mode, then the saved stage.
func (m Model) stageOf(a agent.Agent) agent.Stage {
	if s := m.stages[a.PaneID]; s == agent.Standing || !a.PlanMode {
		return s
	}
	return agent.Planning
}

// rowAgents is a row's agents in on-screen order. Projects: their non-standing
// agents by stage, then scan order. STANDING: standing agents of every project.
func (m Model) rowAgents(id int) []agent.Agent {
	var as []agent.Agent
	switch {
	case id == standingRow:
		for _, p := range m.projects {
			for _, a := range p.Agents {
				if m.stageOf(a) == agent.Standing {
					as = append(as, a)
				}
			}
		}
	case id >= 0 && id < len(m.projects):
		for _, a := range m.projects[id].Agents {
			if m.stageOf(a) != agent.Standing {
				as = append(as, a)
			}
		}
		slices.SortStableFunc(as, func(a, b agent.Agent) int { return m.stageOf(a).Col() - m.stageOf(b).Col() })
	}
	return as
}

func (m Model) agentByPane(pane string) *agent.Agent {
	for _, p := range m.projects {
		for _, a := range p.Agents {
			if a.PaneID == pane {
				return &a
			}
		}
	}
	return nil
}

func (m Model) selectedAgent() *agent.Agent {
	as := m.rowAgents(m.cur())
	if m.col < 0 || m.col >= len(as) {
		return nil
	}
	return &as[m.col]
}

func (m Model) View() string { return m.view() }
