package tmux

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
		if json.Unmarshal(line, &row) == nil && safeID.MatchString(row.ID) {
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
