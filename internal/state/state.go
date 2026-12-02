// Package state models an agent's terminal state and reads the per-session
// state files written by the companion Claude Code hook.
//
// The file format is owned by this tool (see SPEC.md §3): plain key=value lines,
// `state=<name>` and `ts=<unix seconds>`. The hook and this package are the only
// reader/writers.
package state

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// State is an agent's current terminal state.
type State int

const (
	Unknown State = iota
	Idle
	Thinking
	Waiting
	Done
)

// braille spinner frames for the THINKING animation.
var spinnerFrames = []rune{'⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'}

// Icon returns the glyph for the state. For THINKING, frame selects the spinner
// cell so callers can animate it across refreshes.
func (s State) Icon(frame int) string {
	switch s {
	case Thinking:
		return string(spinnerFrames[((frame%len(spinnerFrames))+len(spinnerFrames))%len(spinnerFrames)])
	case Waiting:
		return "◆"
	case Done:
		return "✓"
	case Idle:
		return "○"
	default:
		return "?"
	}
}

// Label is the uppercase name shown on a card.
func (s State) Label() string {
	switch s {
	case Thinking:
		return "THINKING"
	case Waiting:
		return "WAITING"
	case Done:
		return "DONE"
	case Idle:
		return "IDLE"
	default:
		return "UNKNOWN"
	}
}

func parse(name string) State {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "thinking":
		return Thinking
	case "waiting":
		return Waiting
	case "done":
		return Done
	case "idle":
		return Idle
	default:
		return Unknown
	}
}

// Read returns the state and last-updated time for a session id. A missing or
// unreadable file is reported as Unknown with a zero time (not an error — agents
// without hooks installed are normal and fall back to the pane scan).
func Read(stateDir, sessionID string) (State, time.Time) {
	if sessionID == "" {
		return Unknown, time.Time{}
	}
	data, err := os.ReadFile(filepath.Join(stateDir, sessionID))
	if err != nil {
		return Unknown, time.Time{}
	}
	st := Unknown
	var ts time.Time
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "state":
			st = parse(v)
		case "ts":
			if sec, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				ts = time.Unix(sec, 0)
			}
		}
	}
	return st, ts
}

// working matches the live status line, e.g. "✢ Onioning… (42s · ↓ 2.9k tokens)".
var working = regexp.MustCompile(`… \(\d+[smh]`)

// FromPane classifies an agent from the tail of its tmux pane (SPEC §3
// pane-scan fallback). Used when no hook state is available.
// ponytail: string matching on Claude Code's UI text; update if its wording changes.
func FromPane(tail string) State {
	lines := strings.Split(strings.TrimRight(tail, "\n "), "\n")
	bottom := strings.Join(lines[max(0, len(lines)-10):], "\n") // permission prompts sit at the bottom
	switch {
	case working.MatchString(tail):
		return Thinking
	case strings.Contains(bottom, "❯ 1. Yes"):
		return Waiting
	default:
		return Idle
	}
}
