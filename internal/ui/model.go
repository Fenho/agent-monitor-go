// Package ui is the Bubble Tea layer: the key->update->view loop, periodic
// refresh, spinner animation, and navigation over the board.
//
// The board is one row per project (tmux session) and one column per stage;
// each agent is a card in its stage's column. A FREE row on top lists the
// sessions with no agent.
package ui

import (
	"path/filepath"
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

// Config holds the tunables from SPEC.md §10.
type Config struct {
	StateDir        string
	DataDir         string
	RefreshInterval time.Duration
	MinColW         int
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
	err      error // scan failure
	saveErr  error
	digits   string // grid address typed so far, e.g. "1" or "12"
}

type (
	spinnerTickMsg struct{}
	refreshTickMsg struct{}
	refreshedMsg   struct {
		projects []agent.Project
		free     []string
		err      error
	}
)

// New builds the initial model.
func New(cfg Config) Model {
	return Model{cfg: cfg, stages: agent.LoadStages(stagesPath(cfg))}
}

func stagesPath(cfg Config) string { return filepath.Join(cfg.DataDir, "stages") }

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

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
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
	case "left", "h":
		m.col--
	case "right", "l":
		m.col++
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
			return m, jump(a.PaneID)
		}
		if m.cur() == freeRow && m.col < len(m.free) {
			// first window, top-left pane; "=" forces an exact session-name match
			return m, jump("=" + m.free[m.col] + ":^.{top-left}")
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

// typeDigit extends the grid address. <row><stage> names a cell; when the cell
// holds several tasks a third digit picks one. A complete address jumps to the
// agent; an address that names nothing is dropped.
// ponytail: one digit per part, so only rows 0-9 and 10 tasks per cell are
// addressable; switch to a typed-then-Enter number if that's ever too few.
func (m Model) typeDigit(k string) (tea.Model, tea.Cmd) {
	m.digits += k
	if len(m.digits) < 2 {
		return m, nil
	}
	cell := m.cell(int(m.digits[0]-'0'), int(m.digits[1]-'0'))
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
	return m, jump(cell[i].PaneID)
}

// projectRows is the row ids of the visible project rows, top to bottom: the
// first digit of a grid address indexes it.
func (m Model) projectRows() []int {
	return slices.DeleteFunc(m.rows(), func(id int) bool { return id < 0 })
}

// cell is the agents in project row r (0-based among projectRows), stage column c.
func (m Model) cell(r, c int) []agent.Agent {
	pr := m.projectRows()
	if r >= len(pr) {
		return nil
	}
	return slices.DeleteFunc(m.rowAgents(pr[r]), func(a agent.Agent) bool { return m.stageOf(a).Col() != c })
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
	m.saveErr = agent.SaveStages(stagesPath(m.cfg), m.stages, m.projects)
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

func (m Model) selectedAgent() *agent.Agent {
	as := m.rowAgents(m.cur())
	if m.col < 0 || m.col >= len(as) {
		return nil
	}
	return &as[m.col]
}

func (m Model) View() string { return m.view() }
