package ui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

var (
	titleStyle   = lipgloss.NewStyle().Bold(true)
	dimStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	laneLabel    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("245"))
	footerStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	errStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	waitingStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
	doneStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("201")).Bold(true)
	badgeColor   = lipgloss.Color("39")
	codexColor   = lipgloss.Color("177")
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
	if m.handoff != nil {
		return m.handoffScreen()
	}
	if m.progress != nil {
		return m.progressScreen()
	}
	if m.usage.open {
		return m.usageScreen()
	}
	if m.err != nil {
		if m.exit != nil {
			return fmt.Sprintf("\n  tmux scan failed: %v\n\n  finishing ship…\n", m.err)
		}
		return fmt.Sprintf("\n  tmux scan failed: %v\n\n  (is tmux running?)  press q to quit\n", m.err)
	}

	var b strings.Builder
	if !m.loaded && len(m.projects) == 0 {
		spin := state.Thinking.Icon(m.frame)
		b.WriteString("  " + titleStyle.Render("Agent Dashboard") + "   " + dimStyle.Render(spin+" scanning…") + "\n\n")
		b.WriteString("  " + dimStyle.Render(spin+" Loading agents…") + "\n\n")
		b.WriteString(m.footer() + "\n")
		return b.String()
	}

	b.WriteString("  " + titleStyle.Render("Agent Dashboard") + "   " + m.countsLine() + "\n\n")
	b.WriteString(m.freeLine())
	b.WriteString(m.standingLine())
	b.WriteString(m.backgroundLine())

	if !m.hasVisibleAgents() {
		b.WriteString(dimStyle.Render("  No agents found in any tmux session.") + "\n\n")
		b.WriteString(m.footer() + "\n")
		return b.String()
	}

	nameW := 0
	for _, p := range m.projects {
		if slices.ContainsFunc(p.Agents, func(a agent.Agent) bool { return !m.isShipped(a.PaneID) }) {
			nameW = max(nameW, lipgloss.Width(p.Session))
		}
	}
	nameW += 4 // 2 indent + 2 gap
	colW := m.cfg.MinColW
	if m.w > 0 {
		colW = max(colW, (m.w-nameW)/len(agent.Columns))
	}
	name := lipgloss.NewStyle().Width(nameW).PaddingLeft(2)
	cell := lipgloss.NewStyle().Width(colW)

	head := []string{name.Render("")}
	for _, c := range agent.Columns {
		head = append(head, cell.Render(laneLabel.Render(c)))
	}
	b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, head...) + "\n")

	for r, i := range m.projectRows() {
		p := m.projects[i]
		cells := make([][]string, len(agent.Columns))
		for c := range cells {
			cell := m.cell(r, c)
			for t, a := range cell {
				addr := fmt.Sprintf("%d%d", r, c)
				if len(cell) > 1 {
					addr += fmt.Sprint(t)
				}
				j := slices.IndexFunc(m.rowAgents(i), func(b agent.Agent) bool { return b.PaneID == a.PaneID && b.SessionID == a.SessionID }) // detached bg cards share PaneID ""
				if r >= backgroundDigit {
					addr = "" // 7x/8x/9x address BACKGROUND/STANDING/FREE
				}
				card := m.addrLabel(addr, 4) + m.renderAgent(a, i == m.cur() && j == m.col, colW-4)
				if a.Report != nil && a.Report.Msg != "" && m.roleOf(a) == agent.Worker {
					card += "\n" + strings.Repeat(" ", 4) + dimStyle.Render(truncate(a.Report.Msg, colW-6))
				}
				if held := heldReports(p); held != "" && m.roleOf(a) == agent.Orchestrator {
					card += "\n" + strings.Repeat(" ", 4) + waitingStyle.Render(truncate(held, colW-6))
				}
				cells[c] = append(cells[c], card)
			}
		}
		parts := []string{name.Render(titleStyle.Render(p.Session))}
		for _, c := range cells {
			parts = append(parts, cell.Render(strings.Join(c, "\n")))
		}
		b.WriteString(dimStyle.Render("  "+strings.Repeat("─", nameW-2+colW*len(agent.Columns))) + "\n")
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, parts...) + "\n")
	}

	b.WriteString("\n" + m.footer() + "\n")
	return b.String()
}

// heldReports says how many of p's reports its orchestrator hasn't got yet.
func heldReports(p agent.Project) string {
	plural := func(n int) string {
		if n == 1 {
			return "1 report"
		}
		return fmt.Sprintf("%d reports", n)
	}
	var parts []string
	if p.ReportsWaiting > 0 {
		parts = append(parts, plural(p.ReportsWaiting)+" waiting")
	}
	if p.ReportsUnsent > 0 {
		parts = append(parts, plural(p.ReportsUnsent)+" unsent")
	}
	return strings.Join(parts, ", ")
}

