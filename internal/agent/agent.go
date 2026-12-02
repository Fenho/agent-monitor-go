// Package agent defines the domain types: agents (one per feature/fix) grouped
// into projects (one per tmux session), each agent sitting in a work stage.
package agent

import (
	"os"
	"path/filepath"
	"strings"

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

// Agent is a single Claude Code agent running in a tmux pane.
type Agent struct {
	PaneID      string // tmux pane id, e.g. "%12"
	SessionID   string // Claude session id (state-file key), may be empty
	Session     string // tmux session name
	WindowIndex string
	WindowName  string
	Label       string // window name, plus ".<pane index>" when the window has several agents
	Path        string // pane current path
	Branch      string // git branch at Path, if any
	PID         string
	PlanMode    bool // Claude is in plan mode: shown as Planning regardless of the saved stage

	State state.State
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
		for _, s := range append(Stages, Standing) {
			if s.String() == v {
				m[k] = s
			}
		}
	}
	return m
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
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
