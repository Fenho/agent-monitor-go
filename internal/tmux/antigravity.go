package tmux

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type agySummary struct {
	title  string
	status string
}

func antigravityDir() string {
	if d := os.Getenv("ANTIGRAVITY_CLI_DIR"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli")
}

// agyConversationIDs maps each running Antigravity CLI pid to its active
// conversation id by inspecting the conversation DB / lock file it holds open,
// and to the log file it writes.
func agyConversationIDs(pids []string) (ids, logs map[string]string) {
	if len(pids) == 0 {
		return nil, nil
	}
	lsof := "lsof"
	if _, err := exec.LookPath(lsof); err != nil && fileExists("/usr/sbin/lsof") {
		lsof = "/usr/sbin/lsof"
	}
	out, err := exec.Command(lsof, "-Fn", "-p", strings.Join(pids, ",")).Output()
	if err != nil && len(out) == 0 {
		return nil, nil
	}
	return parseLsofConversations(string(out)), parseLsofLogs(string(out))
}

// parseLsofConversations parses `lsof -Fn` output into pid -> conversation id.
func parseLsofConversations(out string) map[string]string {
	ids := map[string]string{}
	var curPID string
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			curPID = line[1:]
		case 'n':
			if curPID == "" {
				continue
			}
			path := line[1:]
			// Prefer the open conversation SQLite DB; fall back to presence lock or brain dir.
			if id, ok := extractConvID(path, "/conversations/", ".db"); ok {
				ids[curPID] = id
			} else if _, has := ids[curPID]; !has {
				if id, ok := extractConvID(path, "/presence/", ".lock"); ok {
					ids[curPID] = id
				} else if id, ok := extractBrainID(path); ok {
					ids[curPID] = id
				}
			}
		}
	}
	return ids
}

func extractConvID(path, marker, suffix string) (string, bool) {
	_, rest, ok := strings.Cut(path, marker)
	if !ok || strings.Contains(rest, "/") {
		return "", false
	}
	if !strings.HasSuffix(rest, suffix) {
		return "", false
	}
	id := strings.TrimSuffix(rest, suffix)
	if id == "" {
		return "", false
	}
	return id, true
}

func extractBrainID(path string) (string, bool) {
	_, rest, ok := strings.Cut(path, "/antigravity-cli/brain/")
	if !ok || rest == "" {
		return "", false
	}
	id, _, _ := strings.Cut(rest, "/")
	if id == "" || strings.HasPrefix(id, ".") {
		return "", false
	}
	return id, true
}

// agySummaries loads recent conversation titles and run statuses from
// Antigravity's local SQLite summary store (best effort; returns nil on error).
func agySummaries(dir string) map[string]agySummary {
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	if _, err := os.Stat(dbPath); err != nil {
		return nil
	}
	query := "SELECT conversation_id, replace(replace(title, char(9), ' '), char(10), ' '), status " +
		"FROM conversation_summaries ORDER BY last_modified_time DESC LIMIT 200;"
	out, err := exec.Command("sqlite3", "-batch", "-noheader", "-cmd", ".timeout 200", "-separator", "\t", dbPath, query).Output()
	if err != nil {
		return nil
	}
	return parseAgySummaries(string(out))
}

func parseAgySummaries(out string) map[string]agySummary {
	m := map[string]agySummary{}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 3 || f[0] == "" {
			continue
		}
		m[f[0]] = agySummary{
			title:  strings.TrimSpace(f[1]),
			status: strings.TrimSpace(f[2]),
		}
	}
	return m
}