// addrLabel is a card's grid address padded to w, highlighted while it's being typed.
func (m Model) addrLabel(addr string, w int) string {
	st := dimStyle
	if m.digits != "" && strings.HasPrefix(addr, m.digits) {
		st = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
	}
	return st.Render(fmt.Sprintf("%-*s", w, addr))
}

// renderAgent shows the state icon, label, and optional CLI badge.
func (m Model) renderAgent(a agent.Agent, selected bool, w int) string {
	badge := a.Kind.Badge()
	badgeW := 0
	if badge != "" {
		badgeW = lipgloss.Width(badge) + 1
	}
	effort := a.Effort
	if effort == "medium" {
		effort = "med"
	}
	if effort != "" {
		badgeW += lipgloss.Width(effort) + 1
	}
	label := []rune(a.Label)
	if lim := w - 4 - badgeW; len(label) > lim && lim > 1 {
		label = append(label[:lim-1], '…')
	}
	line := a.State.Icon(m.frame) + " " + string(label)
	lineStyle := lipgloss.NewStyle().Foreground(stateColor(a.State, a.StateSince))
	if selected {
		lineStyle = selRow
	}
	out := lineStyle.Render(line)
	if badge != "" {
		color := badgeColor
		if a.Kind == agent.KindCodex {
			color = codexColor
		}
		dotStyle := lipgloss.NewStyle().Foreground(color)
		if selected {
			// Reverse video swaps foreground and background.
			dotStyle = selRow.Background(color)
		}
		out += dotStyle.Render(" " + badge)
	}
	if effort != "" {
		out += dimStyle.Render(" " + effort)
	}
	return out
}

// truncate cuts s to w runes, ending in "…" if it was longer.
func truncate(s string, w int) string {
	if r := []rune(s); len(r) > w && w > 1 {
		return string(r[:w-1]) + "…"
	}
	return s
}

func (m Model) countsLine() string {
	var total, working, needs, ready int
	for _, p := range m.projects {
		for _, a := range p.Agents {
			if m.isShipped(a.PaneID) {
				continue
			}
			total++
			if a.State == state.Thinking {
				working++
			}
			if m.roleOf(a) != agent.Worker {
				continue
			}
			switch m.colOf(a) {
			case agent.ColNeedsYou:
				needs++
			case agent.ColReady:
				ready++
			}
		}
	}
	parts := []string{
		dimStyle.Render(fmt.Sprintf("%d agents", total)),
		dimStyle.Render(fmt.Sprintf("%d working", working)),
	}
	if needs > 0 {
		parts = append(parts, waitingStyle.Render(fmt.Sprintf("%d need you", needs)))
	} else {
		parts = append(parts, dimStyle.Render("0 need you"))
	}
	if ready > 0 {
		parts = append(parts, doneStyle.Render(fmt.Sprintf("%d ready", ready)))
	} else {
		parts = append(parts, dimStyle.Render("0 ready"))
	}
	return strings.Join(parts, dimStyle.Render("  "))
}

func (m Model) footer() string {
	if m.exit != nil {
		return "  " + waitingStyle.Render("finishing ship…")
	}
	f := footerStyle.Render("  h/l ↔  j/k ↕  u usage  00-99 go to card  o orchestrator  H handoff  s standing  f ship worker  n notes  Enter jump  r refresh  q quit")
	if m.digits != "" {
		f += "  " + laneLabel.Render("go "+m.digits+"_")
	}
	if m.shipping != "" {
		if a := m.agentByPane(m.shipping); a != nil {
			f = "  " + errStyle.Render(fmt.Sprintf("Ship %s? y accepted · r rejected · any other key cancels", shipName(*a)))
		}
	}
	if m.shipNote != "" { // replaces the key hints: a footer line is cut at the window width
		f = "  " + doneStyle.Render(m.shipNote)
	}
	if m.saveErr != nil && m.shipping == "" { // likewise
		f = "  " + errStyle.Render(m.saveErr.Error())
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
			names[i] += selRow.Render(s.Session)
		} else {
			names[i] += dimStyle.Render(s.Session)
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

// backgroundLine lists Claude background jobs no pane is attached to: they
// belong to no session. Enter attaches one in a new window.
func (m Model) backgroundLine() string {
	as := m.rowAgents(backgroundRow)
	if len(as) == 0 {
		return ""
	}
	cards := make([]string, len(as))
	for i, a := range as {
		cards[i] = m.addrLabel(fmt.Sprintf("%d%d", backgroundDigit, i), 3) +
			m.renderAgent(a, m.cur() == backgroundRow && i == m.col, 40) + dimStyle.Render(" ("+filepath.Base(a.Path)+")")
	}
	return "  " + laneLabel.Render(fmt.Sprintf("BACKGROUND · %d", len(as))) + "  " +
		strings.Join(cards, dimStyle.Render("  ·  ")) + "\n\n"
}

// shipName is the task name the scorecard will show for a.
func shipName(a agent.Agent) string {
	if a.Report != nil && a.Report.Task != "" {
		return a.Report.Task
	}
	return a.Title
}
