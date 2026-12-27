package ui

import (
	"cmp"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

const quietAfter = 7 * 24 * time.Hour

type progressGroup int

const (
	groupNeedsYou progressGroup = iota
	groupMoving
	groupWaitingOnOthers
	groupQuiet
)

func (g progressGroup) title() string {
	switch g {
	case groupNeedsYou:
		return "NEEDS YOU"
	case groupMoving:
		return "MOVING WITHOUT YOU"
	case groupWaitingOnOthers:
		return "WAITING ON OTHERS"
	default:
		return "QUIET"
	}
}

type stepKind int

const (
	stepDone stepKind = iota
	stepCurrent
	stepTodo
)

type stepItem struct {
	kind stepKind
	text string
}

type progressView struct {
	blocks   []block
	selected string
	offset   int
}

type block struct {
	project   agent.Project
	target    *agent.Agent
	group     progressGroup
	activity  time.Time
	name      string
	suggested bool
	goal      string
	steps     []stepItem
	arrow     string
	quietNote string
}

func quietSince(now, at time.Time) string {
	if at.IsZero() {
		return "no recent work"
	}
	day := func(t time.Time) time.Time {
		y, mo, d := t.Date()
		return time.Date(y, mo, d, 0, 0, 0, 0, time.UTC)
	}
	nowL, atL := now.Local(), at.Local()
	days := int(day(nowL).Sub(day(atL)).Hours() / 24)
	switch {
	case days <= 0:
		return "last worked on today"
	case days == 1:
		return "last worked on yesterday"
	case atL.Year() == nowL.Year():
		return "no work since " + atL.Format("2 Jan")
	default:
		return "no work since " + atL.Format("2 Jan 2006")
	}
}

func boardReason(questions, stopped, finished int) string {
	var parts []string
	if questions == 1 {
		parts = append(parts, "An agent has a question")
	} else if questions > 1 {
		parts = append(parts, fmt.Sprintf("%d agents have questions", questions))
	}
	if stopped == 1 {
		parts = append(parts, "An agent stopped before finishing")
	} else if stopped > 1 {
		parts = append(parts, fmt.Sprintf("%d agents stopped before finishing", stopped))
	}
	if finished == 1 {
		parts = append(parts, "1 finished piece to check")
	} else if finished > 1 {
		parts = append(parts, fmt.Sprintf("%d finished pieces to check", finished))
	}
	return strings.Join(parts, ", ")
}

func maxTime(ts ...time.Time) time.Time {
	var best time.Time
	for _, t := range ts {
		if t.After(best) {
			best = t
		}
	}
	return best
}

func (m Model) projectBlock(q agent.Project, p agent.Progress, rows []agent.Finish, now time.Time) block {
	goal := strings.TrimSpace(strings.TrimSuffix(agent.Line(p.Goal), "."))
	b := block{
		project:   q,
		name:      agent.Line(q.Session),
		suggested: p.Suggested,
		goal:      cmp.Or(goal, "no goal yet"),
	}
	for _, r := range rows {
		if r.At.After(b.activity) {
			b.activity = r.At
		}
	}
	seenOpen := false
	for _, ms := range p.Milestones {
		if !ms.Done.IsZero() && ms.Done.After(b.activity) {
			b.activity = ms.Done
		}
		text := agent.Line(ms.Text)
		if text == "" {
			continue
		}
		if !ms.Done.IsZero() {
			b.steps = append(b.steps, stepItem{kind: stepDone, text: text})
		} else if !seenOpen {
			seenOpen = true
			b.steps = append(b.steps, stepItem{kind: stepCurrent, text: text})
		} else {
			b.steps = append(b.steps, stepItem{kind: stepTodo, text: text})
		}
	}

	var orch *agent.Agent
	targetPriority := 0 // 3: asking/blocked, 2: finished/ready, 1: recent unreported worker
	questions, stopped, finished := 0, 0, 0
	working, askingNow := false, false

	for _, a := range q.Agents {
		if detached(a) || m.isShipped(a.PaneID) {
			continue
		}
		role := m.roleOf(a)
		if role == agent.Standing {
			continue
		}
		var repAt time.Time
		if a.Report != nil {
			repAt = a.Report.TS
		}
		aAct := maxTime(a.LastChange, a.StateSince, repAt)
		if aAct.After(b.activity) {
			b.activity = aAct
		}
		aCopy := a
		switch role {
		case agent.Orchestrator:
			orch = &aCopy
			switch a.State {
			case state.Thinking:
				working = true
			case state.Waiting:
				questions++
				askingNow = true
				if targetPriority < 3 {
					b.target, targetPriority = &aCopy, 3
				}
			}
		case agent.Worker:
			switch {
			case a.State == state.Thinking:
				working = true
			case a.State == state.Waiting:
				questions++
				askingNow = true
				if targetPriority < 3 {
					b.target, targetPriority = &aCopy, 3
				}
			case a.Report != nil && a.Report.Status == agent.StatusBlocked:
				questions++
				if targetPriority < 3 {
					b.target, targetPriority = &aCopy, 3
				}
			case a.Report != nil && a.Report.Status == agent.StatusDone:
				finished++
				if targetPriority < 2 {
					b.target, targetPriority = &aCopy, 2
				}
			case a.State == state.Done:
				finished++
				if targetPriority < 2 {
					b.target, targetPriority = &aCopy, 2
				}
			case a.Report != nil && a.Report.Status == "" && (aAct.IsZero() || now.Sub(aAct) < quietAfter):
				stopped++
				if targetPriority < 1 {
					b.target, targetPriority = &aCopy, 1
				}
			}
		}
	}
	if b.target == nil {
		b.target = orch
	}

	waitingMe := p.Waiting == "me"
	boardNeeds := questions > 0 || stopped > 0 || finished > 0
	waitingOther := strings.HasPrefix(p.Waiting, "other:")
	touched := maxTime(b.activity, p.Updated)
	stale := !touched.IsZero() && now.Sub(touched) >= quietAfter

	switch {
	case askingNow:
		b.group = groupNeedsYou
	case working:
		if !stale && (waitingMe || boardNeeds) {
			b.group = groupNeedsYou
		} else {
			b.group = groupMoving
		}
	case stale:
		b.group = groupQuiet
	case waitingMe || boardNeeds:
		b.group = groupNeedsYou
	case waitingOther:
		b.group = groupWaitingOnOthers
	default:
		b.group = groupQuiet
	}

	next := agent.Line(p.Next)
	switch b.group {
	case groupNeedsYou:
		if waitingMe && !stale {
			if next != "" {
				b.arrow = next
			} else if boardNeeds {
				b.arrow = boardReason(questions, stopped, finished)
			} else {
				b.arrow = "Waiting on you"
			}
		} else {
			b.arrow = boardReason(questions, stopped, finished)
		}
	case groupQuiet:
		b.quietNote = quietSince(now, b.activity)
	default:
		b.arrow = next
	}
	return b
}

func (m *Model) loadProgress() {
	qs := slices.Concat(m.projects, m.free, m.withoutTerminal)
	qs = slices.DeleteFunc(qs, func(q agent.Project) bool {
		return len(q.Agents) > 0 && !slices.ContainsFunc(q.Agents, func(a agent.Agent) bool { return !detached(a) })
	})
	path := scorecardPath(m.cfg)
	notes, _ := tmux.ProgressNotes(filepath.Dir(path), qs, nil, time.Time{})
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
		if c := cmp.Compare(a.group, b.group); c != 0 {
			return c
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

func (m Model) progressWidth() int { return cmp.Or(m.w, 80) }

func (m Model) progressHeight() int {
	if m.h == 0 {
		return math.MaxInt32
	}
	return max(1, m.h-4)
}

func (v *progressView) nameWidth(width int) int {
	w := 14
	for _, b := range v.blocks {
		nw := ansi.StringWidth(b.plainName())
		if nw+2 > w {
			w = nw + 2
		}
	}
	capW := max(12, min(24, width/3))
	return min(w, capW)
}

func (b block) plainName() string {
	if b.suggested {
		return b.name + "*"
	}
	return b.name
}

func wrapPlain(s string, w int) []string {
	if w < 1 {
		w = 1
	}
	if ansi.StringWidth(s) <= w {
		return []string{s}
	}
	var out []string
	var cur strings.Builder
	curW := 0
	for _, word := range strings.Fields(s) {
		ww := ansi.StringWidth(word)
		if curW > 0 && curW+1+ww <= w {
			cur.WriteByte(' ')
			cur.WriteString(word)
			curW += 1 + ww
			continue
		}
		if curW > 0 {
			out = append(out, cur.String())
			cur.Reset()
			curW = 0
		}
		if ww <= w {
			cur.WriteString(word)
			curW = ww
			continue
		}
		out = append(out, strings.Split(ansi.Hardwrap(word, w, false), "\n")...)
	}
	if curW > 0 {
		out = append(out, cur.String())
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func (b block) renderLines(width, nameW int, selected bool) []string {
	cw := max(1, width-2)
	var lines []string

	pName := b.plainName()
	nw := ansi.StringWidth(pName)
	gap := max(2, nameW-nw)

	descPlain := b.goal
	descStyled := b.goal
	if b.goal == "no goal yet" {
		descStyled = dimStyle.Render(b.goal)
	}
	if b.group == groupQuiet {
		descPlain += ", " + b.quietNote
		descStyled += dimStyle.Render(", " + b.quietNote)
	}

	styledName := titleStyle.Render(b.name)
	if b.suggested {
		styledName += dimStyle.Render("*")
	}

	if nw+gap+ansi.StringWidth(descPlain) <= cw {
		if selected {
			lines = append(lines, selRow.Render(pName+strings.Repeat(" ", gap)+descPlain))
		} else {
			lines = append(lines, styledName+strings.Repeat(" ", gap)+descStyled)
		}
	} else if nw+gap <= cw-20 {
		avail := cw - (nw + gap)
		descLines := wrapPlain(descPlain, avail)
		pad := strings.Repeat(" ", nw+gap)
		for i, dl := range descLines {
			if i == 0 {
				if selected {
					lines = append(lines, selRow.Render(pName+strings.Repeat(" ", gap)+dl))
				} else {
					lines = append(lines, styledName+strings.Repeat(" ", gap)+dl)
				}
			} else {
				lines = append(lines, pad+dl)
			}
		}
	} else {
		nameLines := wrapPlain(pName, cw)
		for _, nl := range nameLines {
			if selected {
				lines = append(lines, selRow.Render(nl))
			} else {
				lines = append(lines, titleStyle.Render(nl))
			}
		}
		for _, dl := range wrapPlain(descPlain, cw) {
			if b.group == groupQuiet {
				lines = append(lines, dimStyle.Render(dl))
			} else {
				lines = append(lines, dl)
			}
		}
	}

	if b.group == groupQuiet {
		return lines
	}

	if len(b.steps) > 0 {
		lines = append(lines, renderSteps(b.steps, cw)...)
	}

	if b.arrow != "" {
		arrowPrefix := "→ "
		styledArrow := arrowPrefix
		if b.group == groupNeedsYou {
			styledArrow = waitingStyle.Render("→") + " "
		}
		arrowLines := wrapPlain(b.arrow, max(1, cw-2))
		for i, al := range arrowLines {
			if i == 0 {
				lines = append(lines, styledArrow+al)
			} else {
				lines = append(lines, "  "+al)
			}
		}
	}

	return lines
}

func renderSteps(steps []stepItem, cw int) []string {
	var lines []string
	var cur strings.Builder
	curW := 0
	flush := func() {
		if curW > 0 {
			lines = append(lines, cur.String())
			cur.Reset()
			curW = 0
		}
	}
	for _, st := range steps {
		var sym string
		var style = dimStyle
		switch st.kind {
		case stepDone:
			sym = "✓ "
			style = dimStyle
		case stepCurrent:
			sym = "● "
			style = titleStyle
		case stepTodo:
			sym = "○ "
			style = dimStyle
		}
		plain := sym + st.text
		sw := ansi.StringWidth(plain)
		if curW > 0 && curW+3+sw <= cw {
			cur.WriteString("   ")
			cur.WriteString(style.Render(plain))
			curW += 3 + sw
			continue
		}
		flush()
		if sw <= cw {
			cur.WriteString(style.Render(plain))
			curW = sw
			continue
		}
		for _, part := range wrapPlain(plain, cw) {
			lines = append(lines, style.Render(part))
		}
	}
	flush()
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
		w := m.progressWidth()
		limit := max(0, len(v.blocks[i].renderLines(w, v.nameWidth(w), true))-m.progressHeight())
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
	width, height := m.progressWidth(), m.progressHeight()
	nameW := v.nameWidth(width)

	var lines []string
	start := 0
	for i, b := range v.blocks {
		isFirstInGroup := i == 0 || b.group != v.blocks[i-1].group
		groupHeaderStart := len(lines)
		if isFirstInGroup {
			if i > 0 {
				lines = append(lines, "")
				groupHeaderStart = len(lines)
			}
			heading := b.group.title()
			switch b.group {
			case groupNeedsYou:
				heading = waitingStyle.Render(heading)
			case groupQuiet:
				heading = dimStyle.Render(heading)
			default:
				heading = laneLabel.Render(heading)
			}
			lines = append(lines, heading)
		}

		selected := b.project.SessionKey == v.selected
		blockStart := len(lines)
		rendered := b.renderLines(width, nameW, selected)
		for j, s := range rendered {
			prefix := "  "
			if selected {
				if j == 0 {
					prefix = "▸ "
				} else {
					prefix = "│ "
				}
			}
			lines = append(lines, prefix+s)
		}

		if selected {
			top := blockStart
			if isFirstInGroup {
				top = groupHeaderStart
			}
			end := len(lines)
			if end-top <= height {
				start = max(0, end-height)
			} else {
				start = blockStart + min(v.offset, len(rendered)-height)
			}
		}

		if i < len(v.blocks)-1 && v.blocks[i+1].group == b.group && b.group != groupQuiet {
			lines = append(lines, "")
		}
	}

	if len(lines) == 0 {
		lines = []string{"  No open sessions"}
	}

	visible := lines[start:min(len(lines), start+min(height, len(lines)))]
	header := titleStyle.Render(ansi.Truncate("WHERE THINGS STAND", width, ""))
	footer := "↑/↓ j/k scroll   Enter jump   p/Esc back   r refresh   q quit"
	if m.saveErr != nil {
		footer = agent.Line(m.saveErr.Error())
	}
	footer = footerStyle.Render(ansi.Truncate(footer, width, ""))
	return header + "\n\n" + strings.Join(visible, "\n") + "\n\n" + footer
}
