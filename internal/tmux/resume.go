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

// Save/Restore bring agent conversations back after tmux restarts (crash,
// reboot). tmux-resurrect restores sessions, windows and panes; these run as
// its post-save / post-restore hooks and add the part it can't: which
// conversation each pane had, resumed with `claude --resume`, `agy --resume`,
// `gemini --resume`, or `codex resume`.
//
// The resume file has one tab-separated line per agent:
// session, window index, pane index, pane id, session id, cwd, start (unix), kind.
// Legacy 7-column lines without kind default to Claude.

type resumeEntry struct {
	session, window, pane, paneID, agentSession, cwd string
	start                                            int64
	kind                                             agent.Kind
}

// claudeSession is the session file Claude Code keeps for each running process.
type claudeSession struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	StartedAt int64  `json:"startedAt"` // unix ms
	// JobID names a background session; ParkedJobID is the one a pane switched to.
	JobID       string `json:"jobId"`
	ParkedJobID string `json:"parkedJobId"`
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
	projects, _, _, err := Scan("", "")
	if err != nil {
		return 0, err
	}
	var b strings.Builder
	n := 0
	for _, p := range projects {
		for _, a := range p.Agents {
			if a.PaneID == "" {
				continue
			}
			kind := a.Kind
			if kind == "" {
				kind = agent.KindClaude
			}
			var sid, cwd string
			var procStart time.Time

			switch kind {
			case agent.KindClaude:
				if a.Background {
					sid, cwd = a.SessionID, a.Path
					procStart, _ = ProcessStart(a.AgentPID)
					if procStart.IsZero() {
						procStart = time.Now()
					}
					break
				}
				data, err := os.ReadFile(filepath.Join(claudeDir(), "sessions", a.AgentPID+".json"))
				var cs claudeSession
				if err != nil || json.Unmarshal(data, &cs) != nil || cs.SessionID == "" {
					continue // not a Claude Code version that writes session files
				}
				sid, cwd, procStart = cs.SessionID, cs.Cwd, time.UnixMilli(cs.StartedAt)
			case agent.KindAntigravity, agent.KindGemini, agent.KindCodex:
				sid, cwd = a.SessionID, a.Path
				if cwd == "" || (kind == agent.KindCodex && sid == "") {
					continue
				}
				ps, err := ProcessStart(a.AgentPID)
				if err != nil {
					ps = time.Now()
				}
				procStart = ps
			default:
				continue
			}

			start := agent.Started(journalPath, a.PaneID, procStart).Unix()
			fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n",
				a.Session, a.WindowIndex, a.PaneIndex, a.PaneID, sid, cwd, start, kind)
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
		if len(f) < 7 {
			continue
		}
		start, _ := strconv.ParseInt(f[6], 10, 64)
		kind := agent.KindClaude
		if len(f) >= 8 && f[7] != "" {
			kind = agent.Kind(f[7])
		}
		es = append(es, resumeEntry{f[0], f[1], f[2], f[3], f[4], f[5], start, kind})
	}
	return es, nil
}

// Restore resumes each saved conversation in its restored pane, unless that
// pane already runs Claude, and moves roles, the journal and reports to the new pane
// ids. It returns how many conversations it resumed.
func Restore(resumePath, stagesPath, journalPath, reportsDir string) (int, error) {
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
		if pid, _ := procs.agentPID(p.pid); pid != "" {
			continue // already running (restore ran twice, or tmux never died)
		}
		cmd := resumeCommand(e.kind, e.cwd, e.agentSession)
		if cmd == "" {
			continue
		}
		if err := exec.Command("tmux", "send-keys", "-t", p.id, cmd, "Enter").Run(); err != nil {
			return resumed, fmt.Errorf("resuming in %s: %w", p.id, err)
		}
		resumed++
	}
	if err := agent.RemapPanes(stagesPath, journalPath, reportsDir, ids); err != nil {
		return resumed, err
	}
	for _, e := range entries {
		if nu, ok := ids[e.paneID]; ok && e.start > 0 {
			// keep the task's original start (Started uses the oldest entry)
			if err := agent.LogStage(journalPath, nu, agent.Worker, time.Unix(e.start, 0)); err != nil {
				return resumed, err
			}
		}
	}
	return resumed, nil
}

