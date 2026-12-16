package tmux

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

type claudeBackground struct {
	ID, SessionID, Kind, CWD, Name, State string
}

func claudeBackgroundSessions() []claudeBackground {
	// Avoid starting the Claude CLI on installations without background jobs.
	if _, err := os.Stat(filepath.Join(claudeDir(), "jobs")); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "claude", "agents", "--json").Output()
	if err != nil {
		return nil
	}
	var sessions []claudeBackground
	if json.Unmarshal(out, &sessions) != nil {
		return nil
	}
	return sessions
}

func claudeAttachment(cmd string) string {
	fields := strings.Fields(cmd)
	if len(fields) < 3 {
		return ""
	}
	switch fields[1] {
	case "attach":
		if len(fields) >= 4 && fields[2] == "--" {
			return fields[3]
		}
		return fields[2]
	case "--resume", "-r":
		return fields[2]
	}
	return ""
}

// Match attached clients first. A detached job belongs to a tmux session
// only when its working directory identifies that session unambiguously.
func placeClaudeBackgrounds(jobs []claudeBackground, panes []pane, clients map[string]string) (map[string]claudeBackground, []agent.Agent) {
	attached := map[string]claudeBackground{}
	var detached []agent.Agent
	for _, job := range jobs {
		if job.Kind != "background" || job.ID == "" || job.SessionID == "" {
			continue
		}
		found := false
		var project *pane
		ambiguous := false
		for _, p := range panes {
			if id := clients[p.id]; id == job.ID || id == job.SessionID {
				attached[p.id] = job
				found = true
			}
			if job.CWD != "" && p.path == job.CWD {
				ambiguous = ambiguous || (project != nil && project.sessionKey != p.sessionKey)
				project = &p
			}
		}
		if !found && project != nil && !ambiguous {
			a := agent.Agent{Kind: agent.KindClaude, Session: project.session, SessionKey: project.sessionKey, Path: job.CWD}
			job.apply(&a)
			detached = append(detached, a)
		}
	}
	return attached, detached
}

func (job claudeBackground) apply(a *agent.Agent) {
	a.Background = true
	a.SessionID = job.SessionID
	a.Title = job.Name
	if a.Title == "" {
		a.Title = job.ID
	}
	a.Label = "bg " + a.Title
	switch job.State {
	case "running", "working", "starting":
		a.State = state.Thinking
	case "blocked", "waiting":
		a.State = state.Waiting
	default:
		a.State = state.Idle
	}
}

// OpenClaudeBackground attaches to a detached job from a new window.
func OpenClaudeBackground(a agent.Agent) (string, error) {
	key := cmp.Or(a.SessionKey, a.Session)
	paneID, err := mux.newWindow(key, "claude-bg", a.Path, "claude", "attach", "--", a.SessionID)
	if err != nil {
		return "", err
	}
	return paneID, mux.focus(key, paneID)
}
