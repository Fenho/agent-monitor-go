// Package agent defines the domain types: agents (one per feature/fix) grouped
// into projects (one per tmux session), each agent sitting in a work stage.
package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/state"
)

// Stage is where an agent's feature is in its workflow (a board column).
type Stage int

const (
	Executing Stage = iota // zero value: new agents start here
	Planning
	Reviewing
	Standing // always-on agent (e.g. a trainer): its own row, never advances
)

// Stages is the left-to-right column order.
var Stages = []Stage{Planning, Executing, Reviewing}

func (s Stage) String() string {
	switch s {
	case Planning:
		return "PLANNING"
	case Reviewing:
		return "REVIEWING"
	case Standing:
		return "STANDING"
	}
	return "EXECUTING"
}

// Col is the stage's column index in Stages.
func (s Stage) Col() int {
	switch s {
	case Planning:
		return 0
	case Reviewing:
		return 2
	}
	return 1
}

// Step moves the stage d columns, clamped to the board.
func (s Stage) Step(d int) Stage {
	return Stages[max(0, min(len(Stages)-1, s.Col()+d))]
}

// Kind identifies which CLI backs an agent.
type Kind string

const (
	KindClaude      Kind = "claude"
	KindAntigravity Kind = "antigravity"
	KindGemini      Kind = "gemini"
)

// Badge returns a subtle marker for non-Claude agents (empty for Claude/unset).
func (k Kind) Badge() string {
	switch k {
	case KindAntigravity, KindGemini:
		return "•"
	default:
		return ""
	}
}

// Agent is a single AI coding agent running in a tmux pane.
type Agent struct {
	Kind        Kind   // which CLI backs this agent (claude, antigravity, gemini)
	PaneID      string // tmux pane id, e.g. "%12"
	SessionID   string // agent conversation/session id, may be empty
	Session     string // tmux session name
	WindowIndex string
	WindowName  string
	PaneIndex   string
	Label       string // window name, plus ".<pane index>" when the window has several agents
	Path        string // pane current path
	Branch      string // git branch at Path, if any
	PID         string
	PlanMode    bool   // agent is in plan mode: shown as Planning regardless of the saved stage
	Title       string // conversation title, e.g. "Fix tooltip"
	AgentPID    string // the agent process, for its start time

	State      state.State
	StateSince time.Time
}

// Project is all agents in one tmux session: one board row.
type Project struct {
	Session string
	Agents  []Agent
}

// Stages persist as "<pane id>=<STAGE>" lines. Only manual moves are stored;
// a missing entry means Executing.
// ponytail: keyed by pane id, which tmux reuses after a server restart; key by
// Claude session id once hooks exist.

// LoadStages reads the saved stages; a missing file is an empty map.
func LoadStages(path string) map[string]Stage {
	m := map[string]Stage{}
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if s, ok := parseStage(v); ok {
			m[k] = s
		}
	}
	return m
}

func parseStage(v string) (Stage, bool) {
	for _, s := range append(Stages, Standing) {
		if s.String() == v {
			return s, true
		}
	}
	return 0, false
}

// The stage journal records every stage change as "<unix> <pane id> <STAGE>"
// lines, so a shipped task's time per stage can be computed.
// ponytail: plan mode is only seen while the dashboard is open, so it isn't
// journaled; its time counts toward the saved stage. Lines of panes that die
// without shipping are never pruned; the file grows a line per move.

// LogStage appends a stage change to the journal.
func LogStage(path, pane string, s Stage, t time.Time) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "%d %s %s\n", t.Unix(), pane, s); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

type event struct {
	t time.Time
	s Stage
}

// events is a pane's journal entries, oldest first.
func events(path, pane string) []event {
	var es []event
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[1] != pane {
			continue
		}
		sec, err := strconv.ParseInt(f[0], 10, 64)
		if s, ok := parseStage(f[2]); err == nil && ok {
			es = append(es, event{time.Unix(sec, 0), s})
		}
	}
	slices.SortStableFunc(es, func(a, b event) int { return a.t.Compare(b.t) })
	return es
}

