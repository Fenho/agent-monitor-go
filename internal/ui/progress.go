package ui

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

type progressView struct {
	blocks   []block
	selected string
	offset   int
}

type block struct {
	project  agent.Project
	target   *agent.Agent
	needs    bool
	activity time.Time
	lines    []string
}

func age(now, at time.Time) string {
	if at.IsZero() {
		return "unknown"
	}
	d := max(now.Sub(at), 0)
	if d >= 24*time.Hour {
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	return agent.Dur(d)
}

func (m Model) projectBlock(q agent.Project, p agent.Progress, rows []agent.Finish, now time.Time) block {
	b := block{project: q, needs: p.Waiting == "me"}
	var last agent.Finish
	var recent, open []string
	for _, r := range rows {
		last = r
		if now.Sub(r.At) <= 14*24*time.Hour {
			recent = append(recent, r.What)
		}
	}
	done := 0
	for _, ms := range p.Milestones {
		if !ms.Done.IsZero() {
			done++
			if !ms.Done.Before(last.At) {
				last = agent.Finish{At: ms.Done, What: agent.Line(ms.Text) + " — " + agent.Line(ms.Evidence)}
			}
		}
	}
	b.activity = last.At
	var orch *agent.Agent
	for _, a := range q.Agents {
		if detached(a) || m.isShipped(a.PaneID) {
			continue
		}
		if a.LastChange.After(b.activity) {
			b.activity = a.LastChange
		}
		if a.StateSince.After(b.activity) {
			b.activity = a.StateSince
		}
		switch m.roleOf(a) {
		case agent.Orchestrator:
			orch = &a
		case agent.Worker:
			name := cmp.Or(a.Label, a.WindowName, a.Title)
			if a.Report != nil && a.Report.Task != "" {
				name = a.Report.Task
			}
			open = append(open, agent.Line(name))
			col := m.colOf(a)
			if col == agent.ColNeedsYou || col == agent.ColReady {
				b.needs = true
				if b.target == nil || m.colOf(*b.target) == agent.ColReady && col == agent.ColNeedsYou {
					b.target = &a
				}
			}
		}
	}
	if b.target == nil {
		b.target = orch
	}
	heading := agent.Line(q.Session)
	if b.needs {
		heading += "  NEEDS YOU"
	}
	if len(p.Milestones) > 0 {
		heading += fmt.Sprintf("  %d of %d", done, len(p.Milestones))
	}
	if b.activity.IsZero() {
		heading += "  activity unknown"
	} else {
		heading += "  quiet " + age(now, b.activity)
	}
	if !p.Updated.IsZero() {
		heading += "  notes " + age(now, p.Updated) + " ago"
	}
	if p.Suggested {
		heading += "  suggested"
	}
	goal := "goal not set"
	if p.Goal != "" {
		goal = "Goal: " + agent.Line(p.Goal)
	}
	b.lines = []string{heading, goal}
	if !last.At.IsZero() {
		b.lines = append(b.lines, "Last: "+last.What+" ("+age(now, last.At)+" ago)")
	}
	if len(p.Milestones) == 0 {
		if len(recent) > 0 {
			b.lines = append(b.lines, "Finished (14d): "+strings.Join(recent, ", "))
		}
		b.lines = append(b.lines, "Open: "+cmp.Or(strings.Join(open, ", "), "none"))
	}
	next := agent.Line(p.Next)
	wait := agent.Line(p.Waiting)
	if b.needs {
		wait = "me"
	}
	if wait != "" {
		next = cmp.Or(next, "—") + "  · waiting on " + wait
	}
	if next != "" {
		b.lines = append(b.lines, "Next: "+next)
	}
	return b
}

func (m *Model) loadProgress() {
	qs := slices.Concat(m.projects, m.free, m.withoutTerminal)
	qs = slices.DeleteFunc(qs, func(q agent.Project) bool {
		return len(q.Agents) > 0 && !slices.ContainsFunc(q.Agents, func(a agent.Agent) bool { return !detached(a) })
	})
	path := scorecardPath(m.cfg)
	notes, _ := tmux.ProgressNotes(filepath.Dir(path), m.cfg.StateDir, qs, nil)
	rows := agent.AcceptedWork(path)
	m.fillProgress(qs, notes, rows, time.Now())
}

func (m *Model) fillProgress(qs []agent.Project, notes map[string]agent.Progress, rows map[string][]agent.Finish, now time.Time) {
	v := m.progress
	v.blocks = nil
	for _, q := range qs {
		v.blocks = append(v.blocks, m.projectBlock(q, notes[q.SessionKey], rows[q.Session], now))
	}
	slices.SortStableFunc(v.blocks, func(a, b block) int {
		if a.needs != b.needs {
			if a.needs {
				return -1
			}
			return 1
		}
		return b.activity.Compare(a.activity)
	})
	if len(v.blocks) > 0 && v.index() < 0 {
		v.selected = v.blocks[0].project.SessionKey
		v.offset = 0
	}
}

func (v *progressView) index() int {
	return slices.IndexFunc(v.blocks, func(b block) bool { return b.project.SessionKey == v.selected })
}

func (b block) wrapped(w int) []string {
	var lines []string
	for _, line := range b.lines {
		lines = append(lines, strings.Split(ansi.Hardwrap(line, max(1, w-3), false), "\n")...)
	}
	return lines
}

func (m Model) progressKey(k string) (tea.Model, tea.Cmd) {
	v := m.progress
	i := v.index()
	switch k {
	case "esc", "p":
		m.progress = nil
	case "q":
		return m.quitOrWait(tea.Quit)
	case "r":
		return m, m.nextRefresh()
	case "enter":
		if i >= 0 {
			b := v.blocks[i]
			if b.target != nil {
				return m.quitOrWait(m.jumpAgent(*b.target))
			}
			return m.quitOrWait(jumpSession(b.project))
		}
	case "down", "j", "up", "k":
		if i < 0 {
			break
		}
		dir := 1
		if k == "up" || k == "k" {
			dir = -1
		}
		limit := max(0, len(v.blocks[i].wrapped(m.w))-max(1, m.h-2))
		if off := v.offset + dir; off >= 0 && off <= limit {
			v.offset = off
		} else if n := i + dir; n >= 0 && n < len(v.blocks) {
			v.selected = v.blocks[n].project.SessionKey
			v.offset = 0
		}
	}
	return m, nil
}

func (m Model) progressScreen() string {
	v := m.progress
	width, height := max(1, m.w), max(1, m.h-2)
	var lines []string
	start := 0
	for i, b := range v.blocks {
		selected := b.project.SessionKey == v.selected
		wrapped := b.wrapped(width)
		if selected {
			end := len(lines) + len(wrapped)
			start = max(0, end-height)
			if len(wrapped) > height {
				start = len(lines) + min(v.offset, len(wrapped)-height)
			}
		}
		for j, s := range wrapped {
			prefix := "  "
			if selected {
				prefix = "│ "
			}
			if j == 0 {
				if selected {
					prefix = "▸ "
					s = selRow.Render(s)
				} else {
					s = titleStyle.Render(s)
				}
			}
			lines = append(lines, prefix+s)
		}
		if i < len(v.blocks)-1 {
			lines = append(lines, "")
		}
	}
	if len(lines) == 0 {
		lines = []string{"  No open sessions"}
	}
	header := fmt.Sprintf("  PROJECTS   %d/%d", v.index()+1, len(v.blocks))
	footer := "  ↑/↓ j/k scroll   Enter jump   p/Esc back   r refresh   q quit"
	if m.saveErr != nil {
		footer = agent.Line(m.saveErr.Error())
	}
	return titleStyle.Render(ansi.Truncate(header, width, "")) + "\n" + strings.Join(lines[start:min(len(lines), start+height)], "\n") + "\n" + footerStyle.Render(ansi.Truncate(footer, width, ""))
}
