// Package agent defines the domain types — agents grouped into quests (tmux
// sessions) that live in swim lanes within a mode (Main / Review).
package agent

import (
	"strings"

	"github.com/Fenho/agent-monitor-go/internal/state"
)

// Mode partitions sessions: a session whose name contains "reviewing" is in
// Review mode, everything else is Main (SPEC.md §2, §4).
type Mode int

const (
	Main Mode = iota
	Review
)

// ModeOf classifies a session by name.
func ModeOf(session string) Mode {
	if strings.Contains(strings.ToLower(session), "reviewing") {
		return Review
	}
	return Main
}

// Lane is a swim lane. The set and labels depend on the mode.
type Lane int

const (
	Working     Lane = iota // Main: WORKING / Review: AI REVIEWING
	MidReview               // Main: MY REVIEW / Review: HUMAN CHECK
	FinalReview             // Main: PR REVIEW / Review: WAITING FOR CHANGES
	Blocked                 // Main only
)

// MainLanes is the left-to-right order of lanes shown in Main mode.
var MainLanes = []Lane{Working, MidReview, FinalReview}

// ReviewLanes is the left-to-right order of lanes shown in Review mode.
var ReviewLanes = []Lane{Working, MidReview, FinalReview}

// Label returns the lane's display name for a mode.
func (l Lane) Label(m Mode) string {
	if m == Review {
		switch l {
		case Working:
			return "AI REVIEWING"
		case MidReview:
			return "HUMAN CHECK"
		case FinalReview:
			return "WAITING FOR CHANGES"
		}
	}
	switch l {
	case Working:
		return "WORKING"
	case MidReview:
		return "MY REVIEW"
	case FinalReview:
		return "PR REVIEW"
	case Blocked:
		return "BLOCKED"
	}
	return "?"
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

	State state.State
}

// Quest is all agents in one tmux session; they advance through lanes together.
type Quest struct {
	Session string
	Mode    Mode
	Lane    Lane
	Agents  []Agent
}
