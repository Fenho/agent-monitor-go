package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

var (
	titleStyle  = lipgloss.NewStyle().Bold(true)
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	laneLabel   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("245"))
	footerStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	errStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	waitingStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
	doneStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("201")).Bold(true)
	badgeStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	selRow       = lipgloss.NewStyle().Reverse(true)
)

func stateColor(s state.State, since time.Time) lipgloss.Color {
	switch s {
	case state.Thinking:
		return lipgloss.Color("42")
	case state.Waiting:
		if !since.IsZero() {
			switch age := time.Since(since); {
			case age >= 10*time.Minute:
				return lipgloss.Color("196")
			case age >= 2*time.Minute:
				return lipgloss.Color("208")
			default:
				return lipgloss.Color("220")
			}
		}
		return lipgloss.Color("214")
	case state.Done:
		if !since.IsZero() {
			switch age := time.Since(since); {
			case age >= 30*time.Minute:
				return lipgloss.Color("196")
			case age >= 15*time.Minute:
				return lipgloss.Color("208")
			case age >= 5*time.Minute:
				return lipgloss.Color("220")
			}
		}
		return lipgloss.Color("201")
	default:
		return lipgloss.Color("245")
	}
}

func (m Model) view() string {
	if m.err != nil {
		return fmt.Sprintf("\n  tmux scan failed: %v\n\n  (is tmux running?)  press q to quit\n", m.err)
	}

	var b strings.Builder
	b.WriteString("  " + titleStyle.Render("Agent Dashboard") + "   " + m.countsLine() + "\n\n")
	b.WriteString(m.freeLine())
	b.WriteString(m.standingLine())

	if len(m.projects) == 0 {
		b.WriteString(dimStyle.Render("  No agents found in any tmux session.") + "\n\n")
		b.WriteString(m.footer() + "\n")
		return b.String()
	}

	nameW := 0
	for _, p := range m.projects {
		nameW = max(nameW, lipgloss.Width(p.Session))
	}
	nameW += 4 // 2 indent + 2 gap
	colW := m.cfg.MinColW
	if m.w > 0 {
		colW = max(colW, (m.w-nameW)/len(agent.Stages))
	}
	name := lipgloss.NewStyle().Width(nameW).PaddingLeft(2)
	cell := lipgloss.NewStyle().Width(colW)

	head := []string{name.Render("")}
	for _, s := range agent.Stages {
		head = append(head, cell.Render(laneLabel.Render(s.String())))
	}
	b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, head...) + "\n")

	for r, i := range m.projectRows() {
		p := m.projects[i]
		cells := make([][]string, len(agent.Stages))
		for c := range cells {
			cell := m.cell(r, c)
			for t, a := range cell {
				addr := fmt.Sprintf("%d%d", r, c)
				if len(cell) > 1 {
					addr += fmt.Sprint(t)
				}
				j := slices.IndexFunc(m.rowAgents(i), func(b agent.Agent) bool { return b.PaneID == a.PaneID })
				if r >= standingDigit {
					addr = "" // rows 8/9 are reserved for STANDING/FREE
				}
				cells[c] = append(cells[c], m.addrLabel(addr, 4)+m.renderAgent(a, i == m.cur() && j == m.col, colW-4))
			}
		}
		parts := []string{name.Render(titleStyle.Render(p.Session))}
		for _, c := range cells {
			parts = append(parts, cell.Render(strings.Join(c, "\n")))
		}
		b.WriteString(dimStyle.Render("  "+strings.Repeat("─", nameW-2+colW*len(agent.Stages))) + "\n")
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, parts...) + "\n")
	}

	b.WriteString("\n" + m.footer() + "\n")
	return b.String()
}

// addrLabel is a card's grid address padded to w, highlighted while it's being typed.
func (m Model) addrLabel(addr string, w int) string {
	st := dimStyle
	if m.digits != "" && strings.HasPrefix(addr, m.digits) {
		st = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
	}
	return st.Render(fmt.Sprintf("%-*s", w, addr))
}

