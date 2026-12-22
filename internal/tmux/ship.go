package tmux

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// Ship records the verdict before closing the pane. Only the dashboard
// uses the returned record for worktree cleanup.
func Ship(dataDir, scorecard string, a agent.Agent, verdict string) (*agent.Report, error) {
	journal := filepath.Join(dataDir, "stage-events")
	fail := func(what string, err error) (*agent.Report, error) {
		return nil, fmt.Errorf("ship %s: %s: %w", a.Title, what, err)
	}
	rec := agent.ReadReport(agent.ReportsDir(dataDir), strings.TrimPrefix(a.PaneID, "%"))
	start, err := ProcessStart(a.AgentPID)
	if err != nil {
		return fail("agent start time", err)
	}
	now := time.Now()
	if err := agent.AppendScorecard(scorecard, a, verdict, agent.Started(journal, a.PaneID, start), now); err != nil {
		return fail("writing scorecard", err)
	}
	if err := Close(a.PaneID); err != nil {
		return fail("closing pane", err)
	}
	if err := agent.ForgetPane(journal, a.PaneID); err != nil {
		return fail("pruning journal", err)
	}
	if err := agent.RemoveReport(agent.ReportsDir(dataDir), strings.TrimPrefix(a.PaneID, "%")); err != nil {
		return fail("removing report", err)
	}
	return rec, nil
}

var plannerTask = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ClosePlanner accepts only a finished planner with a launched builder in
// the caller's session. A planner never owns a worktree to clean up.
func ClosePlanner(dataDir, stateDir, scorecard, caller, task string) (string, error) {
	if !plannerTask.MatchString(task) || strings.Contains(task, "..") {
		return "", fmt.Errorf("invalid task %q", task)
	}
	if caller == "" || agent.LoadStages(filepath.Join(dataDir, "stages"))[caller] != agent.Orchestrator {
		return "", fmt.Errorf("only the orchestrator can close a planner")
	}
	key, _, err := mux.sessionOf(caller)
	if err != nil {
		return "", err
	}
	name := "plan-" + task
	id, _, err := mux.findWindow(key, name)
	if err != nil || id == "" || id == caller {
		return "", fmt.Errorf("no separate planner window %q in this session", name)
	}
	reports := agent.ReportsDir(dataDir)
	rec := agent.ReadReport(reports, strings.TrimPrefix(id, "%"))
	if rec == nil || rec.Type != "plan" || rec.Task != name || rec.Status != agent.StatusDone || rec.Dir == "" {
		return "", fmt.Errorf("%s needs a done planner record with its directory", name)
	}
	data, err := os.ReadFile(filepath.Join(rec.Dir, "plans", task+".md"))
	if err != nil {
		return "", err
	}
	if !approvedLaunch(string(data), task) {
		return "", fmt.Errorf("plan needs Status: approved and Launched: %s <date>", task)
	}
	builder, _, err := mux.findWindow(key, task)
	if err != nil || builder == "" || builder == id {
		return "", fmt.Errorf("no builder window %q in this session", task)
	}
	if r := agent.ReadReport(reports, strings.TrimPrefix(builder, "%")); r == nil || r.Type == "plan" {
		return "", fmt.Errorf("%s has no builder record", task)
	}
	// A refusal must not clear a visible Done hook.
	projects, _, _, err := scan(mux, stateDir, dataDir, true, nil)
	if err != nil {
		return "", err
	}
	for _, project := range projects {
		for _, a := range project.Agents {
			if a.PaneID != id || a.SessionKey != key || a.WindowName != name {
				continue
			}
			if a.State != state.Idle && a.State != state.Done {
				return "", fmt.Errorf("%s is not idle", name)
			}
			if a.Report == nil || a.Report.Type != "plan" || a.Report.Task != name || a.Report.Status != agent.StatusDone || a.Report.Dir != rec.Dir {
				return "", fmt.Errorf("%s record changed", name)
			}
			if _, err := Ship(dataDir, scorecard, a, agent.Accepted); err != nil {
				return "", fmt.Errorf("%w (do not retry)", err)
			}
			return "closed " + name + " (accepted)", nil
		}
	}
	return "", fmt.Errorf("no running planner agent in %s", name)
}

// Ignore fenced examples and fail closed on conflicting metadata.
func approvedLaunch(plan, task string) bool {
	var fence string
	approved, launched := false, false
	for _, line := range strings.Split(plan, "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "~~~") || strings.HasPrefix(trimmed, "```") {
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
			continue
		}
		if strings.HasPrefix(line, "Status:") {
			if line != "Status: approved" {
				return false
			}
			approved = true
		}
		if strings.HasPrefix(line, "Launched:") {
			date, ok := strings.CutPrefix(line, "Launched: "+task+" ")
			if !ok || strings.TrimSpace(date) == "" {
				return false
			}
			launched = true
		}
	}
	return approved && launched
}
