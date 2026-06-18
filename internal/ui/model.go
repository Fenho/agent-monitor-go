// Package ui is the Bubble Tea layer: the key->update->view loop, periodic
// refresh, spinner animation, and navigation over the Kanban board.
package ui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

// Config holds the tunables from SPEC.md §10.
type Config struct {
	StateDir        string
	RefreshInterval time.Duration
	MinColW         int
	MaxCols         int
}

// Model is the dashboard state.
type Model struct {
	cfg    Config
	quests []agent.Quest
	card   int // selected quest index
	row    int // selected agent index within the quest
	frame  int // spinner animation frame
	w, h   int
	err    error
}

type (
	spinnerTickMsg struct{}
	refreshTickMsg struct{}
	refreshedMsg   struct {
		quests []agent.Quest
		err    error
	}
)

// New builds the initial model.
func New(cfg Config) Model { return Model{cfg: cfg} }

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.refresh(), spinnerTick(), refreshTick(m.cfg.RefreshInterval))
}

func (m Model) refresh() tea.Cmd {
	dir := m.cfg.StateDir
	return func() tea.Msg {
		q, err := tmux.Scan(dir)
		return refreshedMsg{quests: q, err: err}
	}
}

func spinnerTick() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

func refreshTick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return refreshTickMsg{} })
}

func jump(paneID string) tea.Cmd {
	return func() tea.Msg {
		_ = tmux.Jump(paneID)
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
			m.quests = msg.quests
			m.clamp()
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c", "esc":
		return m, tea.Quit
	case "r":
		return m, m.refresh()
	case "left", "h":
		m.card--
		m.row = 0
	case "right", "l":
		m.card++
		m.row = 0
	case "up", "k":
		m.row--
	case "down", "j":
		m.row++
	case "g":
		m.row = 0
	case "G":
		if a := m.currentQuest(); a != nil {
			m.row = len(a.Agents) - 1
		}
	case "enter":
		if a := m.selectedAgent(); a != nil {
			return m, jump(a.PaneID)
		}
	}
	m.clamp()
	return m, nil
}

func (m *Model) clamp() {
	if len(m.quests) == 0 {
		m.card, m.row = 0, 0
		return
	}
	if m.card < 0 {
		m.card = 0
	}
	if m.card > len(m.quests)-1 {
		m.card = len(m.quests) - 1
	}
	n := len(m.quests[m.card].Agents)
	if m.row < 0 {
		m.row = 0
	}
	if n > 0 && m.row > n-1 {
		m.row = n - 1
	}
}

func (m Model) currentQuest() *agent.Quest {
	if m.card < 0 || m.card >= len(m.quests) {
		return nil
	}
	return &m.quests[m.card]
}

func (m Model) selectedAgent() *agent.Agent {
	q := m.currentQuest()
	if q == nil || m.row < 0 || m.row >= len(q.Agents) {
		return nil
	}
	return &q.Agents[m.row]
}

func (m Model) View() string { return m.view() }
