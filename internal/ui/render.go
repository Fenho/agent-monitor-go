package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

var (
	titleStyle  = lipgloss.NewStyle().Bold(true)
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	laneLabel   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("245"))
	footerStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	selRow      = lipgloss.NewStyle().Reverse(true)
)

func laneColor(l agent.Lane) lipgloss.Color {
	switch l {
	case agent.Working:
		return lipgloss.Color("39")
	case agent.MidReview:
		return lipgloss.Color("213")
	case agent.FinalReview:
		return lipgloss.Color("147")
	case agent.Blocked:
		return lipgloss.Color("203")
	}
	return lipgloss.Color("245")
}

func stateColor(s state.State) lipgloss.Color {
	switch s {
	case state.Thinking:
		return lipgloss.Color("42")
	case state.Waiting:
		return lipgloss.Color("214")
	case state.Done:
		return lipgloss.Color("201")
	default:
		return lipgloss.Color("240")
	}
}

func (m Model) view() string {
	if m.err != nil {
		return fmt.Sprintf("\n  tmux scan failed: %v\n\n  (is tmux running?)  press q to quit\n", m.err)
	}

	var b strings.Builder
	b.WriteString("  " + titleStyle.Render("Agent Dashboard") + "   " + m.countsLine() + "\n\n")

	if len(m.quests) == 0 {
		b.WriteString(dimStyle.Render("  No Claude agents found in any tmux session.") + "\n\n")
		b.WriteString(m.freeLine())
		b.WriteString(footerStyle.Render(m.footer()) + "\n")
		return b.String()
	}

	// Group quests by lane label (mode-aware), preserving first-seen order.
	type group struct {
		label string
		idx   []int
	}
	var groups []group
	pos := map[string]int{}
	for i, q := range m.quests {
		label := q.Lane.Label(q.Mode)
		gi, ok := pos[label]
		if !ok {
			pos[label] = len(groups)
			groups = append(groups, group{label: label})
			gi = len(groups) - 1
		}
		groups[gi].idx = append(groups[gi].idx, i)
	}

	cols := m.cfg.MaxCols
	if cols < 1 {
		cols = 1
	}
	for _, g := range groups {
		b.WriteString("  " + laneLabel.Render(fmt.Sprintf("%s · %d", g.label, len(g.idx))) + "\n")
		var cards []string
		for _, qi := range g.idx {
			cards = append(cards, m.renderCard(qi))
		}
		for start := 0; start < len(cards); start += cols {
			end := start + cols
			if end > len(cards) {
				end = len(cards)
			}
			b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, cards[start:end]...) + "\n")
		}
		b.WriteString("\n")
	}

	b.WriteString(m.freeLine())
	b.WriteString(footerStyle.Render(m.footer()) + "\n")
	return b.String()
}

func (m Model) renderCard(qi int) string {
	q := m.quests[qi]
	selected := qi == m.card

	header := titleStyle.Render(q.Session)
	lines := []string{header}
	for r, a := range q.Agents {
		icon := lipgloss.NewStyle().Foreground(stateColor(a.State)).Render(a.State.Icon(m.frame))
		label := lipgloss.NewStyle().Foreground(stateColor(a.State)).Render(a.State.Label())
		meta := a.Label // ponytail: branch dropped from the card; it's in `scan` output
		line := fmt.Sprintf("%s %-8s %s", icon, label, dimStyle.Render(meta))
		if selected && r == m.row {
			line = selRow.Render(strings.TrimRight(line, " "))
		}
		lines = append(lines, line)
	}

	w := m.cfg.MinColW
	border := lipgloss.RoundedBorder()
	bc := laneColor(q.Lane)
	style := lipgloss.NewStyle().
		Border(border).
		BorderForeground(bc).
		Padding(0, 1).
		MarginRight(1).
		Width(w)
	if selected {
		style = style.BorderForeground(lipgloss.Color("231")).Bold(true)
	}
	return style.Render(strings.Join(lines, "\n"))
}

func (m Model) countsLine() string {
	var total, thinking, waiting, idle int
	for _, q := range m.quests {
		for _, a := range q.Agents {
			total++
			switch a.State {
			case state.Thinking:
				thinking++
			case state.Waiting:
				waiting++
			case state.Idle:
				idle++
			}
		}
	}
	return dimStyle.Render(fmt.Sprintf("%d agents  %d thinking  %d waiting  %d idle", total, thinking, waiting, idle))
}

func (m Model) footer() string {
	return "  h/l ↔  j/k ↕  Enter jump  r refresh  q quit"
}

// freeLine lists sessions with no agent, so idle sessions aren't forgotten.
func (m Model) freeLine() string {
	if len(m.free) == 0 {
		return ""
	}
	names := make([]string, len(m.free))
	for i, s := range m.free {
		if len(m.quests)+i == m.card {
			names[i] = selRow.Render(s)
		} else {
			names[i] = dimStyle.Render(s)
		}
	}
	return "  " + laneLabel.Render(fmt.Sprintf("FREE · %d", len(m.free))) + "  " +
		strings.Join(names, dimStyle.Render(" · ")) + "\n\n"
}
