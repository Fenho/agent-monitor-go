package tmux

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// effortOf is the reasoning effort the agent in a pane runs at, or "" if
// unknown. agyLog is the log file an agy process writes to.
func effortOf(kind agent.Kind, pid, paneTitle, cmd, codexSession, agyLog string) string {
	switch kind {
	case agent.KindClaude:
		return claudeEffort(pid, cmd)
	case agent.KindCodex:
		return codexEffort(codexSession, paneTitle)
	case agent.KindAntigravity:
		return agyEffort(agyLog, cmd)
	}
	return ""
}

func envDir(env, fallback string) string {
	if d := os.Getenv(env); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), fallback)
}

var safeID = regexp.MustCompile(`^[0-9a-fA-F-]+$`)

var claudeAttach = regexp.MustCompile(` attach ([0-9a-f]+)\b`)

// claudeSessionID is the session a claude process shows, from Claude Code's own
// per-pid session files. A pane attached to a background job (`claude attach
// <id>`, or a session parked on one) shows that job's session, not its own.
func claudeSessionID(pid, cmd string) string {
	dir := filepath.Join(claudeDir(), "sessions")
	read := func(path string) (s claudeSession) {
		data, _ := os.ReadFile(path)
		_ = json.Unmarshal(data, &s)
		return s
	}
	var job string
	if m := claudeAttach.FindStringSubmatch(cmd); m != nil {
		job = m[1]
	} else {
		s := read(filepath.Join(dir, pid+".json"))
		if s.ParkedJobID == "" {
			return s.SessionID
		}
		job = s.ParkedJobID
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, f := range files {
		if s := read(f); s.JobID == job {
			return s.SessionID
		}
	}
	return ""
}

// claudeEffort reads the status line input that ~/.claude/statusline-command.sh
// saved for the pane's session.
func claudeEffort(pid, cmd string) string {
	id := claudeSessionID(pid, cmd)
	if !safeID.MatchString(id) {
		return ""
	}
	var line struct {
		Effort struct {
			Level string `json:"level"`
		} `json:"effort"`
	}
	data, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".cache", "agent-usage", "claude-sessions", id+".json"))
	_ = json.Unmarshal(data, &line)
	return line.Effort.Level
}

// codexEffort reads the last turn's effort from the thread's rollout file,
// falling back to the configured default.
func codexEffort(sessionID, paneTitle string) string {
	home := envDir("CODEX_HOME", ".codex")
	if sessionID == "" {
		// No hook told us the thread: the pane title starts with its id, cut to
		// 29 characters plus "..." (see paneForThread).
		first, _, _ := strings.Cut(paneTitle, " | ")
		first = strings.TrimSuffix(strings.TrimSuffix(first, "..."), "…")
		if len(first) >= 20 {
			sessionID = first
		}
	}
	if safeID.MatchString(sessionID) {
		if path := rolloutPath(home, sessionID); path != "" {
			if e, _ := lastMatch(path, parseTurnContext); e != "" {
				return e
			}
		}
	}
	data, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	return parseCodexConfigEffort(string(data))
}

var (
	effortMu sync.Mutex
	rollouts = map[string]string{} // thread id -> rollout file
	tailed   = map[string]tailState{}
)

func rolloutPath(home, id string) string {
	effortMu.Lock()
	defer effortMu.Unlock()
	key := home + "\x00" + id
	if p := rollouts[key]; p != "" {
		return p
	}
	m, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*-"+id+"*.jsonl"))
	if len(m) == 0 {
		return ""
	}
	rollouts[key] = m[len(m)-1] // Glob sorts, and names start with the time
	return rollouts[key]
}

func parseTurnContext(line []byte) (string, bool) {
	if !bytes.Contains(line, []byte(`"turn_context"`)) {
		return "", false
	}
	var r struct {
		Type    string `json:"type"`
		Payload struct {
			Effort string `json:"effort"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &r) != nil || r.Type != "turn_context" {
		return "", false
	}
	return r.Payload.Effort, true
}

var codexConfigEffort = regexp.MustCompile(`^\s*model_reasoning_effort\s*=\s*["']([a-z]+)["']`)

// parseCodexConfigEffort reads the top-level setting only, not a profile's.
func parseCodexConfigEffort(toml string) string {
	for _, l := range strings.Split(toml, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "[") {
			break
		}
		if m := codexConfigEffort.FindStringSubmatch(l); m != nil {
			return m[1]
		}
	}
	return ""
}

var (
	agyModelLabel = regexp.MustCompile(`Propagating selected model override to backend: label="([^"]+)"`)
	agyLabelLevel = regexp.MustCompile(`\((?i:(none|low|medium|high|xhigh|max))\)$`)
	agyEffortFlag = regexp.MustCompile(` --effort[= ](none|low|medium|high|xhigh|max)\b`)
)

// parseAgyModel is the effort in a log line that selects a model, e.g.
// `label="Gemini 4 Neon (High)"`; a model without one gives "".
func parseAgyModel(line []byte) (string, bool) {
	m := agyModelLabel.FindSubmatch(line)
	if m == nil {
		return "", false
	}
	if l := agyLabelLevel.FindSubmatch(m[1]); l != nil {
		return strings.ToLower(string(l[1])), true
	}
	return "", true
}

// agyEffort follows the model the process last selected, which /model changes
// mid-session; the --effort flag only covers a log that names none yet.
func agyEffort(logPath, cmd string) string {
	if logPath != "" {
		if e, found := lastMatch(logPath, parseAgyModel); found {
			return e
		}
	}
	if m := agyEffortFlag.FindStringSubmatch(cmd); m != nil {
		return m[1]
	}
	return ""
}

// parseLsofLogs maps each agy pid in `lsof -Fn` output to the log file that is
// its stdout or stderr.
func parseLsofLogs(out string) map[string]string {
	logs := map[string]string{}
	var pid, fd string
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid = line[1:]
		case 'f':
			fd = line[1:]
		case 'n':
			if (fd == "1" || fd == "2") && strings.Contains(line, "/log/") && strings.HasSuffix(line, ".log") {
				logs[pid] = line[1:]
			}
		}
	}
	return logs
}

type tailState struct {
	offset int64
	value  string
	found  bool
}

// lastMatch is the value of the last line of an append-only file that parse
// accepts. Rollouts and logs reach megabytes, so each call reads only the lines
// added since the previous one.
func lastMatch(path string, parse func([]byte) (string, bool)) (string, bool) {
	effortMu.Lock()
	defer effortMu.Unlock()
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	s := tailed[path]
	if fi, err := f.Stat(); err != nil || fi.Size() < s.offset {
		s = tailState{} // rewritten
	}
	if _, err := f.Seek(s.offset, io.SeekStart); err != nil {
		return s.value, s.found
	}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break // an unfinished line is read again next time
		}
		s.offset += int64(len(line))
		if v, ok := parse(line); ok {
			s.value, s.found = v, true
		}
	}
	tailed[path] = s
	return s.value, s.found
}
