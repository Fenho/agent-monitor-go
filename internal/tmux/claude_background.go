package tmux

import (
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
		project := ""
		ambiguous := false
		for _, p := range panes {
			if id := clients[p.id]; id == job.ID || id == job.SessionID {
				attached[p.id] = job
				found = true
			}
			if job.CWD != "" && p.path == job.CWD {
				ambiguous = ambiguous || (project != "" && project != p.session)
				project = p.session
			}
		}
		if !found && project != "" && !ambiguous {
			a := agent.Agent{Kind: agent.KindClaude, Session: project, Path: job.CWD}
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

// OpenClaudeBackground attaches to a detached job from a new tmux window.
func OpenClaudeBackground(a agent.Agent) (string, error) {
	paneID, err := tmuxOut("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "="+a.Session+":",
		"-n", "claude-bg", "-c", a.Path, "claude", "attach", "--", a.SessionID)
	if err != nil {
		return "", err
	}
	return paneID, Jump(paneID)
}