func resumeCommand(kind agent.Kind, cwd, sessionID string) string {
	if kind == agent.KindCodex && sessionID == "" {
		return ""
	}
	return "cd " + shellQuote(cwd) + " && " + resumeLine(kind, sessionID, nil)
}

// resumeLine is the command that resumes conversation sessionID (a fresh
// Codex or Claude when empty), with flags (already quoted) from the agent's own command
// line; see keptFlags.
func resumeLine(kind agent.Kind, sessionID string, flags []string) string {
	f := ""
	if len(flags) > 0 {
		f = strings.Join(flags, " ") + " "
	}
	switch kind {
	case agent.KindAntigravity:
		if sessionID != "" {
			return "agy --remote-control " + f + "--resume " + shellQuote(sessionID)
		}
		return "agy --remote-control " + f + "--continue"
	case agent.KindCodex:
		if sessionID == "" {
			return strings.TrimSpace("codex " + f)
		}
		return "codex resume " + f + "-- " + shellQuote(sessionID)
	case agent.KindGemini:
		if sessionID != "" {
			return "gemini " + f + "--resume " + shellQuote(sessionID)
		}
		return "gemini " + f + "--resume"
	default:
		if sessionID == "" {
			return strings.TrimSpace("claude " + f)
		}
		return "claude " + f + "--resume " + shellQuote(sessionID)
	}
}

// keptFlags are the options a resumed agent keeps from its command line (its
// permission mode, model, effort, settings), each with whether it takes a
// value. dropFlags take a value that goes too (the old conversation, a name).
// Reading stops at the first word that isn't an option: the prompt.
var (
	keptFlags = map[agent.Kind]map[string]bool{
		agent.KindClaude: {"--permission-mode": true, "--model": true, "--effort": true, "--settings": true, "--add-dir": true,
			"--dangerously-skip-permissions": false},
		agent.KindCodex: {"-m": true, "--model": true, "-c": true, "--config": true, "-s": true, "--sandbox": true, "-a": true,
			"--ask-for-approval": true, "-p": true, "--profile": true, "--enable": true, "--disable": true, "--add-dir": true,
			"--full-auto": false, "--dangerously-bypass-approvals-and-sandbox": false, "--yolo": false},
		agent.KindAntigravity: {"--mode": true, "--model": true, "--effort": true, "--settings": true},
	}
	dropFlags = map[string]bool{"-n": true, "--name": true, "-r": true, "--resume": true, "--session-id": true, "--conversation": true, "-i": true, "--prompt-interactive": true}
)

// agentFlags picks keptFlags out of an agent's argv, quoted for a shell.
func agentFlags(kind agent.Kind, argv []string) []string {
	words := argv
	if len(words) > 0 && isJSRuntime(strings.ToLower(filepath.Base(words[0]))) {
		_, words = firstNonFlagArg(words[1:]) // the script
	} else if len(words) > 0 {
		words = words[1:]
	}
	if kind == agent.KindCodex && len(words) > 0 && words[0] == "resume" {
		words = words[1:] // a resumed Codex: its options follow
	}
	var out []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") || w == "--" {
			break
		}
		name, _, inline := strings.Cut(w, "=")
		takes, keep := keptFlags[kind][name]
		hasValue := !inline && i+1 < len(words)
		switch {
		case keep && takes && hasValue:
			out = append(out, shellWord(w), shellWord(words[i+1]))
			i++
		case keep:
			out = append(out, shellWord(w))
		case dropFlags[name] && hasValue && !strings.HasPrefix(words[i+1], "-"):
			i++
		}
	}
	return out
}

// shellWord quotes s for a shell only when it needs it.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return shellQuote(s)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
