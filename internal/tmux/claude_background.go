package tmux

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// placeClaudeBackgrounds matches background jobs to the panes attached to
// them. The rest are detached: they belong to no session (Claude doesn't say
// which one started them), so they have no Session and show on their own row.
func placeClaudeBackgrounds(jobs []claudeBackground, panes []pane, clients map[string]string) (map[string]claudeBackground, []agent.Agent) {
	attached := map[string]claudeBackground{}
	var detached []agent.Agent
	for _, job := range jobs {
		if job.Kind != "background" || job.SessionID == "" {
			continue
		}
		found := false
		for _, p := range panes {
			if id := clients[p.id]; id != "" && (id == job.ID || id == job.SessionID) {
				attached[p.id] = job
				found = true
			}
		}
		if !found {
			a := agent.Agent{Kind: agent.KindClaude, Path: job.CWD}
			job.apply(&a)
			detached = append(detached, a)
		}
	}
	return attached, detached
}

func (job claudeBackground) apply(a *agent.Agent) {
	a.Background = true
	a.JobID = job.ID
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

// OpenClaudeBackground attaches to a detached job from a new window of the
// session the dashboard was opened from.
func OpenClaudeBackground(a agent.Agent) (string, error) {
	if len(a.JobID) != 8 {
		return "", fmt.Errorf("missing or invalid Claude background job ID")
	}
	if _, err := hex.DecodeString(a.JobID); err != nil {
		return "", fmt.Errorf("invalid Claude background job ID")
	}
	key := cmp.Or(a.SessionKey, a.Session)
	if key == "" {
		k, _, err := mux.sessionOf(mux.current())
		if err != nil {
			return "", fmt.Errorf("no session to open it in: %w", err)
		}
		key = k
	}
	paneID, err := mux.newWindow(key, "claude-bg", a.Path, "claude", "attach", a.JobID)
	if err != nil {
		return "", err
	}
	return paneID, mux.focus(key, paneID)
}
