package ui

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

type handoffStep int

const (
	handoffPick handoffStep = iota
	handoffConfirm
	handoffForceConfirm
	handoffRunning
)

type handoffView struct {
	agent     agent.Agent
	clis      []string
	selected  int
	step      handoffStep
	infoReady bool
	info      tmux.OrchestratorInfo
	busyWhy   string
	busyLoss  string
}

type (
	handoffInspectedMsg struct {
		pane string
		info tmux.OrchestratorInfo
	}
	handoffDoneMsg struct {
		pane string
		res  tmux.OrchestratorHandoffResult
		err  error
	}
)

func (v *handoffView) targetCLI() string {
	if v == nil || v.selected < 0 || v.selected >= len(v.clis) {
		return ""
	}
	return v.clis[v.selected]
}

func agentCLIName(k agent.Kind) string {
	if k == agent.KindAntigravity {
		return "agy"
	}
	return string(k)
}

func (m Model) installedCLIs() []string {
	if m.cfg.InstalledCLIs != nil {
		return m.cfg.InstalledCLIs()
	}
	return tmux.InstalledCLIs()
}

func (m Model) inspectOrchestrator(a agent.Agent) tea.Cmd {
	inspect := m.cfg.InspectOrchestrator
	if inspect == nil {
		inspect = tmux.InspectOrchestrator
	}
	return func() tea.Msg {
		return handoffInspectedMsg{pane: a.PaneID, info: inspect(a)}
	}
}

func (m Model) runOrchestratorHandoff(a agent.Agent, targetCLI string, force bool) tea.Cmd {
	stateDir, dataDir := m.cfg.StateDir, m.cfg.DataDir
	handoff := m.cfg.HandoffOrchestrator
	if handoff == nil {
		handoff = tmux.RunDetachedOrchestratorHandoff
	}
	return func() tea.Msg {
		res, err := handoff(stateDir, dataDir, a, targetCLI, force)
		return handoffDoneMsg{pane: a.PaneID, res: res, err: err}
	}
}

func (m Model) startHandoff(a agent.Agent) (tea.Model, tea.Cmd) {
	if m.shippingInFlight() {
		m.saveErr = errors.New("finishing ship; press H again in a moment")
		return m, nil
	}
	clis := m.installedCLIs()
	if len(clis) == 0 {
		m.saveErr = errors.New("no supported CLI (claude, codex, agy) found on PATH")
		return m, nil
	}
	curCLI := agentCLIName(a.Kind)
	initial := 0
	for i, cli := range clis {
		if cli != curCLI {
			initial = i
			break
		}
	}
	m.saveErr = nil
	m.shipNote = ""
	m.handoff = &handoffView{
		agent:    a,
		clis:     clis,
		selected: initial,
		step:     handoffPick,
	}
	return m, tea.Batch(m.startUsage(), m.inspectOrchestrator(a))
}

func (m *Model) gotHandoffInspected(msg handoffInspectedMsg) {
	if m.handoff != nil && m.handoff.agent.PaneID == msg.pane {
		m.handoff.info = msg.info
		m.handoff.infoReady = true
	}
}

func (m Model) gotHandoffDone(msg handoffDoneMsg) (tea.Model, tea.Cmd) {
	if m.handoff == nil || m.handoff.agent.PaneID != msg.pane {
		return m, m.nextRefresh()
	}
	var busy *tmux.OrchestratorBusyError
	if errors.As(msg.err, &busy) {
		m.handoff.step = handoffForceConfirm
		m.handoff.busyWhy = busy.Reason
		m.handoff.busyLoss = cmp.Or(busy.Loss, inferHandoffLoss(busy.Reason))
		return m, nil
	}
	m.handoff = nil
	if msg.err != nil {
		m.saveErr = msg.err
		return m, m.nextRefresh()
	}
	m.saveErr = nil
	m.pendingSelect = msg.res.NewPane
	if msg.res.ResumeCmd != "" {
		m.shipNote = fmt.Sprintf("Handed off to %s · Resume old: %s%s", msg.res.ToCLI, msg.res.ResumeCmd, msg.res.RemoteControlNote)
	} else {
		m.shipNote = fmt.Sprintf("Handed off to %s (no resume command for old conversation)%s", msg.res.ToCLI, msg.res.RemoteControlNote)
	}
	return m, m.nextRefresh()
}