// renderAgent is one card line: state icon + label (+ blue dot for
// Antigravity/Gemini agents), truncated to the column.
func (m Model) renderAgent(a agent.Agent, selected bool, w int) string {
	badge := a.Kind.Badge()
	badgeW := 0
	if badge != "" {
		badgeW = lipgloss.Width(badge) + 1
	}
	label := []rune(a.Label)
	if lim := w - 4 - badgeW; len(label) > lim && lim > 1 {
		label = append(label[:lim-1], '…')
	}
	line := a.State.Icon(m.frame) + " " + string(label)
	if selected {
		if badge != "" {
			line += " " + badge
		}
		return selRow.Render(line)
	}
	out := lipgloss.NewStyle().Foreground(stateColor(a.State, a.StateSince)).Render(line)
	if badge != "" {
		out += badgeStyle.Render(" " + badge)
	}
	return out
}

func (m Model) countsLine() string {
	var total, thinking, waiting, done, idle int
	for _, p := range m.projects {
		for _, a := range p.Agents {
			total++
			switch a.State {
			case state.Thinking:
				thinking++
			case state.Waiting:
				waiting++
			case state.Done:
				done++
			case state.Idle:
				idle++
			}
		}
	}
	parts := []string{
		dimStyle.Render(fmt.Sprintf("%d agents", total)),
		dimStyle.Render(fmt.Sprintf("%d thinking", thinking)),
	}
	if waiting > 0 {
		parts = append(parts, waitingStyle.Render(fmt.Sprintf("%d waiting", waiting)))
	} else {
		parts = append(parts, dimStyle.Render("0 waiting"))
	}
	if done > 0 {
		parts = append(parts, doneStyle.Render(fmt.Sprintf("%d done", done)))
	}
	parts = append(parts, dimStyle.Render(fmt.Sprintf("%d idle", idle)))
	return strings.Join(parts, dimStyle.Render("  "))
}

func (m Model) footer() string {
	f := footerStyle.Render("  h/l ↔  j/k ↕  00-99 go to card  f/b move stage (f on REVIEWING ships)  s standing  n notes  Enter jump  r refresh  q quit")
	if m.digits != "" {
		f += "  " + laneLabel.Render("go "+m.digits+"_")
	}
	if m.shipping != "" {
		if a := m.agentByPane(m.shipping); a != nil {
			f = "  " + errStyle.Render(fmt.Sprintf("Ship %q? Logs it to history and closes its pane.  y / any key to cancel", a.Title))
		}
	}
	if m.saveErr != nil {
		f += "  " + errStyle.Render(m.saveErr.Error())
	}
	return f
}

// freeLine lists sessions with no agent, so idle sessions aren't forgotten.
func (m Model) freeLine() string {
	if len(m.free) == 0 {
		return ""
	}
	names := make([]string, len(m.free))
	for i, s := range m.free {
		names[i] = m.addrLabel(fmt.Sprintf("%d%d", freeDigit, i), 3)
		if m.cur() == freeRow && i == m.col {
			names[i] += selRow.Render(s)
		} else {
			names[i] += dimStyle.Render(s)
		}
	}
	return "  " + laneLabel.Render(fmt.Sprintf("FREE · %d", len(m.free))) + "  " +
		strings.Join(names, dimStyle.Render(" · ")) + "\n\n"
}

// standingLine lists always-on agents (marked with s) from every session.
func (m Model) standingLine() string {
	as := m.rowAgents(standingRow)
	if len(as) == 0 {
		return ""
	}
	cards := make([]string, len(as))
	for i, a := range as {
		cards[i] = m.addrLabel(fmt.Sprintf("%d%d", standingDigit, i), 3) +
			m.renderAgent(a, m.cur() == standingRow && i == m.col, 40) + dimStyle.Render(" ("+a.Session+")")
	}
	return "  " + laneLabel.Render(fmt.Sprintf("STANDING · %d", len(as))) + "  " +
		strings.Join(cards, dimStyle.Render("  ·  ")) + "\n\n"
}
