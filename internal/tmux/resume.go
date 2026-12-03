package tmux

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// Save/Restore bring Claude conversations back after tmux restarts (crash,
// reboot). tmux-resurrect restores sessions, windows and panes; these run as
// its post-save / post-restore hooks and add the part it can't: which Claude
// conversation each pane had, resumed with `claude --resume <id>`.
//
// The resume file has one tab-separated line per agent:
// session, window index, pane index, pane id, Claude session id, cwd, start (unix).

type resumeEntry struct {
	session, window, pane, paneID, claudeSession, cwd string
	start                                             int64
}

// claudeSession is the session file Claude Code keeps for each running process.
type claudeSession struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	StartedAt int64  `json:"startedAt"` // unix ms
}

func claudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".claude")
}

// Save records every running agent's conversation in the resume file. It
// returns how many were saved.
func Save(resumePath, journalPath string) (int, error) {
	projects, _, err := Scan("")
	if err != nil {
		return 0, err
	}
	var b strings.Builder
	n := 0
	for _, p := range projects {
		for _, a := range p.Agents {
			data, err := os.ReadFile(filepath.Join(claudeDir(), "sessions", a.ClaudePID+".json"))
			var cs claudeSession
			if err != nil || json.Unmarshal(data, &cs) != nil || cs.SessionID == "" {
				continue // not a Claude Code version that writes session files
			}
			start := agent.Started(journalPath, a.PaneID, time.UnixMilli(cs.StartedAt)).Unix()
			fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\t%d\n",
				a.Session, a.WindowIndex, a.PaneIndex, a.PaneID, cs.SessionID, cs.Cwd, start)
			n++
		}
	}
	if n == 0 {
		// Right after a crash nothing is running yet: keep the last good save
		// rather than overwrite it with nothing.
		return 0, nil
	}
	tmp := resumePath + ".tmp"
	if err := os.MkdirAll(filepath.Dir(resumePath), 0o755); err != nil {
		return 0, err
	}
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return 0, err
	}
	return n, os.Rename(tmp, resumePath)
}

func loadResume(path string) ([]resumeEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var es []resumeEntry
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 7 {
			continue
		}
		start, _ := strconv.ParseInt(f[6], 10, 64)
		es = append(es, resumeEntry{f[0], f[1], f[2], f[3], f[4], f[5], start})
	}
	return es, nil
}

// Restore resumes each saved conversation in its restored pane, unless that
// pane already runs Claude, and moves stages and stage times to the new pane
// ids. It returns how many conversations it resumed.
func Restore(resumePath, stagesPath, journalPath string) (int, error) {
	entries, err := loadResume(resumePath)
	if err != nil {
		return 0, err
	}
	panes, err := listPanes()
	if err != nil {
		return 0, err
	}
	procs := snapshotProcs()
	byPos := map[string]pane{}
	for _, p := range panes {
		byPos[p.session+"\t"+p.windowIndex+"\t"+p.paneIndex] = p
	}

	ids := map[string]string{}
	resumed := 0
	for _, e := range entries {
		p, ok := byPos[e.session+"\t"+e.window+"\t"+e.pane]
		if !ok {
			continue // that pane wasn't restored
		}
		ids[e.paneID] = p.id
		if procs.claudePID(p.pid) != "" {
			continue // already running (restore ran twice, or tmux never died)
		}
		cmd := "cd " + shellQuote(e.cwd) + " && claude --resume " + shellQuote(e.claudeSession)
		if err := exec.Command("tmux", "send-keys", "-t", p.id, cmd, "Enter").Run(); err != nil {
			return resumed, fmt.Errorf("resuming in %s: %w", p.id, err)
		}
		resumed++
	}
	if err := agent.RemapPanes(stagesPath, journalPath, ids); err != nil {
		return resumed, err
	}
	for _, e := range entries {
		if nu, ok := ids[e.paneID]; ok && e.start > 0 {
			// keep the task's original start (StageTimes uses the oldest entry)
			if err := agent.LogStage(journalPath, nu, agent.Executing, time.Unix(e.start, 0)); err != nil {
				return resumed, err
			}
		}
	}
	return resumed, nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