// Started is when a pane's task began: its agent's process start, or its
// first journal entry if older (an agent resumed after a crash keeps the time
// it had logged before).
func Started(path, pane string, procStart time.Time) time.Time {
	if es := events(path, pane); len(es) > 0 && es[0].t.Before(procStart) {
		return es[0].t
	}
	return procStart
}

// StageTimes is how long a pane spent in each stage between when it started
// (see Started; in EXECUTING) and end.
// ponytail: trusts every journal line for the pane id. Restore re-keys the
// journal to the new pane ids and drops the rest; a tmux restart without
// restore could leave an old agent's lines on a reused id.
func StageTimes(path, pane string, procStart, end time.Time) map[Stage]time.Duration {
	d := map[Stage]time.Duration{}
	cur, at := Executing, Started(path, pane, procStart)
	for _, e := range events(path, pane) {
		d[cur] += e.t.Sub(at)
		cur, at = e.s, e.t
	}
	d[cur] += end.Sub(at)
	return d
}

// RemapPanes re-keys the stages file and the journal after tmux handed out new
// pane ids (old -> new). Entries of panes not in ids are dropped: their ids
// may now belong to unrelated panes.
func RemapPanes(stagesPath, journalPath string, ids map[string]string) error {
	stages := LoadStages(stagesPath)
	var b strings.Builder
	for old, s := range stages {
		if nu, ok := ids[old]; ok && s != Executing {
			b.WriteString(nu + "=" + s.String() + "\n")
		}
	}
	if err := writeFile(stagesPath, b.String()); err != nil {
		return err
	}
	data, _ := os.ReadFile(journalPath)
	b.Reset()
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) == 3 {
			if nu, ok := ids[f[1]]; ok {
				b.WriteString(f[0] + " " + nu + " " + f[2] + "\n")
			}
		}
	}
	return writeFile(journalPath, b.String())
}

// writeFile replaces path atomically, so a crash mid-write can't truncate it.
func writeFile(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(data), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ForgetPane drops a pane's journal lines, so a later agent reusing the pane
// id starts clean.
func ForgetPane(path, pane string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil // no journal: nothing to forget
	}
	var keep []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[1] == pane {
			continue
		}
		keep = append(keep, line)
	}
	out := strings.Join(keep, "\n")
	if out != "" {
		out += "\n"
	}
	return os.WriteFile(path, []byte(out), 0o644)
}

// AppendHistory adds a shipped task as a row of the markdown table at path,
// writing the table header if the file is new.
func AppendHistory(path string, a Agent, shipped time.Time, times map[Stage]time.Duration) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	if _, err := os.Stat(path); os.IsNotExist(err) {
		b.WriteString("# Agent history\n\n")
		b.WriteString("| Shipped | Session | Task | Branch | Planning | Executing | Reviewing | Total |\n")
		b.WriteString("|---|---|---|---|---|---|---|---|\n")
	}
	var total time.Duration
	for _, s := range Stages {
		total += times[s]
	}
	cell := func(s string) string { return strings.ReplaceAll(s, "|", "\\|") }
	fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s |\n",
		shipped.Format("2006-01-02 15:04"), cell(a.Session), cell(a.Title), cell(a.Branch),
		Dur(times[Planning]), Dur(times[Executing]), Dur(times[Reviewing]), Dur(total))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Dur formats a duration to the minute: "2h05m", "12m", "0m".
func Dur(d time.Duration) string {
	m := int(d.Round(time.Minute).Minutes())
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

// SaveStages writes the stages for the given live panes, dropping dead ones.
func SaveStages(path string, stages map[string]Stage, live []Project) error {
	var b strings.Builder
	for _, p := range live {
		for _, a := range p.Agents {
			if s, ok := stages[a.PaneID]; ok && s != Executing {
				b.WriteString(a.PaneID + "=" + s.String() + "\n")
			}
		}
	}
	return writeFile(path, b.String())
}
