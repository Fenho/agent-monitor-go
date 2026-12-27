package tmux

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func codexThreadPrefix(title string) string {
	first, _, _ := strings.Cut(title, " | ")
	first = strings.TrimSuffix(strings.TrimSuffix(first, "..."), "…")
	if len(first) < 20 {
		return ""
	}
	return first
}

var codexThreadID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// A shortened UUID in a title can identify a conflicting thread too.
var codexTitleID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{1,12}$`)

type codexIDs map[string]struct{}

func readCodexIDs() codexIDs {
	data, err := os.ReadFile(filepath.Join(envDir("CODEX_HOME", ".codex"), "session_index.jsonl"))
	if err != nil {
		return nil
	}
	ids := make(codexIDs)
	for line := range bytes.Lines(data) {
		var row struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(line, &row) == nil && codexThreadID.MatchString(row.ID) {
			ids[row.ID] = struct{}{}
		}
	}
	return ids
}

func (ids codexIDs) resolve(title string) string {
	prefix := codexThreadPrefix(title)
	if prefix == "" {
		return ""
	}
	match := ""
	for id := range ids {
		if strings.HasPrefix(id, prefix) {
			if match != "" {
				return ""
			}
			match = id
		}
	}
	return match
}
