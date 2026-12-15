// Package state models an agent's terminal state and reads the per-session
// state files written by companion hooks.
//
// The file format is owned by this tool (see SPEC.md §3): plain key=value lines,
// `state=<name>` and `ts=<unix seconds>`. The hook and this package are the only
// reader/writers.
package state

import (
	"fmt"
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

// Name is the lowercase state name stored in state files.
func (s State) Name() string {
	switch s {
	case Thinking:
		return "thinking"
	case Waiting:
		return "waiting"
	case Done:
		return "done"
	case Idle:
		return "idle"
	default:
		return "unknown"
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

// ReadNewest returns the freshest known state among the given keys.
func ReadNewest(stateDir string, keys ...string) (State, time.Time) {
	bestSt := Unknown
	var bestTS time.Time
	for _, k := range keys {
		if k == "" {
			continue
		}
		st, ts := Read(stateDir, k)
		if st == Unknown {
			continue
		}
		if bestSt == Unknown || ts.After(bestTS) {
			bestSt, bestTS = st, ts
		}
	}
	return bestSt, bestTS
}

// Write atomically writes a state file for key inside stateDir.
func Write(stateDir, key string, s State, at time.Time) error {
	if stateDir == "" || key == "" {
		return nil
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(stateDir, key)
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	body := fmt.Sprintf("state=%s\nts=%d\n", s.Name(), at.Unix())
	if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ClearDone transitions any of the given keys currently in Done to Idle,
// leaving Thinking/Waiting/Idle states untouched.
func ClearDone(stateDir string, keys ...string) error {
	if stateDir == "" {
		return nil
	}
	now := time.Now()
	var firstErr error
	for _, k := range keys {
		if k == "" {
			continue
		}
		if st, _ := Read(stateDir, k); st == Done {
			if err := Write(stateDir, k, Idle, now); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// DoneKeys returns all keys in stateDir currently in the Done state.
func DoneKeys(stateDir string) []string {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return nil
	}
	var keys []string
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		if st, _ := Read(stateDir, e.Name()); st == Done {
			keys = append(keys, e.Name())
		}
	}
	return keys
}

var (
	// working matches Claude Code's live status line, e.g. "✢ Onioning… (42s · ↓ 2.9k tokens)".
	working = regexp.MustCompile(`… \(\d+[smh]`)
	// brailleSpinner matches Antigravity/Gemini CLI active spinner lines, e.g. "⣷  Running command... 8s".
	brailleSpinner = regexp.MustCompile(`(?m)^\s*[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]\s+\S`)
	// waitingChoice matches an active numbered selection cursor (❯/▸/● 1. ...).
	waitingChoice = regexp.MustCompile(`(?m)^\s*(?:❯|▸|●)\s*1\.\s+\S`)
	// waitingHeader matches standalone approval prompt headers anchored to line start.
	waitingHeader = regexp.MustCompile(`(?mi)^\s*(?:allow execution of:|apply this change\?|waiting for approval)`)
)

// waitingFooterHints only match in the bottom 2 lines of the pane (modal footer),
// so prose mentioning these phrases earlier in scrollback won't false-positive.
var waitingFooterHints = []string{
	"enter to select",
	"enter to confirm",
	"enter to submit",
	"↑/↓ to navigate",
	"↑↓ to navigate",
	"space to toggle",
	"space to select",
}

// FromPane classifies an agent from the tail of its tmux pane (SPEC §3
// pane-scan fallback). Used when no hook state is available.
// ponytail: string matching on CLI UI text (Claude Code, Antigravity, Gemini);
// update if their wording changes.
func FromPane(tail string) State {
	lines := strings.Split(strings.TrimRight(tail, "\n "), "\n")
	bottom := strings.Join(lines[max(0, len(lines)-10):], "\n")
	footer := strings.ToLower(strings.Join(lines[max(0, len(lines)-3):], "\n"))
	modalFooter := strings.ToLower(strings.Join(lines[max(0, len(lines)-2):], "\n"))

	switch {
	case working.MatchString(tail) || brailleSpinner.MatchString(bottom):
		return Thinking
	case hasWaitingPrompt(bottom, modalFooter):
		return Waiting
	case strings.Contains(footer, "esc to cancel") || strings.Contains(footer, "esc to interrupt"):
		return Thinking
	default:
		return Idle
	}
}

// FromCodexPane recognizes the Codex turn timer and approval dialog.
func FromCodexPane(tail string) State {
	lines := strings.Split(strings.TrimRight(tail, "\n "), "\n")
	bottom := strings.Join(lines[max(0, len(lines)-20):], "\n")
	if strings.Contains(bottom, "Would you like to run the following command?") ||
		strings.Contains(bottom, "Would you like to make the following edits?") {
		return Waiting
	}
	if strings.Contains(bottom, "esc to interrupt") {
		return Thinking
	}
	return FromPane(tail)
}

func hasWaitingPrompt(bottom, modalFooter string) bool {
	if waitingChoice.MatchString(bottom) || waitingHeader.MatchString(bottom) {
		return true
	}
	for _, hint := range waitingFooterHints {
		if strings.Contains(modalFooter, hint) {
			return true
		}
	}
	return false
}