func (m Model) handoffKey(k string) (tea.Model, tea.Cmd) {
	v := m.handoff
	if v == nil {
		return m, nil
	}
	switch v.step {
	case handoffRunning:
		return m, nil

	case handoffPick:
		switch k {
		case "esc", "H":
			m.handoff = nil
		case "q":
			m.handoff = nil
			return m.quitOrWait(tea.Quit)
		case "r":
			return m, m.startUsage()
		case "up", "k":
			v.selected = max(0, v.selected-1)
		case "down", "j":
			v.selected = min(len(v.clis)-1, v.selected+1)
		case "enter":
			if v.targetCLI() != "" {
				v.step = handoffConfirm
			}
		}
		return m, nil

	case handoffConfirm:
		switch k {
		case "y":
			if !v.infoReady {
				return m, nil
			}
			v.step = handoffRunning
			return m, m.runOrchestratorHandoff(v.agent, v.targetCLI(), false)
		case "b", "backspace":
			v.step = handoffPick
		case "n", "esc":
			m.handoff = nil
		case "q":
			m.handoff = nil
			return m.quitOrWait(tea.Quit)
		}
		return m, nil

	case handoffForceConfirm:
		switch k {
		case "y":
			v.step = handoffRunning
			return m, m.runOrchestratorHandoff(v.agent, v.targetCLI(), true)
		case "n", "esc":
			m.handoff = nil
		case "q":
			m.handoff = nil
			return m.quitOrWait(tea.Quit)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) handoffScreen() string {
	v := m.handoff
	w := cmp.Or(m.w, 80)
	now := time.Now()
	fromCLI := cmp.Or(v.info.FromCLI, agentCLIName(v.agent.Kind))
	targetCLI := v.targetCLI()

	status := ""
	switch {
	case v.step == handoffPick && m.usage.reading:
		status = "reading usage…"
	case v.step == handoffPick && !m.usage.read.IsZero():
		status = "usage read just now"
		if now.Sub(m.usage.read) >= time.Minute {
			status = "usage " + short(now.Sub(m.usage.read)) + " ago"
		}
	}
	title := "  HAND OFF ORCHESTRATOR"
	gap := max(1, min(w, 80)-len(title)-ansi.StringWidth(status))
	header := titleStyle.Render(title)
	if status != "" {
		header += strings.Repeat(" ", gap) + dimStyle.Render(status)
	}

	var out []string
	out = append(out, header, "")
	out = append(out, fmt.Sprintf("  Project: %s · %s (%s)", agent.Line(v.agent.Session), agent.Line(cmp.Or(v.agent.Label, v.agent.WindowName)), fromCLI))

	switch v.step {
	case handoffPick:
		out = append(out, "", "  Pick the CLI to take over (uses its default model and effort):", "")
		if m.usage.err != nil {
			out = append(out, "  "+errStyle.Render("usage: "+agent.Line(m.usage.err.Error())), "")
		}
		for i, cli := range v.clis {
			prefix := "    "
			name := fmt.Sprintf("%-7s", cli)
			if i == v.selected {
				prefix = "  ▸ "
				name = selRow.Render(name)
			} else {
				name = titleStyle.Render(name)
			}
			tag := ""
			if cli == fromCLI {
				tag = dimStyle.Render(" (current)")
			}
			summary := m.cliUsageSummary(cli, now)
			out = append(out, prefix+name+tag+"  "+summary)
		}
		out = append(out, "", footerStyle.Render("  ↑/↓ j/k pick   Enter continue   r refresh usage   Esc cancel   q quit"))

	case handoffConfirm:
		out = append(out, fmt.Sprintf("  Switch:  %s → %s (default model & effort)", fromCLI, targetCLI), "")
		if !v.infoReady {
			spin := state.Thinking.Icon(m.frame)
			out = append(out, "  "+dimStyle.Render(spin+" Checking old conversation…"))
			out = append(out, "", footerStyle.Render("  b back   n/Esc cancel   q quit"))
		} else {
			if v.info.ConvFile != "" {
				for _, l := range wrapPlain("Old conversation: "+v.info.ConvFile, max(20, w-2)) {
					out = append(out, "  "+dimStyle.Render(l))
				}
				for _, l := range wrapPlain(fmt.Sprintf("%s's provider will read the old conversation.", targetCLI), max(20, w-2)) {
					out = append(out, "  "+waitingStyle.Render(l))
				}
			} else {
				for _, l := range wrapPlain("No old conversation file found; the new agent will orient from plans and worker records.", max(20, w-2)) {
					out = append(out, "  "+waitingStyle.Render(l))
				}
			}
			out = append(out, "", footerStyle.Render("  y confirm   b back   n/Esc cancel   q quit"))
		}

	case handoffForceConfirm:
		out = append(out, fmt.Sprintf("  Switch:  %s → %s", fromCLI, targetCLI), "")
		for _, l := range wrapPlain("Cannot hand off cleanly: "+agent.Line(v.busyWhy)+".", max(20, w-2)) {
			out = append(out, "  "+errStyle.Render(l))
		}
		loss := cmp.Or(v.busyLoss, inferHandoffLoss(v.busyWhy))
		for _, l := range wrapPlain("If you continue, "+agent.Line(loss)+".", max(20, w-2)) {
			out = append(out, "  "+waitingStyle.Render(l))
		}
		out = append(out, "  Hand off anyway?", "")
		out = append(out, footerStyle.Render("  y confirm anyway   n/Esc cancel   q quit"))

	case handoffRunning:
		spin := state.Thinking.Icon(m.frame)
		out = append(out, fmt.Sprintf("  Switch:  %s → %s", fromCLI, targetCLI), "")
		out = append(out, "  "+dimStyle.Render(fmt.Sprintf("%s Handing off to %s… (wait until finished)", spin, targetCLI)))
	}

	for i := range out {
		out[i] = ansi.Truncate(out[i], w, "…")
	}
	return strings.Join(out, "\n")
}

// cliUsageSummary formats the known usage for one CLI ("claude", "codex", or "agy").
func (m Model) cliUsageSummary(cli string, now time.Time) string {
	if m.usage.read.IsZero() {
		if m.usage.reading {
			return dimStyle.Render("reading…")
		}
		return dimStyle.Render("usage unknown")
	}
	if cli == "agy" {
		gem := m.providerUsageSummary("agy gemini", now)
		cg := m.providerUsageSummary("agy claude+gpt", now)
		if gem == "" && cg == "" {
			for _, r := range m.usage.rows {
				if r.Provider == "agy" && r.Note != "" {
					return dimStyle.Render(agent.Line(r.Note))
				}
			}
			return dimStyle.Render("no data")
		}
		var parts []string
		if gem != "" {
			parts = append(parts, "Gemini "+gem)
		}
		if cg != "" {
			parts = append(parts, "Claude+GPT "+cg)
		}
		return strings.Join(parts, dimStyle.Render(" · "))
	}
	if s := m.providerUsageSummary(cli, now); s != "" {
		return s
	}
	return dimStyle.Render("no data")
}

func (m Model) providerUsageSummary(provider string, now time.Time) string {
	rows := slices.DeleteFunc(slices.Clone(m.usage.rows), func(r usageRow) bool { return r.Provider != provider })
	if len(rows) == 0 {
		return ""
	}
	slices.SortStableFunc(rows, func(a, b usageRow) int {
		return cmp.Compare(windowRank(a.Window), windowRank(b.Window))
	})
	var parts []string
	for _, r := range rows {
		if r.Window == "?" {
			return dimStyle.Render(cmp.Or(agent.Line(r.Note), "no data"))
		}
		var reset time.Time
		if r.Reset != nil {
			reset = time.Unix(int64(*r.Reset), 0)
		}
		label := agent.Line(r.Window)
		switch {
		case !reset.IsZero() && !reset.After(now):
			parts = append(parts, dimStyle.Render(label+" reset"))
		case r.Left == nil:
			parts = append(parts, dimStyle.Render(label+" "+cmp.Or(agent.Line(r.Note), "?")))
		default:
			left := max(0, min(*r.Left, 100))
			s := fmt.Sprintf("%s %.0f%%", label, left)
			if math.RoundToEven(left) < usageLow {
				parts = append(parts, waitingStyle.Foreground(errStyle.GetForeground()).Render(s+" !"))
			} else {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "  ")
}

func inferHandoffLoss(reason string) string {
	low := strings.ToLower(reason)
	switch {
	case strings.Contains(low, "typed text"):
		return "the typed text will be lost"
	case strings.Contains(low, "working") || strings.Contains(low, "busy"):
		return "the running turn will be lost"
	case strings.Contains(low, "question"):
		return "the running turn and unanswered question will be lost"
	case strings.Contains(low, "menu"):
		return "the open menu and any typed text will be lost"
	case strings.Contains(low, "copy mode"):
		return "your copy-mode selection will be lost"
	case strings.Contains(low, "another program"):
		return "the foreground program and any unsaved work in that pane will be lost"
	default:
		return "any typed text or running turn will be lost"
	}
}
